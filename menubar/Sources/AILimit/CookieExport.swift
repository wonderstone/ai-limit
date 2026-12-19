import Darwin
import Foundation

enum CookieExport {
    private static let home = FileManager.default.homeDirectoryForCurrentUser

    struct Refusal: Error {
        let reason: String
        let code: Int32

        init(_ reason: String, code: Int32 = 2) {
            self.reason = reason
            self.code = code
        }
    }

    struct Job: Decodable {
        let profile: String
        let domain: String
        let out: String
    }

    struct Receipt: Codable {
        var at = Date().ISO8601Format()
        var ok = false
        var reason = ""
        var domain: String
        var profile: String
        var out: String
        var cookie_count = 0
        var auth_groups = "0/0"
        var wrote = false
        var kept_prev = false
        var exit_code: Int32 = 2
        var trigger: String
    }

    struct DomainRule: Decodable {
        let required_any: [[String]]
        let min_cookies: Int?

        var valid: Bool {
            (min_cookies ?? 1) > 0 && !required_any.isEmpty && required_any.allSatisfy {
                !$0.isEmpty && $0.allSatisfy { !$0.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }
            }
        }
    }

    struct Config: Decodable {
        struct Schedule: Decodable {
            let enabled: Bool?
            let interval_hours: Double?
            let jobs: [Job]?
        }

        let domains: [String]?
        let profiles: [String]?
        let output_dirs: [String]?
        let domain_rules: [String: DomainRule]?
        let schedule: Schedule?

        private enum CodingKeys: String, CodingKey {
            case domains, profiles, output_dirs, domain_rules, schedule
        }

        init(from decoder: Decoder) throws {
            let fields = try decoder.container(keyedBy: CodingKeys.self)
            domains = try fields.contains(.domains) ? fields.decode([String].self, forKey: .domains) : nil
            profiles = try fields.contains(.profiles) ? fields.decode([String].self, forKey: .profiles) : nil
            output_dirs = try fields.contains(.output_dirs) ? fields.decode([String].self, forKey: .output_dirs) : nil
            domain_rules = try fields.decodeIfPresent([String: DomainRule].self, forKey: .domain_rules)
            schedule = try fields.decodeIfPresent(Schedule.self, forKey: .schedule)
        }

        func rule(for domain: String) throws -> DomainRule {
            guard BrowserCookies.validDomain(domain), (domains ?? ["youtube.com"]).map(normalizeDomain).contains(domain) else {
                throw Refusal("domain_not_allowlisted")
            }
            let configured = domain_rules?.sorted(by: { $0.key < $1.key }).last { normalizeDomain($0.key) == domain }?.value
            let builtIn = domain == "youtube.com" ? DomainRule(
                required_any: [["__Secure-3PAPISID", "SAPISID"], ["__Secure-3PSID", "SID"]],
                min_cookies: 5
            ) : nil
            guard let rule = configured ?? builtIn, rule.valid else { throw Refusal("domain_has_no_auth_rule") }
            return rule
        }
    }

    private struct ScheduleEntry: Codable {
        var last_attempt: Double?
        var last_success: Double?
        var last_reason: String?
    }

    static func runCLI(_ args: [String]) -> Int32? {
        guard args.first == "export-cookies" else { return nil }
        let flags = Array(args.dropFirst())
        if flags == ["--help"] || flags == ["-h"] {
            print("""
                Usage: export-cookies --profile NAME --domain DOMAIN --out PATH
                       export-cookies --list-profiles
                       export-cookies --scheduled
                """)
            return 0
        }
        if flags == ["--list-profiles"] {
            printJSON(BrowserCookies.profileDisplayNames())
            return 0
        }
        if flags == ["--scheduled"] {
            do {
                let receipts = try scheduled(config: loadConfig(home: home), home: home)
                let failed = receipts.first { !$0.ok }
                printJSON(ScheduleSummary(ok: failed == nil, jobs_run: receipts.count, reasons: receipts.map(\.reason)))
                return failed?.exit_code ?? 0
            } catch {
                printJSON(ConfigFailure(ok: false, reason: "config_unreadable"))
                return 2
            }
        }
        var values: [String: String] = [:]
        var cursor = flags.startIndex
        while cursor < flags.endIndex {
            let flag = flags[cursor]
            guard ["--profile", "--domain", "--out"].contains(flag), values[flag] == nil,
                  cursor + 1 < flags.endIndex, !flags[cursor + 1].hasPrefix("--") else {
                writeError("export-cookies: invalid arguments (see --help)")
                return 2
            }
            values[flag] = flags[cursor + 1]
            cursor += 2
        }
        guard let profile = values["--profile"], let domain = values["--domain"], let out = values["--out"] else {
            writeError("export-cookies: --profile, --domain, and --out are required")
            return 2
        }
        let receipt = export(Job(profile: profile, domain: domain, out: out), home: home, trigger: "manual") {
            try BrowserCookies.exportCookies(profile: $0, domain: $1, allowInteraction: true)
        }
        appendLog(receipt, home: home)
        printJSON(receipt)
        return receipt.exit_code
    }

