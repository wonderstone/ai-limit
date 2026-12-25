import Foundation

struct QuotaLine: Equatable {
    let label: String
    let value: String
    var percent: Double?
    var detail: String?
    var reset: Date?
}

struct Labels {
    let language: String
    func callAsFunction(_ english: String, _ chinese: String) -> String {
        language == "zh" ? chinese : english
    }

    func number(_ number: Double, places: Int = 0) -> String {
        number.formatted(.number.precision(.fractionLength(places)).locale(locale))
    }

    func amount(_ number: Double, _ currency: String?) -> String {
        guard let currency, currency.count == 3 else { return self.number(number, places: 2) }
        return number.formatted(.currency(code: currency).locale(locale))
    }

    func date(_ value: JSONValue?) -> String? {
        value?.date?.formatted(
            .dateTime.month(.abbreviated).day().hour().minute().locale(locale)
        ) ?? value?.string
    }

    /// `yyyy-MM-dd` in the current time zone; non-date strings pass through unchanged.
    func day(_ value: JSONValue?) -> String? {
        guard let date = value?.date else { return value?.string }
        let parts = Self.components(date)
        return "\(Self.pad(parts.year, 4))-\(Self.pad(parts.month, 2))-\(Self.pad(parts.day, 2))"
    }

    /// `MM/dd HH:mm` (24-hour) in the current time zone.
    func compactDate(_ value: JSONValue?) -> String? {
        guard let date = value?.date else { return nil }
        let parts = Self.components(date)
        return "\(Self.pad(parts.month, 2))/\(Self.pad(parts.day, 2)) \(Self.pad(parts.hour, 2)):\(Self.pad(parts.minute, 2))"
    }

    /// Immutable Sendable calendar shared across threads; no per-row `DateFormatter`.
    private static let gregorian = Calendar(identifier: .gregorian)

    private static func components(_ date: Date) -> DateComponents {
        // Time zone is read per call so a system time-zone change is honoured like before.
        gregorian.dateComponents(in: .current, from: date)
    }

    private static func pad(_ value: Int?, _ width: Int) -> String {
        let digits = String(value ?? 0)
        return digits.count >= width ? digits : String(repeating: "0", count: width - digits.count) + digits
    }

    private var locale: Locale {
        language == "zh" ? Locale(identifier: "zh_CN") : Locale(identifier: "en_US")
    }
}

struct ReadingPresentation {
    let labels: Labels
    let period: String
    var now: Date = .now

    /// Drops empty secondary currencies; an account with no funds keeps its first line.
    static func visibleBalances(_ balances: [Record]) -> [Record] {
        let funded = balances.filter { ($0.number("total_balance") ?? 0) != 0 }
        return funded.isEmpty ? Array(balances.prefix(1)) : funded
    }

    /// Active non-expired, spendable credit grants with positive remaining balance, earliest expiry first.
    static func activeGrants(_ grants: [Record], now: Date = .now) -> [Record] {
        grants.filter { item in
            !item.flag("expired")
                && item["spendable"]?.boolean != false
                && (item.number("remaining") ?? 0) > 0
                && (item.value("expires_at")?.date.map { $0 > now } ?? true)
        }.sorted { lhs, rhs in
            switch (lhs.value("expires_at")?.date, rhs.value("expires_at")?.date) {
            case let (l?, r?): l < r
            case (_?, nil): true
            default: false
            }
        }
    }

    /// Returns the single active grant when it covers the whole bucket balance without partial truncation.
    static func singleCoveringGrant(_ active: [Record], balance: Double?) -> Record? {
        guard active.count == 1 else { return nil }
        if let balance, (active[0].number("remaining") ?? 0) + 0.01 < balance { return nil }
        return active[0]
    }

    /// Valid parsed expiry value for a RunningHub reading (`tranche.expires_at` preferred when `remaining > 0`).
    static func runningHubValidExpiry(_ reading: Record) -> JSONValue? {
        let tranche = reading.object("next_expiring_tranche")
        let remaining = tranche.number("remaining") ?? 0
        let trancheExpiry = tranche.value("expires_at").flatMap { $0.date != nil ? $0 : nil }
        let fallbackExpiry = reading.value("points_next_expiry").flatMap { $0.date != nil ? $0 : nil }
        return remaining > 0 ? trancheExpiry ?? fallbackExpiry : fallbackExpiry ?? trancheExpiry
    }

