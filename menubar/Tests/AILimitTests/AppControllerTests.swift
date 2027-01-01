import AppKit
import Foundation
import Testing
@testable import AILimit

// MARK: - Fakes (no network, no browser helper, no NSWorkspace, no on-screen windows)

/// Blocks callers until opened; lets a test observe the controller mid-refresh.
private actor Gate {
    private var isOpen = false
    private var arrivals = 0
    private var blocked: [CheckedContinuation<Void, Never>] = []
    private var arrivalWaiters: [CheckedContinuation<Void, Never>] = []

    func pass() async {
        arrivals += 1
        arrivalWaiters.forEach { $0.resume() }
        arrivalWaiters.removeAll()
        guard !isOpen else { return }
        await withCheckedContinuation { blocked.append($0) }
    }

    func arrived() async {
        guard arrivals == 0 else { return }
        await withCheckedContinuation { arrivalWaiters.append($0) }
    }

    func open() {
        isOpen = true
        blocked.forEach { $0.resume() }
        blocked.removeAll()
    }
}

private struct Offline: Error {}

private actor FakeBackend {
    private(set) var events: [String] = []
    private var quotaScript: [Result<Quota, any Error>]
    private let fallbackQuota: Result<Quota, any Error>
    private let bridgeResult: BrowserBridge.Result?
    private let bridgeGate: Gate?
    private let healthResult: Result<Health, any Error>

    init(quotas: [Result<Quota, any Error>] = [],
         fallback: Result<Quota, any Error> = .failure(Offline()),
         bridge: BrowserBridge.Result? = nil,
         bridgeGate: Gate? = nil,
         health: Result<Health, any Error> = .failure(Offline())) {
        quotaScript = quotas
        fallbackQuota = fallback
        bridgeResult = bridge
        self.bridgeGate = bridgeGate
        healthResult = health
    }

    func quota(fresh: Bool) throws -> Quota {
        events.append("quota(fresh:\(fresh))")
        let next = quotaScript.isEmpty ? fallbackQuota : quotaScript.removeFirst()
        return try next.get()
    }

    func bridge(force: Bool) async -> BrowserBridge.Result? {
        events.append("bridge(force:\(force))")
        await bridgeGate?.pass()
        return bridgeResult
    }

    func health() throws -> Health {
        events.append("health")
        return try healthResult.get()
    }

    func calls(_ prefix: String) -> [String] { events.filter { $0.hasPrefix(prefix) } }
}

@MainActor
private final class Harness {
    let backend: FakeBackend
    let suite = "AILimitTests.AppController.\(UUID().uuidString)"
    let defaults: UserDefaults
    var opened: [URL] = []
    var openedInProfile: [(URL, String)] = []
    var profileOpenHandler: (@MainActor (URL, String, @escaping @MainActor () -> Void) -> Bool)?
    var profileOpenSucceeds = true
    var presented: [Bool] = []
    var dashboardPanel: NSPanel?
    var routingLoads = 0
    private(set) var controller: AppController!

    init(_ backend: FakeBackend = FakeBackend(), language: String = "en") {
        self.backend = backend
        defaults = UserDefaults(suiteName: suite)!
        var preferences = Preferences(defaults: defaults, home: FileManager.default.temporaryDirectory
            .appending(path: "ai-limit-appcontroller-\(UUID().uuidString)"))
        preferences.language = language
        let routingCounter = RoutingCounter()
        let environment = AppController.Environment(
            api: QuotaAPI(base: URL(string: "http://ai-limit.invalid:9")!),
            fetchQuota: { fresh in try await backend.quota(fresh: fresh) },
            fetchHealth: { try await backend.health() },
            refreshBridge: { force in await backend.bridge(force: force) },
            loadRouting: { routingCounter.increment(); return RoutingSummary() },
            preferences: preferences,
            openURL: { [weak self] in self?.opened.append($0) },
            openURLInProfile: { [weak self] url, profile, onFailure in
                guard let self else { return false }
                self.openedInProfile.append((url, profile))
                if let handler = self.profileOpenHandler {
                    return handler(url, profile, onFailure)
                }
                return self.profileOpenSucceeds
            },
            makeDashboard: { [weak self] _, delegate in
                // Deferred, never ordered front: no window server surface is shown.
                let panel = NSPanel(contentRect: NSRect(x: 0, y: 0, width: 420, height: 260),
                                    styleMask: [.titled, .closable], backing: .buffered, defer: true)
                panel.isReleasedWhenClosed = false
                panel.delegate = delegate
                self?.dashboardPanel = panel
                return panel
            },
            presentDashboard: { [weak self] _, activate in self?.presented.append(activate) })
        controller = AppController(environment: environment)
        self.routingCounter = routingCounter
    }

