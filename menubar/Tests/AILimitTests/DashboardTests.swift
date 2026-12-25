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
    "deepseek":{"balances":[{"currency":"USD","total_balance":"0.00"},{"currency":"CNY","total_balance":"13.88"}]},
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
    "grok":{"summary":{"remaining_percent":91,"window":"weekly"}},
    "llm_api":{"available":true,"balances":{"providers":[
      {"provider_profile_id":"openai","display_name":"OpenAI","configured":true,"warning_level":"info",
       "warning_message":"OpenAI cost since cycle start","balance":{"status":"ok","currency":"USD","amount":null,
       "breakdown":{"financial_metric_type":"cost","display_amount":17.076,"display_currency":"USD","cycle_start":"2026-12-01"}}},
      {"provider_profile_id":"openrouter","display_name":"OpenRouter","configured":true,"warning_level":"normal",
       "balance":{"status":"ok","currency":"USD","amount":7.48}},
      {"provider_profile_id":"xai","display_name":"xAI","configured":true,"warning_level":"critical",
       "warning_message":"Balance exhausted","balance":{"status":"ok","currency":"USD","amount":0}},
      {"provider_profile_id":"moonshot","display_name":"Kimi","configured":true,"warning_level":"warning",
       "warning_message":"Balance below warning threshold","balance":{"status":"ok","currency":"USD","amount":4.3}},
      {"provider_profile_id":"ark","display_name":"Doubao","configured":true,"warning_level":"normal",
       "balance":{"status":"ok","currency":"CNY","amount":100}},
      {"provider_profile_id":"dashscope","display_name":"Qwen","configured":true,"warning_level":"normal",
       "balance":{"status":"ok","currency":"CNY","amount":88.97}},
      {"provider_profile_id":"deepseek","display_name":"DeepSeek","configured":true,"warning_level":"warning",
       "warning_message":"Balance below warning threshold","balance":{"status":"ok","currency":"CNY","amount":13.88}}
    ]}}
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
            ["Google", "按量余额"],
            ["Claude", "OpenAI", "Copilot Free", "Grok", "LLM API"],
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
        #expect(claude.sections[1].rows.map(\.title) == ["赠送余额", "购买余额", "最近成功读取"])
        #expect(openAI.sections[1].rows.map(\.title) == ["赠送余额", "购买余额", "本月消耗", "最近成功读取"])
        #expect(openAI.sections[1].rows[2].value == "$17.08")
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
                       labels: preferences.labels, version: "v0.4.1 (394)", routing: routing.summary(preferences.labels),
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
        #expect(try view("LLM API", in: document).frame.maxY < scroll.contentSize.height)
        #expect(try view("按量余额", in: document).frame.maxY < alerts.frame.minY)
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
    #expect(sections.filter { $0.signIn != nil }.map(\.source) == [.billing(.openai), .provider(.copilot)])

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

