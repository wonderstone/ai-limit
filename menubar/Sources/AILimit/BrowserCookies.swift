import CommonCrypto
import CryptoKit
import Darwin
import Foundation
import LocalAuthentication
import Security
import SQLite3

extension URL {
    var canonicalFileURL: URL? {
        guard let resolved = realpath(path, nil) else { return nil }
        defer { free(resolved) }
        return URL(fileURLWithPath: String(cString: resolved))
    }
}

struct BrowserCookie: Encodable, Sendable {
    let domain: String
    let path: String
    let name: String
    let value: String
    let expires: Int64
    let secure: Bool
    let httpOnly: Bool

    var host: String { domain.hasPrefix(".") ? String(domain.dropFirst()) : domain }

    func matches(_ requestHost: String) -> Bool {
        requestHost == host || (domain.hasPrefix(".") && requestHost.hasSuffix("." + host))
    }
}

enum BrowserCookies {
    enum ReadError: String, Error {
        case missingProfile = "profile_not_found"
        case denied = "permission_denied"
        case unavailableKey = "browser_key_unavailable"
        case locked = "cookie_db_locked"
        case unreadable = "cookie_db_unreadable"
        case unsupported = "cookie_format_unsupported"
        case tooLarge = "cookie_db_limit"
    }

    private static let browsers = ["Chrome", "Chrome Canary"]
    private static let home = FileManager.default.homeDirectoryForCurrentUser

    static func normalizeProfile(_ name: String) -> String {
        let name = name.trimmingCharacters(in: .whitespacesAndNewlines)
        return name.contains("/") ? name : "Chrome/" + name
    }

    static func validDomain(_ name: String) -> Bool {
        name.utf8.count <= 253 &&
            name.range(of: #"\A([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\z"#,
                       options: .regularExpression) != nil
    }