    /// True when RunningHub reports `stale_mismatch` without any valid expiry date or dated active batch.
    static func runningHubNeedsExpirySync(_ reading: Record, now: Date = .now) -> Bool {
        guard reading.text("points_expiry_source") == "stale_mismatch" else { return false }
        guard runningHubValidExpiry(reading) == nil else { return false }
        let datedBatches = activeGrants(reading.list("point_batches"), now: now).filter {
            $0.value("expires_at")?.date != nil
        }
        return datedBatches.isEmpty
    }

    func isStale(_ reading: Record) -> Bool {
        let status = reading.text("status") ?? reading.object("cache").text("status")
        return status?.contains("stale") == true || reading.flag("cache_stale")
    }

    func note(_ reading: Record) -> String? {
        if reading.isEmpty { return labels("Waiting for a reading", "等待读数") }
        if reading.flag("needs_human"), let action = reading.text("human_action") { return action }
        if reading.flag("waiting_reset") { return labels("Waiting for quota to reset", "等待额度重置") }
        if let error = reading.text("error") ?? reading.text("unavailable_reason") {
            return error
        }
        if let code = reading.text("error_code") {
            switch code {
            case "binding_required": return labels("Account binding required", "需要绑定账号")
            case "platform_session_permission_required":
                return labels("Platform session permission required", "需要授权使用平台登录态")
            case "balance_unreported": return labels("Balance unavailable", "余额未公布")
            default: return code.replacingOccurrences(of: "_", with: " ")
            }
        }
        return nil
    }