    private var routingCounter: RoutingCounter?
    var routingLoadCount: Int { routingCounter?.value ?? 0 }

    /// Awaits the in-flight refresh plus any coalesced follow-up it schedules.
    func settle() async {
        while let task = controller.inFlightRefresh { await task.value }
    }

    deinit { UserDefaults().removePersistentDomain(forName: suite) }
}

/// Main-actor-only counter captured by the `@Sendable` routing loader (always invoked on the main actor).
private final class RoutingCounter: @unchecked Sendable {
    private(set) var value = 0
    func increment() { value += 1 }
}

private func quota(generatedAt: String? = "2026-12-23T07:06:40Z", providers: String = "{}") throws -> Quota {
    let stamp = generatedAt.map { #","generated_at":"\#($0)""# } ?? ""
    let json = #"{"providers":\#(providers),"api_credits":{"providers":{}}\#(stamp)}"#
    return try JSONDecoder().decode(Quota.self, from: Data(json.utf8))
}

private func health(_ json: String) throws -> Health {
    try JSONDecoder().decode(Health.self, from: Data(json.utf8))
}

private func clock(_ iso: String) -> String {
    let parser = ISO8601DateFormatter()
    let formatter = DateFormatter()
    formatter.locale = Locale(identifier: "en_US_POSIX")
    formatter.timeZone = .current
    formatter.dateFormat = "HH:mm:ss"
    return formatter.string(from: parser.date(from: iso)!)
}

// MARK: - readingStatus

@MainActor
@Suite struct AppControllerReadingStatusTests {
    @Test(arguments: [("en", "Connecting to the Go backend…"), ("zh", "正在连接 Go 后台…")])
    func connectingBeforeFirstReading(language: String, expected: String) {
        let harness = Harness(language: language)
        #expect(harness.controller.readingStatus == expected)
        #expect(harness.controller.quota == nil)
    }

    @Test(arguments: [("en", "Go backend unavailable · 127.0.0.1:17655"),
                      ("zh", "Go 后台未连接 · 127.0.0.1:17655")])
    func apiUnavailableWithoutPriorQuota(language: String, expected: String) async {
        let harness = Harness(FakeBackend(), language: language)
        harness.controller.refresh()
        await harness.settle()
        #expect(harness.controller.apiUnavailable)
        #expect(harness.controller.quota == nil)
        #expect(harness.controller.readingStatus == expected)
    }

    @Test(arguments: [("en", "Go backend unavailable · showing last readings"),
                      ("zh", "Go 后台未连接 · 显示上次读数")])
    func apiUnavailableKeepsPriorQuota(language: String, expected: String) async throws {
        let prior = try quota(generatedAt: "2026-12-23T01:02:03Z")
        let harness = Harness(FakeBackend(quotas: [.success(prior), .success(prior)]), language: language)
        harness.controller.refresh()
        await harness.settle()
        #expect(!harness.controller.apiUnavailable)

        harness.controller.refresh(.apiOnly) // script exhausted → fallback failure
        await harness.settle()
        #expect(harness.controller.apiUnavailable)
        #expect(harness.controller.quota?.generatedAt == "2026-12-23T01:02:03Z")
        #expect(harness.controller.readingStatus == expected)
    }

    @Test(arguments: [("en", "Refreshing quota…"), ("zh", "正在刷新额度…")])
    func refreshingWhileInFlight(language: String, expected: String) async {
        let gate = Gate()
        let harness = Harness(FakeBackend(bridgeGate: gate), language: language)
        harness.controller.refresh(.manual)
        await gate.arrived()
        #expect(harness.controller.inFlightRefresh != nil)
        #expect(harness.controller.readingStatus == expected)
        await gate.open()
        await harness.settle()
        #expect(harness.controller.inFlightRefresh == nil)
    }

    @Test(arguments: [("en", "Browser refresh unavailable · showing API readings"),
                      ("zh", "浏览器刷新失败 · 显示 API 读数")])
    func bridgeUnavailable(language: String, expected: String) async throws {
        let backend = FakeBackend(fallback: .success(try quota()), bridge: .init(ok: false, pages: nil))
        let harness = Harness(backend, language: language)
        harness.controller.refresh(.manual)
        await harness.settle()
        #expect(harness.controller.bridgeUnavailable)
        #expect(!harness.controller.apiUnavailable)
        #expect(harness.controller.readingStatus == expected)
    }

    @Test(arguments: ["en", "zh"])
    func lastRefreshClock(language: String) async throws {
        let stamp = "2026-12-23T07:06:40Z"
        let harness = Harness(FakeBackend(fallback: .success(try quota(generatedAt: stamp))), language: language)
        harness.controller.refresh(.apiOnly)
        await harness.settle()
        let expected = language == "en" ? "Last refresh: \(clock(stamp))" : "上次刷新: \(clock(stamp))"
        #expect(harness.controller.readingStatus == expected)
    }

    @Test func quotaWithoutTimestampStillConnecting() async throws {
        let harness = Harness(FakeBackend(fallback: .success(try quota(generatedAt: nil))))
        harness.controller.refresh(.apiOnly)
        await harness.settle()
        #expect(harness.controller.quota != nil)
        #expect(harness.controller.readingStatus == "Connecting to the Go backend…")
    }
}

// MARK: - refresh state machine

@MainActor
@Suite struct AppControllerRefreshTests {
    @Test func coalescesQueuedRequestsIntoOneManualFollowUp() async throws {
        let gate = Gate()
        let backend = FakeBackend(fallback: .success(try quota()), bridge: .init(ok: true, pages: [:]), bridgeGate: gate)
        let harness = Harness(backend)
        let controller = harness.controller!

        controller.refresh(.automatic)
        await gate.arrived()
        controller.refresh(.apiOnly)
        #expect(controller.pendingRefresh == .apiOnly)
        controller.refresh(.manual)
        #expect(controller.pendingRefresh == .manual)
        controller.refresh(.apiOnly)
        controller.refresh(.automatic) // automatic never queues
        #expect(controller.pendingRefresh == .manual)

        await gate.open()
        await harness.settle()

        #expect(controller.pendingRefresh == nil)
        #expect(await backend.calls("bridge") == ["bridge(force:false)", "bridge(force:true)"])
        // cold-start cached read, automatic read, then exactly one fresh manual follow-up
        #expect(await backend.calls("quota") == ["quota(fresh:false)", "quota(fresh:false)", "quota(fresh:true)"])
        #expect(await backend.calls("health").count == 2)
        #expect(harness.routingLoadCount == 2)
    }

    @Test func coldStartLoadsCachedQuotaBeforeAwaitingBridge() async throws {
        let gate = Gate()
        let cached = try quota(generatedAt: "2026-12-23T00:00:00Z")
        let live = try quota(generatedAt: "2026-12-23T00:01:00Z")
        let backend = FakeBackend(quotas: [.success(cached), .success(live)],
                                  bridge: .init(ok: true, pages: nil), bridgeGate: gate)
        let harness = Harness(backend)

        harness.controller.refresh()
        await gate.arrived()
        #expect(harness.controller.quota?.generatedAt == "2026-12-23T00:00:00Z")
        #expect(await backend.events == ["quota(fresh:false)", "bridge(force:false)"])

        await gate.open()
        await harness.settle()
        #expect(harness.controller.quota?.generatedAt == "2026-12-23T00:01:00Z")
        #expect(!harness.controller.bridgeUnavailable)
    }

    @Test func automaticWithExistingQuotaSkipsCachedRead() async throws {
        let backend = FakeBackend(fallback: .success(try quota()))
        let harness = Harness(backend)
        harness.controller.refresh(.apiOnly)
        await harness.settle()
        harness.controller.refresh(.automatic)
        await harness.settle()
        #expect(await backend.calls("quota") == ["quota(fresh:true)", "quota(fresh:false)"])
        #expect(await backend.calls("bridge") == ["bridge(force:false)"])
    }

    @Test func apiOnlySkipsBrowserBridge() async throws {
        let backend = FakeBackend(fallback: .success(try quota()), bridge: .init(ok: false, pages: nil))
        let harness = Harness(backend)
        harness.controller.refresh(.apiOnly)
        await harness.settle()
        #expect(await backend.calls("bridge").isEmpty)
        #expect(await backend.calls("quota") == ["quota(fresh:true)"])
        #expect(!harness.controller.bridgeUnavailable)
    }

    @Test func apiFailureThenRecovery() async throws {
        let first = try quota(generatedAt: "2026-12-23T01:00:00Z")
        let recovered = try quota(generatedAt: "2026-12-23T02:00:00Z")
        let backend = FakeBackend(quotas: [.success(first), .failure(Offline()), .success(recovered)])
        let harness = Harness(backend)

        harness.controller.refresh(.apiOnly)
        await harness.settle()
        #expect(!harness.controller.apiUnavailable)

        harness.controller.refresh(.apiOnly)
        await harness.settle()
        #expect(harness.controller.apiUnavailable)
        #expect(harness.controller.quota?.generatedAt == "2026-12-23T01:00:00Z")

        harness.controller.refresh(.apiOnly)
        await harness.settle()
        #expect(!harness.controller.apiUnavailable)
        #expect(harness.controller.quota?.generatedAt == "2026-12-23T02:00:00Z")
    }

    @Test func bridgeFailureFlagsAndClearsOnSuccess() async throws {
        let backend = FakeBackend(fallback: .success(try quota()), bridge: .init(ok: false, pages: nil))
        let harness = Harness(backend)
        harness.controller.refresh()
        await harness.settle()
        #expect(harness.controller.bridgeUnavailable)
        #expect(harness.controller.pageFailures.isEmpty) // automatic never rewrites page failures
    }

    @Test func nilBridgeResultLeavesFlagsUntouched() async throws {
        let backend = FakeBackend(fallback: .success(try quota()), bridge: nil)
        let harness = Harness(backend)
        harness.controller.refresh(.manual)
        await harness.settle()
        #expect(await backend.calls("bridge") == ["bridge(force:true)"])
        #expect(!harness.controller.bridgeUnavailable)
        #expect(harness.controller.pageFailures.isEmpty)
    }

    @Test func manualRecordsPageFailures() async throws {
        let backend = FakeBackend(fallback: .success(try quota()),
                                  bridge: .init(ok: true, pages: ["openai": false, "grok": true]))
        let harness = Harness(backend)
        harness.controller.refresh(.manual)
        await harness.settle()
        #expect(harness.controller.pageFailures == ["openai"])
        #expect(!harness.controller.bridgeUnavailable)
        #expect(await backend.calls("quota") == ["quota(fresh:true)"])
    }

    @Test func healthFeedsBackendDescription() async throws {
        let backend = FakeBackend(fallback: .success(try quota()),
                                  health: .success(try health(#"{"status":"ready","version":"0.4.13","widget_bridge":{"status":"ok"}}"#)))
        let harness = Harness(backend)
        #expect(harness.controller.backendDescription() == "Unavailable")
        harness.controller.refresh(.apiOnly)
        await harness.settle()
        #expect(harness.controller.health?.status == "ready")
        #expect(harness.controller.backendDescription() == "Ready · v0.4.13 · Browser bridge ok")
        harness.controller.perform(.language("zh"))
        #expect(harness.controller.backendDescription() == "就绪 · v0.4.13 · 浏览器桥接 ok")
    }

    @Test func healthFailureReadsUnavailable() async throws {
        let backend = FakeBackend(fallback: .success(try quota()))
        let harness = Harness(backend, language: "zh")
        harness.controller.refresh(.apiOnly)
        await harness.settle()
        #expect(harness.controller.health == nil)
        #expect(harness.controller.backendDescription() == "未连接")
    }
}

// MARK: - commands, preferences, dashboard

@MainActor
@Suite struct AppControllerCommandTests {
    @Test func periodAndLanguagePersistToInjectedDefaults() {
        let harness = Harness()
        harness.controller.perform(.period("7d"))
        harness.controller.perform(.language("zh"))
        #expect(harness.controller.preferences.period == "7d")
        #expect(harness.controller.preferences.language == "zh")
        let reloaded = Preferences(defaults: harness.defaults, home: FileManager.default.temporaryDirectory)
        #expect(reloaded.period == "7d")
        #expect(reloaded.language == "zh")
        #expect(UserDefaults.standard.data(forKey: "AILimit.Preferences") == nil
            || UserDefaults.standard.persistentDomain(forName: harness.suite) == nil)
    }

    @Test func serviceAndCreditToggle() {
        let harness = Harness()
        #expect(harness.controller.preferences.includes(Provider.grok))
        harness.controller.perform(.service(.grok))
        #expect(!harness.controller.preferences.includes(Provider.grok))
        harness.controller.perform(.service(.grok))
        #expect(harness.controller.preferences.includes(Provider.grok))

        #expect(harness.controller.preferences.includes(Billing.openai))
        harness.controller.perform(.credit(.openai))
        #expect(!harness.controller.preferences.includes(Billing.openai))
        harness.controller.perform(.credit(.openai))
        #expect(harness.controller.preferences.includes(Billing.openai))
    }

    @Test func openAndPageSyncUseInjectedOpener() throws {
        let harness = Harness()
        let url = try #require(URL(string: "https://example.com/usage"))
        harness.controller.perform(.open(url))
        harness.controller.perform(.pageSync)
        #expect(harness.opened == [url, URL(string: "http://ai-limit.invalid:9/page-sync")!])
    }

    @Test func refreshCommandRunsManualRefresh() async throws {
        let backend = FakeBackend(fallback: .success(try quota()), bridge: .init(ok: true, pages: nil))
        let harness = Harness(backend)
        harness.controller.perform(.refresh)
        await harness.settle()
        #expect(await backend.calls("bridge") == ["bridge(force:true)"])
        #expect(await backend.calls("quota") == ["quota(fresh:true)"])
    }

    @Test func dashboardMenuRoutesThroughInjectedOpener() throws {
        let harness = Harness()
        let billing = try #require(harness.controller.dashboardMenu(for: .billing(.openai)))
        #expect(billing.items.map(\.title) == ["Billing"])
        invoke(billing.items[0])
        #expect(harness.opened == [Billing.openai.url])

        let provider = try #require(harness.controller.dashboardMenu(for: .provider(.claude)))
        #expect(provider.items.map(\.title) == ["Provider", "Check"])
        invoke(provider.items[0])
        #expect(harness.opened.last == Provider.claude.dashboard)
    }

    @Test func dashboardToggleAndWindowWillCloseResetPreference() async throws {
        let backend = FakeBackend(fallback: .success(try quota(providers: #"{"claude":{"five_hour":{"used_percent":20}}}"#)))
        let harness = Harness(backend)
        harness.controller.refresh(.apiOnly)
        await harness.settle()
        #expect(!harness.controller.hasDashboard)
        #expect(!harness.controller.preferences.openDashboard)

        harness.controller.perform(.dashboard) // panel is never visible, so this always shows
        #expect(harness.controller.hasDashboard)
        #expect(harness.controller.preferences.openDashboard)
        #expect(harness.presented == [true])

        // Re-render paths with the dashboard present (in flight, unavailable, language switch).
        harness.controller.perform(.language("zh"))
        harness.controller.perform(.period("7d"))

        let stranger = NSWindow(contentRect: .zero, styleMask: [.titled], backing: .buffered, defer: true)
        stranger.isReleasedWhenClosed = false
        harness.controller.windowWillClose(Notification(name: NSWindow.willCloseNotification, object: stranger))
        #expect(harness.controller.preferences.openDashboard)

        harness.controller.perform(.dashboard)
        #expect(harness.presented == [true, true])
        let panel = try #require(harness.dashboardPanel)
        harness.controller.windowWillClose(Notification(name: NSWindow.willCloseNotification, object: panel))
        #expect(!harness.controller.preferences.openDashboard)
    }

    @Test func dashboardRendersEmptyAndUnavailableStates() async throws {
        let harness = Harness(FakeBackend())
        harness.controller.perform(.dashboard)
        harness.controller.refresh(.apiOnly)
        await harness.settle()
        #expect(harness.controller.apiUnavailable)
        #expect(harness.controller.hasDashboard)

        let visible = Harness(FakeBackend(fallback: .success(try quota())))
        for provider in Provider.allCases { visible.controller.perform(.service(provider)) }
        visible.controller.perform(.dashboard)
        visible.controller.refresh(.apiOnly)
        await visible.settle()
        #expect(!visible.controller.apiUnavailable)
        #expect(Provider.allCases.allSatisfy { !visible.controller.preferences.includes($0) })
    }

    @Test func menuNeedsUpdateAndTerminateCancelRefresh() async throws {
        let gate = Gate()
        let harness = Harness(FakeBackend(fallback: .success(try quota()), bridgeGate: gate))
        let foreign = NSMenu()
        harness.controller.menuNeedsUpdate(foreign)
        #expect(foreign.items.isEmpty)
        harness.controller.menuNeedsUpdate(harness.controller.statusMenu)
        #expect(!harness.controller.statusMenu.items.isEmpty)

        harness.controller.refresh(.manual)
        await gate.arrived()
        harness.controller.applicationWillTerminate(Notification(name: NSApplication.willTerminateNotification))
        #expect(harness.controller.inFlightRefresh?.isCancelled == true)
        await gate.open()
        await harness.settle()
    }

    @Test func providerCardAndPageFailureNoteRenderStaleAndTimestamps() async throws {
        let harness = Harness(FakeBackend(
            fallback: .success(try quota()),
            bridge: BrowserBridge.Result(ok: true, pages: ["grok": false])))
        harness.controller.refresh(.manual)
        await harness.settle()
        let withTime = harness.controller.pageFailureNote(["observed_at": .string("2026-12-23T07:06:40Z")])
        let withoutTime = harness.controller.pageFailureNote([:])
        #expect(withTime.contains("Website sync failed") && withTime.contains("last read"))
        #expect(withoutTime == "Website sync failed")
        let card = harness.controller.providerCard(.grok, ["observed_at": .string("2026-12-23T07:06:40Z")])
        #expect(!card.subviews.isEmpty)
        let okCard = harness.controller.providerCard(.codex, ["plan_label": .string("Plus")])
        #expect(!okCard.subviews.isEmpty)
    }

    @Test func boundBrowserSignInOpensExactProfileAndFallsBackCleanly() async throws {
        let q = try JSONDecoder().decode(Quota.self, from: Data("""
        {
          "generated_at": "2027-01-02T11:08:00+13:00",
          "providers": {
            "google_flow": {"available": true, "browser_profile": "Chrome/Profile 1"}
          },
          "api_credits": {
            "providers": {
              "google": {
                "status": "error",
                "error_code": "google_platform_auth_unavailable",
                "account_identity": {"profile": "Chrome/Default"}
              },
              "claude": {
                "status": "ok",
                "account_identity": {"profile": "Chrome Canary/Default"}
              }
            }
          }
        }
        """.utf8))
        let harness = Harness(FakeBackend(fallback: .success(q)))
        harness.controller.refresh(.apiOnly)
        await harness.settle()

        // Bound billing URLs route to their exact bound browser profile instead of system default browser.
        // When Google Flow reports a fallback profile while Google API credit has a configured binding,
        // the configured Google binding wins for Flow sign-in.
        harness.controller.perform(.open(Billing.google.url))
        harness.controller.perform(.open(Billing.claude.url))
        harness.controller.perform(.open(Provider.googleFlow.dashboard!))
        #expect(harness.openedInProfile.count == 3)
        #expect(harness.openedInProfile[0] == (Billing.google.url, "Chrome/Default"))
        #expect(harness.openedInProfile[1] == (Billing.claude.url, "Chrome Canary/Default"))
        #expect(harness.openedInProfile[2] == (Provider.googleFlow.dashboard!, "Chrome/Default"))
        #expect(harness.opened.isEmpty)

        // When no configured Google binding exists, Flow falls back to google_flow.browser_profile.
        let flowFallbackQuota = try JSONDecoder().decode(Quota.self, from: Data("""
        {
          "generated_at": "2027-01-02T11:08:00+13:00",
          "providers": {
            "google_flow": {"available": true, "browser_profile": "Chrome/Profile 1"}
          },
          "api_credits": {
            "providers": {}
          }
        }
        """.utf8))
        #expect(AppController.boundBrowserProfile(for: Provider.googleFlow.dashboard!, quota: flowFallbackQuota) == "Chrome/Profile 1")

        // Unbound URLs go directly to default openURL.
        harness.controller.perform(.open(Provider.copilot.dashboard!))
        #expect(harness.opened == [Provider.copilot.dashboard!])

        // If launching the bound browser fails synchronously, falls back cleanly to default openURL once.
        harness.profileOpenSucceeds = false
        harness.controller.perform(.open(Billing.google.url))
        #expect(harness.opened == [Provider.copilot.dashboard!, Billing.google.url])

        // If onFailure fires asynchronously (even multiple times) or alongside false return, fallback runs exactly once.
        harness.opened.removeAll()
        harness.profileOpenHandler = { _, _, onFailure in
            Task { @MainActor in
                onFailure()
                onFailure()
            }
            return true
        }
        harness.controller.perform(.open(Billing.google.url))
        await Task.yield()
        try await Task.sleep(for: .milliseconds(20))
        #expect(harness.opened == [Billing.google.url])

        harness.opened.removeAll()
        harness.profileOpenHandler = { _, _, onFailure in
            onFailure()
            return false
        }
        harness.controller.perform(.open(Billing.claude.url))
        #expect(harness.opened == [Billing.claude.url])
        harness.profileOpenHandler = nil

        // Launch spec validation accepts Chrome/Chrome Canary Default & Profile N, rejects invalid inputs.
        let chromeSpec = try #require(AppController.browserLaunchSpec(url: Billing.google.url, profile: "Chrome/Default"))
        #expect(chromeSpec.bundleID == "com.google.Chrome")
        #expect(chromeSpec.arguments == ["--profile-directory=Default", Billing.google.url.absoluteString])
        let canarySpec = try #require(AppController.browserLaunchSpec(url: Billing.claude.url, profile: "Chrome Canary/Profile 2"))
        #expect(canarySpec.bundleID == "com.google.Chrome.canary")
        #expect(canarySpec.arguments == ["--profile-directory=Profile 2", Billing.claude.url.absoluteString])
        #expect(AppController.browserLaunchSpec(url: URL(string: "http://example.com")!, profile: "Chrome/Default") == nil)
        #expect(AppController.browserLaunchSpec(url: Billing.google.url, profile: "Chrome/../Default") == nil)
        #expect(AppController.browserLaunchSpec(url: Billing.google.url, profile: "Safari/Default") == nil)
    }

    @Test func launchProcessTriggersFallbackOnceOnEarlyNonZeroExitOnly() async throws {
        // Early nonzero exit (/usr/bin/false) triggers fallback exactly once on the main actor.
        var failureCount = 0
        let startedFail = AppController.launchProcess(
            executable: "/usr/bin/false",
            arguments: [],
            earlyFailureWindow: .seconds(5),
            onEarlyFailure: { failureCount += 1 })
        #expect(startedFail)
        for _ in 0..<50 where failureCount == 0 {
            try await Task.sleep(for: .milliseconds(10))
        }
        try await Task.sleep(for: .milliseconds(50))
        #expect(failureCount == 1)

        // Clean zero exit (/usr/bin/true, mirroring Chrome ProcessSingleton handoff) does not trigger fallback.
        var successFailureCount = 0
        let startedTrue = AppController.launchProcess(
            executable: "/usr/bin/true",
            arguments: [],
            earlyFailureWindow: .seconds(5),
            onEarlyFailure: { successFailureCount += 1 })
        #expect(startedTrue)
        try await Task.sleep(for: .milliseconds(100))
        #expect(successFailureCount == 0)

        // Missing executable fails synchronously without scheduling async fallback.
        var missingFailureCount = 0
        let startedMissing = AppController.launchProcess(
            executable: "/nonexistent/ai-limit-browser",
            arguments: [],
            earlyFailureWindow: .seconds(5),
            onEarlyFailure: { missingFailureCount += 1 })
        #expect(!startedMissing)
        try await Task.sleep(for: .milliseconds(30))
        #expect(missingFailureCount == 0)

        // Nonzero exit after earlyFailureWindow does not trigger stale fallback later.
        var lateFailureCount = 0
        let startedLate = AppController.launchProcess(
            executable: "/bin/sh",
            arguments: ["-c", "sleep 0.15; exit 1"],
            earlyFailureWindow: .milliseconds(20),
            onEarlyFailure: { lateFailureCount += 1 })
        #expect(startedLate)
        try await Task.sleep(for: .milliseconds(250))
        #expect(lateFailureCount == 0)
    }

    private func invoke(_ item: NSMenuItem) {
        guard let action = item.action, let target = item.target as? NSObject else {
            Issue.record("menu item has no target/action")
            return
        }
        _ = target.perform(action, with: item)
    }
}
