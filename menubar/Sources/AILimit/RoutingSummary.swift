import Darwin
import Foundation

struct RoutingSummary {
    struct Badge {
        let text: String
        let color: UInt32
    }

    struct ByokSummary: Equatable {
        let text: String
        let compact: String?
        let badge: String
        let tooltip: String
    }

    private var resources: Record = [:]
    private var providers: [String: Record] = [:]

    static func load(home: URL = FileManager.default.homeDirectoryForCurrentUser,
                     now: Date = .now) -> Self {
        let dir = home.appending(path: ".global-jade/ops-console")
        let file = dir.appending(path: "state.json")
        guard (try? dir.resourceValues(forKeys: [.isSymbolicLinkKey]).isSymbolicLink) == false else { return Self() }
        let descriptor = open(file.path, O_RDONLY | O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC)
        guard descriptor >= 0 else { return Self() }
        let handle = FileHandle(fileDescriptor: descriptor, closeOnDealloc: true)
        defer { try? handle.close() }
        var details = stat()
        let maximum = 512 * 1024
        guard fstat(descriptor, &details) == 0, details.st_mode & S_IFMT == S_IFREG,
              details.st_size <= maximum,
              let data = try? handle.read(upToCount: maximum + 1), data.count <= maximum,
              let state = try? JSONDecoder().decode(Record.self, from: data) else { return Self() }
        let stamp = state.number("generated_ts") ?? state["generated_at"]?.date?.timeIntervalSince1970
        let ttl = min(7200, max(60, state.number("stale_after_sec") ?? 900))
        guard let stamp, (-60...ttl).contains(now.timeIntervalSince1970 - stamp) else { return Self() }
        var result = Self()
        result.resources = state.object("resources")
        for item in result.resources.list("providers").prefix(64) {
            if let name = item.text("provider")?.lowercased() { result.providers[name] = item }
        }
        return result
    }

    private var primary: String? {
        if case .bool(false) = resources["primary_dev_available"] { return nil }
        return resources.text("primary_dev")?.lowercased()
    }

    private var delegates: [String] {
        resources["delegate_ranking"]?.array.prefix(16).compactMap { $0.string?.lowercased() } ?? []
    }

    private func mode(_ name: String) -> String? {
        resources.object("self_budget").object(name).text("mode")
    }

    private var isAuto: Bool { resources.text("primary_dev_mode")?.lowercased() == "auto" }

    private var eligibleDelegates: [String] {
        delegates.filter { $0 != primary && mode($0) != "dispatch_only" }
    }