    func provider(_ provider: Provider, _ reading: Record) -> [QuotaLine] {
        let percentName = labels("Remaining", "剩余")
        let totalName = labels("Balance", "余额")
        let subscription = reading.object("summary")
        let initial = percentage(
            provider == .grok ? labels("Weekly limit", "每周额度") : percentName,
            reading: subscription.isEmpty ? reading : subscription
        )
        var rows: [QuotaLine?] = []
        switch provider {
        case .claude, .codex:
            for key in [period, period == "5h" ? "7d" : "5h"] {
                rows.append(percentage(
                    key == "5h" ? labels("5 hours", "5 小时") : labels("7 days", "7 天"),
                    remaining: reading.number("\(key)_left"), reset: reading["\(key)_reset"]
                ))
            }
            if provider == .claude {
                rows += reading.list("weekly_models").map { item in
                    percentage(item.text("model") ?? percentName, reading: item)
                }
                let cloud = reading.object("cloud_session_credits")
                rows.append(amount(labels("Cloud sessions", "云端会话"),
                                   cloud.number("remaining"), "USD", date: cloud["expires_at"]))
                if let reason = cloud.text("locked_reason") {
                    rows.append(QuotaLine(label: labels("Cloud sessions", "云端会话"), value: reason))
                }
            } else {
                rows += buckets(reading)
                let credits = reading.object("credits")
                let title = labels("Codex credits", "Codex 积分")
                if credits.flag("unlimited") {
                    rows.append(QuotaLine(label: title, value: labels("Unlimited", "不限")))
                } else if credits.flag("has_credits") || credits.number("balance") != nil {
                    rows.append(count(title, credits.number("balance")))
                }
                let batches = Self.activeGrants(credits.list("batches"), now: now)
                if batches.count > 1 {
                    rows += cappedBatches(batches) { batch in
                        guard let rem = batch.number("remaining") else { return nil }
                        let kind = batch.text("grant_type") == "promotional_credit"
                            ? labels("Promo batch", "赠金批次")
                            : batch.text("grant_type") == "auto_recharge_credit"
                            ? labels("Purchased batch", "购金批次")
                            : labels("Credit batch", "积分批次")
                        return QuotaLine(label: kind, value: labels.number(rem, places: rem.rounded() == rem ? 0 : 2),
                                         detail: labels.day(batch["expires_at"]))
                    }
                }
                let reset = reading.object("rate_limit_reset_credits")
                rows.append(count(labels("Rate-limit reset credits", "额度重置积分"), reset.number("available_count")))
            }
        case .google, .gemini, .copilot, .grok:
            rows.append(initial)
            rows += buckets(reading)
            if provider == .copilot {
                rows.append(count(labels("Requests left", "剩余请求"), reading.number("remaining"),
                                  detail: reading.number("entitlement").map { labels("of \(labels.number($0))", "总计 \(labels.number($0))") }))
                if reading.flag("overage_permitted") {
                    rows.append(count(labels("Overage requests", "超额请求"), reading.number("overage_count")))
                }
            }
            if provider == .grok {
                rows += reading.list("products").map {
                    percentage($0.text("display_name") ?? $0.text("product") ?? percentName, reading: $0)
                }
                rows.append(amount(labels("Prepaid credits", "预付额度"), subscription.number("prepaid_balance_usd"), "USD"))
            }
        case .googleFlow:
            rows += [
                count(labels("Credits", "积分"), reading.number("balance_total"),
                      reset: reading.value("reset_at") ?? reading.value("reset_time")),
                count(labels("Subscription credits", "订阅积分"), reading.number("subscription_credits")),
                count(labels("Top-up credits", "充值积分"), reading.number("top_up_credits")),
                count(labels("Daily remaining", "每日剩余"), reading.number("daily_remaining")),
                count(labels("Monthly allowance", "月度额度"), reading.number("monthly_allowance")),
            ]
        case .deepseek:
            rows += Self.visibleBalances(reading.list("balances")).flatMap { balance in
                [
                    amount(totalName, balance.number("total_balance"), balance.text("currency")),
                    amount(labels("Top-up", "充值"), balance.number("topped_up_balance"), balance.text("currency")),
                    amount(labels("Grants", "赠金"), balance.number("granted_balance"), balance.text("currency")),
                ]
            }
        case .venice:
            rows += [
                amount(totalName, reading.number("total_usd"), "USD"),
                amount(labels("Purchased", "已购"), reading.number("usd"), "USD"),
                amount(labels("Bundled credits", "内含额度"), reading.number("bundled_credits"), "USD"),
                amount(labels("Earned credits", "已获额度"), reading.number("earned_credits"), "USD"),
                count("DIEM", reading.number("diem")),
                percentage("DIEM", remaining: reading.number("diem_remaining_percent")),
            ]
        case .runninghub:
            rows += [
                count(labels("Points", "积分"), reading.number("remain_points")),
                amount(totalName, reading.number("remain_money"), reading.text("currency")),
                count(labels("Active tasks", "运行任务"), reading.number("current_task_counts")),
            ]
            let batches = Self.activeGrants(reading.list("point_batches"), now: now)
            if Self.runningHubNeedsExpirySync(reading, now: now) {
                rows.append(QuotaLine(label: labels("Points expiry", "积分到期"),
                                      value: labels("Open site to sync", "打开官网同步")))
            } else if batches.count > 1 {
                rows += cappedBatches(batches) { batch in
                    guard let rem = batch.number("remaining") else { return nil }
                    return QuotaLine(label: batch.text("source") ?? labels("Points batch", "积分批次"),
                                     value: labels.number(rem, places: rem.rounded() == rem ? 0 : 2),
                                     detail: labels.day(batch["expires_at"]))
                }
            }
        case .cloudflare:
            rows.append(amount(totalName, reading.number("total_usd"), "USD"))
            rows += reading.list("accounts").map { account in
                amount(account.text("account_name") ?? totalName, account.number("total_usd") ?? account.number("balance_usd"), "USD")
            }
        case .llmAPI:
            let balances = reading.object("balances")
            rows += balances.list("providers").compactMap { item in
                guard item.flag("configured"), let name = item.text("display_name") else { return nil }
                let balance = item.object("balance")
                let warned = ["warning", "critical"].contains(item.text("warning_level") ?? "")
                let warning = warned ? item.text("warning_message") : nil
                let cost = balance.object("breakdown")
                if cost.text("financial_metric_type") == "cost", let total = cost.number("display_amount") {
                    let value = labels.amount(total, cost.text("display_currency") ?? "USD")
                    return QuotaLine(label: name, value: labels("Spend \(value)", "消耗 \(value)"), detail: warning)
                }
                var line = amount(name, balance.number("amount"), balance.text("currency"))
                    ?? QuotaLine(label: name, value: balance.text("message") ?? labels("Unavailable", "不可用"))
                line.detail = warning
                return line
            }
        }
        if provider != .runninghub || !Self.runningHubNeedsExpirySync(reading, now: now) {
            let topTranche = reading.object("next_expiring_tranche")
            let effectiveTranche = topTranche.isEmpty ? reading.object("credits").object("next_expiring_tranche") : topTranche
            rows.append(tranche(effectiveTranche, currency: nil, dayOnly: provider == .codex))
        }
        return rows.compactMap { $0 }
    }

