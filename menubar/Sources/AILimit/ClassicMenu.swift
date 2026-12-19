import AppKit

@MainActor
struct ClassicMenu {
    enum Command {
        case dashboard, refresh, pageSync, importReading, login, settings, quit
        case period(String), language(String), service(Provider), credit(Billing), open(URL)
    }

    private static let services: [Provider] = [
        .claude, .codex, .deepseek, .venice, .runninghub, .cloudflare,
        .google, .gemini, .googleFlow, .copilot, .grok, .llmAPI,
    ]
    private static let credits: [Billing] = [.openai, .claude, .google]
    private static let repository = URL(string: "https://github.com/wonderstone/ai-limit")!
    // Order and labels follow the v0.3.88 menu.
    private static let links: [(english: String, chinese: String, url: URL?)] = [
        ("Open CodeX analytics", "打开 CodeX 分析页", Provider.codex.dashboard),
        ("Open Claude usage", "打开 Claude 用量页", Provider.claude.dashboard),
        ("Open Claude API billing", "打开 Claude API 账单页", Billing.claude.url),
        ("Open OpenAI API billing", "打开 OpenAI API 账单页", Billing.openai.url),
        ("Open DeepSeek usage", "打开 DeepSeek 用量页", Provider.deepseek.dashboard),
        ("Open Venice API dashboard", "打开 Venice API 页", Provider.venice.dashboard),
        ("Open RunningHub", "打开 RunningHub", Provider.runninghub.dashboard),
        ("Open Cloudflare credits", "打开 Cloudflare 额度页", Provider.cloudflare.dashboard),
        ("Open Google quota docs", "打开 Google 配额说明页", Provider.google.dashboard),
        ("Open Google API credits", "打开 Google API 赠金页", Billing.google.url),
        ("Open Gemini App usage", "打开 Gemini App 用量页", Provider.gemini.dashboard),
        ("Open Google Flow", "打开 Google Flow", Provider.googleFlow.dashboard),
        ("Open Copilot usage", "打开 Copilot 用量页", Provider.copilot.dashboard),
        ("Open Grok usage", "打开 Grok 用量页", Provider.grok.dashboard),
    ]

    let preferences: Preferences
    let quota: Quota?
    let dashboardVisible: Bool
    let loginAvailable: Bool
    let loginEnabled: Bool

    private var labels: Labels { preferences.labels }

