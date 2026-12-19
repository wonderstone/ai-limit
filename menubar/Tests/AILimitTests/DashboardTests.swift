import AppKit
import Testing
@testable import AILimit

private let dashboardFixture = """
{
  "providers": {
    "google": {"buckets":[
      {"group_display_name":"Gemini Models","window":"weekly","remaining_percent":92},
      {"group_display_name":"Gemini Models","window":"5h","remaining_percent":68},
      {"group_display_name":"Claude and GPT models","window":"weekly","remaining_percent":0},
      {"group_display_name":"Claude and GPT models","window":"5h","remaining_percent":81}
    ]},
    "gemini":{"buckets":[{"window":"current","remaining_percent":90},{"window":"weekly","remaining_percent":72}]},
    "google_flow":{"balance_total":2500},
    "deepseek":{"balances":[{"currency":"CNY","total_balance":"13.88"}]},
    "cloudflare":{"total_usd":25},
    "copilot":{"subscription_status":"free","buckets":[
      {"bucket_id":"chat","remaining_percent":19,"remaining":9,"entitlement":50},
      {"bucket_id":"completions","remaining_percent":88}
    ]},
    "claude":{"plan":"Ultra","7d_left":77,"weekly_models":[{"model":"Fable","remaining_percent":93}]},
    "codex":{"7d_left":71,"credits":{"has_credits":true,"balance":1500,
             "next_expiring_tranche":{"remaining":300,"urgency":"normal"}}},
    "venice":{"total_usd":21.28},
    "runninghub":{"remain_points":45244.69,"remain_money":23,"currency":"CNY"},
    "grok":{"summary":{"remaining_percent":91,"window":"weekly"}}
  },
  "api_credits":{"providers":{
    "google":{"currency":"USD","cache_hit":true,"promotional_balance":81,"purchased_balance":30,
              "observed_at":"2026-12-20T00:00:00Z","next_expiring_tranche":{"remaining":20,"urgency":"normal"}},
    "claude":{"currency":"USD","cache_hit":true,"promotional_balance":54,"purchased_balance":15,
              "observed_at":"2026-12-20T00:00:00Z"},
    "openai":{"currency":"USD","cache_hit":true,"promotional_balance":8,"purchased_balance":25,
              "observed_at":"2026-12-20T00:00:00Z"}
  }}
}
"""

private func withFixture(_ test: (Quota, Preferences, RoutingSummary) throws -> Void) throws {
    let home = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
    let routingDir = home.appending(path: ".global-jade/ops-console")
    try FileManager.default.createDirectory(at: routingDir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: home) }
    try Data("""
    {"generated_ts":100000,"resources":{
      "primary_dev":"google","primary_dev_available":true,"primary_dev_mode":"auto",
      "delegate_ranking":["claude","codex","grok"],"self_budget":{"claude":{"mode":"lean"}},
      "providers":[
        {"provider":"google","surplus_percent":0.3,"hours_to_reset":168},
        {"provider":"claude","surplus_percent":2.2,"hours_to_reset":83},
        {"provider":"codex","surplus_percent":-1.9,"hours_to_reset":168},
        {"provider":"grok","surplus_percent":-9.1,"hours_to_reset":110},
        {"provider":"gemini","surplus_percent":1.2,"hours_to_reset":93},
        {"provider":"copilot","surplus_percent":-2.5,"hours_to_reset":240}
      ]
    }}
    """.utf8).write(to: routingDir.appending(path: "state.json"))
    let suite = "AILimitTests.\(UUID())"
    let defaults = try #require(UserDefaults(suiteName: suite))
    defer { defaults.removePersistentDomain(forName: suite) }
    var preferences = Preferences(defaults: defaults, home: home)
    preferences.language = "zh"
    let quota = try JSONDecoder().decode(Quota.self, from: Data(dashboardFixture.utf8))
    try test(quota, preferences, RoutingSummary.load(home: home, now: Date(timeIntervalSince1970: 100000)))
}

