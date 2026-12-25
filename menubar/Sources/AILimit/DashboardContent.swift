import Foundation

struct DashboardContent {
    enum Source: Equatable {
        case provider(Provider), billing(Billing)
    }

    /// Balance sections start with a summary followed by any compact reminders.
    enum Layout { case standard, balances, keys }

    struct Block {
        var layout = Layout.standard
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
        var tint: UInt32? = nil
    }

    struct Row {
        let title: String
        let value: String
        let color: UInt32
        var ring = false
        var percent: Double? = nil
        var detail: String? = nil
        var compactDetail: String? = nil
        var freshness = false
        var urgency: String? = nil
        var isExpiry = false

        var urgent: Bool { urgency == "red" || urgency == "yellow" }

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
         apiUnavailable: Bool = false, pageFailures: Set<String> = [], now: Date = .now) {
        let labels = preferences.labels
        let builder = DashboardReadings(labels: labels, apiUnavailable: apiUnavailable, now: now)
        let mint: UInt32 = 0x34d399
        let lavender: UInt32 = 0xa5b4fc
        let blue: UInt32 = 0x93c5fd
        var alerts: [Alert] = []

        let llm = preferences.includes(Provider.llmAPI) ? quota?.providers[Provider.llmAPI.rawValue] : nil
        let keys = (llm?.object("balances").list("providers") ?? []).filter { $0.flag("configured") }

        func keyWarning(_ key: Record) -> UInt32? {
            switch key.text("warning_level") {
            case "critical": 0xf87171
            case "warning": 0xfbbf24
            default: nil
            }
        }

        /// Month-to-date cost reported through an API key, shown beside that vendor's API credits.
        func spend(_ ids: Set<String>, color: UInt32) -> Row? {
            guard let llm, let key = keys.first(where: { ids.contains($0.text("provider_profile_id") ?? "") }) else { return nil }
            let cost = key.object("balance").object("breakdown")
            guard cost.text("financial_metric_type") == "cost", let amount = cost.number("display_amount") else { return nil }
            let monthly = cost.text("cycle_start")?.hasSuffix("-01") != false
            let title = monthly ? labels("Month spend", "本月消耗") : labels("Cycle spend", "周期消耗")
            let cached = builder.stale(llm) ? labels(" · cached", " · 缓存") : ""
            return builder.amount(title + cached, amount, currency: cost.text("display_currency") ?? "USD",
                                  color: color, detail: nil)
        }

        func section(_ source: Source, title: String? = nil, code: String, badge: RoutingSummary.Badge? = nil,
                     rows: (Record) -> [Row], display: (([Row], Record) -> [Row])? = nil) -> Section? {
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
                    var title = "\(code) · \(item.title)"
                    if item.percent == nil, let detail = item.detail, !detail.isEmpty {
                        title += " · \(detail)"
                    }
                    alerts.append(Alert(title: title, value: item.value, severity: severity))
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
            return Section(title: title, source: source, badge: badge, rows: display?(items, reading) ?? items,
                           notice: note, noticeDetail: full, signIn: signIn)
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

        func credit(_ billing: Billing, _ title: String, _ color: UInt32, _ code: String,
                    spend: Row? = nil) -> Section? {
            let reading = quota?.apiCredits.providers[billing.rawValue] ?? [:]
            let cached = builder.stale(reading) || reading.flag("cache_hit")
            let suffix = cached ? labels(" · cached", " · 缓存") : ""
            let result = section(.billing(billing), title: title + suffix, code: code) {
                var rows = builder.credit($0, color: color, showExpiry: billing == .google)
                if let spend { rows.insert(spend, at: rows.firstIndex(where: \.freshness) ?? rows.endIndex) }
                return rows
            }
            // Without a billing reading the spend still needs its place.
            guard result == nil, let spend, preferences.includes(billing) else { return result }
            return Section(title: title, source: .billing(billing), rows: [spend])
        }

        /// Keep expiry reminders visible while retaining all readings in the tooltip.
        func balance(_ provider: Provider, _ color: UInt32, _ code: String, warning: Record? = nil,
                     value: @escaping (Record) -> [String], rows: (Record) -> [Row]) -> Section? {
            section(.provider(provider), title: provider.name, code: code, rows: rows) { items, reading in
                let parts = value(reading)
                let urgent = items.first { $0.urgency == "red" } ?? items.first { $0.urgency == "yellow" }
                let tint = warning.flatMap(keyWarning) ?? urgent?.color
                var details = items.map { item in
                    let line = item.value.isEmpty ? item.title : "\(item.title) \(item.value)"
                    return [line, item.detail].compactMap { $0 }.joined(separator: " · ")
                }
                if tint != nil, let message = warning?.text("warning_message") { details.append(message) }
                return [Row(title: provider.name, value: parts.isEmpty ? "—" : parts.joined(separator: " · "),
                            color: parts.isEmpty ? 0x71717a : tint ?? 0xf4f4f5,
                            detail: details.joined(separator: "\n"))] + items.filter(\.isExpiry)
            }.map { item in
                var item = item
                item.tint = color
                return item
            }
        }

        let metered = RoutingSummary.Badge(text: labels("Metered", "按量积分"), color: 0xa1a1aa)
        let google = family("Google", mint, badge: routing.dashboardBadge("google", labels, liveQuota: quota), sections: [
            section(.provider(.google), title: "Antigravity", code: "AG",
                    badge: routing.secondaryBucketBadge("google", labels, liveQuota: quota), rows: builder.antigravity),
            section(.provider(.gemini), title: "Gemini App", code: "GM",
                    badge: routing.dashboardBadge("gemini", labels, liveQuota: quota), rows: builder.gemini),
            credit(.google, labels("AI Studio · API credits", "AI Studio · API 赠金"), 0x86efac, "GG"),
            section(.provider(.googleFlow), title: "Google Flow", code: "GF", badge: metered, rows: builder.googleFlow),
        ])

        let claude = quota?.providers["claude"] ?? [:]
        let plan = preferences.includes(Provider.claude) ? claude.text("plan") : nil
        var claudeBadge = routing.dashboardBadge("claude", labels, liveQuota: quota)
        if let plan, plan != "?" {
            claudeBadge = claudeBadge.map { .init(text: "\(plan)  /  \($0.text)", color: $0.color) }
                ?? .init(text: plan, color: 0xc084fc)
        }
        let claudeBlock = family("Claude", 0xc084fc, badge: claudeBadge, sections: [
            section(.provider(.claude), title: labels("Subscription & cloud quota", "订阅与云端额度"),
                    code: "CL", rows: builder.claude),
            credit(.claude, labels("API credits", "API 额度"), lavender, "CL",
                   spend: spend(["claude", "anthropic"], color: lavender)),
        ])
        let openAI = family("OpenAI", 0x60a5fa, badge: routing.dashboardBadge("codex", labels, liveQuota: quota), sections: [
            section(.provider(.codex), title: labels("Codex usage & credits", "Codex 用量与积分"),
                    code: "CX", rows: builder.codex),
            credit(.openai, labels("API credits", "API 额度"), blue, "OA", spend: spend(["openai"], color: blue)),
        ])

        func money(_ value: Double?, _ currency: String?) -> String? {
            value.map { builder.formatAmount($0, currency: currency) }
        }

        let deepSeekKey = keys.first { $0.text("provider_profile_id") == "deepseek" }
        let deepSeek = balance(.deepseek, 0x38bdf8, "DS", warning: deepSeekKey, value: { reading in
            ReadingPresentation.visibleBalances(reading.list("balances")).compactMap {
                money($0.number("total_balance"), $0.text("currency"))
            }
        }) { reading in
            ReadingPresentation.visibleBalances(reading.list("balances")).map {
                builder.amount(labels("API balance", "API 余额"), $0.number("total_balance"),
                               currency: $0.text("currency"), color: 0x38bdf8)
            }
        }
        let balances = [
            deepSeek,
            balance(.cloudflare, 0xfb923c, "CF", value: { [money($0.number("total_usd"), "USD")].compactMap { $0 } }) {
                [builder.amount(labels("AI credits", "AI 额度"), $0.number("total_usd"), currency: "USD", color: 0xfb923c)]
            },
            balance(.venice, 0xfbbf24, "VN", value: { [money($0.number("total_usd"), "USD")].compactMap { $0 } }) {
                [builder.amount(labels("API balance", "API 余额"), $0.number("total_usd"), currency: "USD", color: 0xfbbf24)]
            },
            balance(.runninghub, 0x818cf8, "RH", value: { reading in
                [reading.number("remain_points").map(builder.pointsWithUnit),
                 money(reading.number("remain_money"), reading.text("currency"))].compactMap { $0 }
            }, rows: builder.runningHub),
        ].compactMap { $0 }
        let payAsYouGo = balances.isEmpty ? nil
            : Block(layout: .balances, title: labels("Pay-as-you-go", "按量余额"), color: 0x2dd4bf,
                    framed: true, sections: balances)

        // A DeepSeek warning is already carried by the tint of its own balance line.
        let apiKeys = section(.provider(.llmAPI), code: "API") { _ in
            guard !keys.isEmpty else { return [] }
            let online = keys.filter { !["error", "missing_credentials"].contains($0.object("balance").text("status") ?? "") }
            let flagged = keys.filter { keyWarning($0) != nil }
            let count = online.count == keys.count ? "\(keys.count)" : "\(online.count)/\(keys.count)"
            var summary = labels("\(count) online", "\(count) 家在线")
            if !flagged.isEmpty {
                let noun = flagged.count == 1 ? "alert" : "alerts"
                summary += labels(" · \(flagged.count) \(noun)", " · \(flagged.count) 项告警")
            }
            let messages = flagged.compactMap { key in
                key.text("warning_message").map { "\(key.text("display_name") ?? "API") · \($0)" }
            }
            let total = Row(title: "API Keys", value: summary, color: flagged.isEmpty ? 0x34d399 : 0xfbbf24,
                            detail: messages.isEmpty ? nil : messages.joined(separator: "\n"))
            let unique = flagged.filter { deepSeek == nil || $0.text("provider_profile_id") != "deepseek" }
            return [total] + unique.map { key in
                let reading = key.object("balance")
                return Row(title: key.text("display_name") ?? "API",
                           value: money(reading.number("amount"), reading.text("currency")) ?? labels("Error", "异常"),
                           color: keyWarning(key) ?? 0xfbbf24, detail: key.text("warning_message"))
            }
        }

        let copilot = quota?.providers["copilot"] ?? [:]
        let left = [google, payAsYouGo]
        let right = [
            claudeBlock,
            openAI,
            provider(.copilot, copilot.text("subscription_status") == "free" ? "Copilot Free" : "Copilot",
                     0x4ade80, "CP", badge: routing.dashboardBadge("copilot", labels, liveQuota: quota),
                     rows: builder.copilot),
            provider(.grok, "Grok", 0xd4d4d8, "GK", badge: routing.dashboardBadge("grok", labels, liveQuota: quota),
                     rows: builder.grok),
            apiKeys.map { Block(layout: .keys, title: Provider.llmAPI.name, color: blue, framed: true, sections: [$0]) },
        ]
        columns = [left.compactMap { $0 }, right.compactMap { $0 }]
        self.alerts = alerts.sorted { $0.severity < $1.severity }
    }
}

private struct DashboardReadings {
    typealias Row = DashboardContent.Row

