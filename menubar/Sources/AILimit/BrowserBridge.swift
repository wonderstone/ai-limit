import Darwin
import Foundation
import OSLog

actor BrowserBridge {
    struct Result: Decodable, Sendable, Equatable {
        let ok: Bool
        let pages: [String: Bool]?
    }

    struct Profile: Encodable, Sendable {
        let profile: String
        let headers: [String: String]
        let flow: [BrowserCookie]
        let denied: Bool
    }

    private struct Request: Encodable {
        let force: Bool
        let profiles: [Profile]
    }

    struct BillingBinding: Decodable, Sendable, Equatable {
        let profile: String
        let organization_id: String?
        let reuse_platform_session: Bool?
    }

    /// Builds the per-profile request payload. Injected so tests never touch real browsers or the Keychain.
    typealias ProfileProvider = @Sendable (_ force: Bool, _ bindings: [String: BillingBinding]) -> [Profile]

    private static let hosts = [
        "claude.ai", "chatgpt.com",
        "dash.cloudflare.com", "grok.com", "gemini.google.com", "runninghub.ai",
        "www.runninghub.ai", "runninghub.cn", "www.runninghub.cn"
    ]
    private static let flowHosts = ["flow.google.com", "accounts.google.com"]
    private static let installedBundlePath = "/Applications/ai-limit.app"
    private static let maxReplyBytes = 512
    private static let maxBindingBytes = 16_384
    private static let terminateGrace: TimeInterval = 1.0
    private static let killGrace: TimeInterval = 1.0
    private static let log = Logger(subsystem: "com.zhuchenxi.ai-limit", category: "browser-bridge")

    private let bundleURL: URL
    private let requireInstalledBundle: Bool
    private let executableURL: URL
    private let readTimeout: TimeInterval
    private let configDirectory: URL?
    private let profileProvider: ProfileProvider
    private let scheduledExport: (@Sendable () -> Void)?

    private var child: Process?
    private var requests: FileHandle?
    private var replies: FileHandle?
    private var lastScheduleCheck: Date?

    /// Production bridge: only the installed app launches its bundled helper.
    init() {
        let bundleURL = Bundle.main.bundleURL
        self.init(bundleURL: bundleURL,
                  requireInstalledBundle: true,
                  executableURL: bundleURL.appending(path: "Contents/Helpers/ai-limit-menubar-bridge"),
                  readTimeout: 45.0,
                  configDirectory: nil,
                  profileProvider: BrowserBridge.liveProfiles,
                  scheduledExport: CookieExport.runScheduled)
    }

    /// Test seam. `configDirectory == nil` resolves `XDG_CONFIG_HOME` / `~/.config` on every call.
    init(bundleURL: URL,
         requireInstalledBundle: Bool,
         executableURL: URL,
         readTimeout: TimeInterval,
         configDirectory: URL?,
         profileProvider: @escaping ProfileProvider,
         scheduledExport: (@Sendable () -> Void)? = nil) {
        self.bundleURL = bundleURL
        self.requireInstalledBundle = requireInstalledBundle
        self.executableURL = executableURL
        self.readTimeout = readTimeout
        self.configDirectory = configDirectory
        self.profileProvider = profileProvider
        self.scheduledExport = scheduledExport
    }

    deinit {
        try? requests?.close()
        try? replies?.close()
        if let child, child.isRunning {
            child.terminate()
        }
    }

    func refresh(force: Bool) -> Result? {
        // Build copies are safe to launch for UI checks alongside the installed
        // app. Only the installed agent can publish the compatibility cache.
        if requireInstalledBundle, bundleURL.path != Self.installedBundlePath { return nil }
        do {
            if let scheduledExport, lastScheduleCheck.map({ Date().timeIntervalSince($0) >= 900 }) ?? true {
                lastScheduleCheck = Date()
                scheduledExport()
            }
            let profiles = profileProvider(force, billingBindings())
            if child?.isRunning != true {
                try start()
            }
            guard let requests, let replies else { return Result(ok: false, pages: nil) }
            var request = try JSONEncoder().encode(Request(force: force, profiles: profiles))
            guard request.count < 2 * 1024 * 1024 else {
                Self.log.error("Browser bridge input exceeded the size limit")
                return Result(ok: false, pages: nil)
            }
            request.append(0x0a)
            let deadline = ProcessInfo.processInfo.systemUptime + readTimeout
            switch Self.write(request, to: requests.fileDescriptor, deadline: deadline) {
            case .done:
                break
            case .timedOut:
                reset()
                Self.log.error("Browser bridge request timed out")
                return Result(ok: false, pages: nil)
            case .failed:
                reset()
                Self.log.error("Browser bridge request failed")
                return Result(ok: false, pages: nil)
            }
            switch Self.readLine(from: replies.fileDescriptor, limit: Self.maxReplyBytes, deadline: deadline) {
            case .line(let response):
                return try JSONDecoder().decode(Result.self, from: response)
            case .timedOut:
                reset()
                Self.log.error("Browser bridge response timed out")
            case .failed:
                reset()
                Self.log.error("Browser bridge response missing or too large")
            }
        } catch {
            reset()
            Self.log.error("Browser bridge unavailable")
        }
        return Result(ok: false, pages: nil)
    }

    // MARK: - Profiles

    private static func liveProfiles(force: Bool, bindings: [String: BillingBinding]) -> [Profile] {
        var profiles = BrowserCookies.profiles().prefix(63).map { profile in
            do {
                var hosts = Self.hosts
                if let claude = bindings["claude"], claude.profile == profile, !(claude.organization_id ?? "").isEmpty {
                    hosts.append("platform.claude.com")
                }
                if let google = bindings["google"], google.profile == profile,
                   google.reuse_platform_session == true, !(google.organization_id ?? "").isEmpty {
                    hosts.append("me.developers.google.com")
                }
                let cookies = try BrowserCookies.scopedCookies(for: profile, hosts: hosts + Self.flowHosts,
                                                               allowInteraction: force)
                let headers = BrowserCookies.cookieHeaders(cookies, hosts: hosts)
                let flow = cookies.filter { cookie in Self.flowHosts.contains(where: cookie.matches) }
                return Profile(profile: profile, headers: headers, flow: flow, denied: false)
            } catch {
                log.notice("Browser data unavailable for a profile")
                let issue = error as? BrowserCookies.ReadError
                return Profile(profile: profile, headers: [:], flow: [],
                               denied: issue == .denied || issue == .unavailableKey || issue == .locked)
            }
        }
        if let headers = try? BrowserCookies.firefoxCookieHeaders(), !headers.isEmpty {
            profiles.append(Profile(profile: "Firefox", headers: headers, flow: [], denied: false))
        }
        return profiles
    }

    /// Reads `ai-limit/api-credit-profiles.json`: regular file only, never through a final-component
    /// symlink (`O_NOFOLLOW`), at most 16 KiB.
    func billingBindings() -> [String: BillingBinding] {
        let config = configDirectory ?? ProcessInfo.processInfo.environment["XDG_CONFIG_HOME"].flatMap { value in
            value.isEmpty ? nil : URL(fileURLWithPath: value, isDirectory: true)
        } ?? FileManager.default.homeDirectoryForCurrentUser.appending(path: ".config")
        let path = config.appending(path: "ai-limit/api-credit-profiles.json").path
        let fd = open(path, O_RDONLY | O_NOFOLLOW | O_CLOEXEC | O_NONBLOCK)
        guard fd >= 0 else { return [:] }
        defer { close(fd) }
        var info = stat()
        guard fstat(fd, &info) == 0, (info.st_mode & S_IFMT) == S_IFREG,
              info.st_size >= 0, info.st_size <= off_t(Self.maxBindingBytes) else { return [:] }
        var data = Data()
        var buffer = [UInt8](repeating: 0, count: 4096)
        while data.count <= Self.maxBindingBytes {
            let count = buffer.withUnsafeMutableBytes { read(fd, $0.baseAddress, $0.count) }
            if count < 0, errno == EINTR { continue }
            guard count >= 0 else { return [:] }
            if count == 0 { break }
            data.append(contentsOf: buffer[0..<count])
        }
        guard data.count <= Self.maxBindingBytes else { return [:] }
        return (try? JSONDecoder().decode([String: BillingBinding].self, from: data)) ?? [:]
    }

    // MARK: - Helper process

    private func start() throws {
        reset()
        let child = Process()
        child.executableURL = executableURL
        var environment = ProcessInfo.processInfo.environment
        let localPath = FileManager.default.homeDirectoryForCurrentUser.appending(path: ".local/bin").path
        environment["PATH"] = [localPath, "/opt/homebrew/bin", "/usr/local/bin",
                               environment["PATH"] ?? "/usr/bin:/bin:/usr/sbin:/sbin"].joined(separator: ":")
        child.environment = environment
        let input = Pipe()
        let output = Pipe()
        child.standardInput = input
        child.standardOutput = output
        child.standardError = FileHandle.nullDevice
        do {
            try child.run()
        } catch {
            try? input.fileHandleForReading.close()
            try? input.fileHandleForWriting.close()
            try? output.fileHandleForReading.close()
            try? output.fileHandleForWriting.close()
            throw error
        }
        // The child holds its own copies; dropping ours lets EOF/EPIPE surface when it exits.
        try? input.fileHandleForReading.close()
        try? output.fileHandleForWriting.close()
        // A helper that died must yield EPIPE, not a process-killing SIGPIPE; non-blocking writes
        // keep a helper that stops reading stdin from wedging the actor once the pipe is full.
        let requestFD = input.fileHandleForWriting.fileDescriptor
        _ = fcntl(requestFD, F_SETNOSIGPIPE, 1)
        _ = fcntl(requestFD, F_SETFL, fcntl(requestFD, F_GETFL) | O_NONBLOCK)
        self.child = child
        requests = input.fileHandleForWriting
        replies = output.fileHandleForReading
    }

    /// Closes the pipes and makes sure the helper exits and is reaped (SIGTERM, then SIGKILL).
    private func reset() {
        try? requests?.close()
        try? replies?.close()
        requests = nil
        replies = nil
        guard let child else { return }
        self.child = nil
        guard child.isRunning else { return }
        child.terminate()
        if Self.waitForExit(child, within: Self.terminateGrace) { return }
        Self.log.error("Browser bridge ignored SIGTERM; sending SIGKILL")
        let pid = child.processIdentifier
        if pid > 0 {
            kill(pid, SIGKILL)
        }
        if !Self.waitForExit(child, within: Self.killGrace) {
            Self.log.error("Browser bridge did not exit after SIGKILL")
        }
    }

    /// Foundation reaps the child on its own queue; `isRunning` flips once `waitpid` has run.
    private static func waitForExit(_ child: Process, within interval: TimeInterval) -> Bool {
        let deadline = ProcessInfo.processInfo.systemUptime + interval
        while child.isRunning {
            if ProcessInfo.processInfo.systemUptime >= deadline { return false }
            usleep(10_000)
        }
        return true
    }

    // MARK: - Bounded pipe I/O

    private enum WriteOutcome { case done, timedOut, failed }
    private enum ReadOutcome { case line(Data), timedOut, failed }
    private enum PollOutcome { case ready, timedOut, failed }

    private static func wait(_ fd: Int32, for events: Int16, deadline: TimeInterval) -> PollOutcome {
        while true {
            let remaining = deadline - ProcessInfo.processInfo.systemUptime
            guard remaining > 0 else { return .timedOut }
            var entry = pollfd(fd: fd, events: events, revents: 0)
            let millis = Int32(min(ceil(remaining * 1000), Double(Int32.max)))
            let result = poll(&entry, 1, millis)
            if result < 0 {
                if errno == EINTR { continue }
                return .failed
            }
            if result == 0 { continue }
            if entry.revents & Int16(POLLNVAL) != 0 { return .failed }
            if entry.revents & events != 0 { return .ready }
            // POLLHUP without data, or POLLERR: the other end is gone.
            if entry.revents & Int16(POLLERR | POLLHUP) != 0 { return .failed }
        }
    }

    private static func write(_ data: Data, to fd: Int32, deadline: TimeInterval) -> WriteOutcome {
        var offset = 0
        while offset < data.count {
            switch wait(fd, for: Int16(POLLOUT), deadline: deadline) {
            case .ready: break
            case .timedOut: return .timedOut
            case .failed: return .failed
            }
            // The request fd is O_NONBLOCK: a partial write or EAGAIN just goes back to poll.
            let written = data.withUnsafeBytes { bytes in
                Darwin.write(fd, bytes.baseAddress! + offset, data.count - offset)
            }
            if written < 0 {
                if errno == EINTR || errno == EAGAIN { continue }
                return .failed
            }
            guard written > 0 else { return .failed }
            offset += written
        }
        return .done
    }

    /// Reads one byte at a time so nothing past the newline is consumed from the shared pipe.
    private static func readLine(from fd: Int32, limit: Int, deadline: TimeInterval) -> ReadOutcome {
        var line = Data()
        var byte: UInt8 = 0
        while line.count < limit {
            switch wait(fd, for: Int16(POLLIN), deadline: deadline) {
            case .ready: break
            case .timedOut: return .timedOut
            case .failed: return .failed
            }
            let count = Darwin.read(fd, &byte, 1)
            if count < 0 {
                if errno == EINTR || errno == EAGAIN { continue }
                return .failed
            }
            if count == 0 { return .failed }
            if byte == 0x0a { return .line(line) }
            line.append(byte)
        }
        return .failed
    }
}
