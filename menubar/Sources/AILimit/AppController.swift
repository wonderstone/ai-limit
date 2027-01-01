import AppKit

@MainActor
final class AppController: NSObject, NSApplicationDelegate, NSWindowDelegate, NSMenuDelegate {
    /// Side-effect seams. `live()` reproduces the production wiring exactly; tests inject fakes so they
    /// never hit the local API, launch the browser helper, open URLs or put windows on screen.
    struct Environment {
        var api: QuotaAPI
        var fetchQuota: @Sendable (_ fresh: Bool) async throws -> Quota
        var fetchHealth: @Sendable () async throws -> Health
        var refreshBridge: @Sendable (_ force: Bool) async -> BrowserBridge.Result?
        var loadRouting: @Sendable () -> RoutingSummary
        var preferences: Preferences
        var openURL: @MainActor (URL) -> Void
        var openURLInProfile: @MainActor (_ url: URL, _ profile: String, _ onFailure: @escaping @MainActor () -> Void) -> Bool = { _, _, _ in false }
        var makeDashboard: @MainActor (_ content: NSViewController, _ delegate: any NSWindowDelegate) -> NSPanel
        var presentDashboard: @MainActor (_ panel: NSPanel, _ activate: Bool) -> Void

        static func live() -> Environment {
            let api = QuotaAPI()
            let browserBridge = BrowserBridge()
            return Environment(
                api: api,
                fetchQuota: { fresh in try await api.quota(fresh: fresh) },
                fetchHealth: { try await api.health() },
                refreshBridge: { force in await browserBridge.refresh(force: force) },
                loadRouting: { RoutingSummary.load() },
                preferences: Preferences(),
                openURL: { NSWorkspace.shared.open($0) },
                openURLInProfile: { url, profile, onFailure in
                    AppController.openInBoundBrowser(url, profile: profile, onFailure: onFailure)
                },
                makeDashboard: { content, delegate in AppController.makeDashboardPanel(content: content, delegate: delegate) },
                presentDashboard: { panel, activate in
                    if activate {
                        AppController.activateApp()
                        panel.makeKeyAndOrderFront(nil)
                        panel.orderFrontRegardless()
                    } else {
                        panel.orderFront(nil)
                    }
                })
        }
    }

    private let api: QuotaAPI
    private let fetchQuota: @Sendable (_ fresh: Bool) async throws -> Quota
    private let fetchHealth: @Sendable () async throws -> Health
    private let refreshBridge: @Sendable (_ force: Bool) async -> BrowserBridge.Result?
    private let loadRouting: @Sendable () -> RoutingSummary
    private let openURL: @MainActor (URL) -> Void
    private let openURLInProfile: @MainActor (_ url: URL, _ profile: String, _ onFailure: @escaping @MainActor () -> Void) -> Bool
    private let makeDashboard: @MainActor (_ content: NSViewController, _ delegate: any NSWindowDelegate) -> NSPanel
    private let presentDashboard: @MainActor (_ panel: NSPanel, _ activate: Bool) -> Void
    private let dashboardSurface = DashboardSurface()
    let statusMenu = NSMenu()
    private var statusItem: NSStatusItem?
    private var dashboard: NSPanel?
    private var settings: NSWindow?
    private var detail: NSPanel?
    private var timer: Timer?
    private var updateTask: Task<Void, Never>?
    enum Refresh: Int, Comparable {
        case automatic, apiOnly, manual
        static func < (lhs: Self, rhs: Self) -> Bool { lhs.rawValue < rhs.rawValue }
    }
    private(set) var pendingRefresh: Refresh?
    private(set) var preferences: Preferences
    private(set) var quota: Quota?
    private(set) var health: Health?
    private(set) var apiUnavailable = false
    private(set) var bridgeUnavailable = false
    private(set) var pageFailures: Set<String> = []
    private var routing = RoutingSummary()
    private weak var backendStatusLabel: NSTextField?
    private var labels: Labels { preferences.labels }
    private var presentation: ReadingPresentation {
        ReadingPresentation(labels: labels, period: preferences.period)
    }

