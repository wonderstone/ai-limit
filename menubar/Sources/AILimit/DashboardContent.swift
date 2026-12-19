import Foundation

struct DashboardContent {
    enum Source: Equatable {
        case provider(Provider), billing(Billing)
    }

    struct Block {
        let title: String
        let color: UInt32
        var badge: RoutingSummary.Badge? = nil
        var framed = false
        let sections: [Section]
    }

    struct Section {
        let title: String?
        let source: Source
        var badge: RoutingSummary.Badge? = nil
        let rows: [Row]
        var notice: String? = nil
        var noticeDetail: String? = nil
        var signIn: URL? = nil
    }

    struct Row {
        let title: String
        let value: String
        let color: UInt32
        var ring = false
        var percent: Double? = nil
        var detail: String? = nil
        var freshness = false
        var urgency: String? = nil

        static func riskColor(_ percent: Double?) -> UInt32 {
            guard let percent else { return 0x71717a }
            if percent <= 5 { return 0xf87171 }
            if percent <= 20 { return 0xfbbf24 }
            return 0x34d399
        }
    }

    struct Alert {
        let title: String
        let value: String
        let severity: Double
        var signIn: URL? = nil

        var critical: Bool { severity <= 5 }
    }

    let columns: [[Block]]
    let alerts: [Alert]

