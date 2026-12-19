import Foundation
import OSLog

actor BrowserBridge {
    struct Result: Decodable, Sendable {
        let ok: Bool
        let pages: [String: Bool]?
    }

    private struct Profile: Encodable {
        let profile: String
        let headers: [String: String]
        let flow: [BrowserCookie]
        let denied: Bool
    }

    private struct Request: Encodable {
        let force: Bool
        let profiles: [Profile]
    }

    private struct BillingBinding: Decodable {
        let profile: String
        let organization_id: String?
        let reuse_platform_session: Bool?
    }

    private static let hosts = [
        "claude.ai", "chatgpt.com",
        "dash.cloudflare.com", "grok.com", "gemini.google.com", "runninghub.ai",
        "www.runninghub.ai", "runninghub.cn", "www.runninghub.cn"
    ]
    private static let flowHosts = ["flow.google.com", "accounts.google.com"]
    private let log = Logger(subsystem: "com.zhuchenxi.ai-limit", category: "browser-bridge")
    private var child: Process?
    private var requests: FileHandle?
    private var replies: FileHandle?
    private var lastScheduleCheck: Date?

    func refresh(force: Bool) -> Result? {
        // Build copies are safe to launch for UI checks alongside the installed
        // app. Only the installed agent can publish the compatibility cache.
        guard Bundle.main.bundleURL.path == "/Applications/ai-limit.app" else { return nil }
        do {
            if lastScheduleCheck.map({ Date().timeIntervalSince($0) >= 900 }) ?? true {
                lastScheduleCheck = Date()
                CookieExport.runScheduled()
            }
            let bindings = billingBindings()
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
            if child?.isRunning != true {
                try start()
            }
            guard let requests, let replies else { return Result(ok: false, pages: nil) }
            var request = try JSONEncoder().encode(Request(force: force, profiles: profiles))
            guard request.count < 2 * 1024 * 1024 else {
                log.error("Browser bridge input exceeded the size limit")
                return Result(ok: false, pages: nil)
            }
            request.append(0x0a)
            try requests.write(contentsOf: request)
            var response = Data()
            while response.count < 512, let byte = try replies.read(upToCount: 1), !byte.isEmpty {
                if byte.first == 0x0a {
                    return try JSONDecoder().decode(Result.self, from: response)
                }
                response.append(byte)
            }
            reset()
            log.error("Browser bridge response missing or too large")
        } catch {
            reset()
            log.error("Browser bridge unavailable")
        }
        return Result(ok: false, pages: nil)
    }

    private func billingBindings() -> [String: BillingBinding] {
        let home = FileManager.default.homeDirectoryForCurrentUser
        let config = ProcessInfo.processInfo.environment["XDG_CONFIG_HOME"].flatMap { value in
            value.isEmpty ? nil : URL(fileURLWithPath: value, isDirectory: true)
        } ?? home.appending(path: ".config")
        let file = config.appending(path: "ai-limit/api-credit-profiles.json")
        guard let data = try? Data(contentsOf: file), data.count <= 16_384 else { return [:] }
        return (try? JSONDecoder().decode([String: BillingBinding].self, from: data)) ?? [:]
    }

    private func start() throws {
        reset()
        let child = Process()
        child.executableURL = Bundle.main.bundleURL.appending(path: "Contents/Helpers/ai-limit-menubar-bridge")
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
        try child.run()
        self.child = child
        requests = input.fileHandleForWriting
        replies = output.fileHandleForReading
    }

    private func reset() {
        try? requests?.close()
        try? replies?.close()
        if let child, child.isRunning {
            child.terminate()
        }
        requests = nil
        replies = nil
        child = nil
    }
}