    private static func validProfileName(_ name: String) -> Bool {
        name == "Default" || name.range(of: #"\AProfile [0-9]+\z"#, options: .regularExpression) != nil
    }

    private static func root(_ browser: String, home: URL) -> URL {
        home.appendingPathComponent("Library/Application Support/Google/" + browser)
    }

    static func profiles(home: URL = home) -> [String] {
        browsers.flatMap { browser in
            let root = root(browser, home: home)
            let names = (try? FileManager.default.contentsOfDirectory(atPath: root.path)) ?? []
            return names.sorted().compactMap { name -> String? in
                guard validProfileName(name), isDirectory(root.appendingPathComponent(name)) else { return nil }
                return browser + "/" + name
            }
        }
    }

    static func profileDisplayNames(home: URL = home) -> [[String: String]] {
        let labels = profiles(home: home)
        return browsers.flatMap { browser in
            let state = root(browser, home: home).appendingPathComponent("Local State")
            let data = try? Data(contentsOf: state)
            let config = data.flatMap { try? JSONSerialization.jsonObject(with: $0) as? [String: Any] }
            let profile = config?["profile"] as? [String: Any]
            let cache = profile?["info_cache"] as? [String: [String: Any]]
            let prefix = browser + "/"
            return labels.filter { $0.hasPrefix(prefix) }.map { label in
                let info = cache?[String(label.dropFirst(prefix.count))]
                return ["profile": label, "display_name": info?["name"] as? String ?? ""]
            }
        }
    }

    static func cookieHeaders(for profile: String, hosts: [String], allowInteraction: Bool = false) throws -> [String: String] {
        let cookies = try scopedCookies(for: profile, hosts: hosts, allowInteraction: allowInteraction)
        return cookieHeaders(cookies, hosts: hosts)
    }

    static func cookieHeaders(_ cookies: [BrowserCookie], hosts: [String]) -> [String: String] {
        let controls = CharacterSet(charactersIn: "\u{0}\t\r\n")
        return Dictionary(uniqueKeysWithValues: Set(hosts).compactMap { host in
            let scoped = cookies.filter { $0.path == "/" && $0.matches(host) }
                .sorted { ($0.host != host ? 1 : 0, $0.name, $0.domain) < ($1.host != host ? 1 : 0, $1.name, $1.domain) }
            var names = Set<String>()
            let header = scoped.compactMap { cookie -> String? in
                guard !cookie.name.isEmpty, cookie.name.rangeOfCharacter(from: controls) == nil,
                      !cookie.name.contains("="), !cookie.name.contains(";"), !cookie.value.contains(";"),
                      cookie.value.rangeOfCharacter(from: controls) == nil,
                      names.insert(cookie.name).inserted else { return nil }
                return cookie.name + "=" + cookie.value
            }.joined(separator: "; ")
            return header.isEmpty ? nil : (host, header)
        })
    }

    static func scopedCookies(for profile: String, hosts: [String], allowInteraction: Bool = false,
                              home: URL = home) throws -> [BrowserCookie] {
        guard !hosts.isEmpty, hosts.count <= 16, hosts.allSatisfy(validDomain) else { return [] }
        // Domain cookies may apply to subdomains. A host-only parent cookie
        // stays on the parent host.
        var domains = Set(hosts)
        for host in hosts {
            let parts = host.split(separator: ".")
            for start in 0..<(parts.count - 1) {
                domains.insert("." + parts[start...].joined(separator: "."))
            }
        }
        let expression = "host_key IN (" + domains.map { _ in "?" }.joined(separator: ", ") + ")"
        return try read(profile, home: home, expression: expression, bindings: domains.sorted(),
                        allowInteraction: allowInteraction, refuseUnsupported: false)
    }

    static func exportCookies(profile: String, domain: String, home: URL = home,
                              allowInteraction: Bool) throws -> [BrowserCookie] {
        guard validDomain(domain) else { return [] }
        return try read(profile, home: home, expression: "ltrim(host_key, '.') = ? OR host_key GLOB ?",
                        bindings: [domain, "*." + domain], allowInteraction: allowInteraction, refuseUnsupported: true)
    }

    // These are the two unbound Firefox collectors in the previous app.
    // Keep this route separate from the Chrome-only cookie export allowlist.
    static func firefoxCookieHeaders(home: URL = home) throws -> [String: String] {
        guard let folder = firefoxProfile(home) else { return [:] }
        let url = folder.appendingPathComponent("cookies.sqlite")
        var handle: OpaquePointer?
        let result = sqlite3_open_v2(url.path, &handle, SQLITE_OPEN_READONLY | SQLITE_OPEN_NOFOLLOW, nil)
        defer { sqlite3_close(handle) }
        guard result == SQLITE_OK, let db = handle else { throw sqliteError(handle) }
        sqlite3_busy_timeout(db, 350)
        sqlite3_limit(db, SQLITE_LIMIT_LENGTH, 1 << 20)
        let sql = """
            SELECT host, path, name, value, expiry, isSecure, isHttpOnly FROM moz_cookies
            WHERE host IN ('chatgpt.com', '.chatgpt.com', 'grok.com', '.grok.com')
              AND originAttributes = '' AND path = '/' AND expiry > ? LIMIT 2049
            """
        var statement: OpaquePointer?
        guard sqlite3_prepare_v2(db, sql, -1, &statement, nil) == SQLITE_OK, let statement else {
            throw sqliteError(db)
        }
        defer { sqlite3_finalize(statement) }
        sqlite3_bind_int64(statement, 1, Int64(Date().timeIntervalSince1970))
        var rows: [BrowserCookie] = []
        var status = sqlite3_step(statement)
        while status == SQLITE_ROW {
            guard rows.count < 2048 else { throw ReadError.tooLarge }
            rows.append(BrowserCookie(domain: text(statement, 0), path: text(statement, 1),
                                      name: text(statement, 2), value: text(statement, 3),
                                      expires: sqlite3_column_int64(statement, 4),
                                      secure: sqlite3_column_int(statement, 5) != 0,
                                      httpOnly: sqlite3_column_int(statement, 6) != 0))
            status = sqlite3_step(statement)
        }
        guard status == SQLITE_DONE else { throw sqliteError(db) }
        return cookieHeaders(rows, hosts: ["chatgpt.com", "grok.com"])
    }

    private static func firefoxProfile(_ home: URL) -> URL? {
        let support = home.appendingPathComponent("Library/Application Support/Firefox")
        guard let root = support.canonicalFileURL, isDirectory(root) else { return nil }
        let file = root.appendingPathComponent("profiles.ini")
        var settings: [(String, [String: String])] = []
        if let handle = try? FileHandle(forReadingFrom: file),
           let data = try? handle.read(upToCount: (64 << 10) + 1), data.count <= (64 << 10),
           let content = String(data: data, encoding: .utf8) {
            for line in content.split(whereSeparator: \.isNewline) {
                let line = line.trimmingCharacters(in: .whitespaces)
                if line.hasPrefix("["), line.hasSuffix("]") {
                    settings.append((String(line.dropFirst().dropLast()), [:]))
                } else if !settings.isEmpty, let separator = line.firstIndex(of: "=") {
                    let key = line[..<separator].trimmingCharacters(in: .whitespaces)
                    settings[settings.count - 1].1[key] = line[line.index(after: separator)...].trimmingCharacters(in: .whitespaces)
                }
            }
        }
        let profiles = settings.filter { $0.0.hasPrefix("Profile") }
        let selected = settings.first { $0.0.hasPrefix("Install") }?.1["Default"]
            ?? profiles.first { $0.1["Default"] == "1" }?.1["Path"]
        if let selected, !selected.isEmpty, !selected.contains("\u{0}"),
           let entry = profiles.first(where: { $0.1["Path"] == selected }) {
            let folder: URL
            if entry.1["IsRelative"] == "0", selected.hasPrefix("/") {
                folder = URL(fileURLWithPath: selected)
            } else {
                folder = root.appendingPathComponent(selected)
                guard let resolved = folder.canonicalFileURL, resolved.path.hasPrefix(root.path + "/") else { return nil }
            }
            return folder.canonicalFileURL
        }
        // The prior collector globbed for a database when no default was set.
        let profilesRoot = root.appendingPathComponent("Profiles")
        let names = (try? FileManager.default.contentsOfDirectory(atPath: profilesRoot.path)) ?? []
        return names.sorted().lazy.map { profilesRoot.appendingPathComponent($0) }
            .first { folder in
                var info = stat()
                return isDirectory(folder) && lstat(folder.appendingPathComponent("cookies.sqlite").path, &info) == 0
                    && (info.st_mode & S_IFMT) == S_IFREG
            }
    }

    private static func isDirectory(_ url: URL) -> Bool {
        var info = stat()
        return lstat(url.path, &info) == 0 && (info.st_mode & S_IFMT) == S_IFDIR
    }

    private static func database(for profile: String, home: URL) throws -> URL {
        let parts = normalizeProfile(profile).split(separator: "/", omittingEmptySubsequences: false).map(String.init)
        guard parts.count == 2, browsers.contains(parts[0]), validProfileName(parts[1]) else {
            throw ReadError.missingProfile
        }
        guard let parent = root(parts[0], home: home).canonicalFileURL else {
            throw [EACCES, EPERM].contains(errno) ? ReadError.denied : ReadError.missingProfile
        }
        let directory = parent.appendingPathComponent(parts[1])
        guard isDirectory(directory) else {
            throw [EACCES, EPERM].contains(errno) ? ReadError.denied : ReadError.missingProfile
        }
        let network = directory.appendingPathComponent("Network")
        let folders = isDirectory(network) ? [network, directory] : [directory]
        for folder in folders {
            let url = folder.appendingPathComponent("Cookies")
            var info = stat()
            if lstat(url.path, &info) == 0, (info.st_mode & S_IFMT) == S_IFREG {
                return url
            }
            if [EACCES, EPERM].contains(errno) { throw ReadError.denied }
        }
        throw ReadError.missingProfile
    }

    private static func sqliteError(_ db: OpaquePointer?) -> ReadError {
        if [EACCES, EPERM].contains(sqlite3_system_errno(db)) { return .denied }
        switch sqlite3_errcode(db) {
        case SQLITE_BUSY, SQLITE_LOCKED: return .locked
        case SQLITE_PERM, SQLITE_AUTH: return .denied
        default: return .unreadable
        }
    }

    private static func text(_ statement: OpaquePointer, _ column: Int32) -> String {
        guard let bytes = sqlite3_column_text(statement, column) else { return "" }
        return String(decoding: UnsafeBufferPointer(start: bytes, count: Int(sqlite3_column_bytes(statement, column))), as: UTF8.self)
    }

    private static func databaseVersion(_ db: OpaquePointer) throws -> Int {
        var statement: OpaquePointer?
        guard sqlite3_prepare_v2(db, "SELECT value FROM meta WHERE key = 'version'", -1, &statement, nil) == SQLITE_OK,
              let statement else { throw sqliteError(db) }
        defer { sqlite3_finalize(statement) }
        guard sqlite3_step(statement) == SQLITE_ROW, let version = Int(text(statement, 0)), version > 0 else {
            throw ReadError.unreadable
        }
        return version
    }

    private static func cookieColumns(_ db: OpaquePointer) throws -> Set<String> {
        var statement: OpaquePointer?
        let sql = "PRAGMA table_info(cookies)"
        guard sqlite3_prepare_v2(db, sql, -1, &statement, nil) == SQLITE_OK, let statement else {
            throw sqliteError(db)
        }
        defer { sqlite3_finalize(statement) }
        var columns = Set<String>()
        var status = sqlite3_step(statement)
        while status == SQLITE_ROW {
            columns.insert(text(statement, 1))
            status = sqlite3_step(statement)
        }
        guard status == SQLITE_DONE else { throw sqliteError(db) }
        return columns
    }

    private static func read(_ profile: String, home: URL, expression: String, bindings: [String],
                             allowInteraction: Bool, refuseUnsupported: Bool) throws -> [BrowserCookie] {
        let url = try database(for: profile, home: home)
        var handle: OpaquePointer?
        let result = sqlite3_open_v2(url.path, &handle, SQLITE_OPEN_READONLY | SQLITE_OPEN_NOFOLLOW, nil)
        defer { sqlite3_close(handle) }
        guard result == SQLITE_OK, let db = handle else { throw sqliteError(handle) }
        sqlite3_busy_timeout(db, 350)
        sqlite3_limit(db, SQLITE_LIMIT_LENGTH, 1 << 20)
        let version = try databaseVersion(db)
        let columns = try cookieColumns(db)
        let partitionFilter = columns.contains("top_frame_site_key") ? " AND top_frame_site_key = ''" : ""
        let secure = columns.contains("is_secure") ? "is_secure" : "secure"
        let sql = """
            SELECT host_key, path, name, value, encrypted_value, expires_utc, \(secure), is_httponly
            FROM cookies WHERE (\(expression))\(partitionFilter) LIMIT 2049
            """
        var query: OpaquePointer?
        guard sqlite3_prepare_v2(db, sql, -1, &query, nil) == SQLITE_OK, let query else { throw sqliteError(db) }
        defer { sqlite3_finalize(query) }
        let transient = unsafeBitCast(-1, to: sqlite3_destructor_type.self)
        for (index, binding) in bindings.enumerated() {
            guard sqlite3_bind_text(query, Int32(index + 1), binding, -1, transient) == SQLITE_OK else {
                throw sqliteError(db)
            }
        }
        let now = Int64(Date().timeIntervalSince1970)
        var key: Data?
        var cookies: [BrowserCookie] = []
        var count = 0
        var status = sqlite3_step(query)
        while status == SQLITE_ROW {
            count += 1
            guard count <= 2048 else { throw ReadError.tooLarge }
            let row = try cookie(query, version: version, now: now, key: &key,
                                 allowInteraction: allowInteraction, refuseUnsupported: refuseUnsupported)
            if let row { cookies.append(row) }
            status = sqlite3_step(query)
        }
        guard status == SQLITE_DONE else { throw sqliteError(db) }
        return cookies
    }

    private static func cookie(_ row: OpaquePointer, version: Int, now: Int64, key: inout Data?,
                               allowInteraction: Bool, refuseUnsupported: Bool) throws -> BrowserCookie? {
        let chromiumExpiry = sqlite3_column_int64(row, 5)
        let expires = chromiumExpiry == 0 ? 0 : chromiumExpiry / 1_000_000 - 11_644_473_600
        guard expires == 0 || expires > now else { return nil }
        let domain = text(row, 0)
        let path = text(row, 1)
        let name = text(row, 2)
        guard !name.isEmpty, path.hasPrefix("/"), !name.contains("="), !name.contains(";") else { return nil }
        var value = text(row, 3)
        if let blob = sqlite3_column_blob(row, 4), value.isEmpty {
            let encrypted = Data(bytes: blob, count: Int(sqlite3_column_bytes(row, 4)))
            guard encrypted.starts(with: Data("v10".utf8)) else {
                if refuseUnsupported { throw ReadError.unsupported }
                return nil
            }
            if key == nil { key = try storageKey(allowInteraction: allowInteraction) }
            guard let key else { throw ReadError.unavailableKey }
            value = try decode(encrypted.dropFirst(3), host: domain, verifyHost: version >= 24, key: key)
        }
        let controls = CharacterSet(charactersIn: "\u{0}\t\r\n")
        guard [domain, path, name, value].allSatisfy({ $0.rangeOfCharacter(from: controls) == nil }) else { return nil }
        return BrowserCookie(domain: domain, path: path, name: name, value: value, expires: expires,
                             secure: sqlite3_column_int(row, 6) != 0, httpOnly: sqlite3_column_int(row, 7) != 0)
    }

    private static func storageKey(allowInteraction: Bool) throws -> Data {
        var query: [CFString: Any] = [
            kSecClass: kSecClassGenericPassword,
            kSecAttrService: "Chrome Safe Storage",
            kSecAttrAccount: "Chrome",
            kSecReturnData: true,
            kSecMatchLimit: kSecMatchLimitOne,
        ]
        if !allowInteraction {
            let context = LAContext()
            context.interactionNotAllowed = true
            query[kSecUseAuthenticationContext] = context
        }
        var item: CFTypeRef?
        guard SecItemCopyMatching(query as CFDictionary, &item) == errSecSuccess,
              let password = item as? Data, let key = derivedKey(password: password) else {
            throw ReadError.unavailableKey
        }
        return key
    }

    /// Chromium's macOS cookie key: PBKDF2-HMAC-SHA1(password, "saltysalt", 1003) → AES-128.
    /// Internal (not private) only so tests can exercise it without the Keychain.
    static func derivedKey(password: Data) -> Data? {
        guard !password.isEmpty else { return nil }
        let salt: [UInt8] = Array("saltysalt".utf8)
        var key = Data(count: kCCKeySizeAES128)
        let status = key.withUnsafeMutableBytes { derived in
            password.withUnsafeBytes { raw in
                CCKeyDerivationPBKDF(CCPBKDFAlgorithm(kCCPBKDF2), raw.bindMemory(to: CChar.self).baseAddress,
                                      raw.count, salt, salt.count, CCPseudoRandomAlgorithm(kCCPRFHmacAlgSHA1),
                                      1003, derived.bindMemory(to: UInt8.self).baseAddress, derived.count)
            }
        }
        return status == kCCSuccess ? key : nil
    }

    /// Decrypts a Chromium `v10` value (prefix already removed). Internal only for tests.
    static func decode(_ ciphertext: Data, host: String, verifyHost: Bool, key: Data) throws -> String {
        guard !ciphertext.isEmpty, ciphertext.count % kCCBlockSizeAES128 == 0 else {
            throw ReadError.unavailableKey
        }
        let iv = [UInt8](repeating: 0x20, count: kCCBlockSizeAES128)
        var clear = Data(count: ciphertext.count + kCCBlockSizeAES128)
        var count = 0
        let status = clear.withUnsafeMutableBytes { output in
            key.withUnsafeBytes { key in
                ciphertext.withUnsafeBytes { input in
                    CCCrypt(CCOperation(kCCDecrypt), CCAlgorithm(kCCAlgorithmAES), CCOptions(kCCOptionPKCS7Padding),
                            key.baseAddress, key.count, iv, input.baseAddress, input.count,
                            output.baseAddress, output.count, &count)
                }
            }
        }
        guard status == kCCSuccess else { throw ReadError.unavailableKey }
        var payload = clear.prefix(count)
        if verifyHost {
            let digest = Data(SHA256.hash(data: Data(host.utf8)))
            guard payload.starts(with: digest) else { throw ReadError.unavailableKey }
            payload = payload.dropFirst(digest.count)
        }
        guard let value = String(data: payload, encoding: .utf8) else { throw ReadError.unreadable }
        return value
    }
}