    init(quota: Quota?, preferences: Preferences, routing: RoutingSummary,
         apiUnavailable: Bool = false, pageFailures: Set<String> = []) {
        let labels = preferences.labels
        let builder = DashboardReadings(labels: labels, apiUnavailable: apiUnavailable)
        let mint: UInt32 = 0x34d399
        let lavender: UInt32 = 0xa5b4fc
        let blue: UInt32 = 0x93c5fd
        var alerts: [Alert] = []

        func section(_ source: Source, title: String? = nil, code: String, badge: RoutingSummary.Badge? = nil,
                     rows: (Record) -> [Row]) -> Section? {
            let reading: Record?
            let failed: Bool
            let signInURL: URL?
            switch source {
            case .provider(let provider):
                guard preferences.includes(provider) else { return nil }
                reading = quota?.providers[provider.rawValue]
                signInURL = provider.dashboard
                failed = provider == .grok && pageFailures.contains(provider.rawValue)
            case .billing(let billing):
                guard preferences.includes(billing) else { return nil }
                reading = quota?.apiCredits.providers[billing.rawValue]
                signInURL = billing.url
                failed = billing == .openai && pageFailures.contains(billing.rawValue)
            }
            guard let reading else { return nil }
            let items = rows(reading)
            for item in items {
                let severity = item.percent ?? (item.urgency == "red" ? 0 : item.urgency == "yellow" ? 20 : 100)
                if severity <= 20 {
                    alerts.append(Alert(title: "\(code) · \(item.title)", value: item.value, severity: severity))
                }
            }
            let signIn = SignIn.required(reading) ? signInURL : nil
            let error = signIn == nil ? builder.error(reading, pageFailed: failed)
                : SignIn.isAccessProblem(reading) ? labels("Access permission needed", "需要访问权限")
                : labels("Sign-in required", "需要登录")
            if let error {
                alerts.append(Alert(title: "\(code) · \(error)", value: labels("Error", "异常"),
                                    severity: -1, signIn: signIn))
            }
            let note = error ?? (builder.stale(reading) ? labels("Last known reading", "上次读数") : nil)
            let full = signIn == nil ? nil : reading.text("human_action") ?? reading.text("error")
            return Section(title: title, source: source, badge: badge, rows: items, notice: note,
                           noticeDetail: full, signIn: signIn)
        }

        func family(_ name: String, _ color: UInt32, badge: RoutingSummary.Badge?,
                    sections: [Section?]) -> Block? {
            let visible = sections.compactMap { $0 }
            guard !visible.isEmpty else { return nil }
            return Block(title: name, color: color, badge: badge, framed: true, sections: visible)
        }

        func provider(_ provider: Provider, _ title: String, _ color: UInt32, _ code: String,
                      badge: RoutingSummary.Badge? = nil, rows: (Record) -> [Row]) -> Block? {
            guard let item = section(.provider(provider), code: code, rows: rows) else { return nil }
            return Block(title: title, color: color, badge: badge, sections: [item])
        }

        func credit(_ billing: Billing, _ title: String, _ color: UInt32, _ code: String) -> Section? {
            let reading = quota?.apiCredits.providers[billing.rawValue] ?? [:]
            let cached = builder.stale(reading) || reading.flag("cache_hit")
            let suffix = cached ? labels(" · cached", " · 缓存") : ""
            return section(.billing(billing), title: title + suffix, code: code) {
                builder.credit($0, color: color, showExpiry: billing == .google)
            }
        }

        let metered = RoutingSummary.Badge(text: labels("Metered", "按量积分"), color: 0xa1a1aa)
        let google = family("Google", mint, badge: routing.dashboardBadge("google", labels), sections: [
            section(.provider(.google), title: "Antigravity", code: "AG", rows: builder.antigravity),
            section(.provider(.gemini), title: "Gemini App", code: "GM",
                    badge: routing.dashboardBadge("gemini", labels), rows: builder.gemini),
            credit(.google, labels("AI Studio · API credits", "AI Studio · API 赠金"), 0x86efac, "GG"),
            section(.provider(.googleFlow), title: "Google Flow", code: "GF", badge: metered) {
                builder.metered($0, title: labels("Flow credits", "Flow 点数"), balance: "balance_total", color: 0x86efac)
            },
        ])

        let claude = quota?.providers["claude"] ?? [:]
        let plan = preferences.includes(Provider.claude) ? claude.text("plan") : nil
        var claudeBadge = routing.dashboardBadge("claude", labels)
        if let plan, plan != "?" {
            claudeBadge = claudeBadge.map { .init(text: "\(plan)  /  \($0.text)", color: $0.color) }
                ?? .init(text: plan, color: 0xc084fc)
        }
        let claudeBlock = family("Claude", 0xc084fc, badge: claudeBadge, sections: [
            section(.provider(.claude), title: labels("Subscription & cloud quota", "订阅与云端额度"),
                    code: "CL", rows: builder.claude),
            credit(.claude, labels("API credits", "API 额度"), lavender, "CL"),
        ])
        let openAI = family("OpenAI", 0x60a5fa, badge: routing.dashboardBadge("codex", labels), sections: [
            section(.provider(.codex), title: labels("Codex usage & credits", "Codex 用量与积分"),
                    code: "CX", rows: builder.codex),
            credit(.openai, labels("API credits", "API 额度"), blue, "OA"),
        ])

        let copilot = quota?.providers["copilot"] ?? [:]
        let left = [
            google,
            provider(.deepseek, "DeepSeek", 0x38bdf8, "DS") { reading in
                let balances = reading.list("balances")
                return (balances.isEmpty ? [[:]] : balances).map {
                    builder.amount(labels("API balance", "API 余额"), $0.number("total_balance"),
                                   currency: $0.text("currency"), color: 0x38bdf8)
                }
            },
            provider(.cloudflare, "Cloudflare", 0xfb923c, "CF") {
                [builder.amount(labels("AI credits", "AI 额度"), $0.number("total_usd"), currency: "USD", color: 0xfb923c)]
            },
            provider(.copilot, copilot.text("subscription_status") == "free" ? "Copilot Free" : "Copilot",
                     0x4ade80, "CP", badge: routing.dashboardBadge("copilot", labels), rows: builder.copilot),
        ]
        let right = [
            claudeBlock,
            openAI,
            provider(.venice, "Venice", 0xfbbf24, "VN") {
                [builder.amount(labels("API balance", "API 余额"), $0.number("total_usd"), currency: "USD", color: 0xfbbf24)]
            },
            provider(.runninghub, "RunningHub", 0x818cf8, "RH", badge: metered) {
                builder.metered($0, title: labels("Points", "积分"), balance: "remain_points", color: 0x818cf8)
                + [builder.amount(labels("Wallet", "钱包"), $0.number("remain_money"),
                                  currency: $0.text("currency"), color: 0x818cf8)]
            },
            provider(.grok, "Grok", 0xd4d4d8, "GK", badge: routing.dashboardBadge("grok", labels), rows: builder.grok),
            provider(.llmAPI, Provider.llmAPI.name, 0x93c5fd, "API") {
                ReadingPresentation(labels: labels, period: preferences.period).provider(.llmAPI, $0).map {
                    Row(title: $0.label, value: $0.value, color: blue, detail: $0.detail)
                }
            },
        ]
        columns = [left.compactMap { $0 }, right.compactMap { $0 }]
        self.alerts = alerts.sorted { $0.severity < $1.severity }
    }
}

private struct DashboardReadings {
    typealias Row = DashboardContent.Row

    let labels: Labels
    let apiUnavailable: Bool

    func stale(_ reading: Record) -> Bool {
        apiUnavailable || ReadingPresentation(labels: labels, period: "7d").isStale(reading)
    }