    func populate(_ menu: NSMenu, perform: @escaping (Command) -> Void) {
        menu.removeAllItems()
        menu.autoenablesItems = false
        menu.minimumWidth = 290

        func action(_ title: String, _ command: Command, checked: Bool = false) -> NSMenuItem {
            let item = MenuAction(title) { perform(command) }
            item.state = checked ? .on : .off
            return item
        }

        let signIns = signInTargets()
        if !signIns.isEmpty {
            for target in signIns {
                menu.addItem(action(labels("⚠️ Sign in to \(target.name)…", "⚠️ 重新登录 \(target.name)…"), .open(target.url)))
            }
            menu.addItem(.separator())
        }

        menu.addItem(action(dashboardVisible ? labels("Hide quota widget", "隐藏独立额度浮窗")
                                               : labels("Open quota widget", "打开独立额度浮窗"), .dashboard))
        menu.addItem(action(labels("Refresh now", "立即刷新"), .refresh))
        menu.addItem(action(labels("Sync website readings…", "同步官网读数…"), .pageSync))
        menu.addItem(action(labels("Import copied website reading", "导入已复制的官网读数"), .importReading))
        menu.addItem(.separator())

        let fiveHours = labels("5 hours", "5 小时")
        let sevenDays = labels("7 days", "7 天")
        let period = preferences.period == "5h" ? fiveHours : sevenDays
        let language = labels("English", "中文")
        menu.addItem(submenu(labels("Default window (\(period))", "默认窗口（\(period)）"), [
            action(fiveHours, .period("5h"), checked: preferences.period == "5h"),
            action(sevenDays, .period("7d"), checked: preferences.period == "7d"),
        ]))
        menu.addItem(submenu(labels("Language (\(language))", "语言（\(language)）"), [
            action("中文", .language("zh"), checked: preferences.language == "zh"),
            action("English", .language("en"), checked: preferences.language == "en"),
        ]))
        let services = Self.services.filter { preferences.includes($0) }
        let selection = services.count == Self.services.count
            ? labels("All", "全部") : services.map(name).joined(separator: ", ")
        let serviceActions = Self.services.map { action(name($0), .service($0), checked: preferences.includes($0)) }
        let creditActions = Self.credits.map { action(name($0), .credit($0), checked: preferences.includes($0)) }
        menu.addItem(submenu(labels("Services (\(selection))", "监控服务（\(selection)）"),
                             serviceActions + [.separator()] + creditActions))

        let login = action(labels("Launch at Login", "开机自启"), .login, checked: loginEnabled)
        login.isEnabled = loginAvailable
        login.toolTip = loginAvailable ? nil : labels("Available in the installed app", "安装到“应用程序”后可设置登录启动")
        menu.addItem(login)
        menu.addItem(.separator())

        for link in Self.links {
            if let url = link.url { menu.addItem(action(labels(link.english, link.chinese), .open(url))) }
        }
        menu.addItem(.separator())

        let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? ""
        let build = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String ?? ""
        let project = version.isEmpty ? "ai-limit" : "ai-limit \(version)"
        let full = build.isEmpty ? project : "\(project) (\(build))"
        let monitors = "Claude / CodeX / DeepSeek / Venice / RunningHub / Cloudflare / Google / Gemini App / Copilot / Grok"
        menu.addItem(submenu(labels("Project (\(project))", "项目信息（\(project)）"), [
            action(labels("Open project repository", "打开项目仓库"), .open(Self.repository)),
            info(labels("Version: \(full)", "版本：\(full)")),
            info(labels("Monitors: \(monitors)", "监控：\(monitors)")),
            info(labels("Surfaces: menu bar / CLI / daemon", "界面：菜单栏 / CLI / daemon")),
            info(labels("Status: current build includes Google, Gemini App, GitHub Copilot, and Grok quota",
                        "状态：当前版本已接入 Google、Gemini App、GitHub Copilot 与 Grok 配额")),
            .separator(),
            action(labels("Settings…", "设置…"), .settings),
        ]))
        menu.addItem(.separator())
        menu.addItem(action(labels("Quit", "退出"), .quit))
    }

    private func signInTargets() -> [(name: String, url: URL)] {
        guard let quota else { return [] }
        let providers: [(String, URL)] = Self.services.compactMap { provider in
            guard preferences.includes(provider), let reading = quota.providers[provider.rawValue],
                  SignIn.required(reading), let url = provider.dashboard else { return nil }
            return (name(provider), url)
        }
        let credits: [(String, URL)] = Self.credits.compactMap { billing in
            guard preferences.includes(billing), let reading = quota.apiCredits.providers[billing.rawValue],
                  SignIn.required(reading) else { return nil }
            return (name(billing), billing.url)
        }
        return providers + credits
    }

    private func name(_ provider: Provider) -> String {
        switch provider {
        case .codex: "CodeX"
        case .google: "Google"
        case .gemini: "Gemini App"
        case .copilot: "Copilot"
        default: provider.name
        }
    }

    private func name(_ billing: Billing) -> String {
        billing == .google ? "Google AI Studio" : billing.name
    }

    private func info(_ title: String) -> NSMenuItem {
        let item = NSMenuItem(title: title, action: nil, keyEquivalent: "")
        item.isEnabled = false
        return item
    }

    private func submenu(_ title: String, _ items: [NSMenuItem]) -> NSMenuItem {
        let item = NSMenuItem(title: title, action: nil, keyEquivalent: "")
        item.submenu = makeMenu(items)
        return item
    }

    private func makeMenu(_ items: [NSMenuItem]) -> NSMenu {
        let menu = NSMenu()
        menu.autoenablesItems = false
        items.forEach(menu.addItem)
        return menu
    }
}

@MainActor
private final class MenuAction: NSMenuItem {
    private let handler: () -> Void

    init(_ title: String, handler: @escaping () -> Void) {
        self.handler = handler
        super.init(title: title, action: #selector(invoke(_:)), keyEquivalent: "")
        target = self
    }

    @available(*, unavailable)
    required init(coder: NSCoder) { fatalError("init(coder:) is unavailable") }

    @objc private func invoke(_ sender: NSMenuItem) { handler() }
}