    func credit(_ reading: Record) -> [QuotaLine] {
        let currency = reading.text("currency")
        let promoBalance = reading.number("promotional_balance")
        let purchasedBalance = reading.number("purchased_balance")
        let activePromo = Self.activeGrants(reading.list("grants"), now: now)
        let activePurchased = Self.activeGrants(reading.list("purchased_grants"), now: now)
        let promoExpiry = Self.singleCoveringGrant(activePromo, balance: promoBalance)?.value("expires_at")
        let purchasedExpiry = Self.singleCoveringGrant(activePurchased, balance: purchasedBalance)?.value("expires_at")
        var rows: [QuotaLine?] = [
            amount(labels("Balance", "余额"), reading.number("total"), currency),
            amount(labels("Promotional", "赠金"), promoBalance, currency, date: promoExpiry, dayOnly: true),
            amount(labels("Purchased", "已购"), purchasedBalance, currency, date: purchasedExpiry, dayOnly: true),
            tranche(reading.object("next_expiring_tranche"), currency: currency, dayOnly: true),
        ]
        if activePromo.count > 1 {
            rows += cappedBatches(activePromo) { grant in
                amount(grant.text("name") ?? labels("Grant batch", "赠金批次"),
                       grant.number("remaining"), currency, date: grant["expires_at"], dayOnly: true)
            }
        }
        if activePurchased.count > 1 {
            rows += cappedBatches(activePurchased) { grant in
                amount(grant.text("name") ?? labels("Purchased batch", "购金批次"),
                       grant.number("remaining"), currency, date: grant["expires_at"], dayOnly: true)
            }
        }
        if let date = labels.day(reading["next_expiry"]) {
            rows.append(QuotaLine(label: labels("Next expiry", "下次到期"), value: date))
        }
        if let date = labels.day(reading["next_grant_at"]) {
            rows.append(QuotaLine(label: labels("Next grant", "下次发放"), value: date))
        }
        if let org = reading.object("organization_identity").text("name") {
            rows.append(QuotaLine(label: labels("Organization", "组织"), value: org))
        }
        return rows.compactMap { $0 }
    }

    private func cappedBatches(_ items: [Record], limit: Int = 8,
                               render: (Record) -> QuotaLine?) -> [QuotaLine?] {
        let rendered = items.compactMap(render)
        guard rendered.count > limit else { return rendered }
        let extra = rendered.count - limit
        return Array(rendered.prefix(limit)) + [
            QuotaLine(label: labels("More batches", "更多批次"),
                      value: labels("+\(extra) more", "另有 \(extra) 批")),
        ]
    }

    private func buckets(_ reading: Record) -> [QuotaLine?] {
        reading.list("buckets").map { bucket in
            let names = [bucket.text("group_display_name"), bucket.text("display_name")
                ?? bucket.text("label") ?? bucket.text("name") ?? bucket.text("window")]
            let label = names.compactMap { $0 }.joined(separator: " · ")
            return percentage(label.isEmpty ? labels("Quota", "额度") : label, reading: bucket)
        }
    }

    private func tranche(_ reading: Record, currency: String?, dayOnly: Bool = false) -> QuotaLine? {
        guard let value = reading.number("remaining") else { return nil }
        let validExpiry = reading.value("expires_at").flatMap { $0.date != nil ? $0 : nil }
        let formattedDate = dayOnly ? labels.day(validExpiry) : labels.date(validExpiry)
        return QuotaLine(label: labels("Expiring next", "即将到期"),
                         value: currency == nil ? labels.number(value, places: 2) : labels.amount(value, currency),
                         detail: formattedDate)
    }

    private func count(_ label: String, _ value: Double?, detail: String? = nil, reset: JSONValue? = nil) -> QuotaLine? {
        value.map { QuotaLine(label: label, value: labels.number($0), detail: renewal(reset) ?? detail, reset: reset?.date) }
    }

    private func amount(_ label: String, _ value: Double?, _ currency: String?, date: JSONValue? = nil,
                        dayOnly: Bool = false) -> QuotaLine? {
        let formattedDate = dayOnly ? labels.day(date) : labels.date(date)
        return value.map { QuotaLine(label: label, value: labels.amount($0, currency), detail: formattedDate) }
    }

    private func percentage(_ label: String, reading: Record) -> QuotaLine? {
        if reading.flag("unlimited") {
            return QuotaLine(label: label, value: labels("Unlimited", "不限"))
        }
        return percentage(label,
                          remaining: reading.number("remaining_percent") ?? reading.number("used_percent").map { 100 - $0 },
                          reset: reading.value("reset_time") ?? reading.value("resets_at"),
                          resetText: reading.text("reset_text"))
    }

    private func percentage(_ label: String, remaining: Double?, reset: JSONValue? = nil,
                            resetText: String? = nil) -> QuotaLine? {
        guard let remaining, (0...100).contains(remaining) else { return nil }
        return QuotaLine(label: label, value: "\(labels.number(remaining))%",
                         percent: remaining, detail: renewal(reset) ?? resetText, reset: reset?.date)
    }

    private func renewal(_ reset: JSONValue?) -> String? {
        labels.date(reset).map { labels("Resets \($0)", "\($0) 重置") }
    }
}