    static func runScheduled() {
        guard let config = try? loadConfig(home: home) else { return }
        _ = try? scheduled(config: config, home: home)
    }

    static func loadConfig(home: URL) throws -> Config {
        let url = home.appendingPathComponent(".config/ai-limit/cookie-export.json")
        do {
            return try JSONDecoder().decode(Config.self, from: readFile(url, limit: 128 << 10) ?? Data("{}".utf8))
        } catch {
            throw Refusal("config_unreadable")
        }
    }

    static func export(_ job: Job, home: URL, trigger: String,
                       config: Config? = nil, source: (String, String) throws -> [BrowserCookie]) -> Receipt {
        let domain = normalizeDomain(job.domain), profile = BrowserCookies.normalizeProfile(job.profile)
        var receipt = Receipt(domain: domain, profile: profile, out: job.out, trigger: trigger)
        do {
            let config = try config ?? loadConfig(home: home)
            let rule = try config.rule(for: domain)
            guard (config.profiles ?? []).map(BrowserCookies.normalizeProfile).contains(profile) else {
                throw Refusal("profile_not_allowlisted")
            }
            let allowed = config.output_dirs ?? ["~/.infoweave/secrets"]
            let output = try OutputFile(job.out, allowed: allowed, home: home)
            receipt.out = output.path
            let jar: [BrowserCookie]
            do {
                jar = try source(profile, domain)
            } catch let error as BrowserCookies.ReadError {
                throw Refusal(error.rawValue, code: error == .missingProfile ? 2 : 4)
            } catch {
                throw Refusal("source_error", code: 4)
            }
            let now = Int64(Date().timeIntervalSince1970)
            let cookies = jar.filter {
                ($0.host == domain || $0.host.hasSuffix("." + domain)) && !$0.name.isEmpty &&
                    ($0.expires == 0 || $0.expires > now)
            }
            let names = Set(cookies.filter { !$0.value.isEmpty }.map(\.name))
            let matched = rule.required_any.filter { !names.isDisjoint(with: $0) }.count
            receipt.cookie_count = cookies.count
            receipt.auth_groups = "\(matched)/\(rule.required_any.count)"
            guard !cookies.isEmpty else { throw Refusal("jar_empty", code: 3) }
            guard matched == rule.required_any.count else { throw Refusal("jar_missing_auth_cookies", code: 3) }
            guard cookies.count >= (rule.min_cookies ?? 1) else { throw Refusal("jar_too_small", code: 3) }
            let data = try netscape(cookies)
            receipt.kept_prev = try output.write(data, keepPrevious: true)
            receipt.ok = true
            receipt.wrote = true
            receipt.exit_code = 0
            receipt.reason = "exported"
        } catch let error as Refusal {
            receipt.exit_code = error.code
            receipt.reason = error.reason
        } catch {
            receipt.exit_code = 5
            receipt.reason = "write_failed"
        }
        return receipt
    }

    private struct ScheduleSummary: Encodable {
        var ok: Bool
        var jobs_run: Int
        var reasons: [String]
    }

    private struct ConfigFailure: Encodable {
        var ok: Bool
        var reason: String
    }

    private static func scheduled(config: Config, home: URL) throws -> [Receipt] {
        guard let schedule = config.schedule, schedule.enabled == true, let jobs = schedule.jobs, !jobs.isEmpty else { return [] }
        let directory = home.appendingPathComponent(".config/ai-limit")
        let url = directory.appendingPathComponent("cookie-export-state.json")
        let initial = try readFile(url, limit: 256 << 10)
        var state = initial.flatMap { try? JSONDecoder().decode([String: ScheduleEntry].self, from: $0) } ?? [:]
        let now = Date().timeIntervalSince1970
        let interval = max(1, schedule.interval_hours ?? 6) * 3600
        var receipts: [Receipt] = []
        for job in jobs {
            let key = [job.profile, job.domain, job.out].joined(separator: "|")
            var entry = state[key] ?? ScheduleEntry()
            if now - (entry.last_success ?? 0) < interval || now - (entry.last_attempt ?? 0) < 3600 { continue }
            let receipt = export(job, home: home, trigger: "schedule", config: config) {
                try BrowserCookies.exportCookies(profile: $0, domain: $1, home: home, allowInteraction: false)
            }
            appendLog(receipt, home: home)
            receipts.append(receipt)
            entry.last_attempt = now
            entry.last_reason = receipt.reason
            if receipt.ok { entry.last_success = now }
            state[key] = entry
        }
        if !receipts.isEmpty {
            let output = try OutputFile(url.path, allowed: [directory.path], home: home)
            _ = try output.write(JSONEncoder().encode(state), keepPrevious: false)
        }
        return receipts
    }