@Test func dashboardKeepsQuotaAndCreditsInTheirProviderFamilies() throws {
    try withFixture { quota, preferences, routing in
        let content = DashboardContent(quota: quota, preferences: preferences, routing: routing)
        #expect(content.columns.map { $0.map(\.title) } == [
            ["Google", "DeepSeek", "Cloudflare", "Copilot Free"],
            ["Claude", "OpenAI", "Venice", "RunningHub", "Grok"],
        ])
        let google = content.columns[0][0]
        #expect(google.sections.map(\.source) == [.provider(.google), .provider(.gemini), .billing(.google), .provider(.googleFlow)])
        #expect(google.sections.map(\.title) == ["Antigravity", "Gemini App", "AI Studio · API 赠金 · 缓存", "Google Flow"])
        #expect(google.sections[0].rows.map(\.title) == ["Gemini · Weekly", "Gemini · 5h", "Claude + GPT · Weekly", "Claude + GPT · 5h"])
        #expect(google.sections[2].rows.map(\.title) == ["即将到期", "赠送余额", "购买余额", "最近成功读取"])
        let claude = content.columns[1][0]
        let openAI = content.columns[1][1]
        #expect(claude.sections.map(\.source) == [.provider(.claude), .billing(.claude)])
        #expect(openAI.sections.map(\.source) == [.provider(.codex), .billing(.openai)])
        #expect(claude.sections[0].rows.map(\.title) == ["weekly", "Fable weekly"])
        #expect(openAI.sections[0].rows.map(\.title) == ["Weekly", "即将到期积分", "总积分"])
        #expect([claude, openAI].allSatisfy { $0.sections[1].rows.map(\.title) == ["赠送余额", "购买余额", "最近成功读取"] })
        #expect(content.columns[0][2].sections[0].rows.first?.value == "$25.00")
        #expect(content.columns[1][2].sections[0].rows.first?.value == "$21.28")
        #expect(google.badge?.text == "自动主力 · +0.3% · 168h")
        #expect(claude.badge?.text == "Ultra  /  委派#1·省用 · +2.2% · 83h")
        #expect(openAI.badge?.color == 0xfbbf24)
        #expect(routing.summary(preferences.labels) == "⚡ 主力 auto→Google (+0.3%) · 委派 Claude (+2.2%) > Codex (-1.9%) > Grok (-9.1%)")
    }
}

@Test func dashboardFlagsZeroAndErrorsWhileUnknownRingsAndHiddenReadingsStayOutOfAlerts() throws {
    try withFixture { quota, preferences, routing in
        let content = DashboardContent(quota: quota, preferences: preferences, routing: routing,
                                       pageFailures: ["openai"])
        #expect(content.alerts.map(\.title) == ["OA · 官网同步失败", "AG · Claude + GPT · Weekly", "CP · Chat"])
        #expect(content.alerts.map(\.critical) == [true, true, false])
        #expect(content.alerts[1].value == "0%")
        #expect(content.columns[0][0].sections[0].rows.map(\.color) == [0x34d399, 0x34d399, 0xf87171, 0x34d399])

        let partial = Quota(providers: ["google": ["available": .bool(true)]], apiCredits: .init(providers: [:]), generatedAt: nil)
        let unknown = DashboardContent(quota: partial, preferences: preferences, routing: routing)
        #expect(unknown.alerts.isEmpty)
        #expect(unknown.columns[0][0].sections[0].rows.allSatisfy { $0.ring && $0.percent == nil && $0.color == 0x71717a })
        var hidden = preferences
        hidden.set(Provider.google, visible: false)
        let filtered = DashboardContent(quota: quota, preferences: hidden, routing: routing)
        #expect(filtered.columns[0][0].sections.map(\.source) == [.provider(.gemini), .billing(.google), .provider(.googleFlow)])
        #expect(filtered.alerts.map(\.title) == ["CP · Chat"])
    }
}

@MainActor
@Test func appKitDashboardRendersTwoColumnsAndAllCoreProvidersAtDefaultSize() throws {
    _ = NSApplication.shared
    try withFixture { quota, preferences, routing in
        let surface = DashboardSurface()
        let scroll = try #require(surface.view as? NSScrollView)
        scroll.frame = NSRect(origin: .zero, size: DashboardSurface.defaultSize)
        surface.update(DashboardContent(quota: quota, preferences: preferences, routing: routing),
                       labels: preferences.labels, version: "v0.4.0 (393)", routing: routing.summary(preferences.labels),
                       status: "上次刷新 11:22:00", actions: [], emptyAction: nil, open: { _ in }) { _ in nil }
        scroll.layoutSubtreeIfNeeded()
        let document = try #require(scroll.documentView)
        @MainActor func view(_ id: String, in parent: NSView) throws -> NSView {
            try #require(parent.subviews.first { $0.identifier?.rawValue == id })
        }
        let google = try view("Google", in: document)
        let claude = try view("Claude", in: document)
        let openAI = try view("OpenAI", in: document)
        let alerts = try view("需要注意", in: document)
        #expect(google.frame.minY == claude.frame.minY)
        #expect(google.frame.width == openAI.frame.width)
        #expect(google.frame.maxX < claude.frame.minX)
        #expect(openAI.frame.minY > claude.frame.maxY)
        #expect(try view("routing", in: document).frame.maxX == claude.frame.maxX)
        #expect(try view("Grok", in: document).frame.maxY < scroll.contentSize.height)
        #expect(try view("Copilot Free", in: document).frame.maxY < alerts.frame.minY)
        #expect(document.frame.height <= scroll.contentSize.height)
        #expect(google.layer?.backgroundColor == dashboardColor(0x1c1f26).cgColor)

        let antigravity = try view("Antigravity", in: google)
        let rings = antigravity.subviews.compactMap { $0 as? DashboardRing }
        #expect(rings.count == 4)
        #expect(rings.allSatisfy { $0.frame.size == NSSize(width: 16, height: 16) })
        #expect(rings[2].accessibilityValue() as? String == "0%")
        let low = try view("alert", in: alerts)
        #expect(low.layer?.backgroundColor == dashboardColor(0x3f1d25).cgColor)
        #expect(low.subviews.compactMap { ($0 as? NSTextField)?.stringValue } == ["AG · Claude + GPT · Weekly", "0%"])

        scroll.setFrameSize(NSSize(width: 420, height: 440))
        scroll.layoutSubtreeIfNeeded()
        let narrowGoogle = try view("Google", in: document)
        let narrowClaude = try view("Claude", in: document)
        #expect(narrowGoogle.frame.minX == narrowClaude.frame.minX)
        #expect(narrowGoogle.frame.maxY < narrowClaude.frame.minY)
        #expect(document.frame.height > scroll.contentSize.height)
        #expect(scroll.contentView.bounds.origin.y == 0)
    }
}