    override convenience init() {
        self.init(environment: .live())
    }

    init(environment: Environment) {
        api = environment.api
        fetchQuota = environment.fetchQuota
        fetchHealth = environment.fetchHealth
        refreshBridge = environment.refreshBridge
        loadRouting = environment.loadRouting
        preferences = environment.preferences
        openURL = environment.openURL
        openURLInProfile = environment.openURLInProfile
        makeDashboard = environment.makeDashboard
        presentDashboard = environment.presentDashboard
        super.init()
    }

    /// The refresh currently running, if any (read-only; lets callers await completion).
    var inFlightRefresh: Task<Void, Never>? { updateTask }

    /// Whether the dashboard panel exists (created, not necessarily on screen).
    var hasDashboard: Bool { dashboard != nil }

    func applicationDidFinishLaunching(_ notification: Notification) {
        if let identifier = Bundle.main.bundleIdentifier,
           NSRunningApplication.runningApplications(withBundleIdentifier: identifier)
            .contains(where: {
                $0.processIdentifier != ProcessInfo.processInfo.processIdentifier
                    && $0.bundleURL?.resolvingSymlinksInPath() == Bundle.main.bundleURL.resolvingSymlinksInPath()
            }) {
            NSApp.terminate(nil)
            return
        }
        let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        statusItem = item
        if let button = item.button {
            let symbol = NSImage(systemSymbolName: "gauge.with.dots.needle.67percent", accessibilityDescription: "AI Limit")
                ?? NSImage(systemSymbolName: "gauge", accessibilityDescription: "AI Limit")
            if let symbol {
                let configuration = NSImage.SymbolConfiguration(pointSize: 14, weight: .semibold)
                let icon = symbol.withSymbolConfiguration(configuration) ?? symbol
                icon.isTemplate = true
                button.image = icon
                button.imagePosition = .imageOnly
            } else {
                button.title = "AI"
            }
        }
        statusMenu.delegate = self
        item.menu = statusMenu
        render()
        if preferences.openDashboard { showDashboard(activate: false) }
        refresh()
        let timer = Timer(timeInterval: 60, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.refresh() }
        }
        RunLoop.main.add(timer, forMode: .common)
        self.timer = timer
    }

    func applicationWillTerminate(_ notification: Notification) {
        timer?.invalidate()
        updateTask?.cancel()
    }

    func windowWillClose(_ notification: Notification) {
        if let window = notification.object as? NSWindow, window === dashboard {
            preferences.openDashboard = false
        }
    }

    func menuNeedsUpdate(_ menu: NSMenu) {
        guard menu === statusMenu else { return }
        ClassicMenu(preferences: preferences, quota: quota,
                    dashboardVisible: dashboard?.isVisible == true,
                    loginAvailable: LoginItem.available, loginEnabled: LoginItem.enabled)
            .populate(menu) { [weak self] command in self?.perform(command) }
    }

    func perform(_ command: ClassicMenu.Command) {
        switch command {
        case .dashboard:
            if dashboard?.isVisible == true { dashboard?.close() }
            else { showDashboard() }
        case .refresh: refresh(.manual)
        case .pageSync: openPageSync()
        case .importReading: importReading()
        case .period(let period): preferences.period = period
        case .language(let language): preferences.language = language
        case .service(let provider): preferences.set(provider, visible: !preferences.includes(provider))
        case .credit(let billing): preferences.set(billing, visible: !preferences.includes(billing))
        case .login: setLoginItem(!LoginItem.enabled)
        case .open(let url): open(url)
        case .settings: showSettings()
        case .quit: NSApp.terminate(nil)
        }
        render()
        renderSettings()
    }

    func refresh(_ mode: Refresh = .automatic) {
        if updateTask != nil {
            if mode != .automatic { pendingRefresh = max(pendingRefresh ?? mode, mode) }
            return
        }
        let fetchQuota = fetchQuota, fetchHealth = fetchHealth, refreshBridge = refreshBridge
        updateTask = Task {
            if quota == nil && mode == .automatic {
                quota = try? await fetchQuota(false)
                if quota != nil { render() }
            }
            if mode != .apiOnly, let result = await refreshBridge(mode == .manual) {
                bridgeUnavailable = !result.ok
                if mode == .manual {
                    pageFailures = Set((result.pages ?? [:]).filter { !$0.value }.keys)
                }
            }
            async let status = try? fetchHealth()
            do {
                quota = try await fetchQuota(mode != .automatic)
                apiUnavailable = false
            } catch {
                apiUnavailable = true
            }
            health = await status
            routing = loadRouting()
            updateTask = nil
            let retry = pendingRefresh
            pendingRefresh = nil
            render()
            if let retry { refresh(retry) }
        }
        render()
    }

    var readingStatus: String {
        if apiUnavailable {
            return quota == nil
                ? labels("Go backend unavailable · 127.0.0.1:17655", "Go 后台未连接 · 127.0.0.1:17655")
                : labels("Go backend unavailable · showing last readings", "Go 后台未连接 · 显示上次读数")
        } else if updateTask != nil {
            return labels("Refreshing quota…", "正在刷新额度…")
        } else if bridgeUnavailable {
            return labels("Browser refresh unavailable · showing API readings", "浏览器刷新失败 · 显示 API 读数")
        } else if let time = quota?.generatedAt.flatMap({ JSONValue.string($0).date }) {
            let clock = time.formatted(.dateTime.hour(.twoDigits(amPM: .omitted)).minute(.twoDigits).second(.twoDigits).locale(Locale(identifier: "en_GB")))
            return labels("Last refresh: \(clock)", "上次刷新: \(clock)")
        } else {
            return labels("Connecting to the Go backend…", "正在连接 Go 后台…")
        }
    }

    private func open(_ url: URL) {
        if let profile = Self.boundBrowserProfile(for: url, quota: quota) {
            var didFallback = false
            let fallback: @MainActor () -> Void = { [openURL] in
                guard !didFallback else { return }
                didFallback = true
                openURL(url)
            }
            if openURLInProfile(url, profile, fallback) {
                return
            }
            fallback()
            return
        }
        openURL(url)
    }

    private static func nonEmptyProfile(_ value: String?) -> String? {
        guard let trimmed = value?.trimmingCharacters(in: .whitespacesAndNewlines), !trimmed.isEmpty else {
            return nil
        }
        return trimmed
    }

    static func boundBrowserProfile(for url: URL, quota: Quota?) -> String? {
        guard let quota else { return nil }
        if let billing = Billing.allCases.first(where: { $0.url == url }) {
            return nonEmptyProfile(quota.apiCredits.providers[billing.rawValue]?.object("account_identity").text("profile"))
        }
        if url == Provider.googleFlow.dashboard {
            return nonEmptyProfile(quota.apiCredits.providers[Billing.google.rawValue]?.object("account_identity").text("profile"))
                ?? nonEmptyProfile(quota.providers[Provider.googleFlow.rawValue]?.text("browser_profile"))
        }
        return nil
    }

    static func browserLaunchSpec(url: URL, profile: String) -> (executable: String, bundleID: String, arguments: [String])? {
        guard url.scheme?.lowercased() == "https" else { return nil }
        let parts = profile.trimmingCharacters(in: .whitespacesAndNewlines)
            .split(separator: "/", maxSplits: 1, omittingEmptySubsequences: false)
            .map(String.init)
        guard parts.count == 2 else { return nil }
        let dir = parts[1].trimmingCharacters(in: .whitespacesAndNewlines)
        let validDir = dir == "Default"
            || dir.range(of: #"\AProfile [0-9]+\z"#, options: .regularExpression) != nil
        guard validDir else { return nil }
        switch parts[0].trimmingCharacters(in: .whitespacesAndNewlines) {
        case "Chrome":
            return ("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
                    "com.google.Chrome", ["--profile-directory=\(dir)", url.absoluteString])
        case "Chrome Canary":
            return ("/Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary",
                    "com.google.Chrome.canary", ["--profile-directory=\(dir)", url.absoluteString])
        default:
            return nil
        }
    }

    static let earlyLaunchFailureWindow: Duration = .seconds(5)

    @MainActor
    static func launchProcess(
        executable: String,
        arguments: [String],
        earlyFailureWindow: Duration = earlyLaunchFailureWindow,
        onEarlyFailure: @escaping @MainActor () -> Void
    ) -> Bool {
        guard FileManager.default.isExecutableFile(atPath: executable) else { return false }
        let process = Process()
        process.executableURL = URL(fileURLWithPath: executable)
        process.arguments = arguments
        process.standardOutput = FileHandle.nullDevice
        process.standardError = FileHandle.nullDevice
        let startedAt = ContinuousClock.now
        process.terminationHandler = { proc in
            let elapsed = ContinuousClock.now - startedAt
            let failed = proc.terminationReason == .uncaughtSignal || proc.terminationStatus != 0
            guard failed, elapsed <= earlyFailureWindow else { return }
            Task { @MainActor in
                onEarlyFailure()
            }
        }
        do {
            try process.run()
            return true
        } catch {
            process.terminationHandler = nil
            return false
        }
    }

    @MainActor
    static func openInBoundBrowser(
        _ url: URL,
        profile: String,
        onFailure: @escaping @MainActor () -> Void
    ) -> Bool {
        guard let spec = browserLaunchSpec(url: url, profile: profile) else { return false }
        guard launchProcess(executable: spec.executable, arguments: spec.arguments, onEarlyFailure: onFailure) else {
            return false
        }
        NSRunningApplication.runningApplications(withBundleIdentifier: spec.bundleID).first?.activate()
        return true
    }

    private func render() {
        let status = readingStatus
        statusItem?.button?.toolTip = "ai-limit — \(status)"
        statusItem?.button?.setAccessibilityLabel("ai-limit — \(status)")
        backendStatusLabel?.stringValue = backendDescription()
        if dashboard != nil { renderDashboard(status: status) }
    }

    private func renderDashboard(status: String) {
        let refreshButton = dashboardButton(labels("Refresh", "刷新"), symbol: "arrow.clockwise") { [weak self] in
            self?.refresh(.manual)
        }
        if updateTask != nil { refreshButton.toolTip = labels("Queue another refresh", "排队再次刷新") }
        let settingsButton = dashboardButton(labels("Settings", "设置"), symbol: "gearshape") { [weak self] in
            self?.showSettings()
        }
        let content = DashboardContent(quota: quota, preferences: preferences, routing: routing,
                                       apiUnavailable: apiUnavailable, pageFailures: pageFailures)
        let empty = content.columns.allSatisfy(\.isEmpty)
        let install = empty && quota == nil && apiUnavailable ? backendInstaller.map(installButton) : nil
        let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String
        let build = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String
        let badge = version.map { "v\($0)" + (build.map { " (\($0))" } ?? "") } ?? ""
        let message = empty && quota != nil && !apiUnavailable
            ? labels("No visible providers. Choose providers in Settings.", "没有可见服务。请在设置中选择服务。")
            : status
        dashboard?.title = ["AI Limit", version.map { "v\($0)" }].compactMap { $0 }.joined(separator: " ")
        dashboardSurface.update(content, labels: labels, version: badge,
                                routing: routing.baseSummary(labels, liveQuota: quota),
                                routingByok: routing.byokSummary(labels),
                                status: message, actions: [refreshButton, settingsButton], emptyAction: install,
                                open: { [weak self] in self?.open($0) },
                                detail: { [weak self] source in
                                    if case .provider(let provider) = source {
                                        self?.showDetail(provider, endpoint: provider.endpoint)
                                    }
                                }) { [weak self] in
            self?.dashboardMenu(for: $0)
        }
    }

    private func dashboardButton(_ title: String, symbol: String, action: @escaping () -> Void) -> ActionButton {
        let button = ActionButton("", systemImage: symbol) { _ in action() }
        button.imagePosition = .imageOnly
        button.isBordered = false
        button.contentTintColor = dashboardColor(0xa1a1aa)
        button.toolTip = title
        button.setAccessibilityLabel(title)
        return button
    }

    func dashboardMenu(for source: DashboardContent.Source) -> NSMenu? {
        let menu = NSMenu()
        switch source {
        case .provider(let provider):
            if let url = provider.dashboard {
                menu.addItem(DashboardMenuItem(labels("Provider", "官网")) { [weak self] in self?.open(url) })
            }
            if let endpoint = provider.endpoint {
                menu.addItem(DashboardMenuItem(labels("Check", "核对")) { [weak self] in
                    self?.showDetail(provider, endpoint: endpoint)
                })
            }
        case .billing(let billing):
            menu.addItem(DashboardMenuItem(labels("Billing", "账单")) { [weak self] in self?.open(billing.url) })
        }
        return menu.items.isEmpty ? nil : menu
    }

    func providerCard(_ provider: Provider, _ reading: Record) -> NSView {
        let pageFailed = provider == .grok && pageFailures.contains(provider.rawValue)
        let stale = pageFailed || apiUnavailable || presentation.isStale(reading)
        let lines = presentation.provider(provider, reading)
        let active: String? = stale ? labels("Stale", "旧数据")
            : reading.text("plan_label") ?? reading.text("plan") ?? routing.dashboardBadge(provider.rawValue, labels, liveQuota: quota)?.text
        let note = pageFailed ? pageFailureNote(reading)
            : presentation.note(reading) ?? (lines.isEmpty ? labels("No quota reported", "暂无额度读数") : nil)
        var actions: [NSView] = []
        if let url = provider.dashboard {
            actions.append(ActionButton(labels("Provider", "官网")) { [weak self] _ in
                self?.open(url)
            })
        }
        if let endpoint = provider.endpoint {
            actions.append(ActionButton(labels("Check", "核对")) { [weak self] _ in
                self?.showDetail(provider, endpoint: endpoint)
            })
        }
        return quotaCard(title: provider.name, subtitle: active, lines: lines, notice: note, stale: stale, actions: actions)
    }

    func pageFailureNote(_ reading: Record) -> String {
        let message = labels("Website sync failed", "官网读数同步失败")
        guard let time = labels.date(reading.value("observed_at")) else { return message }
        return labels("\(message) · last read \(time)", "\(message) · 上次读取 \(time)")
    }

    private func showDashboard(activate: Bool = true) {
        let panel = dashboard ?? makeDashboard(dashboardSurface, self)
        dashboard = panel
        if !preferences.openDashboard { preferences.openDashboard = true }
        render()
        presentDashboard(panel, activate)
    }

    private static func makeDashboardPanel(content: NSViewController, delegate: any NSWindowDelegate) -> NSPanel {
        let panel = NSPanel(contentRect: NSRect(origin: .zero, size: DashboardSurface.defaultSize),
                            styleMask: [.titled, .closable, .resizable, .miniaturizable],
                            backing: .buffered, defer: false)
        panel.titleVisibility = .hidden
        panel.titlebarAppearsTransparent = true
        panel.appearance = NSAppearance(named: .darkAqua)
        panel.backgroundColor = dashboardColor(0x15171c)
        panel.contentViewController = content
        panel.contentMinSize = NSSize(width: 420, height: 260)
        panel.isReleasedWhenClosed = false
        panel.hidesOnDeactivate = false
        panel.level = .floating
        panel.collectionBehavior = [.moveToActiveSpace, .fullScreenAuxiliary]
        panel.delegate = delegate
        let restored = panel.setFrameAutosaveName("AiLimitDashboard")
        let defaultRect = panel.frameRect(forContentRect: NSRect(origin: .zero, size: DashboardSurface.defaultSize))
        if !restored || panel.frame.width < 420 || panel.frame.height < 260 {
            if let screen = NSScreen.main ?? NSScreen.screens.first {
                let available = screen.visibleFrame.insetBy(dx: 16, dy: 16)
                let w = min(defaultRect.width, available.width)
                let h = min(defaultRect.height, available.height)
                panel.setFrame(NSRect(x: available.midX - w / 2, y: available.midY - h / 2, width: w, height: h),
                               display: false)
            } else {
                panel.setFrame(defaultRect, display: false)
                panel.center()
            }
        }
        return panel
    }

    /// Providers without their own API route (LLM API) show the reading already loaded.
    private func showDetail(_ provider: Provider, endpoint: String?) {
        detail?.close()
        let surface = QuotaSurface()
        let panel = NSPanel(contentRect: NSRect(x: 0, y: 0, width: 450, height: 450),
                            styleMask: [.titled, .closable, .resizable], backing: .buffered, defer: false)
        panel.title = provider.name
        panel.isReleasedWhenClosed = false
        panel.contentViewController = surface
        panel.center()
        detail = panel
        surface.update(title: provider.name, message: labels("Checking local API…", "正在核对本地 API…"),
                       actions: [], cards: [], footerActions: [])
        panel.makeKeyAndOrderFront(nil)
        let show: (Record) -> Void = { [weak self] reading in
            guard let self else { return }
            let details = [reading.text("source"), labels.date(reading["observed_at"])].compactMap { $0 }
            surface.update(title: provider.name, message: details.joined(separator: " · "),
                           actions: [], cards: [providerCard(provider, reading)], footerActions: [])
        }
        guard let endpoint else {
            show(quota?.providers[provider.rawValue] ?? [:])
            return
        }
        Task {
            do {
                show(try await api.provider(endpoint))
            } catch {
                surface.update(title: provider.name, message: labels("Provider query failed", "服务查询失败"),
                               actions: [], cards: [], footerActions: [])
            }
        }
    }

    private func openPageSync() { openURL(api.base.appending(path: "page-sync")) }

    private func showSettings() {
        if settings == nil {
            let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 460, height: 548),
                                  styleMask: [.titled, .closable], backing: .buffered, defer: false)
            window.isReleasedWhenClosed = false
            window.center()
            settings = window
        }
        settings?.title = labels("ai-limit Settings", "ai-limit 设置")
        renderSettings()
        Self.activateApp()
        settings?.makeKeyAndOrderFront(nil)
    }

    private func renderSettings() {
        guard let settings else { return }
        let stack = verticalStack(spacing: 11, edge: NSEdgeInsets(top: 16, left: 18, bottom: 16, right: 18),
                                  scrolling: true)
        let scroll = NSScrollView()
        scroll.hasVerticalScroller = true
        scroll.autohidesScrollers = true
        scroll.documentView = stack
        stack.translatesAutoresizingMaskIntoConstraints = false
        NSLayoutConstraint.activate([
            stack.leadingAnchor.constraint(equalTo: scroll.contentView.leadingAnchor),
            stack.topAnchor.constraint(equalTo: scroll.contentView.topAnchor),
            stack.widthAnchor.constraint(equalTo: scroll.contentView.widthAnchor),
        ])
        settings.contentView = scroll

        stack.addFullWidth(horizontalStack([label(labels("Language", "语言"), weight: .semibold),
            radio("English", selected: preferences.language == "en") { $0.preferences.language = "en" },
            radio("简体中文", selected: preferences.language == "zh") { $0.preferences.language = "zh" }]))
        stack.addFullWidth(horizontalStack([label(labels("Status bar window", "菜单栏额度周期"), weight: .semibold),
            radio(labels("5 hours", "5 小时"), selected: preferences.period == "5h") { $0.preferences.period = "5h" },
            radio(labels("7 days", "7 天"), selected: preferences.period == "7d") { $0.preferences.period = "7d" }]))
        let login = ActionButton(labels("Launch at login", "登录时启动"), kind: .switch) { [weak self] sender in
            sender.isEnabled = false
            self?.setLoginItem(sender.state == .on)
        }
        login.isEnabled = LoginItem.available
        login.state = LoginItem.enabled ? .on : .off
        stack.addFullWidth(login)
        if !LoginItem.available {
            stack.addFullWidth(label(labels("Install in Applications to change launch at login.", "安装到“应用程序”后可设置登录启动。"),
                                     size: 11, color: .secondaryLabelColor, wrapping: true))
        }

        stack.addFullWidth(label(labels("Visible providers", "可见服务"), weight: .semibold))
        let providers = Provider.allCases.map { item in
            checkbox(item.name, selected: preferences.includes(item)) { owner, visible in owner.preferences.set(item, visible: visible) }
        }
        let credits = Billing.allCases.map { item in
            checkbox(item.name, selected: preferences.includes(item)) { owner, visible in owner.preferences.set(item, visible: visible) }
        }
        let grid = NSGridView(views: stride(from: 0, to: providers.count, by: 3).map { index in
            Array(providers[index..<min(index + 3, providers.count)])
        } + [credits])
        grid.columnSpacing = 14
        grid.rowSpacing = 6
        stack.addFullWidth(grid)

        stack.addFullWidth(label(labels("Website readings", "官网读数"), weight: .semibold))
        stack.addFullWidth(horizontalStack([
            ActionButton(labels("Sync instructions", "同步说明")) { [weak self] _ in self?.openPageSync() },
            ActionButton(labels("Import copied website reading", "导入已复制的官网读数")) { [weak self] _ in self?.importReading() },
        ]))
        if let extensionFolder = Bundle.main.resourceURL?.appending(path: "page-refresh"),
           FileManager.default.fileExists(atPath: extensionFolder.path) {
            stack.addFullWidth(ActionButton(labels("Show browser extension in Finder", "在访达显示浏览器扩展")) { _ in
                NSWorkspace.shared.activateFileViewerSelecting([extensionFolder])
            })
        }

        stack.addFullWidth(label(labels("Local backend", "本地后台"), weight: .semibold))
        let backend = label(backendDescription(), color: .secondaryLabelColor)
        backendStatusLabel = backend
        stack.addFullWidth(backend)
        if let installer = backendInstaller { stack.addFullWidth(installButton(installer)) }
        stack.addFullWidth(ActionButton(labels("Open project repository", "打开项目仓库")) { [weak self] _ in
            self?.openURL(URL(string: "https://github.com/wonderstone/ai-limit")!)
        })
        if let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String {
            stack.addFullWidth(label("ai-limit v\(version)", size: 11, color: .secondaryLabelColor))
        }
    }

    func backendDescription() -> String {
        let daemon = health?.status == "ready"
            ? labels("Ready", "就绪") + (health?.version.map { " · v\($0)" } ?? "")
            : labels("Unavailable", "未连接")
        let bridge = health?.widgetBridge?.text("status")
        let backendInfo = [daemon, bridge.map { labels("Browser bridge \($0)", "浏览器桥接 \($0)") }]
        return backendInfo.compactMap { $0 }.joined(separator: " · ")
    }

    private func setLoginItem(_ enabled: Bool) {
        Task {
            do {
                try await Task.detached(priority: .utility) { try LoginItem.set(enabled) }.value
            } catch {
                alert(labels("Could not change launch at login", "无法更改登录启动"))
            }
            renderSettings()
        }
    }

    private func radio(_ title: String, selected: Bool, action: @escaping (AppController) -> Void) -> ActionButton {
        let button = ActionButton(title, kind: .radio) { [weak self] _ in
            guard let self else { return }
            action(self)
            render()
            renderSettings()
        }
        button.state = selected ? .on : .off
        return button
    }

    private func checkbox(_ title: String, selected: Bool,
                          action: @escaping (AppController, Bool) -> Void) -> ActionButton {
        let button = ActionButton(title, kind: .switch) { [weak self] sender in
            guard let self else { return }
            action(self, sender.state == .on)
            render()
        }
        button.state = selected ? .on : .off
        return button
    }

    private var backendInstaller: URL? {
        let path = Bundle.main.resourceURL?.appending(path: "install-api-agent.sh")
        return path.flatMap { FileManager.default.isExecutableFile(atPath: $0.path) ? $0 : nil }
    }

    private func installButton(_ installer: URL) -> ActionButton {
        ActionButton(labels("Install Go Backend…", "安装 Go 后台…")) { [weak self] _ in
            self?.installBackend(installer)
        }
    }

    private func installBackend(_ installer: URL) {
        let dialog = NSAlert()
        dialog.messageText = labels("Install the local Go backend?", "安装本地 Go 后台？")
        dialog.informativeText = labels("This installs the bundled ai-limit commands and starts the user LaunchAgent.",
                                        "这会安装随附的 ai-limit 命令并启动当前用户的 LaunchAgent。")
        dialog.addButton(withTitle: labels("Install", "安装"))
        dialog.addButton(withTitle: labels("Cancel", "取消"))
        guard dialog.runModal() == .alertFirstButtonReturn else { return }
        Task {
            let result = await Task.detached(priority: .utility) {
                Self.runCommand(installer, ["--bundled"])
            }.value
            if result {
                refresh(.apiOnly)
            } else {
                alert(labels("The Go backend installation failed", "Go 后台安装失败"))
            }
        }
    }

    private func importReading() {
        let path = Bundle.main.bundleURL.appending(path: "Contents/Helpers/ai-limit-menubar-bridge")
        guard let text = NSPasteboard.general.string(forType: .string), !text.isEmpty,
              text.utf8.count <= 4096, FileManager.default.isExecutableFile(atPath: path.path) else {
            alert(labels("Copy a valid website reading first", "请先复制有效的官网读数"))
            return
        }
        let data = Data(text.utf8)
        Task {
            let result = await Task.detached(priority: .utility) {
                Self.runCommand(path, ["import-page"], input: data)
            }.value
            if result {
                if let provider = (try? JSONDecoder().decode(JSONValue.self, from: data))?.object.text("provider") {
                    pageFailures.remove(provider)
                }
                refresh(.apiOnly)
            } else {
                alert(labels("Check the copied website reading and configured account", "请核对复制的官网读数与已配置的账号"))
            }
        }
    }

    nonisolated private static func runCommand(_ executable: URL, _ arguments: [String], input: Data? = nil) -> Bool {
        let task = Process()
        task.executableURL = executable
        task.arguments = arguments
        task.standardOutput = FileHandle.nullDevice
        task.standardError = FileHandle.nullDevice
        let pipe = Pipe()
        task.standardInput = input == nil ? FileHandle.nullDevice : pipe
        do {
            try task.run()
            if let input {
                try pipe.fileHandleForWriting.write(contentsOf: input)
                try pipe.fileHandleForWriting.close()
            }
            task.waitUntilExit()
            return task.terminationStatus == 0
        } catch {
            try? pipe.fileHandleForWriting.close()
            return false
        }
    }

    private func alert(_ message: String) {
        let alert = NSAlert()
        alert.messageText = message
        alert.runModal()
    }

    private static func activateApp() {
        if #available(macOS 14, *) { NSApp.activate() }
        else { NSApp.activate(ignoringOtherApps: true) }
    }
}