    private static func normalizeDomain(_ value: String) -> String {
        let domain = value.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return String(domain.drop(while: { $0 == "." }))
    }

    private static func netscape(_ cookies: [BrowserCookie]) throws -> Data {
        var lines = ["# Netscape HTTP Cookie File", "# Generated by ai-limit export-cookies. Do not edit; it is overwritten.", ""]
        let controls = CharacterSet(charactersIn: "\u{0}\t\r\n")
        for cookie in cookies.sorted(by: { ($0.domain, $0.path, $0.name) < ($1.domain, $1.path, $1.name) }) {
            let fields = [
                (cookie.httpOnly ? "#HttpOnly_" : "") + cookie.domain,
                cookie.domain.hasPrefix(".") ? "TRUE" : "FALSE",
                cookie.path.isEmpty ? "/" : cookie.path,
                cookie.secure ? "TRUE" : "FALSE",
                String(cookie.expires), cookie.name, cookie.value,
            ]
            guard fields.allSatisfy({ $0.rangeOfCharacter(from: controls) == nil }) else {
                throw Refusal("cookie_field_has_control_char", code: 3)
            }
            lines.append(fields.joined(separator: "\t"))
        }
        return Data((lines.joined(separator: "\n") + "\n").utf8)
    }

    private static func readFile(_ url: URL, limit: Int) throws -> Data? {
        let fd = open(url.path, O_RDONLY | O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC)
        if fd < 0, errno == ENOENT { return nil }
        guard fd >= 0 else { throw Refusal("config_unreadable") }
        let file = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
        var info = stat()
        guard fstat(fd, &info) == 0, validFile(info), info.st_size <= limit,
              let data = try file.read(upToCount: limit + 1), data.count <= limit else {
            throw Refusal("config_unreadable")
        }
        return data
    }

    private static func validFile(_ info: stat) -> Bool {
        (info.st_mode & S_IFMT) == S_IFREG && info.st_uid == geteuid() && (info.st_mode & 0o022) == 0
    }