@Test func deepSeekHidesEmptyCurrenciesOnlyWhileAnotherHoldsFunds() throws {
    func balances(_ json: String) throws -> [String?] {
        let record = try JSONDecoder().decode(Record.self, from: Data(#"{"balances":\#(json)}"#.utf8))
        return ReadingPresentation.visibleBalances(record.list("balances")).map { $0.text("currency") }
    }
    #expect(try balances(#"[{"currency":"USD","total_balance":"0.00"},{"currency":"CNY","total_balance":"13.88"}]"#) == ["CNY"])
    #expect(try balances(#"[{"currency":"USD","total_balance":"2"},{"currency":"CNY","total_balance":"13.88"}]"#) == ["USD", "CNY"])
    #expect(try balances(#"[{"currency":"CNY","total_balance":"0"},{"currency":"USD","total_balance":0}]"#) == ["CNY"])
    #expect(try balances("[]") == [])
}

@Test func payAsYouGoIsOneCardAndLLMKeysDoNotRepeatProviders() throws {
    try withFixture { quota, preferences, routing in
        let content = DashboardContent(quota: quota, preferences: preferences, routing: routing)
        let card = try #require(content.columns[0].first { $0.layout == .balances })
        #expect(card.sections.map(\.source) == [.provider(.deepseek), .provider(.cloudflare), .provider(.venice), .provider(.runninghub)])
        #expect(card.sections.allSatisfy { $0.rows.count == 1 })
        #expect(card.sections.map { $0.rows[0].value } == ["¥13.88", "$25.00", "$21.28", "45,245 积分 · ¥23.00"])
        #expect(card.sections.map(\.tint) == [0x38bdf8, 0xfb923c, 0xfbbf24, 0x818cf8])
        #expect(card.sections[0].rows[0].color == 0xfbbf24)
        #expect(!card.sections[0].rows[0].detail!.contains("$0.00"))

        let keys = try #require(content.columns[1].last)
        #expect(keys.layout == .keys)
        let rows = keys.sections[0].rows
        #expect(rows.map(\.title) == ["API Keys", "xAI", "Kimi"])
        #expect(rows[0].value == "7 家在线 · 3 项告警")
        #expect(rows.dropFirst().map(\.value) == ["$0.00", "$4.30"])

        var hidden = preferences
        for provider in [Provider.deepseek, .cloudflare, .venice, .runninghub] { hidden.set(provider, visible: false) }
        let without = DashboardContent(quota: quota, preferences: hidden, routing: routing)
        #expect(!without.columns.flatMap { $0 }.contains { $0.layout == .balances })
        // With no DeepSeek line of its own, its warning stays on the key summary.
        #expect(without.columns[1].last?.sections[0].rows.map(\.title) == ["API Keys", "xAI", "Kimi", "DeepSeek"])
        hidden.set(Provider.llmAPI, visible: false)
        let noKeys = DashboardContent(quota: quota, preferences: hidden, routing: routing)
        #expect(!noKeys.columns.flatMap { $0 }.flatMap(\.sections).flatMap(\.rows).contains { $0.title == "本月消耗" })
    }
}

private let runningHubExpiry = JSONValue.string("2027-01-09T14:28:00Z")

private func runningHubReading(_ urgency: String) -> Record {
    [
        "available": .bool(true), "currency": .string("USD"),
        "remain_points": .number(12672.34), "remain_money": .number(4.347),
        "next_expiring_tranche": .object([
            "expires_at": runningHubExpiry, "granted": .number(19300), "hours_to_expire": .number(492.47),
            "overlap_count": .number(3), "remaining": .number(11476.94), "urgency": .string(urgency),
        ]),
        "points_expiring_next": .number(11476.94), "points_next_expiry": runningHubExpiry,
    ]
}

@Test func runningHubExpiryHandlesPartialReadingsWithoutInventingDatesOrAmounts() throws {
    try withFixture { _, preferences, routing in
        func reminder(_ reading: Record) throws -> DashboardContent.Row {
            let quota = Quota(providers: ["runninghub": reading], apiCredits: .init(providers: [:]), generatedAt: nil)
            let content = DashboardContent(quota: quota, preferences: preferences, routing: routing)
            let rows = try #require(content.columns[0].first?.sections.first?.rows)
            #expect(rows.count == 2)
            return try #require(rows.dropFirst().first)
        }
        let date = try #require(preferences.labels.date(runningHubExpiry))
        let dated = try reminder(["next_expiring_tranche": .object(["expires_at": runningHubExpiry])])
        #expect(dated.detail == date)
        #expect(dated.value.isEmpty)
        let amount = try reminder(["next_expiring_tranche": .object(["remaining": .number(300)])])
        #expect(amount.detail == nil)
        #expect(amount.value == "300 积分")
        let fallback = try reminder([
            "next_expiring_tranche": .object(["remaining": .number(0)]),
            "points_next_expiry": runningHubExpiry, "points_expiring_next": .number(800),
        ])
        #expect(fallback.title == "积分到期")
        #expect(fallback.detail == date)
        #expect(fallback.value == "800 积分")
    }
}

@MainActor
@Test(arguments: ["zh", "en"], ["normal", "yellow", "red", "dateOnly"])
func runningHubExpiryIsVisibleInBalancesAndUrgentAlerts(language: String, scenario: String) throws {
    _ = NSApplication.shared
    try withFixture { quota, preferences, routing in
        var preferences = preferences
        preferences.language = language
        let labels = preferences.labels
        let date = try #require(labels.date(runningHubExpiry))
        let dateOnly = scenario == "dateOnly"
        var providers = quota.providers
        providers["runninghub"] = dateOnly ? ["points_next_expiry": runningHubExpiry] : runningHubReading(scenario)
        let full = Quota(providers: providers, apiCredits: quota.apiCredits, generatedAt: nil)
        let content = DashboardContent(quota: full, preferences: preferences, routing: routing)
        let surface = DashboardSurface()
        let scroll = try #require(surface.view as? NSScrollView)
        scroll.frame = NSRect(origin: .zero, size: DashboardSurface.defaultSize)
        surface.update(content, labels: labels, version: "", routing: nil, status: "",
                       actions: [], emptyAction: nil, open: { _ in }) { _ in NSMenu() }
        scroll.layoutSubtreeIfNeeded()
        let document = try #require(scroll.documentView)
        let card = try #require(document.subviews.first { $0.identifier?.rawValue == labels("Pay-as-you-go", "按量余额") })
        let main = try #require(card.subviews.first { $0.identifier?.rawValue == "RunningHub" })
        let reminder = try #require(card.subviews.first { $0.identifier?.rawValue == "balanceDetail" })
        #expect(reminder.frame.minY == main.frame.maxY)
        #expect(card.bounds.contains(reminder.frame))
        #expect(!reminder.isHiddenOrHasHiddenAncestor)
        let fields = reminder.subviews.compactMap { $0 as? NSTextField }
        let title = dateOnly ? labels("Points expire", "积分到期") : labels("Expiring next", "即将到期")
        let caption = "\(title) · \(date)"
        let points = labels("11,477 pts", "11,477 积分")
        #expect(fields.map(\.stringValue) == (dateOnly ? [caption] : [caption, points]))
        #expect(fields.allSatisfy { $0.frame.width >= $0.fittingSize.width && $0.toolTip?.contains(date) == true })
        let urgent = scenario == "yellow" || scenario == "red"
        let tint: UInt32 = scenario == "red" ? 0xf87171 : 0xfbbf24
        #expect(fields.first?.textColor == dashboardColor(urgent ? tint : 0xa1a1aa))
        if !dateOnly {
            #expect(fields.last?.textColor == dashboardColor(urgent ? tint : 0xa5b4fc))
            let balance = main.subviews.compactMap { ($0 as? NSTextField)?.stringValue }
            #expect(balance == ["RunningHub", labels("12,672 pts · $4.35", "12,672 积分 · $4.35")])
        }
        let alerts = try #require(document.subviews.first { $0.identifier?.rawValue == labels("Needs attention", "需要注意") })
        let pills = alerts.subviews.filter { $0.identifier?.rawValue == "alert" }
        let titles = pills.compactMap { pill in pill.subviews.compactMap { ($0 as? NSTextField)?.stringValue }.first }
        #expect(titles == content.alerts.map(\.title))
        #expect(titles.filter { $0.hasPrefix("RH ·") }.count == (urgent ? 1 : 0))
        if urgent {
            let index = try #require(titles.firstIndex(of: "RH · \(caption)"))
            let pill = pills[index]
            let text = pill.subviews.compactMap { $0 as? NSTextField }
            #expect(text.map(\.stringValue) == ["RH · \(caption)", points])
            for field in text {
                #expect(field.frame.width >= field.fittingSize.width, "\(field.stringValue)")
                #expect(abs(field.frame.midY - pill.bounds.midY) <= 1)
            }
            #expect(pill.layer?.backgroundColor == dashboardColor(scenario == "red" ? 0x3f1d25 : 0x3a2c16).cgColor)
        }
    }
}

@MainActor
@Test(arguments: ["zh", "en"])
func runningHubStaleMismatchRendersSyncHintWithoutAlertOrOverflow(language: String) throws {
    _ = NSApplication.shared
    try withFixture { quota, preferences, routing in
        var preferences = preferences
        preferences.language = language
        let labels = preferences.labels
        var providers = quota.providers
        providers["claude"]?["cloud_session_credits"] = .object(["remaining": .number(92)])
        providers["grok"]?["summary"] = .object([
            "remaining_percent": .number(4), "window": .string("weekly"), "prepaid_balance_usd": .number(5),
        ])
        providers["venice"] = ["available": .bool(false), "needs_human": .bool(true)]
        providers["runninghub"] = [
            "available": .bool(true), "currency": .string("USD"),
            "remain_points": .number(12672.34), "remain_money": .number(4.347),
            "points_expiry_source": .string("stale_mismatch"),
            "next_expiring_tranche": .null, "points_next_expiry": .null,
        ]
        let full = Quota(providers: providers, apiCredits: quota.apiCredits, generatedAt: nil)
        let content = DashboardContent(quota: full, preferences: preferences, routing: routing)

        let balances = try #require(content.columns[0].first { $0.layout == .balances })
        let rhSection = try #require(balances.sections.first { $0.source == .provider(.runninghub) })
        #expect(rhSection.rows.count == 2)
        #expect(rhSection.rows[0].color == 0xf4f4f5)
        let hint = rhSection.rows[1]
        #expect(hint.title == labels("Points expiry", "积分到期"))
        #expect(hint.value == labels("Open site to sync", "打开官网同步"))
        #expect(hint.color == 0xfbbf24)
        #expect(hint.detail == nil)
        #expect(hint.urgency == nil)
        #expect(!content.alerts.contains { $0.title.hasPrefix("RH ·") })

        let surface = DashboardSurface()
        let scroll = try #require(surface.view as? NSScrollView)
        scroll.frame = NSRect(origin: .zero, size: DashboardSurface.defaultSize)
        surface.update(content, labels: labels, version: "v0.4.15 (408)", routing: routing.summary(labels),
                       status: "上次刷新 11:22:00", actions: [], emptyAction: nil, open: { _ in }) { _ in NSMenu() }
        scroll.layoutSubtreeIfNeeded()
        let document = try #require(scroll.documentView)
        #expect(document.frame.height <= DashboardSurface.defaultSize.height)

        let card = try #require(document.subviews.first { $0.identifier?.rawValue == labels("Pay-as-you-go", "按量余额") })
        let main = try #require(card.subviews.first { $0.identifier?.rawValue == "RunningHub" })
        let subrow = try #require(card.subviews.first { $0.identifier?.rawValue == "balanceDetail" })
        #expect(subrow.frame.minY == main.frame.maxY)
        #expect(subrow.frame.height == 16)
        #expect(card.bounds.contains(subrow.frame))
        #expect(!subrow.isHiddenOrHasHiddenAncestor)
        let fields = subrow.subviews.compactMap { $0 as? NSTextField }
        #expect(fields.map(\.stringValue) == [labels("Points expiry", "积分到期"), labels("Open site to sync", "打开官网同步")])
        #expect(fields[0].textColor == dashboardColor(0xa1a1aa))
        #expect(fields[1].textColor == dashboardColor(0xfbbf24))
        #expect(fields.allSatisfy { $0.frame.width >= $0.fittingSize.width })
    }
}

@MainActor
@Test(arguments: ["zh", "en"])
func runningHubCachedFifoRendersNormalExpiryRowAndUrgentAlert(language: String) throws {
    _ = NSApplication.shared
    try withFixture { quota, preferences, routing in
        var preferences = preferences
        preferences.language = language
        let labels = preferences.labels
        let date = try #require(labels.date(runningHubExpiry))
        var reading = runningHubReading("yellow")
        reading["points_expiry_source"] = .string("cached_fifo")
        var providers = quota.providers
        providers["runninghub"] = reading
        let full = Quota(providers: providers, apiCredits: quota.apiCredits, generatedAt: nil)
        let content = DashboardContent(quota: full, preferences: preferences, routing: routing)

        let caption = "\(labels("Expiring next", "即将到期")) · \(date)"
        let points = labels("11,477 pts", "11,477 积分")
        #expect(content.alerts.contains { $0.title == "RH · \(caption)" && $0.value == points })

        let surface = DashboardSurface()
        let scroll = try #require(surface.view as? NSScrollView)
        scroll.frame = NSRect(origin: .zero, size: DashboardSurface.defaultSize)
        surface.update(content, labels: labels, version: "", routing: nil, status: "",
                       actions: [], emptyAction: nil, open: { _ in }) { _ in NSMenu() }
        scroll.layoutSubtreeIfNeeded()
        let document = try #require(scroll.documentView)
        #expect(document.frame.height <= DashboardSurface.defaultSize.height)

        let card = try #require(document.subviews.first { $0.identifier?.rawValue == labels("Pay-as-you-go", "按量余额") })
        let subrow = try #require(card.subviews.first { $0.identifier?.rawValue == "balanceDetail" })
        let fields = subrow.subviews.compactMap { $0 as? NSTextField }
        #expect(fields.map(\.stringValue) == [caption, points])
        #expect(fields[0].textColor == dashboardColor(0xfbbf24))
        #expect(fields[1].textColor == dashboardColor(0xfbbf24))
    }
}

@Test(arguments: ["zh", "en"])
func runningHubInvalidExpiryDatesAgreeOnSyncHintAndNeverCarryUrgencyIntoAlerts(language: String) throws {
    try withFixture { quota, preferences, routing in
        var preferences = preferences
        preferences.language = language
        let labels = preferences.labels

        func evaluate(_ reading: Record) throws -> (DashboardContent, DashboardContent.Row) {
            var providers = quota.providers
            providers["runninghub"] = reading
            let content = DashboardContent(
                quota: Quota(providers: providers, apiCredits: quota.apiCredits, generatedAt: nil),
                preferences: preferences, routing: routing
            )
            let balances = try #require(content.columns[0].first { $0.layout == .balances })
            let rhSection = try #require(balances.sections.first { $0.source == .provider(.runninghub) })
            #expect(rhSection.rows.count == 2)
            return (content, rhSection.rows[1])
        }

        // 1. stale_mismatch + invalid points_next_expiry ("bad-date") -> sync hint, no alert.
        let badDateReading: Record = [
            "available": .bool(true), "currency": .string("USD"),
            "remain_points": .number(5000), "remain_money": .number(10),
            "points_expiry_source": .string("stale_mismatch"),
            "points_next_expiry": .string("bad-date"),
        ]
        let (badDateContent, badDateRow) = try evaluate(badDateReading)
        #expect(badDateRow.title == labels("Points expiry", "积分到期"))
        #expect(badDateRow.value == labels("Open site to sync", "打开官网同步"))
        #expect(badDateRow.detail == nil)
        #expect(badDateRow.urgency == nil)
        #expect(!badDateContent.alerts.contains { $0.title.hasPrefix("RH ·") })

        // 2. stale_mismatch + malformed tranche (remaining > 0, invalid date, urgency: "red") -> sync hint, no alert.
        let malformedStaleReading: Record = [
            "available": .bool(true), "currency": .string("USD"),
            "remain_points": .number(5000), "remain_money": .number(10),
            "points_expiry_source": .string("stale_mismatch"),
            "next_expiring_tranche": .object([
                "remaining": .number(500),
                "expires_at": .string("bad-date"),
                "urgency": .string("red"),
            ]),
        ]
        let (malformedContent, malformedRow) = try evaluate(malformedStaleReading)
        #expect(malformedRow.title == labels("Points expiry", "积分到期"))
        #expect(malformedRow.value == labels("Open site to sync", "打开官网同步"))
        #expect(malformedRow.detail == nil)
        #expect(malformedRow.urgency == nil)
        #expect(!malformedContent.alerts.contains { $0.title.hasPrefix("RH ·") })

        // 3. Non-stale_mismatch tranche with positive remaining, invalid date, and urgency: "red" -> no urgency/alert.
        let invalidNormalReading: Record = [
            "available": .bool(true), "currency": .string("USD"),
            "remain_points": .number(5000), "remain_money": .number(10),
            "next_expiring_tranche": .object([
                "remaining": .number(500),
                "expires_at": .string("bad-date"),
                "urgency": .string("red"),
            ]),
        ]
        let (invalidNormalContent, invalidNormalRow) = try evaluate(invalidNormalReading)
        #expect(invalidNormalRow.title == labels("Expiring next", "即将到期"))
        #expect(invalidNormalRow.value == labels("500 pts", "500 积分"))
        #expect(invalidNormalRow.detail == nil)
        #expect(invalidNormalRow.urgency == nil)
        #expect(invalidNormalRow.color == 0xa5b4fc)
        #expect(!invalidNormalContent.alerts.contains { $0.title.hasPrefix("RH ·") })
    }
}

@MainActor
@Test func fullDashboardFitsWithoutScrollingAndCentersEveryLine() throws {
    _ = NSApplication.shared
    try withFixture { quota, preferences, routing in
        // Everything the live API can report at once, plus a sign-in alert.
        var providers = quota.providers
        providers["claude"]?["cloud_session_credits"] = .object(["remaining": .number(92)])
        providers["grok"]?["summary"] = .object([
            "remaining_percent": .number(4), "window": .string("weekly"), "prepaid_balance_usd": .number(5),
        ])
        providers["venice"] = ["available": .bool(false), "needs_human": .bool(true)]
        providers["runninghub"] = runningHubReading("yellow")
        let full = Quota(providers: providers, apiCredits: quota.apiCredits, generatedAt: nil)
        let content = DashboardContent(quota: full, preferences: preferences, routing: routing)
        #expect(content.alerts.count == 5)

        let surface = DashboardSurface()
        let scroll = try #require(surface.view as? NSScrollView)
        scroll.frame = NSRect(origin: .zero, size: DashboardSurface.defaultSize)
        var opened: [DashboardContent.Source] = []
        surface.update(content, labels: preferences.labels, version: "v0.4.1 (394)", routing: routing.summary(preferences.labels),
                       status: "上次刷新 11:22:00", actions: [], emptyAction: nil, open: { _ in },
                       detail: { opened.append($0) }) { _ in NSMenu() }
        scroll.layoutSubtreeIfNeeded()
        let document = try #require(scroll.documentView)
        print("Full dashboard document height: \(document.frame.height) pt")
        #expect(document.frame.height <= DashboardSurface.defaultSize.height)

        @MainActor func all(_ view: NSView) -> [NSView] { view.subviews + view.subviews.flatMap(all) }
        let views = all(document)
        for field in views.compactMap({ $0 as? NSTextField }) {
            #expect(field.frame.height == ceil(field.fittingSize.height), "loose frame: \(field.stringValue)")
        }
        let pills = views.filter { ["alert", "routing"].contains($0.identifier?.rawValue) }
        #expect(pills.count == 6)
        for pill in pills {
            for child in pill.subviews {
                #expect(abs(child.frame.midY - pill.bounds.midY) <= 1, "off centre in pill: \(child.frame)")
            }
        }
        for ring in views.compactMap({ $0 as? DashboardRing }) {
            let fields = ring.superview!.subviews.compactMap { $0 as? NSTextField }
            #expect(fields.filter { abs($0.frame.midY - ring.frame.midY) <= 1 }.count == 2)
        }

        let card = try #require(document.subviews.first { $0.identifier?.rawValue == "按量余额" })
        let rows = card.subviews.filter { $0.identifier != nil && $0.identifier?.rawValue != "balanceDetail" }
        #expect(rows.map { $0.identifier!.rawValue } == ["DeepSeek", "Cloudflare", "Venice", "RunningHub"])
        #expect(rows.allSatisfy { $0.menu != nil && $0.frame.height == 22 })
        let details = card.subviews.filter { $0.identifier?.rawValue == "balanceDetail" }
        #expect(details.count == 1)
        let detail = try #require(details.first)
        #expect(detail.frame.height == 16)
        #expect(detail.frame.minY == rows.last?.frame.maxY)
        #expect(detail.menu === rows.last?.menu)
        #expect(detail.subviews.count == 2)
        for row in rows + details {
            for field in row.subviews.compactMap({ $0 as? NSTextField }) {
                #expect(abs(field.frame.midY - row.bounds.midY) <= 1)
                #expect(field.menu === row.menu)
            }
        }

        let button = try #require(views.compactMap { $0 as? ActionButton }.first { $0.identifier?.rawValue == "detail" })
        button.performClick(nil)
        #expect(opened == [.provider(.llmAPI)])

        // Optional visual check: AI_LIMIT_SNAPSHOT=/path/to.png swift test
        if let path = ProcessInfo.processInfo.environment["AI_LIMIT_SNAPSHOT"] {
            try snapshot(document, to: URL(filePath: path))
        }
    }
}

@Test func routingSummaryFallsBackWhenSurplusIsNilAndFiltersBlockedDelegates() throws {
    let home = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
    let routingDir = home.appending(path: ".global-jade/ops-console")
    try FileManager.default.createDirectory(at: routingDir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: home) }

    func load(_ json: String) throws -> RoutingSummary {
        try Data(json.utf8).write(to: routingDir.appending(path: "state.json"))
        return RoutingSummary.load(home: home, now: Date(timeIntervalSince1970: 100000))
    }

    let live = try load("""
    {"generated_ts":100000,"resources":{
      "primary_dev":"google","primary_dev_available":true,"primary_dev_mode":"auto",
      "delegate_ranking":["codex","grok","claude","copilot"],
      "self_budget":{
        "codex":{"mode":"dispatch_only"},
        "grok":{"mode":"lean"},
        "claude":{"mode":"lean"},
        "copilot":{"mode":"lean"}
      },
      "providers":[
        {"provider":"google","remaining_percent":100,"surplus_percent":null,"hours_to_reset":null,"tier_label":"subscription_paid"},
        {"provider":"codex","remaining_percent":57,"surplus_percent":-24.3,"hours_to_reset":141.1,"tier_label":"subscription_paid"},
        {"provider":"grok","remaining_percent":12,"surplus_percent":-2.6,"hours_to_reset":45,"tier_label":"subscription_paid"},
        {"provider":"claude","remaining_percent":16,"surplus_percent":-6.3,"hours_to_reset":56.1,"tier_label":"subscription_paid"},
        {"provider":"copilot","remaining_percent":24,"surplus_percent":-10.4,"hours_to_reset":263.1,"tier_label":"subscription_free_limited"},
        {"provider":"llm_api","remaining_percent":null,"surplus_percent":null,"tier_label":"metered_or_unknown"}
      ]
    }}
    """)
    let zh = Labels(language: "zh")
    let en = Labels(language: "en")
    #expect(live.summary(zh) == "⚡ 主力 auto→Google (100%) · 委派 Grok (-2.6%) > Claude (-6.3%) > Copilot (-10.4%) · 禁派 Codex (-24.3%)")
    #expect(live.summary(en) == "⚡ Primary auto→Google (100%) · Delegate Grok (-2.6%) > Claude (-6.3%) > Copilot (-10.4%) · Blocked Codex (-24.3%)")

    let googleZh = try #require(live.dashboardBadge("google", zh))
    #expect(googleZh.text == "自动主力 · 100%")
    #expect(googleZh.color == 0x86efac)
    #expect(live.dashboardBadge("google", en)?.text == "Auto primary · 100%")

    let codexZh = try #require(live.dashboardBadge("codex", zh))
    #expect(codexZh.text == "禁派 · -24.3% · 141h")
    #expect(codexZh.color == 0xfca5a5)
    #expect(live.dashboardBadge("grok", zh)?.text == "委派#1·省用 · -2.6% · 45h")
    #expect(live.dashboardBadge("claude", zh)?.text == "委派#2·省用 · -6.3% · 56h")
    #expect(live.dashboardBadge("copilot", zh)?.text == "委派#3·省用 · -10.4% · 263h")
    #expect(live.dashboardBadge("llm_api", zh) == nil)

    let manualAndBlockedNil = try load("""
    {"generated_ts":100000,"resources":{
      "primary_dev":"google","primary_dev_available":true,"primary_dev_mode":"manual",
      "delegate_ranking":["codex"],
      "self_budget":{"codex":{"mode":"dispatch_only"}},
      "providers":[
        {"provider":"google","remaining_percent":100,"surplus_percent":null,"tier_label":"subscription_paid"},
        {"provider":"codex","remaining_percent":0,"surplus_percent":null,"tier_label":"subscription_paid"}
      ]
    }}
    """)
    #expect(manualAndBlockedNil.dashboardBadge("google", zh)?.text == "主力 · 100%")
    #expect(manualAndBlockedNil.dashboardBadge("google", zh)?.color == 0x86efac)
    #expect(manualAndBlockedNil.dashboardBadge("codex", zh)?.text == "禁派 · 0%")
    #expect(manualAndBlockedNil.dashboardBadge("codex", zh)?.color == 0xfca5a5)
    #expect(manualAndBlockedNil.summary(zh) == "⚡ 主力 Google (100%) · 禁派 Codex (0%)")
}

@Test func routingSummaryDisplaysGoogleDualSubBucketsInHeaderAndAntigravitySubheader() throws {
    let home = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
    let routingDir = home.appending(path: ".global-jade/ops-console")
    try FileManager.default.createDirectory(at: routingDir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: home) }

    func load(_ json: String) throws -> RoutingSummary {
        try Data(json.utf8).write(to: routingDir.appending(path: "state.json"))
        return RoutingSummary.load(home: home, now: Date(timeIntervalSince1970: 100000))
    }

    let zh = Labels(language: "zh")
    let en = Labels(language: "en")

    // Case 1: active_bucket = claude_gpt (normal), secondary = gemini (lean)
    let claudeActive = try load("""
    {"generated_ts":100000,"resources":{
      "primary_dev":"google","primary_dev_available":true,"primary_dev_mode":"auto",
      "delegate_ranking":["grok","claude"],
      "self_budget":{"google":{"mode":"normal"},"grok":{"mode":"lean"},"claude":{"mode":"lean"}},
      "providers":[
        {"provider":"google","remaining_percent":99,"surplus_percent":-0.9,"hours_to_reset":167.8,
         "active_bucket":"claude_gpt","active_bucket_label":"Claude+GPT","pace_advice":"on_pace",
         "sub_buckets":{
           "claude_gpt":{"label":"Claude+GPT","remaining_percent":99,"surplus_percent":-0.9,"hours_to_reset":167.8,"idle_full":false,"mode":"normal","pace_advice":"on_pace"},
           "gemini":{"label":"Gemini","remaining_percent":69,"surplus_percent":-11.3,"hours_to_reset":139.7,"idle_full":false,"mode":"lean","pace_advice":"conserve"}
         }},
        {"provider":"grok","remaining_percent":12,"surplus_percent":-2.7,"hours_to_reset":45},
        {"provider":"claude","remaining_percent":16,"surplus_percent":-7.5,"hours_to_reset":56}
      ]
    }}
    """)
    #expect(claudeActive.summary(zh) == "⚡ 主力 auto→Google/Claude+GPT (-0.9%) · 委派 Grok (-2.7%) > Claude (-7.5%)")
    #expect(claudeActive.summary(en) == "⚡ Primary auto→Google/Claude+GPT (-0.9%) · Delegate Grok (-2.7%) > Claude (-7.5%)")
    #expect(claudeActive.dashboardBadge("google", zh)?.text == "自动主力·Claude+GPT · -0.9% · 168h")
    #expect(claudeActive.dashboardBadge("google", en)?.text == "Auto·Claude+GPT · -0.9% · 168h")
    let secondaryGeminiZh = try #require(claudeActive.secondaryBucketBadge("google", zh))
    #expect(secondaryGeminiZh.text == "Gemini·省用 · -11.3% · 140h")
    #expect(secondaryGeminiZh.color == 0xfbbf24)
    #expect(claudeActive.secondaryBucketBadge("google", en)?.text == "Gemini·Lean · -11.3% · 140h")

    // Verify DashboardContent attaches primary badge to Google card and secondary badge to Antigravity subheader.
    let suite = "AILimitTests.\(UUID())"
    let defaults = try #require(UserDefaults(suiteName: suite))
    defer { defaults.removePersistentDomain(forName: suite) }
    var prefs = Preferences(defaults: defaults, home: home)
    prefs.language = "zh"
    // Live Antigravity weekly buckets agree with this ops snapshot (99% / 69%), so no drift guard kicks in.
    let agreeing = dashboardFixture
        .replacingOccurrences(of: #""Gemini Models","window":"weekly","remaining_percent":92"#,
                              with: #""Gemini Models","window":"weekly","remaining_percent":69"#)
        .replacingOccurrences(of: #""Claude and GPT models","window":"weekly","remaining_percent":0"#,
                              with: #""Claude and GPT models","window":"weekly","remaining_percent":99"#)
    let quota = try JSONDecoder().decode(Quota.self, from: Data(agreeing.utf8))
    let content = DashboardContent(quota: quota, preferences: prefs, routing: claudeActive)
    let googleCard = content.columns[0][0]
    #expect(googleCard.badge?.text == "自动主力·Claude+GPT · -0.9% · 168h")
    #expect(googleCard.sections[0].title == "Antigravity")
    #expect(googleCard.sections[0].badge?.text == "Gemini·省用 · -11.3% · 140h")

    // Case 2: active_bucket = gemini (lean), secondary = claude_gpt (dispatch_only)
    let geminiActive = try load("""
    {"generated_ts":100000,"resources":{
      "primary_dev":"google","primary_dev_available":true,"primary_dev_mode":"auto",
      "delegate_ranking":[],
      "self_budget":{"google":{"mode":"lean"}},
      "providers":[
        {"provider":"google","remaining_percent":68,"surplus_percent":-9.7,"hours_to_reset":135.9,
         "active_bucket":"gemini","active_bucket_label":"Gemini","pace_advice":"conserve",
         "sub_buckets":{
           "claude_gpt":{"label":"Claude+GPT","remaining_percent":75,"surplus_percent":-22.2,"hours_to_reset":164,"idle_full":false,"mode":"dispatch_only","pace_advice":"conserve"},
           "gemini":{"label":"Gemini","remaining_percent":68,"surplus_percent":-9.7,"hours_to_reset":135.9,"idle_full":false,"mode":"lean","pace_advice":"conserve"}
         }}
      ]
    }}
    """)
    #expect(geminiActive.summary(zh) == "⚡ 主力 auto→Google/Gemini (-9.7%)")
    #expect(geminiActive.dashboardBadge("google", zh)?.text == "自动主力·Gemini·省用 · -9.7% · 136h")
    #expect(geminiActive.dashboardBadge("google", zh)?.color == 0xfbbf24)
    let secondaryClaudeZh = try #require(geminiActive.secondaryBucketBadge("google", zh))
    #expect(secondaryClaudeZh.text == "Claude+GPT·禁派 · -22.2% · 164h")
    #expect(secondaryClaudeZh.color == 0xfca5a5)
    #expect(geminiActive.secondaryBucketBadge("google", en)?.text == "Claude+GPT·Blocked · -22.2% · 164h")

    // Case 3: active_bucket idle_full = true (surplus null, 100%)
    let idleFull = try load("""
    {"generated_ts":100000,"resources":{
      "primary_dev":"google","primary_dev_available":true,"primary_dev_mode":"auto",
      "delegate_ranking":[],
      "self_budget":{"google":{"mode":"normal"}},
      "providers":[
        {"provider":"google","remaining_percent":100,"surplus_percent":null,"hours_to_reset":null,
         "active_bucket":"claude_gpt","active_bucket_label":"Claude+GPT",
         "sub_buckets":{
           "claude_gpt":{"label":"Claude+GPT","remaining_percent":100,"surplus_percent":null,"hours_to_reset":null,"idle_full":true,"mode":"normal"},
           "gemini":{"label":"Gemini","remaining_percent":100,"surplus_percent":null,"hours_to_reset":null,"idle_full":true,"mode":"normal"}
         }}
      ]
    }}
    """)
    #expect(idleFull.summary(zh) == "⚡ 主力 auto→Google/Claude+GPT (100%)")
    let fullBadge = try #require(idleFull.dashboardBadge("google", zh))
    #expect(fullBadge.text == "自动主力·Claude+GPT · 100%")
    #expect(fullBadge.color == 0x86efac)
    let fullSecondary = try #require(idleFull.secondaryBucketBadge("google", zh))
    #expect(fullSecondary.text == "Gemini · 100%")
    #expect(fullSecondary.color == 0x86efac)

    // Case 4: Edge cases — empty active_bucket_label, single-entry sub_buckets, mismatched active_bucket key
    let emptyLabelAndSingle = try load("""
    {"generated_ts":100000,"resources":{
      "primary_dev":"google","primary_dev_available":true,"primary_dev_mode":"auto",
      "delegate_ranking":[],
      "self_budget":{"google":{"mode":"normal"}},
      "providers":[
        {"provider":"google","remaining_percent":99,"surplus_percent":-0.9,"hours_to_reset":168,
         "active_bucket":"claude_gpt","active_bucket_label":"",
         "sub_buckets":{"gemini":{"label":"Gemini","remaining_percent":69,"surplus_percent":-11.3,"hours_to_reset":140,"mode":"lean"}}}
      ]
    }}
    """)
    #expect(emptyLabelAndSingle.summary(zh) == "⚡ 主力 auto→Google (-0.9%)")
    #expect(emptyLabelAndSingle.dashboardBadge("google", zh)?.text == "自动主力 · -0.9% · 168h")
    #expect(emptyLabelAndSingle.secondaryBucketBadge("google", zh) == nil)

    let mismatchedKey = try load("""
    {"generated_ts":100000,"resources":{
      "primary_dev":"google","primary_dev_available":true,"primary_dev_mode":"auto",
      "delegate_ranking":[],
      "self_budget":{"google":{"mode":"normal"}},
      "providers":[
        {"provider":"google","remaining_percent":99,"surplus_percent":-0.9,"hours_to_reset":168,
         "active_bucket":"claude-gpt","active_bucket_label":"Claude+GPT",
         "sub_buckets":{
           "claude_gpt":{"label":"Claude+GPT","remaining_percent":99,"surplus_percent":-0.9,"hours_to_reset":168,"mode":"normal"},
           "gemini":{"label":"Gemini","remaining_percent":69,"surplus_percent":-11.3,"hours_to_reset":140,"mode":"lean"}
         }}
      ]
    }}
    """)
    #expect(mismatchedKey.secondaryBucketBadge("google", zh) == nil)
}

@Test func routingDriftGuardReplacesStaleBadgesAndRestoresResetPrimary() throws {
    let home = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
    let routingDir = home.appending(path: ".global-jade/ops-console")
    try FileManager.default.createDirectory(at: routingDir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: home) }

    func load(_ json: String) throws -> RoutingSummary {
        try Data(json.utf8).write(to: routingDir.appending(path: "state.json"))
        return RoutingSummary.load(home: home, now: Date(timeIntervalSince1970: 100000))
    }
    func state(mode: String) -> String {
        """
        {"generated_ts":100000,"resources":{
          "primary_dev":"claude","primary_dev_available":false,"primary_dev_mode":"\(mode)",
          "delegate_ranking":["codex","google","grok"],
          "self_budget":{"claude":{"mode":"lean"}},
          "providers":[
            {"provider":"claude","remaining_percent":1,"surplus_percent":-4.6,"hours_to_reset":32},
            {"provider":"codex","remaining_percent":58,"surplus_percent":-2.5,"hours_to_reset":100},
            {"provider":"grok","remaining_percent":10,"surplus_percent":-20.7,"hours_to_reset":12},
            {"provider":"google","remaining_percent":64,"surplus_percent":1.2,"hours_to_reset":90,
             "active_bucket":"gemini","active_bucket_label":"Gemini",
             "sub_buckets":{
               "claude_gpt":{"label":"Claude+GPT","remaining_percent":1,"surplus_percent":-30,"hours_to_reset":20,"mode":"dispatch_only"},
               "gemini":{"label":"Gemini","remaining_percent":64,"surplus_percent":1.2,"hours_to_reset":90,"mode":"normal"}
             }}
          ]
        }}
        """
    }
    func live(claude: Double) -> Quota {
        Quota(providers: [
            "claude": ["plan": .string("Ultra"), "7d_left": .number(claude)],
            "codex": ["7d_left": .number(57)],
            "grok": ["summary": .object(["remaining_percent": .number(90)])],
            "google": ["buckets": .array([
                .object(["group_display_name": .string("Gemini Models"), "window": .string("weekly"),
                         "remaining_percent": .number(64)]),
                .object(["group_display_name": .string("Claude and GPT models"), "window": .string("weekly"),
                         "remaining_percent": .number(100)]),
            ])],
        ], apiCredits: .init(providers: [:]), generatedAt: nil)
    }

    let zh = Labels(language: "zh")
    let en = Labels(language: "en")
    let manual = try load(state(mode: "manual"))
    let reset = live(claude: 100)

    // liveQuota == nil keeps the exact pre-guard output.
    #expect(manual.baseSummary(zh) == "⚡ 委派 Codex (-2.5%) > Google/Gemini (+1.2%) > Grok (-20.7%)")
    #expect(manual.dashboardBadge("claude", zh)?.text == "省用 · -4.6% · 32h")
    #expect(manual.secondaryBucketBadge("google", zh)?.text == "Claude+GPT·禁派 · -30.0% · 20h")

    // Claude reset 1% -> 100%: primary comes back as syncing, stale delegates read syncing too.
    #expect(manual.baseSummary(zh, liveQuota: reset)
            == "⚡ 主力 Claude (同步中) · 委派 Codex (-2.5%) > Google/Gemini (+1.2%) > Grok (同步中)")
    #expect(manual.summary(en, liveQuota: reset)
            == "⚡ Primary Claude (syncing) · Delegate Codex (-2.5%) > Google/Gemini (+1.2%) > Grok (syncing)")
    let auto = try load(state(mode: "auto"))
    #expect(auto.baseSummary(zh, liveQuota: reset)?.hasPrefix("⚡ 主力 auto→Claude (同步中) · ") == true)

    let syncing = try #require(manual.dashboardBadge("claude", zh, liveQuota: reset))
    #expect(syncing.text == "路由同步中")
    #expect(syncing.color == 0xa1a1aa)
    #expect(manual.dashboardBadge("claude", en, liveQuota: reset)?.text == "Syncing routing…")
    #expect(manual.dashboardBadge("grok", zh, liveQuota: reset)?.text == "路由同步中")

    // Within the threshold (live 57% vs ops 58%) the routing badge is unchanged.
    let codex = try #require(manual.dashboardBadge("codex", zh, liveQuota: reset))
    #expect(codex.text == "委派#1 · -2.5% · 100h")
    #expect(codex.color == manual.dashboardBadge("codex", zh)?.color)
    #expect(manual.dashboardBadge("google", zh, liveQuota: reset)?.text == manual.dashboardBadge("google", zh)?.text)

    // Google secondary sub-bucket: ops 1% vs live Claude+GPT weekly 100%.
    let secondary = try #require(manual.secondaryBucketBadge("google", zh, liveQuota: reset))
    #expect(secondary.text == "Claude+GPT · 同步中")
    #expect(secondary.color == 0xa1a1aa)
    #expect(manual.secondaryBucketBadge("google", en, liveQuota: reset)?.text == "Claude+GPT · Syncing…")

    // A recovery that is still below the floor does not resurrect the primary.
    #expect(manual.baseSummary(zh, liveQuota: live(claude: 12))?.hasPrefix("⚡ 委派 ") == true)

    // Dashboard cards: plan prefix is kept, the stale lean/surplus text is not.
    let suite = "AILimitTests.\(UUID())"
    let defaults = try #require(UserDefaults(suiteName: suite))
    defer { defaults.removePersistentDomain(forName: suite) }
    var prefs = Preferences(defaults: defaults, home: home)
    prefs.language = "zh"
    let content = DashboardContent(quota: reset, preferences: prefs, routing: manual)
    let claudeCard = try #require(content.columns[1].first { $0.title == "Claude" })
    #expect(claudeCard.badge?.text == "Ultra  /  路由同步中")
    #expect(content.columns[0][0].sections[0].badge?.text == "Claude+GPT · 同步中")
    let openAI = try #require(content.columns[1].first { $0.title == "OpenAI" })
    #expect(openAI.badge?.text == "委派#1 · -2.5% · 100h")
}