    func error(_ reading: Record, pageFailed: Bool) -> String? {
        if pageFailed || reading.flag("page_sync_failed") { return labels("Website sync failed", "官网同步失败") }
        // Quota exhaustion already produces an alert for the affected row.
        if reading.flag("waiting_reset") { return nil }
        if let note = ReadingPresentation(labels: labels, period: "7d").note(reading), !reading.isEmpty { return note }
        if reading.flag("needs_human") { return labels("Sign-in required", "需要登录") }
        if case .bool(false) = reading["available"] { return labels("Reading unavailable", "读数不可用") }
        if reading.text("status") == "error" || reading.text("refresh_error_code") != nil
            || reading.text("status") == "unavailable" || reading.object("summary").text("quota_state") == "unavailable" {
            return labels("Reading unavailable", "读数不可用")
        }
        return nil
    }

    func antigravity(_ reading: Record) -> [Row] {
        let buckets = reading.list("buckets")
        return [("gemini", "Gemini"), ("claude", "Claude + GPT")].flatMap { group, name in
            ["weekly", "5h"].map { window in
                let bucket = buckets.first {
                    let key = $0.text("group_display_name") ?? $0.text("bucket_id") ?? ""
                    return key.lowercased().contains(group) && $0.text("window") == window
                } ?? [:]
                return gauge("\(name) · \(window == "weekly" ? "Weekly" : window)", bucket)
            }
        }
    }

    func gemini(_ reading: Record) -> [Row] {
        let buckets = reading.list("buckets")
        let weekly = buckets.first { $0.text("window") == "weekly" }
        let current = buckets.first { $0.text("window") == "current" }
            ?? buckets.first { $0.text("window") != "weekly" }
            ?? (weekly == nil ? reading.object("summary") : [:])
        return [gauge(labels("Current usage", "当前用量"), current), gauge(labels("Weekly limit", "每周限额"), weekly ?? [:])]
    }

    func claude(_ reading: Record) -> [Row] {
        var rows = [gauge("weekly", percent: reading.number("7d_left"), reset: reading.value("7d_reset"))]
        rows += reading.list("weekly_models").map { gauge("\($0.text("model") ?? "Model") weekly", $0) }
        let cloud = reading.object("cloud_session_credits")
        if let remaining = cloud.number("remaining") {
            rows.append(amount(labels("Cloud sessions", "云端会话"), remaining,
                               currency: "USD", color: 0xa5b4fc, detail: labels.date(cloud["expires_at"])))
        } else if let reason = cloud.text("locked_reason") {
            rows.append(Row(title: labels("Cloud sessions", "云端会话"), value: reason, color: 0xa1a1aa))
        }
        return rows
    }

    func codex(_ reading: Record) -> [Row] {
        let weekly = reading.object("weekly")
        let quota = weekly.isEmpty
            ? gauge("Weekly", percent: reading.number("7d_left"), reset: reading.value("7d_reset"))
            : gauge("Weekly", weekly)
        var rows = [quota]
        let credits = reading.object("credits")
        let tranche = credits.object("next_expiring_tranche")
        let expiry = tranche.isEmpty ? reading.object("next_expiring_tranche") : tranche
        if let expiring = expiringRow(labels("Expiring credits", "即将到期积分"), expiry, color: 0x93c5fd) {
            rows.append(expiring)
        }
        if credits.flag("unlimited") || credits.flag("has_credits") || credits.number("balance") != nil || !expiry.isEmpty {
            let balance = credits.flag("unlimited") ? labels("Unlimited", "不限量")
                : credits.number("balance").map { formatPoints($0) } ?? "—"
            rows.append(Row(title: labels("Total credits", "总积分"), value: balance,
                            color: balance == "—" ? 0x71717a : 0x93c5fd))
        }
        return rows
    }

    func copilot(_ reading: Record) -> [Row] {
        let buckets = reading.list("buckets")
        func bucket(_ token: String) -> Record {
            buckets.first { item in
                let name = item.text("bucket_id") ?? item.text("display_name") ?? ""
                return name.lowercased().contains(token)
            } ?? [:]
        }
        let chat = bucket("chat")
        let completions = bucket("completion")
        var rows = [gauge("Chat", chat), gauge("Completions", completions)]
        for item in buckets {
            let name = item.text("display_name") ?? item.text("bucket_id") ?? "Quota"
            let id = (item.text("bucket_id") ?? name).lowercased()
            if !id.contains("chat"), !id.contains("completion"),
               case .bool(true) = item["has_quota"], !item.flag("unlimited") {
                rows.append(gauge(name, item))
            }
        }
        return rows
    }