    private static func appendLog(_ receipt: Receipt, home: URL) {
        let directory = home.appendingPathComponent("Library/Logs/ai-limit")
        guard (try? FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)) != nil else { return }
        let path = directory.appendingPathComponent("cookie-export.jsonl").path
        let fd = open(path, O_WRONLY | O_APPEND | O_CREAT | O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC, 0o600)
        guard fd >= 0 else { return }
        let file = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
        var info = stat()
        guard fstat(fd, &info) == 0, validFile(info), info.st_nlink == 1, fchmod(fd, 0o600) == 0,
              var data = try? JSONEncoder().encode(receipt) else { return }
        data.append(0x0a)
        try? file.write(contentsOf: data)
    }

    private static func printJSON(_ value: some Encodable) {
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.sortedKeys, .withoutEscapingSlashes]
        guard let data = try? encoder.encode(value) else { return }
        print(String(decoding: data, as: UTF8.self))
    }

    private static func writeError(_ message: String) {
        try? FileHandle.standardError.write(contentsOf: Data((message + "\n").utf8))
    }

    private final class OutputFile {
        let descriptor: Int32
        let name: String
        let path: String

        init(_ path: String, allowed: [String], home: URL) throws {
            let path = Self.expand(path, home: home)
            guard !path.contains("\u{0}") else { throw Refusal("output_name_reserved") }
            guard path.hasPrefix("/") else { throw Refusal("output_not_absolute") }
            let url = URL(fileURLWithPath: path)
            let name = url.lastPathComponent
            guard !name.isEmpty, !name.hasPrefix("."), !name.hasSuffix(".prev"), !name.hasSuffix(".tmp") else {
                throw Refusal("output_name_reserved")
            }
            guard let parent = url.deletingLastPathComponent().canonicalFileURL else {
                throw Refusal("output_dir_missing")
            }
            guard allowed.contains(where: {
                let path = Self.expand($0, home: home)
                guard path.hasPrefix("/"), !path.contains("\u{0}") else { return false }
                guard let root = URL(fileURLWithPath: path).canonicalFileURL?.path else { return false }
                return parent.path == root || parent.path.hasPrefix(root.hasSuffix("/") ? root : root + "/")
            }) else { throw Refusal("output_dir_not_allowlisted") }

            let fd = try Self.openDirectory(parent)
            do {
                var info = stat()
                guard fstat(fd, &info) == 0, info.st_uid == geteuid(), (info.st_mode & 0o022) == 0 else {
                    throw Refusal("output_dir_group_or_world_writable")
                }
                try Self.validateTarget(fd, name: name)
            } catch {
                close(fd)
                throw error
            }
            descriptor = fd
            self.name = name
            self.path = parent.appendingPathComponent(name).path
        }

        deinit { close(descriptor) }

        private static func expand(_ path: String, home: URL) -> String {
            path.hasPrefix("~/") ? home.appendingPathComponent(String(path.dropFirst(2))).path : path
        }

        private static func openDirectory(_ url: URL) throws -> Int32 {
            // Traverse the already resolved path using no-follow directory
            // descriptors. A symlink swap after validation cannot redirect IO.
            let flags = O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC
            var fd = open("/", flags)
            guard fd >= 0 else { throw Refusal("output_dir_missing") }
            for component in url.pathComponents.dropFirst() {
                let next = openat(fd, component, flags)
                close(fd)
                guard next >= 0 else { throw Refusal("output_dir_missing") }
                fd = next
            }
            return fd
        }

        private static func validateTarget(_ fd: Int32, name: String) throws {
            var info = stat()
            if fstatat(fd, name, &info, AT_SYMLINK_NOFOLLOW) == 0 {
                if (info.st_mode & S_IFMT) == S_IFLNK { throw Refusal("output_is_symlink") }
                guard (info.st_mode & S_IFMT) == S_IFREG, info.st_uid == geteuid() else {
                    throw Refusal("output_not_regular_file")
                }
            } else if errno != ENOENT {
                throw Refusal("output_not_regular_file")
            }
        }

        func write(_ data: Data, keepPrevious: Bool) throws -> Bool {
            guard flock(descriptor, LOCK_EX) == 0 else { throw Refusal("write_failed", code: 5) }
            defer { flock(descriptor, LOCK_UN) }
            let suffix = UUID().uuidString
            let temporary = ".ai-limit-" + suffix + ".tmp"
            let previous = name + ".prev"
            let backup = ".ai-limit-" + suffix + ".prev.tmp"
            defer {
                unlinkat(descriptor, temporary, 0)
                unlinkat(descriptor, backup, 0)
            }
            try Self.validateTarget(descriptor, name: name)
            try writeTemp(temporary, data: data)
            var keep = false
            if keepPrevious {
                try Self.validateTarget(descriptor, name: previous)
                if let previousData = try readCurrent() {
                    try writeTemp(backup, data: previousData)
                    keep = true
                }
            }
            guard renameat(descriptor, temporary, descriptor, name) == 0 else { throw Refusal("write_failed", code: 5) }
            if keep, renameat(descriptor, backup, descriptor, previous) != 0 { return false }
            _ = fsync(descriptor)
            return keep
        }

        private func readCurrent() throws -> Data? {
            let fd = openat(descriptor, name, O_RDONLY | O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC)
            if fd < 0, errno == ENOENT { return nil }
            guard fd >= 0 else { throw Refusal("write_failed", code: 5) }
            let file = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
            var info = stat()
            let limit = 16 << 20
            guard fstat(fd, &info) == 0, (info.st_mode & S_IFMT) == S_IFREG, info.st_uid == geteuid(),
                  info.st_size <= limit else { throw Refusal("write_failed", code: 5) }
            let data = try file.read(upToCount: limit + 1) ?? Data()
            guard data.count <= limit else { throw Refusal("write_failed", code: 5) }
            return data
        }

        private func writeTemp(_ name: String, data: Data) throws {
            let fd = openat(descriptor, name, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW | O_CLOEXEC, 0o600)
            guard fd >= 0 else { throw Refusal("write_failed", code: 5) }
            let file = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
            guard fchmod(fd, 0o600) == 0 else { throw Refusal("write_failed", code: 5) }
            try file.write(contentsOf: data)
            try file.synchronize()
        }
    }
}