@MainActor
@Test(arguments: ["zh", "en"])
func apiCreditExpiriesAndCompactResetTimesRenderVisiblyAcrossProviders(language: String) throws {
    _ = NSApplication.shared
    try withFixture { quota, preferences, routing in
        var preferences = preferences
        preferences.language = language
        let labels = preferences.labels

        let claudeExpiry = JSONValue.string("2027-01-11T00:00:00Z")
        let openAIPromoExpiry = JSONValue.string("2026-12-29T19:26:54+00:00")
        let openAIPurchasedExpiry = JSONValue.string("2027-04-01T00:00:00+00:00")
        let googleTrancheExpiry = JSONValue.string("2027-11-22T11:37:16+00:00")
        let codexExpiry = JSONValue.string("2027-01-20T00:00:00Z")
        let agReset = JSONValue.string("2026-12-28T14:57:31+13:00")

        var providers = quota.providers
        providers["google"] = [
            "buckets": .array([
                .object(["group_display_name": .string("Gemini Models"), "window": .string("weekly"),
                         "remaining_percent": .number(64), "reset_time": .string("2026-12-27T10:48:31+13:00")]),
                .object(["group_display_name": .string("Gemini Models"), "window": .string("5h"),
                         "remaining_percent": .number(98), "reset_time": .string("2026-12-22T12:53:31+13:00")]),
                .object(["group_display_name": .string("Claude and GPT models"), "window": .string("weekly"),
                         "remaining_percent": .number(61), "reset_time": agReset]),
                .object(["group_display_name": .string("Claude and GPT models"), "window": .string("5h"),
                         "remaining_percent": .number(100)]),
            ]),
        ]
        providers["codex"] = [
            "7d_left": .number(46),
            "7d_reset": .number(1798322319),
            "credits": .object([
                "has_credits": .bool(true), "balance": .number(26268.3),
                "next_expiring_tranche": .object([
                    "remaining": .number(23643.3), "expires_at": codexExpiry, "urgency": .string("normal"),
                ]),
            ]),
        ]
        var credits = quota.apiCredits.providers
        credits["claude"] = [
            "currency": .string("USD"), "cache_hit": .bool(true),
            "promotional_balance": .number(140.94), "purchased_balance": .number(0),
            "grants": .array([.object([
                "remaining": .number(140.94), "expires_at": claudeExpiry,
                "spendable": .bool(true), "expired": .bool(false),
            ])]),
            "purchased_grants": .array([]),
            "next_expiring_tranche": .object([
                "remaining": .number(140.94), "expires_at": claudeExpiry,
                "overlap_count": .number(1), "urgency": .string("normal"),
            ]),
            "observed_at": .string("2026-12-21T19:59:29Z"),
        ]
        credits["openai"] = [
            "currency": .string("USD"), "cache_hit": .bool(true),
            "promotional_balance": .number(182.01), "purchased_balance": .number(13.92),
            "grants": .array([.object([
                "remaining": .number(182.01), "expires_at": openAIPromoExpiry,
                "spendable": .bool(true), "expired": .bool(false),
            ])]),
            "purchased_grants": .array([.object([
                "remaining": .number(13.92), "expires_at": openAIPurchasedExpiry,
                "spendable": .bool(true), "expired": .bool(false),
            ])]),
            "next_expiring_tranche": .object([
                "remaining": .number(182.01), "expires_at": openAIPromoExpiry,
                "overlap_count": .number(2), "urgency": .string("normal"),
            ]),
            "observed_at": .string("2026-12-21T19:59:29Z"),
        ]
        credits["google"] = [
            "currency": .string("NZD"), "cache_hit": .bool(true),
            "promotional_balance": .number(207.95),
            "grants": .array([
                .object(["remaining": .number(0), "expires_at": .string("2027-04-07T04:39:41+00:00"),
                         "spendable": .bool(false), "expired": .bool(false)]),
                .object(["remaining": .number(29.95), "expires_at": googleTrancheExpiry,
                         "spendable": .bool(true), "expired": .bool(false)]),
                .object(["remaining": .number(178), "expires_at": .string("2027-11-25T19:29:59+00:00"),
                         "spendable": .bool(true), "expired": .bool(false)]),
            ]),
            "next_expiring_tranche": .object([
                "remaining": .number(29.95), "expires_at": googleTrancheExpiry,
                "overlap_count": .number(2), "urgency": .string("normal"),
            ]),
            "observed_at": .string("2026-12-21T19:59:30Z"),
        ]

        let fixedNow = try #require(JSONValue.string("2026-12-21T20:00:00Z").date)
        let liveQuota = Quota(providers: providers, apiCredits: .init(providers: credits), generatedAt: nil)
        let content = DashboardContent(quota: liveQuota, preferences: preferences, routing: routing, now: fixedNow)

        let surface = DashboardSurface()
        let scroll = try #require(surface.view as? NSScrollView)
        scroll.frame = NSRect(origin: .zero, size: DashboardSurface.defaultSize)
        surface.update(content, labels: labels, version: "v0.4.5 (398)", routing: routing.summary(labels),
                       status: "上次刷新 09:00:00", actions: [], emptyAction: nil, open: { _ in }) { _ in nil }
        scroll.layoutSubtreeIfNeeded()
        let document = try #require(scroll.documentView)
        #expect(document.frame.height <= DashboardSurface.defaultSize.height)

        @MainActor func fields(in view: NSView) -> [NSTextField] {
            view.subviews.compactMap { $0 as? NSTextField } + view.subviews.flatMap(fields(in:))
        }
        let texts = fields(in: document)
        let strings = texts.map(\.stringValue)

        let claudeDay = try #require(labels.day(claudeExpiry))
        let openAIPromoDay = try #require(labels.day(openAIPromoExpiry))
        let openAIPurchasedDay = try #require(labels.day(openAIPurchasedExpiry))
        let googleDay = try #require(labels.day(googleTrancheExpiry))
        let codexDay = try #require(labels.day(codexExpiry))
        let agCompact = try #require(labels.compactDate(agReset))
        let agFull = try #require(labels.date(agReset))

        // 1. Claude API (20d -> normal) & OpenAI API (8d -> yellow highlight + countdown + alert; purchased -> normal)
        let eightDays = labels("8d", "8天")
        #expect(strings.contains("\(labels("Promotional", "赠送余额")) · \(claudeDay)"))
        #expect(strings.contains("\(labels("Promotional", "赠送余额")) · \(openAIPromoDay) (\(eightDays))"))
        #expect(strings.contains("\(labels("Purchased", "购买余额")) · \(openAIPurchasedDay)"))
        let openAIPromoField = try #require(texts.first { $0.stringValue == "\(labels("Promotional", "赠送余额")) · \(openAIPromoDay) (\(eightDays))" })
        #expect(openAIPromoField.textColor == dashboardColor(0xfbbf24))
        #expect(content.alerts.filter { $0.title.hasPrefix("OA ·") }.map(\.title) == [
            "OA · \(labels("Promotional", "赠送余额")) · \(openAIPromoDay) (\(eightDays))",
        ])
        #expect(content.alerts.filter { $0.title.hasPrefix("CL ·") }.isEmpty)
        #expect(content.columns[1][0].sections[1].rows.map(\.title) == [
            labels("Promotional", "赠送余额"), labels("Purchased", "购买余额"), labels("Last successful read", "最近成功读取"),
        ])
        #expect(content.columns[1][1].sections[1].rows.map(\.title) == [
            labels("Promotional", "赠送余额"), labels("Purchased", "购买余额"),
            labels("Month spend", "本月消耗"), labels("Last successful read", "最近成功读取"),
        ])

        // 2. Google AI Studio multi-batch expiring tranche renders with explicit year, spent grants ignored
        #expect(strings.contains("\(labels("Expiring next", "即将到期")) · \(googleDay)"))
        #expect(content.columns[0][0].sections[2].rows[1].detail == nil)

        // 3. Codex expiring credits renders with explicit year in BOTH zh and en (no EN drop!)
        #expect(strings.contains("\(labels("Expiring credits", "即将到期积分")) · \(codexDay)"))

        // 4. Antigravity Claude + GPT Weekly keeps reset time via compact fallback + full tooltip
        let agField = try #require(texts.first { $0.stringValue.hasPrefix("Claude + GPT · Weekly") })
        #expect(agField.stringValue.contains("↻"))
        #expect(agField.stringValue.contains(agFull) || agField.stringValue.contains(agCompact))
        #expect(agField.toolTip?.contains(agFull) == true)

        // 4b. Mac mini saved frame (626pt): the tight percent ring column keeps the compact reset visible.
        scroll.setFrameSize(NSSize(width: 626, height: DashboardSurface.defaultSize.height))
        scroll.layoutSubtreeIfNeeded()
        let narrowAG = try #require(fields(in: document).first { $0.stringValue.hasPrefix("Claude + GPT · Weekly") })
        #expect(narrowAG.stringValue.contains("↻ \(agCompact)"))
        #expect(narrowAG.frame.width >= ceil(narrowAG.fittingSize.width))
        #expect(narrowAG.toolTip?.contains(agFull) == true)

        // 5. Fallback behavior without grants list: single-bucket inline vs ambiguous multi-bucket expiringRow + urgent alert
        var fallbackCredits = credits
        fallbackCredits["claude"] = [
            "currency": .string("USD"),
            "promotional_balance": .number(100), "purchased_balance": .number(0),
            "next_expiring_tranche": .object([
                "remaining": .number(100), "expires_at": claudeExpiry, "urgency": .string("yellow"),
            ]),
        ]
        fallbackCredits["openai"] = [
            "currency": .string("USD"),
            "promotional_balance": .number(100), "purchased_balance": .number(20),
            "next_expiring_tranche": .object([
                "remaining": .number(100), "expires_at": openAIPromoExpiry, "urgency": .string("normal"),
            ]),
        ]
        let fbContent = DashboardContent(
            quota: Quota(providers: providers, apiCredits: .init(providers: fallbackCredits), generatedAt: nil),
            preferences: preferences, routing: routing, now: fixedNow)
        let fbClaude = fbContent.columns[1][0].sections[1].rows
        #expect(fbClaude[0].title == labels("Expiring next", "即将到期"))
        #expect(fbClaude[0].detail == claudeDay)
        #expect(fbClaude[1].detail == claudeDay)
        #expect(fbContent.alerts.contains { $0.title == "CL · \(labels("Expiring next", "即将到期")) · \(claudeDay)" })

        let fbOpenAI = fbContent.columns[1][1].sections[1].rows
        #expect(fbOpenAI[0].title == labels("Expiring next", "即将到期"))
        #expect(fbOpenAI[0].detail == openAIPromoDay)
        #expect(fbOpenAI[1].detail == nil)
        #expect(fbOpenAI[2].detail == nil)

        // 6. B1 regression: missing promo grants + present purchased_grants must NEVER misattribute purchased expiry to Promotional
        let purchasedOnlyExpiry = JSONValue.string("2027-03-01T00:00:00Z")
        let purchasedOnlyDay = try #require(labels.day(purchasedOnlyExpiry))
        var b1Credits = credits
        b1Credits["openai"] = [
            "currency": .string("USD"),
            "promotional_balance": .number(5), "purchased_balance": .number(10),
            "grants": .null,
            "purchased_grants": .array([.object([
                "remaining": .number(10), "expires_at": purchasedOnlyExpiry,
                "spendable": .bool(true), "expired": .bool(false),
            ])]),
            "next_expiring_tranche": .object([
                "remaining": .number(10), "expires_at": purchasedOnlyExpiry, "urgency": .string("normal"),
            ]),
        ]
        let b1Content = DashboardContent(
            quota: Quota(providers: providers, apiCredits: .init(providers: b1Credits), generatedAt: nil),
            preferences: preferences, routing: routing, now: fixedNow)
        let b1OpenAI = b1Content.columns[1][1].sections[1].rows
        let b1Promo = try #require(b1OpenAI.first { $0.title == labels("Promotional", "赠送余额") })
        let b1Purchased = try #require(b1OpenAI.first { $0.title == labels("Purchased", "购买余额") })
        #expect(b1Promo.detail == nil)
        #expect(b1Purchased.detail == purchasedOnlyDay)
        #expect(b1OpenAI.filter { $0.title == labels("Expiring next", "即将到期") }.count == 0)
    }
}