    func grok(_ reading: Record) -> [Row] {
        let summary = reading.object("summary")
        let data = summary.isEmpty ? reading : summary
        let title = (reading.text("window") ?? data.text("window")) == "monthly" ? "Grok / Monthly" : "Grok / Weekly"
        var rows = [gauge(title, percent: remaining(data), reset: data.value("reset_time") ?? reading.value("reset_time"))]
        if let prepaid = summary.number("prepaid_balance_usd") {
            rows.append(amount(labels("Prepaid credits", "预付额度"), prepaid, currency: "USD", color: 0xd4d4d8))
        }
        return rows
    }

    func credit(_ reading: Record, color: UInt32, showExpiry: Bool) -> [Row] {
        let currency = reading.text("currency")
        var rows: [Row] = []
        if showExpiry || ["red", "yellow"].contains(reading.object("next_expiring_tranche").text("urgency")) {
            if let expiring = expiringRow(labels("Expiring next", "即将到期"), reading.object("next_expiring_tranche"),
                                          color: color, currency: currency) {
                rows.append(expiring)
            }
        }
        if reading.flag("page_snapshot") || (reading.number("total") != nil
                                              && reading.number("promotional_balance") == nil
                                              && reading.number("purchased_balance") == nil) {
            let title = reading.flag("page_snapshot") ? labels("Website balance", "官网总余额") : labels("Balance", "余额")
            rows.append(amount(title, reading.number("total"), currency: currency, color: color,
                               detail: labels.date(reading.value("next_expiry"))))
        } else {
            rows += [
                amount(labels("Promotional", "赠送余额"), reading.number("promotional_balance"), currency: currency, color: color),
                amount(labels("Purchased", "购买余额"), reading.number("purchased_balance"), currency: currency, color: color),
            ]
        }
        let observed = labels.date(reading.value("observed_at"))
        rows.append(Row(title: labels("Last successful read", "最近成功读取"), value: observed ?? "—",
                        color: 0xa1a1aa, freshness: true))
        return rows
    }

    func metered(_ reading: Record, title: String, balance: String, color: UInt32) -> [Row] {
        let total = reading.number(balance)
        let tranche = reading.object("next_expiring_tranche")
        let expiry = expiringRow(labels("Expiring next", "即将到期"), tranche, color: color)
        let detail = labels.date(reading.value("reset_at") ?? reading.value("reset_time"))
        let row = Row(title: title, value: total.map(formatPoints) ?? "—",
                      color: total == nil ? 0x71717a : color, detail: detail)
        return [expiry, row].compactMap { $0 }
    }

    func amount(_ title: String, _ value: Double?, currency: String?, color: UInt32, detail: String? = nil) -> Row {
        Row(title: title, value: value.map { formatAmount($0, currency: currency) } ?? "—",
            color: value == nil ? 0x71717a : color, detail: detail)
    }

    private func expiringRow(_ title: String, _ tranche: Record, color: UInt32, currency: String? = nil) -> Row? {
        guard let remaining = tranche.number("remaining"), remaining > 0 else { return nil }
        let urgency = tranche.text("urgency")
        let tint: UInt32 = urgency == "red" ? 0xf87171 : urgency == "yellow" ? 0xfbbf24 : color
        return Row(title: title, value: currency.map { formatAmount(remaining, currency: $0) } ?? formatPoints(remaining),
                   color: tint, detail: labels.date(tranche["expires_at"]), urgency: urgency)
    }

    private func formatAmount(_ value: Double, currency: String?) -> String {
        if currency == "USD" { return "$" + labels.number(value, places: 2) }
        return labels.amount(value, currency)
    }

    private func formatPoints(_ value: Double) -> String {
        labels.number(value, places: value.rounded() == value ? 0 : 2)
    }

    private func remaining(_ reading: Record) -> Double? {
        reading.number("remaining_percent") ?? reading.number("used_percent").map { 100 - $0 }
    }

    private func gauge(_ title: String, _ reading: Record) -> Row {
        if reading.flag("unlimited") {
            return Row(title: title, value: labels("Unlimited", "不限"), color: 0x71717a, ring: true)
        }
        let percent = reading.flag("disabled") ? nil : remaining(reading)
        return gauge(title, percent: percent, reset: reading.value("reset_time") ?? reading.value("resets_at"))
    }

    private func gauge(_ title: String, percent: Double?, reset: JSONValue?) -> Row {
        let valid = percent.flatMap { (0...100).contains($0) ? $0 : nil }
        return Row(title: title, value: valid.map { "\(labels.number($0))%" } ?? "—",
                   color: Row.riskColor(valid), ring: true, percent: valid, detail: labels.date(reset))
    }
}