@Test func signInDetectionSeparatesAuthFailuresFromOtherErrors() throws {
    func required(_ json: String) throws -> Bool {
        SignIn.required(try JSONDecoder().decode(Record.self, from: Data(json.utf8)))
    }
    #expect(try required(#"{"needs_human":true}"#))
    for code in ["not_logged_in", "session_expired", "auth_unavailable", "keychain_locked"] {
        #expect(try required(#"{"error_class":"\#(code)"}"#))
        #expect(try required(#"{"status":"error","error_code":"\#(code)"}"#))
    }
    #expect(try required(#"{"available":false,"error_class":"unknown_error","error":"GitHub Copilot sign-in not found. Run copilot login first"}"#))
    #expect(try !required(#"{"available":false,"error_class":"timeout","error":"login check timed out"}"#))
    #expect(try !required(#"{"available":false,"error":"HTTP 502 bad gateway"}"#))
    #expect(try !required(#"{"available":true,"error":"previous login"}"#))
    #expect(try !required(#"{"available":true,"error_class":"auth_expired","auth_failure_streak":1}"#))
    #expect(try !required(#"{"available":true,"error_class":"waiting_reset"}"#))
}

@MainActor
@Test func dashboardSignInButtonsOpenTheMatchingProviderAndBillingPages() throws {
    _ = NSApplication.shared
    let suite = "AILimitTests.\(UUID())"
    let defaults = try #require(UserDefaults(suiteName: suite))
    defer { defaults.removePersistentDomain(forName: suite) }
    var preferences = Preferences(defaults: defaults, home: FileManager.default.temporaryDirectory)
    preferences.language = "zh"
    let quota = try JSONDecoder().decode(Quota.self, from: Data("""
    {
      "providers": {
        "copilot": {"available":false,"error_class":"unknown_error","error":"GitHub Copilot sign-in not found"},
        "claude": {"available":true,"7d_left":80}
      },
      "api_credits": {"providers": {
        "openai": {"status":"error","needs_human":true,"error_class":"auth_expired","human_action":"重新登录 OpenAI"}
      }}
    }
    """.utf8))
    let content = DashboardContent(quota: quota, preferences: preferences, routing: RoutingSummary())
    let copilot = try #require(Provider.copilot.dashboard)

    #expect(content.alerts.map(\.title) == ["OA · 需要登录", "CP · 需要登录"])
    #expect(content.alerts.map(\.signIn) == [Billing.openai.url, copilot])
    let sections = content.columns.flatMap { $0 }.flatMap(\.sections)
    #expect(sections.filter { $0.signIn != nil }.map(\.source) == [.provider(.copilot), .billing(.openai)])

    var opened: [URL] = []
    let surface = DashboardSurface()
    let scroll = try #require(surface.view as? NSScrollView)
    scroll.frame = NSRect(origin: .zero, size: DashboardSurface.defaultSize)
    surface.update(content, labels: preferences.labels, version: "", routing: nil, status: "",
                   actions: [], emptyAction: nil, open: { opened.append($0) }) { _ in nil }
    scroll.layoutSubtreeIfNeeded()
    let document = try #require(scroll.documentView)
    @MainActor func buttons(_ view: NSView) -> [ActionButton] {
        view.subviews.flatMap { ($0 as? ActionButton).map { [$0] } ?? buttons($0) }
    }
    let all = buttons(document)
    let pills = all.filter { $0.identifier?.rawValue == "signIn" }
    #expect(pills.map(\.title).sorted() == ["去登录", "去登录", "去登录 ↗", "去登录 ↗"])
    #expect(pills.allSatisfy { $0.frame.width > 0 && $0.frame.maxX <= $0.superview!.bounds.width })
    for button in all { button.performClick(nil) }
    #expect(opened.filter { $0 == copilot }.count == 3)
    #expect(opened.filter { $0 == Billing.openai.url }.count == 3)
}