    var byokCreditPools: [String] {
        (resources["byok_credit_pools"]?.array.prefix(8) ?? [])
            .compactMap { $0.string?.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
    }

    func byokSummary(_ text: Labels) -> ByokSummary? {
        let pools = byokCreditPools
        guard let first = pools.first else { return nil }
        let prefix = text("BYOK", "BYOK赠金")
        let extra = pools.count > 1 ? " +\(pools.count - 1)" : ""
        let short = "\(prefix) \(first)\(extra)"
        let compact = Self.compactByokLabel(first, prefix: prefix, extraCount: pools.count - 1)
        let badge = "\(prefix) ×\(pools.count)"
        let full = text("BYOK credits: ", "BYOK 赠金：") + pools.joined(separator: ", ")
        return ByokSummary(text: short, compact: compact, badge: badge, tooltip: full)
    }

    private static func compactByokLabel(_ first: String, prefix: String, extraCount: Int) -> String? {
        guard let open = first.firstIndex(of: "("),
              let close = first.lastIndex(of: ")"), open < close else { return nil }
        let providerRaw = String(first[..<open])
        let provider = providerRaw.hasSuffix("-api") ? String(providerRaw.dropLast(4)) : providerRaw
        let inside = first[first.index(after: open)..<close]
        guard let slash = inside.lastIndex(of: "/") else { return nil }
        let expiry = inside[inside.index(after: slash)...]
        guard !provider.isEmpty, !expiry.isEmpty else { return nil }
        let extra = extraCount > 0 ? "+\(extraCount)" : ""
        return "\(prefix) \(provider)(\(expiry))\(extra)"
    }

    func baseSummary(_ text: Labels, liveQuota: Quota? = nil) -> String? {
        let parts = baseSummaryParts(text, liveQuota: liveQuota)
        return parts.isEmpty ? nil : "⚡ " + parts.joined(separator: " · ")
    }

    func summary(_ text: Labels, liveQuota: Quota? = nil) -> String? {
        var parts = baseSummaryParts(text, liveQuota: liveQuota)
        if let byok = byokSummary(text) { parts.append(byok.text) }
        return parts.isEmpty ? nil : "⚡ " + parts.joined(separator: " · ")
    }

    private func baseSummaryParts(_ text: Labels, liveQuota: Quota?) -> [String] {
        var parts: [String] = []
        // ops-console polls every few minutes; a primary marked unavailable just before a live reset
        // stays in the bar as "syncing" instead of silently vanishing.
        let shown = primary ?? resyncingPrimary(liveQuota)
        if let shown {
            let prefix = isAuto ? "auto→" : ""
            parts.append(text("Primary", "主力") + " " + prefix + description(shown, text, liveQuota: liveQuota))
        }
        let next = eligibleDelegates.filter { $0 != shown }.prefix(3)
        if !next.isEmpty {
            parts.append(text("Delegate", "委派") + " "
                + next.map { description($0, text, liveQuota: liveQuota) }.joined(separator: " > "))
        }
        let blocked = providers.keys.sorted().filter { mode($0) == "dispatch_only" }.prefix(2)
        if !blocked.isEmpty {
            parts.append(text("Blocked", "禁派") + " "
                + blocked.map { description($0, text, liveQuota: liveQuota) }.joined(separator: ", "))
        }
        return parts
    }

    // MARK: Live-vs-ops drift guard

    /// Live and ops-console remaining percentages this far apart mean the routing snapshot is stale.
    static let driftThreshold = 15.0

    /// Live weekly remaining percentage from the 60s quota reading; `bucket` selects a Google sub-bucket.
    static func liveRemaining(_ name: String, bucket: String? = nil, in quota: Quota?) -> Double? {
        guard let quota else { return nil }
        let reading = quota.providers[name] ?? [:]
        switch name {
        case "claude":
            return reading.number("7d_left")
        case "codex":
            return reading.object("weekly").number("remaining_percent") ?? reading.number("7d_left")
        case "grok", "copilot":
            return reading.object("summary").number("remaining_percent") ?? reading.number("remaining_percent")
        case "gemini":
            return reading.list("buckets").first { $0.text("window") == "weekly" }?.number("remaining_percent")
                ?? reading.object("summary").number("remaining_percent")
        case "google":
            let group: String? = switch bucket?.lowercased() {
            case "gemini": "gemini"
            case "claude_gpt": "claude"
            default: nil
            }
            guard let group else { return nil }
            return reading.list("buckets").first {
                let key = ($0.text("group_display_name") ?? $0.text("bucket_id") ?? "").lowercased()
                return key.contains(group) && $0.text("window") == "weekly"
            }?.number("remaining_percent")
        default:
            return nil
        }
    }

    /// Signed live-minus-ops gap when both readings exist and differ by at least the threshold.
    private func drift(_ name: String, liveQuota: Quota?) -> Double? {
        guard let liveQuota, let provider = providers[name] else { return nil }
        let ops: Double?
        let live: Double?
        if name == "google" {
            guard let active = provider.text("active_bucket")?.lowercased(), !active.isEmpty else { return nil }
            ops = activeSubBucket(provider)?.number("remaining_percent") ?? provider.number("remaining_percent")
            live = Self.liveRemaining(name, bucket: active, in: liveQuota)
        } else {
            ops = provider.number("remaining_percent")
            live = Self.liveRemaining(name, in: liveQuota)
        }
        return Self.gap(live: live, ops: ops)
    }

    private static func gap(live: Double?, ops: Double?) -> Double? {
        guard let live, let ops, abs(live - ops) >= driftThreshold else { return nil }
        return live - ops
    }

    /// The configured primary that ops-console marked unavailable but whose live quota has since recovered.
    private func resyncingPrimary(_ liveQuota: Quota?) -> String? {
        guard case .bool(false) = resources["primary_dev_available"],
              let name = resources.text("primary_dev")?.lowercased(),
              let gap = drift(name, liveQuota: liveQuota), gap > 0,
              let live = name == "google"
                ? Self.liveRemaining(name, bucket: providers[name]?.text("active_bucket"), in: liveQuota)
                : Self.liveRemaining(name, in: liveQuota),
              live >= Self.driftThreshold else { return nil }
        return name
    }

    func dashboardBadge(_ name: String, _ text: Labels, liveQuota: Quota? = nil) -> Badge? {
        guard let provider = providers[name] else { return nil }
        if provider.text("tier_label") != "metered_credits", drift(name, liveQuota: liveQuota) != nil {
            return Badge(text: text("Syncing routing…", "路由同步中"), color: 0xa1a1aa)
        }
        if provider.text("tier_label") == "metered_credits" {
            return Badge(text: text("Metered", "按量积分"), color: 0xa1a1aa)
        }
        let lean = mode(name) == "lean"
        let blocked = mode(name) == "dispatch_only"
        let rank = eligibleDelegates.firstIndex(of: name).map { $0 + 1 }
        let activeLabel = provider.text("active_bucket_label")
        let activeIdleFull = activeSubBucket(provider)?.flag("idle_full") ?? false
        var role: String?
        if blocked { role = text("Blocked", "禁派") }
        else if name == primary {
            if let activeLabel, !activeLabel.isEmpty {
                role = isAuto ? text("Auto·\(activeLabel)", "自动主力·\(activeLabel)")
                    : text("Primary·\(activeLabel)", "主力·\(activeLabel)")
            } else {
                role = isAuto ? text("Auto primary", "自动主力") : text("Primary", "主力")
            }
        } else if let rank { role = text("Del#\(rank)", "委派#\(rank)") }
        if let activeLabel, !activeLabel.isEmpty, name != primary {
            role = role.map { "\($0)·\(activeLabel)" } ?? activeLabel
        }
        if lean {
            let pace = text("Lean", "省用")
            role = role.map { "\($0)·\(pace)" } ?? pace
        }
        let surplusValue = activeIdleFull ? nil : provider.number("surplus_percent")
        let amount = (activeIdleFull ? nil : surplus(provider, text))
            ?? provider.number("remaining_percent").map { "\(text.number($0))%" }
        guard surplusValue != nil || role != nil else { return nil }
        var parts = [role, amount].compactMap { $0 }
        if !activeIdleFull, let hours = provider.number("hours_to_reset"), hours >= 0 {
            parts.append("\(text.number(hours, places: hours < 10 ? 1 : 0))h")
        }
        let color: UInt32
        if blocked || (surplusValue.map { $0 <= -15 } ?? false) { color = 0xfca5a5 }
        else if lean || (surplusValue.map { $0 < 0 } ?? false) { color = 0xfbbf24 }
        else if activeIdleFull || name == primary || (rank ?? Int.max) <= 2 || (surplusValue.map { $0 >= 5 } ?? false)
            || provider.text("pace_advice") == "burn_first" {
            color = 0x86efac
        } else { color = 0xa1a1aa }
        return Badge(text: parts.joined(separator: " · "), color: color)
    }

    func secondaryBucketBadge(_ name: String, _ text: Labels, liveQuota: Quota? = nil) -> Badge? {
        guard let provider = providers[name],
              let active = provider.text("active_bucket")?.lowercased(), !active.isEmpty else { return nil }
        let buckets = provider.object("sub_buckets")
        guard buckets.count >= 2,
              buckets.keys.contains(where: { $0.lowercased() == active }),
              let key = buckets.keys.sorted().first(where: { $0.lowercased() != active }) else { return nil }
        let bucket = buckets.object(key)
        guard !bucket.isEmpty else { return nil }
        let label = bucket.text("label") ?? (key == "claude_gpt" ? "Claude+GPT" : key == "gemini" ? "Gemini" : key)
        if Self.gap(live: Self.liveRemaining(name, bucket: key, in: liveQuota),
                    ops: bucket.number("remaining_percent")) != nil {
            return Badge(text: "\(label) · \(text("Syncing…", "同步中"))", color: 0xa1a1aa)
        }
        let bucketMode = bucket.text("mode")?.lowercased()
        let blocked = bucketMode == "dispatch_only"
        let lean = bucketMode == "lean"
        let idleFull = bucket.flag("idle_full")
        var title = label
        if blocked { title += "·\(text("Blocked", "禁派"))" }
        else if lean { title += "·\(text("Lean", "省用"))" }
        let surplusValue = idleFull ? nil : bucket.number("surplus_percent")
        let amount = (idleFull ? nil : surplus(bucket, text))
            ?? bucket.number("remaining_percent").map { "\(text.number($0))%" }
        var parts = [title, amount].compactMap { $0 }
        if !idleFull, let hours = bucket.number("hours_to_reset"), hours >= 0 {
            parts.append("\(text.number(hours, places: hours < 10 ? 1 : 0))h")
        }
        let color: UInt32
        if blocked || (surplusValue.map { $0 <= -15 } ?? false) { color = 0xfca5a5 }
        else if lean || (surplusValue.map { $0 < 0 } ?? false) { color = 0xfbbf24 }
        else if idleFull || (surplusValue.map { $0 >= 5 } ?? false)
            || bucket.text("pace_advice") == "burn_first" || bucketMode == "normal" || bucketMode == "burn_more" {
            color = 0x86efac
        } else { color = 0xa1a1aa }
        return Badge(text: parts.joined(separator: " · "), color: color)
    }

    private func activeSubBucket(_ provider: Record) -> Record? {
        guard let active = provider.text("active_bucket")?.lowercased(), !active.isEmpty else { return nil }
        let buckets = provider.object("sub_buckets")
        guard let key = buckets.keys.first(where: { $0.lowercased() == active }) else { return nil }
        let bucket = buckets.object(key)
        return bucket.isEmpty ? nil : bucket
    }

    private func description(_ name: String, _ text: Labels, liveQuota: Quota?) -> String {
        let base: String = switch name {
        case "google": "Google"
        case "claude": "Claude"
        case "gemini": "Gemini"
        case "copilot": "Copilot"
        default: Provider(rawValue: name)?.name ?? name
        }
        let item = providers[name] ?? [:]
        let title = item.text("active_bucket_label").flatMap { $0.isEmpty ? nil : "\(base)/\($0)" } ?? base
        if drift(name, liveQuota: liveQuota) != nil { return "\(title) (\(text("syncing", "同步中")))" }
        if activeSubBucket(item)?.flag("idle_full") == true {
            if let amount = item.number("remaining_percent") { return "\(title) (\(text.number(amount))%)" }
            return title
        }
        if let amount = surplus(item, text) { return "\(title) (\(amount))" }
        if let amount = item.number("remaining_percent") { return "\(title) (\(text.number(amount))%)" }
        return title
    }

    private func surplus(_ item: Record, _ text: Labels) -> String? {
        item.number("surplus_percent").map { "\($0 >= 0 ? "+" : "")\(text.number($0, places: 1))%" }
    }
}
