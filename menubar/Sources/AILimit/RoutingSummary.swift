import Darwin
import Foundation

struct RoutingSummary {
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

    func summary(_ text: Labels) -> String? {
        var parts: [String] = []
        if let primary {
            let mode = resources.text("primary_dev_mode") == "auto"
                ? text("Auto primary", "自动主力") : text("Primary", "主力")
            parts.append("\(mode) \(description(primary, text))")
        }
        let next = delegates.filter { $0 != primary }.prefix(3)
        if !next.isEmpty {
            parts.append(text("Delegate", "委派") + " " + next.map { description($0, text) }.joined(separator: " › "))
        }
        let blocked = providers.keys.sorted().filter { mode($0) == "dispatch_only" }.prefix(2)
        if !blocked.isEmpty {
            parts.append(text("Blocked", "禁派") + " " + blocked.map { description($0, text) }.joined(separator: ", "))
        }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
    }

    func badge(_ name: String, _ text: Labels) -> String? {
        guard let provider = providers[name] else { return nil }
        let role: String?
        if mode(name) == "dispatch_only" { role = text("Blocked", "禁派") }
        else if name == primary { role = text("Primary", "主力") }
        else if let rank = delegates.firstIndex(of: name) { role = text("Delegate \(rank + 1)", "委派 \(rank + 1)") }
        else { role = nil }
        var parts = [role, surplus(provider, text)].compactMap { $0 }
        if mode(name) == "lean" { parts.append(text("Lean", "省用")) }
        if provider.text("tier_label") == "metered_credits" { parts.append(text("Metered", "按量")) }
        if let hours = provider.number("hours_to_reset"), hours >= 0 {
            parts.append("\(text.number(hours, places: hours < 10 ? 1 : 0))h")
        }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
    }

    private func description(_ name: String, _ text: Labels) -> String {
        let title = Provider(rawValue: name)?.name ?? name
        let item = providers[name] ?? [:]
        if let amount = surplus(item, text) { return "\(title) (\(amount))" }
        if let amount = item.number("remaining_percent") { return "\(title) (\(text.number(amount))%)" }
        return title
    }

    private func surplus(_ item: Record, _ text: Labels) -> String? {
        item.number("surplus_percent").map { "\($0 >= 0 ? "+" : "")\(text.number($0, places: 1))%" }
    }
}