@MainActor
@Test(arguments: ["zh", "en"])
func promotionalCreditExpiryHighlightsAndAlertsByThresholdAndBuffer(language: String) throws {
    _ = NSApplication.shared
    try withFixture { quota, preferences, routing in
        var preferences = preferences
        preferences.language = language
        let labels = preferences.labels
        let fixedNow = try #require(JSONValue.string("2026-12-21T20:00:00Z").date)

        let in5Days = JSONValue.string("2026-12-26T20:00:00Z")
        let in12Hours = JSONValue.string("2026-12-22T08:00:00Z")
        let in14Days = JSONValue.string("2027-01-04T20:00:00Z")
        let in40Days = JSONValue.string("2027-01-30T20:00:00Z")

        var credits = quota.apiCredits.providers
        // Claude: 5 days left, $80 > $5 -> RED inline + critical alert (0px extra row)
        credits["claude"] = [
            "currency": .string("USD"),
            "promotional_balance": .number(80), "purchased_balance": .number(0),
            "grants": .array([.object([
                "remaining": .number(80), "expires_at": in5Days, "spendable": .bool(true), "expired": .bool(false),
            ])]),
            "next_expiring_tranche": .object([
                "remaining": .number(80), "expires_at": in5Days, "urgency": .string("normal"),
            ]),
        ]
        // OpenAI: promo $5.00 (at buffer -> no alert!) + purchased $100 expiring in 5 days (purchased -> no promo alert!)
        credits["openai"] = [
            "currency": .string("USD"),
            "promotional_balance": .number(5.0), "purchased_balance": .number(100),
            "grants": .array([.object([
                "remaining": .number(5.0), "expires_at": in5Days, "spendable": .bool(true), "expired": .bool(false),
            ])]),
            "purchased_grants": .array([.object([
                "remaining": .number(100), "expires_at": in5Days, "spendable": .bool(true), "expired": .bool(false),
            ])]),
            "next_expiring_tranche": .object([
                "remaining": .number(105), "expires_at": in5Days, "urgency": .string("normal"),
            ]),
        ]
        // Google: multi-batch promo (29.95 in 14 days + 178 in 40 days) -> YELLOW on Expiring next, single GG alert, no EN drop
        credits["google"] = [
            "currency": .string("NZD"),
            "promotional_balance": .number(207.95),
            "grants": .array([
                .object(["remaining": .number(29.95), "expires_at": in14Days, "spendable": .bool(true)]),
                .object(["remaining": .number(178), "expires_at": in40Days, "spendable": .bool(true)]),
            ]),
            "next_expiring_tranche": .object([
                "remaining": .number(29.95), "expires_at": in14Days, "urgency": .string("normal"),
            ]),
        ]

        let q = Quota(providers: quota.providers, apiCredits: .init(providers: credits), generatedAt: nil)
        let content = DashboardContent(quota: q, preferences: preferences, routing: routing, now: fixedNow)

        let surface = DashboardSurface()
        let scroll = try #require(surface.view as? NSScrollView)
        scroll.frame = NSRect(origin: .zero, size: DashboardSurface.defaultSize)
        surface.update(content, labels: labels, version: "v0.4.6 (399)", routing: routing.summary(labels),
                       status: "", actions: [], emptyAction: nil, open: { _ in }) { _ in nil }
        scroll.layoutSubtreeIfNeeded()
        let document = try #require(scroll.documentView)
        #expect(document.frame.height <= DashboardSurface.defaultSize.height)

        @MainActor func fields(in view: NSView) -> [NSTextField] {
            view.subviews.compactMap { $0 as? NSTextField } + view.subviews.flatMap(fields(in:))
        }
        let texts = fields(in: document)

        let day5 = try #require(labels.day(in5Days))
        let tag5 = labels("5d", "5天")
        let claudePromoText = "\(labels("Promotional", "赠送余额")) · \(day5) (\(tag5))"
        let claudeField = try #require(texts.first { $0.stringValue == claudePromoText })
        #expect(claudeField.textColor == dashboardColor(0xf87171))
        let clAlerts = content.alerts.filter { $0.title.hasPrefix("CL ·") }
        #expect(clAlerts.count == 1)
        #expect(clAlerts[0].title == "CL · \(claudePromoText)")
        #expect(clAlerts[0].critical == true)

        // OpenAI ($5.00 promo at buffer + purchased in 5d): zero alerts, normal colors
        #expect(content.alerts.filter { $0.title.hasPrefix("OA ·") }.isEmpty)
        let openAIRows = content.columns[1][1].sections[1].rows
        #expect(openAIRows[0].urgency == nil)
        #expect(openAIRows[1].urgency == nil)

        // Google multi-batch 14d: Expiring next highlighted yellow, single GG alert, date never dropped in EN
        let day14 = try #require(labels.day(in14Days))
        let tag14 = labels("14d", "14天")
        let ggAlerts = content.alerts.filter { $0.title.hasPrefix("GG ·") }
        #expect(ggAlerts.count == 1)
        #expect(ggAlerts[0].title == "GG · \(labels("Expiring next", "即将到期")) · \(day14) (\(tag14))")
        #expect(ggAlerts[0].critical == false)
        let ggExpField = try #require(texts.first { $0.stringValue.hasPrefix(labels("Expiring next", "即将到期")) })
        #expect(ggExpField.stringValue.contains(day14))
        #expect(ggExpField.textColor == dashboardColor(0xfbbf24))

        // <24h with backend red urgency: single red alert with hours tag, no duplicate between Expiring next & Promotional
        credits["claude"] = [
            "currency": .string("USD"),
            "promotional_balance": .number(60), "purchased_balance": .number(0),
            "grants": .array([.object([
                "remaining": .number(60), "expires_at": in12Hours, "spendable": .bool(true),
            ])]),
            "next_expiring_tranche": .object([
                "remaining": .number(60), "expires_at": in12Hours, "urgency": .string("red"),
            ]),
        ]
        let urgentContent = DashboardContent(
            quota: Quota(providers: quota.providers, apiCredits: .init(providers: credits), generatedAt: nil),
            preferences: preferences, routing: routing, now: fixedNow)
        let urgentClAlerts = urgentContent.alerts.filter { $0.title.hasPrefix("CL ·") }
        #expect(urgentClAlerts.count == 1)
        #expect(urgentClAlerts[0].critical == true)
        #expect(urgentClAlerts[0].title.contains(labels("12h", "12小时")))

        // B1 regression: multi-batch promo ($50 in 5d + $100 in 60d) + earlier purchased tranche ($20 in 3d)
        let in3Days = JSONValue.string("2026-12-24T20:00:00Z")
        let in60Days = JSONValue.string("2027-02-19T20:00:00Z")
        credits["openai"] = [
            "currency": .string("USD"),
            "promotional_balance": .number(150), "purchased_balance": .number(20),
            "grants": .array([
                .object(["remaining": .number(50), "expires_at": in5Days, "spendable": .bool(true)]),
                .object(["remaining": .number(100), "expires_at": in60Days, "spendable": .bool(true)]),
            ]),
            "purchased_grants": .array([
                .object(["remaining": .number(20), "expires_at": in3Days, "spendable": .bool(true)]),
            ]),
            "next_expiring_tranche": .object([
                "remaining": .number(20), "expires_at": in3Days, "urgency": .string("normal"),
            ]),
        ]
        let b1MultiContent = DashboardContent(
            quota: Quota(providers: quota.providers, apiCredits: .init(providers: credits), generatedAt: nil),
            preferences: preferences, routing: routing, now: fixedNow)
        let b1MultiAlerts = b1MultiContent.alerts.filter { $0.title.hasPrefix("OA ·") }
        #expect(b1MultiAlerts.count == 1)
        #expect(b1MultiAlerts[0].critical == true)
        #expect(b1MultiAlerts[0].title.contains(tag5))

        // Exact boundary checks: 168h -> red (7d), 168h+1m -> yellow (8d), 15d -> normal (0 alerts)
        for (iso, expectedCritical, expectedTag) in [
            ("2026-12-28T20:00:00Z", true as Bool?, labels("7d", "7天") as String?),
            ("2026-12-28T20:01:00Z", false as Bool?, labels("8d", "8天") as String?),
            ("2027-01-05T20:00:00Z", nil as Bool?, nil as String?),
        ] {
            var boundaryCredits = quota.apiCredits.providers
            boundaryCredits["claude"] = [
                "currency": .string("USD"),
                "promotional_balance": .number(50), "purchased_balance": .number(0),
                "grants": .array([.object([
                    "remaining": .number(50), "expires_at": .string(iso), "spendable": .bool(true),
                ])]),
                "next_expiring_tranche": .object([
                    "remaining": .number(50), "expires_at": .string(iso), "urgency": .string("normal"),
                ]),
            ]
            let bc = DashboardContent(
                quota: Quota(providers: quota.providers, apiCredits: .init(providers: boundaryCredits), generatedAt: nil),
                preferences: preferences, routing: routing, now: fixedNow)
            let alerts = bc.alerts.filter { $0.title.hasPrefix("CL ·") }
            if let expectedCritical, let expectedTag {
                #expect(alerts.count == 1)
                #expect(alerts[0].critical == expectedCritical)
                #expect(alerts[0].title.contains("(\(expectedTag))"))
            } else {
                #expect(alerts.isEmpty)
            }
        }
    }
}