    let labels: Labels
    let apiUnavailable: Bool
    let now: Date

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
        if let expiring = expiringRow(labels("Expiring credits", "即将到期积分"), expiry,
                                      color: 0x93c5fd, dayOnly: true) {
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

    private static let promoWarningBuffer = 5.0
    private static let promoYellowHours = 14.0 * 24.0
    private static let promoRedHours = 7.0 * 24.0

    func credit(_ reading: Record, color: UInt32, showExpiry: Bool) -> [Row] {
        let currency = reading.text("currency")
        let tranche = reading.object("next_expiring_tranche")
        let backendUrgency = ["red", "yellow"].contains(tranche.text("urgency")) ? tranche.text("urgency") : nil
        let promo = reading.number("promotional_balance")
        let purchased = reading.number("purchased_balance")
        let activePromo = ReadingPresentation.activeGrants(reading.list("grants"), now: now)
        let activePurchased = ReadingPresentation.activeGrants(reading.list("purchased_grants"), now: now)
        let coveringPromo = ReadingPresentation.singleCoveringGrant(activePromo, balance: promo)
        let coveringPurchased = ReadingPresentation.singleCoveringGrant(activePurchased, balance: purchased)
        let promoPartial = !activePromo.isEmpty && coveringPromo == nil
        let purchasedPartial = !activePurchased.isEmpty && coveringPurchased == nil

        let promoFallback: JSONValue? = {
            guard activePromo.isEmpty, let promo, promo > 0 else { return nil }
            let hasPurchased = (purchased ?? 0) > 0
            if hasPurchased || !activePurchased.isEmpty { return nil }
            if let remaining = tranche.number("remaining"), remaining + 0.01 < promo { return nil }
            return tranche.value("expires_at") ?? reading.value("next_expiry")
        }()
        let promoExpiryValue = promoPartial ? nil : (coveringPromo?.value("expires_at") ?? promoFallback)
        let promoDay = labels.day(promoExpiryValue)
        let purchasedDate = purchasedPartial ? nil : labels.day(coveringPurchased?.value("expires_at"))

        // Earliest spendable promotional tranche (pooling grants within 1s, matching Go NextTranche).
        let earliestPromo: (remaining: Double, expiresAt: JSONValue)? = {
            if let first = activePromo.first, let exp = first.value("expires_at") {
                let firstDate = exp.date
                let pooled = activePromo.reduce(0.0) { total, item in
                    if let f = firstDate, let d = item.value("expires_at")?.date {
                        return abs(d.timeIntervalSince(f)) < 1 ? total + (item.number("remaining") ?? 0) : total
                    }
                    return item.value("expires_at")?.string == exp.string ? total + (item.number("remaining") ?? 0) : total
                }
                return (pooled, exp)
            }
            if let fallback = promoFallback, let promo, promo > 0 {
                return (promo, fallback)
            }
            return nil
        }()
        let promoTrancheUrgency = earliestPromo.flatMap { promoUrgency(remaining: $0.remaining, expiresAt: $0.expiresAt) }

        let isTotalOnly = reading.flag("page_snapshot")
            || (reading.number("total") != nil && promo == nil && purchased == nil)
        let trancheRemaining = tranche.number("remaining") ?? 0
        let hasUnshownTranche = trancheRemaining > 0
            && tranche.value("expires_at") != nil
            && promoDay == nil && purchasedDate == nil && !isTotalOnly
        let shouldShowExpiring = showExpiry || backendUrgency != nil || promoPartial || purchasedPartial || hasUnshownTranche

        let trancheMatchesPromo: Bool = {
            guard promoTrancheUrgency != nil,
                  let tDate = tranche.value("expires_at")?.date,
                  let pDate = earliestPromo?.expiresAt.date else { return false }
            return abs(tDate.timeIntervalSince(pDate)) < 1
        }()

        var rows: [Row] = []
        var emittedExpiring = false
        if shouldShowExpiring {
            let rowUrgency = trancheMatchesPromo
                ? strongerUrgency(backendUrgency, promoTrancheUrgency)
                : backendUrgency
            if let expiring = expiringRow(labels("Expiring next", "即将到期"), tranche,
                                          color: color, currency: currency, dayOnly: true,
                                          urgencyOverride: rowUrgency, includeCountdown: trancheMatchesPromo && promoTrancheUrgency != nil) {
                rows.append(expiring)
                emittedExpiring = true
            }
        }
        if isTotalOnly {
            let title = reading.flag("page_snapshot") ? labels("Website balance", "官网总余额") : labels("Balance", "余额")
            let totalExpiry = labels.day(reading.value("next_expiry") ?? tranche.value("expires_at"))
            rows.append(amount(title, reading.number("total"), currency: currency, color: color,
                               detail: totalExpiry))
        } else {
            let inlinePromoUrgency = (emittedExpiring && trancheMatchesPromo) ? nil : promoTrancheUrgency
            let inlinePromoExpiry = inlinePromoUrgency != nil ? (promoExpiryValue ?? earliestPromo?.expiresAt) : promoExpiryValue
            let inlinePromoDay = labels.day(inlinePromoExpiry)
            let inlinePromoDetail: String? = {
                guard let inlinePromoDay else { return nil }
                if inlinePromoUrgency != nil, let tag = remainingTag(inlinePromoExpiry) {
                    return "\(inlinePromoDay) (\(tag))"
                }
                return inlinePromoDay
            }()
            let inlinePromoCompact = (inlinePromoUrgency != nil && inlinePromoDetail != inlinePromoDay) ? inlinePromoDay : nil
            var promoRow = amount(labels("Promotional", "赠送余额"), promo, currency: currency,
                                  color: expiryColor(inlinePromoUrgency, normal: color), detail: inlinePromoDetail)
            promoRow.compactDetail = inlinePromoCompact
            promoRow.urgency = inlinePromoUrgency
            promoRow.isExpiry = inlinePromoUrgency != nil
            rows += [
                promoRow,
                amount(labels("Purchased", "购买余额"), purchased, currency: currency, color: color, detail: purchasedDate),
            ]
        }
        let observed = labels.date(reading.value("observed_at"))
        rows.append(Row(title: labels("Last successful read", "最近成功读取"), value: observed ?? "—",
                        color: 0xa1a1aa, freshness: true))
        return rows
    }

    private func promoUrgency(remaining: Double, expiresAt: JSONValue) -> String? {
        guard remaining > Self.promoWarningBuffer, let date = expiresAt.date else { return nil }
        let hours = date.timeIntervalSince(now) / 3600
        guard hours > 0 else { return nil }
        if hours <= Self.promoRedHours { return "red" }
        if hours <= Self.promoYellowHours { return "yellow" }
        return nil
    }

    private func strongerUrgency(_ lhs: String?, _ rhs: String?) -> String? {
        if lhs == "red" || rhs == "red" { return "red" }
        if lhs == "yellow" || rhs == "yellow" { return "yellow" }
        return nil
    }

    private func remainingTag(_ expiresAt: JSONValue?) -> String? {
        guard let date = expiresAt?.date else { return nil }
        let hours = date.timeIntervalSince(now) / 3600
        guard hours > 0 else { return nil }
        if hours < 24 {
            let h = max(1, Int(ceil(hours)))
            return labels("\(h)h", "\(h)小时")
        }
        let d = Int(ceil(hours / 24))
        return labels("\(d)d", "\(d)天")
    }

    func googleFlow(_ reading: Record) -> [Row] {
        let expiry = expiringRow(labels("Expiring next", "即将到期"), reading.object("next_expiring_tranche"), color: 0x86efac)
        let credits = meteredBalance(reading, title: labels("Flow credits", "Flow 点数"), balance: "balance_total", color: 0x86efac)
        return [expiry, credits].compactMap { $0 }
    }

    func runningHub(_ reading: Record) -> [Row] {
        let points = meteredBalance(reading, title: labels("Points", "积分"), balance: "remain_points", color: 0x818cf8)
        let wallet = amount(labels("Wallet", "钱包"), reading.number("remain_money"),
                            currency: reading.text("currency"), color: 0x818cf8)
        return [pointsExpiry(reading), points, wallet].compactMap { $0 }
    }

    func pointsWithUnit(_ value: Double) -> String {
        "\(labels.number(value)) \(labels("pts", "积分"))"
    }

    private func pointsExpiry(_ reading: Record) -> Row? {
        let tranche = reading.object("next_expiring_tranche")
        let remaining = tranche.number("remaining") ?? 0
        let trancheDate = labels.date(tranche["expires_at"])
        let fallback = labels.date(reading["points_next_expiry"])
        let date = remaining > 0 ? trancheDate ?? fallback : fallback ?? trancheDate
        guard remaining > 0 || date != nil else {
            if reading.text("points_expiry_source") == "stale_mismatch" {
                return Row(title: labels("Points expiry", "积分到期"),
                           value: labels("Open site to sync", "打开官网同步"),
                           color: 0xfbbf24, detail: nil, urgency: nil, isExpiry: true)
            }
            return nil
        }
        let points = remaining > 0 ? remaining : reading.number("points_expiring_next") ?? 0
        let urgency = tranche.text("urgency")
        return Row(title: remaining > 0 ? labels("Expiring next", "即将到期") : labels("Points expire", "积分到期"),
                   value: points > 0 ? pointsWithUnit(points) : "", color: expiryColor(urgency, normal: 0xa5b4fc),
                   detail: date, urgency: urgency, isExpiry: true)
    }

    private func meteredBalance(_ reading: Record, title: String, balance: String, color: UInt32) -> Row {
        let total = reading.number(balance)
        let reset = reading.value("reset_at") ?? reading.value("reset_time")
        return Row(title: title, value: total.map(formatPoints) ?? "—",
                   color: total == nil ? 0x71717a : color,
                   detail: labels.date(reset), compactDetail: labels.compactDate(reset))
    }

    func amount(_ title: String, _ value: Double?, currency: String?, color: UInt32, detail: String? = nil) -> Row {
        Row(title: title, value: value.map { formatAmount($0, currency: currency) } ?? "—",
            color: value == nil ? 0x71717a : color, detail: detail)
    }

    private func expiringRow(_ title: String, _ tranche: Record, color: UInt32,
                             currency: String? = nil, dayOnly: Bool = false,
                             urgencyOverride: String? = nil, includeCountdown: Bool = false) -> Row? {
        guard let remaining = tranche.number("remaining"), remaining > 0 else { return nil }
        let urgency = urgencyOverride ?? tranche.text("urgency")
        let baseDetail = dayOnly ? labels.day(tranche["expires_at"]) : labels.date(tranche["expires_at"])
        let detail: String? = {
            guard let baseDetail else { return nil }
            if includeCountdown, let tag = remainingTag(tranche["expires_at"]) {
                return "\(baseDetail) (\(tag))"
            }
            return baseDetail
        }()
        let compact: String? = {
            if includeCountdown, detail != baseDetail { return baseDetail }
            return dayOnly ? nil : labels.compactDate(tranche["expires_at"])
        }()
        return Row(title: title, value: currency.map { formatAmount(remaining, currency: $0) } ?? formatPoints(remaining),
                   color: expiryColor(urgency, normal: color), detail: detail, compactDetail: compact,
                   urgency: urgency, isExpiry: true)
    }

    private func expiryColor(_ urgency: String?, normal: UInt32) -> UInt32 {
        urgency == "red" ? 0xf87171 : urgency == "yellow" ? 0xfbbf24 : normal
    }

    func formatAmount(_ value: Double, currency: String?) -> String {
        if currency == "USD" { return "$" + labels.number(value, places: 2) }
        return labels.amount(value, currency)
    }

    func formatPoints(_ value: Double) -> String {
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
                   color: Row.riskColor(valid), ring: true, percent: valid,
                   detail: labels.date(reset), compactDetail: labels.compactDate(reset))
    }
}