@MainActor
@Test(arguments: ["zh", "en"])
func routingBannerRendersByokCreditPoolsWithoutClippingOrExtraHeight(language: String) throws {
    _ = NSApplication.shared
    let home = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
    let routingDir = home.appending(path: ".global-jade/ops-console")
    try FileManager.default.createDirectory(at: routingDir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: home) }

    func load(_ json: String) throws -> RoutingSummary {
        try Data(json.utf8).write(to: routingDir.appending(path: "state.json"))
        return RoutingSummary.load(home: home, now: Date(timeIntervalSince1970: 100000))
    }

    let labels = Labels(language: language)

    // Case 1: Live multi-item byok_credit_pools -> compact first item +1, full tooltip, 0px extra height
    let withByok = try load("""
    {"generated_ts":100000,"resources":{
      "primary_dev":"claude","primary_dev_available":true,"primary_dev_mode":"auto",
      "delegate_ranking":["google","copilot"],
      "self_budget":{"codex":{"mode":"dispatch_only"}},
      "byok_credit_pools":["openai-api(182USD/8天)","claude-api(141USD/21天)"],
      "providers":[
        {"provider":"claude","remaining_percent":11,"surplus_percent":null},
        {"provider":"google","surplus_percent":-4.5,"active_bucket_label":"Claude+GPT"},
        {"provider":"copilot","surplus_percent":-11.5},
        {"provider":"codex","surplus_percent":-21.6}
      ]
    }}
    """)
    let byok = try #require(withByok.byokSummary(labels))
    let expectedPrefix = labels("BYOK", "BYOK赠金")
    #expect(byok.text == "\(expectedPrefix) openai-api(182USD/8天) +1")
    #expect(byok.tooltip.contains("openai-api(182USD/8天), claude-api(141USD/21天)"))
    #expect(withByok.summary(labels)?.hasSuffix("· \(byok.text)") == true)

    try withFixture { quota, preferences, _ in
        var prefs = preferences
        prefs.language = language
        let content = DashboardContent(quota: quota, preferences: prefs, routing: withByok)
        let surface = DashboardSurface()
        let scroll = try #require(surface.view as? NSScrollView)
        scroll.frame = NSRect(origin: .zero, size: DashboardSurface.defaultSize)
        surface.update(content, labels: labels, version: "v0.4.7 (400)",
                       routing: withByok.baseSummary(labels), routingByok: withByok.byokSummary(labels),
                       status: "", actions: [], emptyAction: nil, open: { _ in }) { _ in nil }
        scroll.layoutSubtreeIfNeeded()
        let document = try #require(scroll.documentView)
        #expect(document.frame.height <= DashboardSurface.defaultSize.height)

        let banner = try #require(document.subviews.first { $0.identifier?.rawValue == "routing" })
        #expect(banner.frame.height == 22)
        let byokField = try #require(banner.subviews.compactMap { $0 as? NSTextField }.first {
            $0.identifier?.rawValue == "routingByok"
        })
        let leftField = try #require(banner.subviews.compactMap { $0 as? NSTextField }.first {
            $0.identifier?.rawValue != "routingByok"
        })
        // B1 regression: default 660pt MUST keep the ENTIRE routing line (including Blocked/禁派) AND BYOK untruncated!
        #expect(leftField.frame.width >= ceil(leftField.fittingSize.width))
        #expect(byokField.frame.width >= ceil(byokField.fittingSize.width))
        #expect(byokField.stringValue.hasPrefix(expectedPrefix))
        #expect(byokField.toolTip == byok.tooltip)
        #expect(leftField.toolTip == withByok.baseSummary(labels))
        #expect(byokField.textColor == dashboardColor(0xfbbf24))
        #expect(leftField.frame.maxX < byokField.frame.minX)
        #expect(abs(byokField.frame.midY - banner.bounds.midY) <= 1)
        #expect(abs(leftField.frame.midY - banner.bounds.midY) <= 1)

        // Wide window (820pt): full BYOK text fits alongside full routing line
        scroll.setFrameSize(NSSize(width: 820, height: 850))
        scroll.layoutSubtreeIfNeeded()
        let wideBanner = try #require(document.subviews.first { $0.identifier?.rawValue == "routing" })
        let wideByok = try #require(wideBanner.subviews.compactMap { $0 as? NSTextField }.first {
            $0.identifier?.rawValue == "routingByok"
        })
        #expect(wideByok.stringValue == byok.text)

        // Narrow 420pt width: left and right fields must never overlap
        scroll.setFrameSize(NSSize(width: 420, height: 440))
        scroll.layoutSubtreeIfNeeded()
        let narrowBanner = try #require(document.subviews.first { $0.identifier?.rawValue == "routing" })
        let narrowByok = try #require(narrowBanner.subviews.compactMap { $0 as? NSTextField }.first {
            $0.identifier?.rawValue == "routingByok"
        })
        let narrowLeft = try #require(narrowBanner.subviews.compactMap { $0 as? NSTextField }.first {
            $0.identifier?.rawValue != "routingByok"
        })
        #expect(narrowLeft.frame.maxX <= narrowByok.frame.minX)
    }

    // Case 2: Single item -> no "+N" suffix
    let singleByok = try load("""
    {"generated_ts":100000,"resources":{"byok_credit_pools":["openai-api(182USD/8天)"]}}
    """)
    #expect(singleByok.byokSummary(labels)?.text == "\(expectedPrefix) openai-api(182USD/8天)")
    #expect(singleByok.baseSummary(labels) == nil)
    #expect(singleByok.summary(labels) == "⚡ \(expectedPrefix) openai-api(182USD/8天)")

    // Case 3: Empty array / blank strings -> nil (not rendered)
    let emptyByok = try load("""
    {"generated_ts":100000,"resources":{
      "primary_dev":"claude","primary_dev_available":true,
      "byok_credit_pools":["", "   "],
      "providers":[{"provider":"claude","remaining_percent":50}]
    }}
    """)
    #expect(emptyByok.byokSummary(labels) == nil)
    #expect(emptyByok.summary(labels) == emptyByok.baseSummary(labels))
}

@MainActor
private func snapshot(_ view: NSView, to url: URL) throws {
    let window = NSWindow(contentRect: view.bounds, styleMask: [.borderless], backing: .buffered, defer: false)
    window.appearance = NSAppearance(named: .darkAqua)
    window.backgroundColor = dashboardColor(0x15171c)
    let scale: CGFloat = 2
    let bitmap = try #require(NSBitmapImageRep(
        bitmapDataPlanes: nil, pixelsWide: Int(view.bounds.width * scale), pixelsHigh: Int(view.bounds.height * scale),
        bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
        colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0))
    bitmap.size = view.bounds.size
    view.wantsLayer = true
    view.layer?.backgroundColor = dashboardColor(0x15171c).cgColor
    view.cacheDisplay(in: view.bounds, to: bitmap)
    try #require(bitmap.representation(using: .png, properties: [:])).write(to: url)
}
