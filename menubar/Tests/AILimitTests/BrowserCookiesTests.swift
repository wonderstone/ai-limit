import CommonCrypto
import CryptoKit
import Darwin
import Foundation
import SQLite3
import Testing
@testable import AILimit

// Every fixture lives under a fresh temporary home. Nothing here opens a real
// browser profile or the Keychain: v10 values are sealed with a fixture password.

private struct FixtureError: Error {}

private func withTempHome(_ run: (URL) throws -> Void) throws {
    let home = FileManager.default.temporaryDirectory
        .appendingPathComponent("ai-limit-browser-test-" + UUID().uuidString, isDirectory: true)
    try FileManager.default.createDirectory(at: home, withIntermediateDirectories: true,
                                            attributes: [.posixPermissions: 0o700])
    defer { try? FileManager.default.removeItem(at: home) }
    try run(home)
}

private func chromeProfile(_ home: URL, _ name: String) -> URL {
    home.appendingPathComponent("Library/Application Support/Google/Chrome/" + name, isDirectory: true)
}

/// Creates a Chromium-style Cookies database. `rows` is SQL run after the schema.
private func makeChromeDatabase(at folder: URL, version: Int? = 24, legacySchema: Bool = false,
                                rows: String) throws {
    try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
    var database: OpaquePointer?
    guard sqlite3_open(folder.appendingPathComponent("Cookies").path, &database) == SQLITE_OK else {
        sqlite3_close(database)
        throw FixtureError()
    }
    defer { sqlite3_close(database) }
    let columns = legacySchema
        ? "host_key TEXT, path TEXT, name TEXT, value TEXT, encrypted_value BLOB, expires_utc INTEGER, secure INTEGER, is_httponly INTEGER"
        : "host_key TEXT, path TEXT, name TEXT, value TEXT, encrypted_value BLOB, expires_utc INTEGER, is_secure INTEGER, is_httponly INTEGER, top_frame_site_key TEXT"
    let meta = version.map { "INSERT INTO meta VALUES ('version', '\($0)');" } ?? ""
    let sql = "CREATE TABLE meta (key TEXT, value TEXT); \(meta) CREATE TABLE cookies (\(columns)); \(rows)"
    guard sqlite3_exec(database, sql, nil, nil, nil) == SQLITE_OK else { throw FixtureError() }
}

private func makeFirefoxDatabase(at folder: URL, rows: String) throws {
    try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
    var database: OpaquePointer?
    guard sqlite3_open(folder.appendingPathComponent("cookies.sqlite").path, &database) == SQLITE_OK else {
        sqlite3_close(database)
        throw FixtureError()
    }
    defer { sqlite3_close(database) }
    let sql = """
        CREATE TABLE moz_cookies (
            host TEXT, path TEXT, name TEXT, value TEXT, expiry INTEGER, isSecure INTEGER,
            isHttpOnly INTEGER, originAttributes TEXT
        );
        \(rows)
        """
    guard sqlite3_exec(database, sql, nil, nil, nil) == SQLITE_OK else { throw FixtureError() }
}

/// AES-128-CBC with Chromium's fixed IV of sixteen spaces and PKCS#7 padding.
private func chromiumSeal(_ plain: Data, key: Data) throws -> Data {
    let iv = [UInt8](repeating: 0x20, count: kCCBlockSizeAES128)
    var output = Data(count: plain.count + kCCBlockSizeAES128)
    var written = 0
    let status = output.withUnsafeMutableBytes { out in
        key.withUnsafeBytes { key in
            plain.withUnsafeBytes { input in
                CCCrypt(CCOperation(kCCEncrypt), CCAlgorithm(kCCAlgorithmAES), CCOptions(kCCOptionPKCS7Padding),
                        key.baseAddress, key.count, iv, input.baseAddress, input.count,
                        out.baseAddress, out.count, &written)
            }
        }
    }
    guard status == kCCSuccess else { throw FixtureError() }
    return output.prefix(written)
}

// Unix 2100-01-01T00:00:00Z and the same instant in Chromium's 1601-based microseconds.
private let unix2100: Int64 = 4_102_444_800
private let chromium2100: Int64 = (4_102_444_800 + 11_644_473_600) * 1_000_000

// MARK: - Chromium v10 decryption

@Test func chromiumKeyDerivationIsDeterministicAndRejectsEmptyPasswords() throws {
    let key = try #require(BrowserCookies.derivedKey(password: Data("fixture-safe-storage".utf8)))
    #expect(key.count == kCCKeySizeAES128)
    #expect(BrowserCookies.derivedKey(password: Data("fixture-safe-storage".utf8)) == key)
    #expect(BrowserCookies.derivedKey(password: Data("other-password".utf8)) != key)
    #expect(BrowserCookies.derivedKey(password: Data()) == nil)
}

@Test func chromiumV10ValuesStripTheSha256HostPrefixFromVersion24() throws {
    let key = try #require(BrowserCookies.derivedKey(password: Data("fixture-safe-storage".utf8)))
    let host = ".youtube.com"
    let digest = Data(SHA256.hash(data: Data(host.utf8)))
    #expect(digest.count == 32)

    // The reader passes the blob after dropping "v10", i.e. a slice with a non-zero start index.
    let blob = Data("v10".utf8) + (try chromiumSeal(digest + Data("SID-fixture".utf8), key: key))
    #expect(try BrowserCookies.decode(blob.dropFirst(3), host: host, verifyHost: true, key: key) == "SID-fixture")

    // A digest-only payload is an empty cookie value, not an error.
    let empty = try chromiumSeal(digest, key: key)
    #expect(try BrowserCookies.decode(empty, host: host, verifyHost: true, key: key) == "")

    // A value bound to another host is refused rather than returned.
    let sealed = Data(blob.dropFirst(3))
    #expect(throws: BrowserCookies.ReadError.unavailableKey) {
        try BrowserCookies.decode(sealed, host: ".evil.test", verifyHost: true, key: key)
    }
    #expect(throws: BrowserCookies.ReadError.unavailableKey) {
        try BrowserCookies.decode(sealed, host: "youtube.com", verifyHost: true, key: key)
    }
}

@Test func chromiumV10ValuesBeforeVersion24HaveNoHostPrefix() throws {
    let key = try #require(BrowserCookies.derivedKey(password: Data("fixture-safe-storage".utf8)))
    let legacy = try chromiumSeal(Data("legacy-fixture".utf8), key: key)
    #expect(try BrowserCookies.decode(legacy, host: ".youtube.com", verifyHost: false, key: key) == "legacy-fixture")
    // A version 24+ database never accepts an undigested value.
    #expect(throws: BrowserCookies.ReadError.unavailableKey) {
        try BrowserCookies.decode(legacy, host: ".youtube.com", verifyHost: true, key: key)
    }
}

@Test func chromiumV10DecryptionFailsClosedOnWrongKeysTruncationAndBadUtf8() throws {
    let key = try #require(BrowserCookies.derivedKey(password: Data("fixture-safe-storage".utf8)))
    let wrong = try #require(BrowserCookies.derivedKey(password: Data("wrong-password".utf8)))
    let host = ".youtube.com"
    let sealed = try chromiumSeal(Data(SHA256.hash(data: Data(host.utf8))) + Data("SID-fixture".utf8), key: key)

    #expect(throws: BrowserCookies.ReadError.unavailableKey) {
        try BrowserCookies.decode(sealed, host: host, verifyHost: true, key: wrong)
    }
    #expect(throws: BrowserCookies.ReadError.unavailableKey) {
        try BrowserCookies.decode(Data(sealed.dropLast()), host: host, verifyHost: true, key: key)
    }
    #expect(throws: BrowserCookies.ReadError.unavailableKey) {
        try BrowserCookies.decode(sealed, host: host, verifyHost: true, key: Data(repeating: 1, count: 7))
    }
    let binary = try chromiumSeal(Data([0xff, 0xfe, 0xfd]), key: key)
    #expect(throws: BrowserCookies.ReadError.unreadable) {
        try BrowserCookies.decode(binary, host: host, verifyHost: false, key: key)
    }
}

// MARK: - Domain validation and matching

@Test func validDomainAcceptsOnlyLowercaseMultiLabelHostnames() {
    for name in ["youtube.com", "m.youtube.com", "a-b.example.co", "xn--fiq228c.com",
                 String(repeating: "a", count: 63) + ".com"] {
        #expect(BrowserCookies.validDomain(name), "\(name) is valid")
    }
    let tooLong = Array(repeating: String(repeating: "a", count: 63), count: 4).joined(separator: ".")
    for name in ["", "localhost", "YouTube.com", ".youtube.com", "youtube.com.", "a..b", "-bad.com", "bad-.com",
                 "you tube.com", "youtube.com\n", "*.youtube.com", "youtube.com/x", "../youtube.com",
                 "youtube.com;x", "you_tube.com", String(repeating: "a", count: 64) + ".com", tooLong] {
        #expect(!BrowserCookies.validDomain(name), "\(name.debugDescription) is refused")
    }
}

@Test func cookieMatchingKeepsHostOnlyCookiesOnTheirHost() {
    func cookie(_ domain: String) -> BrowserCookie {
        BrowserCookie(domain: domain, path: "/", name: "n", value: "v", expires: 0, secure: true, httpOnly: true)
    }
    #expect(cookie(".google.com").matches("google.com"))
    #expect(cookie(".google.com").matches("flow.google.com"))
    #expect(!cookie(".google.com").matches("notgoogle.com"))
    #expect(!cookie(".google.com").matches("google.com.evil.test"))
    #expect(cookie("google.com").matches("google.com"))
    #expect(!cookie("google.com").matches("flow.google.com"))
}

@Test func cookieHeadersPreferExactHostsAndDropUnsafeOrDuplicateCookies() {
    func cookie(_ domain: String, _ name: String, _ value: String, path: String = "/") -> BrowserCookie {
        BrowserCookie(domain: domain, path: path, name: name, value: value, expires: 0, secure: true, httpOnly: true)
    }
    let jar = [
        cookie(".google.com", "Parent", "p"),
        cookie("google.com", "HostOnly", "h"),
        cookie("flow.google.com", "Exact", "e"),
        cookie(".google.com", "Exact", "parent-dup"),
        cookie(".google.com", "Semi", "has;semicolon"),
        cookie(".google.com", "Tab", "a\tb"),
        cookie(".google.com", "Line\n", "v"),
        cookie(".google.com", "Eq=uals", "v"),
        cookie(".google.com", "", "nameless"),
        cookie("flow.google.com", "Deep", "d", path: "/x"),
        cookie(".notgoogle.com", "Other", "o"),
    ]
    let headers = BrowserCookies.cookieHeaders(jar, hosts: ["flow.google.com", "google.com", "google.com",
                                                            "notgoogle.com", "unmatched.test"])
    #expect(headers == [
        "flow.google.com": "Exact=e; Parent=p",
        "google.com": "Exact=parent-dup; HostOnly=h; Parent=p",
        "notgoogle.com": "Other=o",
    ])
}

@Test func normalizeProfileDefaultsToChrome() {
    #expect(BrowserCookies.normalizeProfile(" Profile 3 \n") == "Chrome/Profile 3")
    #expect(BrowserCookies.normalizeProfile("Default") == "Chrome/Default")
    #expect(BrowserCookies.normalizeProfile("Chrome Canary/Default") == "Chrome Canary/Default")
}

// MARK: - Chrome database reads

@Test func chromeExportScopesToTheDomainAndDropsUnsafeRows() throws {
    try withTempHome { home in
        try makeChromeDatabase(at: chromeProfile(home, "Profile 3").appendingPathComponent("Network"), rows: """
            INSERT INTO cookies VALUES
                ('youtube.com', '/', 'HostOnly', 'a', '', 0, 1, 1, ''),
                ('.youtube.com', '/', 'Domain', 'b', '', 0, 1, 0, ''),
                ('m.youtube.com', '/', 'Sub', 'c', '', 0, 0, 0, ''),
                ('.youtube.com', '/', 'Future', 'g', '', \(chromium2100), 1, 1, ''),
                ('.youtube.com', '/', 'PlainWins', 'plain', x'763130deadbeef', 0, 1, 1, ''),
                ('.notyoutube.com', '/', 'Sibling', 'd', '', 0, 1, 1, ''),
                ('youtube.com.evil.test', '/', 'Suffix', 'e', '', 0, 1, 1, ''),
                ('.youtube.com', '/', 'Partitioned', 'f', '', 0, 1, 1, 'https://site.test'),
                ('.youtube.com', '/', 'Expired', 'h', '', 1, 1, 1, ''),
                ('.youtube.com', 'relative', 'NoSlash', 'i', '', 0, 1, 1, ''),
                ('.youtube.com', '/', 'Eq=uals', 'j', '', 0, 1, 1, ''),
                ('.youtube.com', '/', 'Semi;colon', 'k', '', 0, 1, 1, ''),
                ('.youtube.com', '/', 'Tab', 'x' || char(9) || 'y', '', 0, 1, 1, ''),
                ('.youtube.com', '/', '', 'nameless', '', 0, 1, 1, '');
            """)
        let rows = try BrowserCookies.exportCookies(profile: "Profile 3", domain: "youtube.com", home: home,
                                                    allowInteraction: false)
        #expect(Set(rows.map(\.name)) == ["HostOnly", "Domain", "Sub", "Future", "PlainWins"])
        let byName = Dictionary(uniqueKeysWithValues: rows.map { ($0.name, $0) })
        #expect(byName["Future"]?.expires == unix2100)
        #expect(byName["HostOnly"]?.expires == 0)
        // A plaintext value wins over the encrypted blob, so no key is ever requested.
        #expect(byName["PlainWins"]?.value == "plain")
        #expect(byName["Domain"]?.secure == true && byName["Domain"]?.httpOnly == false)
        #expect(byName["Sub"]?.secure == false)
    }
}

@Test func chromeExportRefusesUnsupportedEncryptionWhileScopedReadsSkipIt() throws {
    try withTempHome { home in
        try makeChromeDatabase(at: chromeProfile(home, "Profile 3").appendingPathComponent("Network"), rows: """
            INSERT INTO cookies VALUES
                ('.youtube.com', '/', 'SID', '', x'7632300102030405', 0, 1, 1, ''),
                ('.youtube.com', '/', 'PREF', 'plain', '', 0, 1, 1, '');
            """)
        #expect(throws: BrowserCookies.ReadError.unsupported) {
            try BrowserCookies.exportCookies(profile: "Profile 3", domain: "youtube.com", home: home,
                                             allowInteraction: false)
        }
        let scoped = try BrowserCookies.scopedCookies(for: "Profile 3", hosts: ["www.youtube.com"], home: home)
        #expect(scoped.map(\.name) == ["PREF"])
    }
}

@Test func chromeReadsValidateDomainsAndHostListsBeforeTouchingDisk() throws {
    try withTempHome { home in
        // No Chrome profile exists: any disk access would throw `missingProfile`.
        for domain in ["../../etc", "", "YouTube.com", "*.youtube.com", "youtube.com' OR 1=1 --"] {
            let exported = try BrowserCookies.exportCookies(profile: "Profile 3", domain: domain, home: home,
                                                            allowInteraction: false)
            #expect(exported.isEmpty)
        }
        let seventeen = (0..<17).map { "h\($0).example.com" }
        for hosts in [[], seventeen, ["ok.example.com", "BAD"], ["ok.example.com", "../etc"]] {
            let scoped = try BrowserCookies.scopedCookies(for: "Profile 3", hosts: hosts, home: home)
            #expect(scoped.isEmpty)
        }
        #expect(throws: BrowserCookies.ReadError.missingProfile) {
            try BrowserCookies.exportCookies(profile: "Profile 3", domain: "youtube.com", home: home,
                                             allowInteraction: false)
        }
    }
}

@Test func chromeProfilePathsRefuseTraversalAndSymlinks() throws {
    try withTempHome { home in
        let real = chromeProfile(home, "Profile 3")
        try makeChromeDatabase(at: real.appendingPathComponent("Network"), rows: """
            INSERT INTO cookies VALUES ('.youtube.com', '/', 'PREF', 'plain', '', 0, 1, 1, '');
            """)
        let manager = FileManager.default
        // Profile directory symlinked to a real profile.
        try manager.createSymbolicLink(at: chromeProfile(home, "Default"), withDestinationURL: real)
        // Cookies file symlinked into a real database.
        let linkedFile = chromeProfile(home, "Profile 4").appendingPathComponent("Network")
        try manager.createDirectory(at: linkedFile, withIntermediateDirectories: true)
        try manager.createSymbolicLink(at: linkedFile.appendingPathComponent("Cookies"),
                                       withDestinationURL: real.appendingPathComponent("Network/Cookies"))
        // Network directory symlinked to a real one.
        try manager.createDirectory(at: chromeProfile(home, "Profile 5"), withIntermediateDirectories: true)
        try manager.createSymbolicLink(at: chromeProfile(home, "Profile 5").appendingPathComponent("Network"),
                                       withDestinationURL: real.appendingPathComponent("Network"))

        #expect(try BrowserCookies.scopedCookies(for: "Profile 3", hosts: ["www.youtube.com"], home: home).count == 1)
        for profile in ["Default", "Profile 4", "Profile 5", "Chrome/Default",
                        "../../etc", "Chrome/../Profile 3", "Chrome/Profile 3/..", "Chrome//Profile 3",
                        "Firefox/Profile 3", "Chrome Beta/Default", "Chrome/Profile x", "Chrome/", "/Profile 3",
                        "Chrome/Profile 3/Network"] {
            #expect(throws: BrowserCookies.ReadError.missingProfile, "\(profile) must be refused") {
                try BrowserCookies.scopedCookies(for: profile, hosts: ["www.youtube.com"], home: home)
            }
        }
    }
}

@Test func chromeReadsLegacySchemaInTheProfileRoot() throws {
    try withTempHome { home in
        // Older Chrome: Cookies beside the profile, `secure` column, no partition key.
        try makeChromeDatabase(at: chromeProfile(home, "Profile 6"), version: 23, legacySchema: true, rows: """
            INSERT INTO cookies VALUES ('.youtube.com', '/', 'PREF', 'legacy', '', 0, 1, 0);
            """)
        let rows = try BrowserCookies.exportCookies(profile: "Profile 6", domain: "youtube.com", home: home,
                                                    allowInteraction: false)
        #expect(rows.map(\.value) == ["legacy"])
        #expect(rows.first?.secure == true)
    }
}

@Test func chromeDatabaseWithoutAVersionIsUnreadable() throws {
    try withTempHome { home in
        try makeChromeDatabase(at: chromeProfile(home, "Profile 3").appendingPathComponent("Network"), version: nil,
                               rows: "INSERT INTO cookies VALUES ('.youtube.com', '/', 'PREF', 'v', '', 0, 1, 1, '');")
        #expect(throws: BrowserCookies.ReadError.unreadable) {
            try BrowserCookies.exportCookies(profile: "Profile 3", domain: "youtube.com", home: home,
                                             allowInteraction: false)
        }
    }
}

@Test func chromeReadsStopAt2048Rows() throws {
    try withTempHome { home in
        let network = chromeProfile(home, "Profile 3").appendingPathComponent("Network")
        try makeChromeDatabase(at: network, rows: """
            WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2049)
            INSERT INTO cookies SELECT '.youtube.com', '/', 'c' || i, 'v', '', 0, 1, 1, '' FROM n;
            """)
        #expect(throws: BrowserCookies.ReadError.tooLarge) {
            try BrowserCookies.exportCookies(profile: "Profile 3", domain: "youtube.com", home: home,
                                             allowInteraction: false)
        }
        var database: OpaquePointer?
        #expect(sqlite3_open(network.appendingPathComponent("Cookies").path, &database) == SQLITE_OK)
        #expect(sqlite3_exec(database, "DELETE FROM cookies WHERE name = 'c2049';", nil, nil, nil) == SQLITE_OK)
        sqlite3_close(database)
        #expect(try BrowserCookies.exportCookies(profile: "Profile 3", domain: "youtube.com", home: home,
                                                 allowInteraction: false).count == 2048)
    }
}

// MARK: - Firefox

@Test func firefoxWithoutAProfileReturnsNoHeaders() throws {
    try withTempHome { home in
        let headers = try BrowserCookies.firefoxCookieHeaders(home: home)
        #expect(headers.isEmpty)
    }
}

@Test func firefoxRefusesARelativeProfileThatEscapesItsRoot() throws {
    try withTempHome { home in
        let support = home.appendingPathComponent("Library/Application Support")
        let root = support.appendingPathComponent("Firefox")
        try makeFirefoxDatabase(at: support.appendingPathComponent("escape"), rows: """
            INSERT INTO moz_cookies VALUES ('.chatgpt.com', '/', 'Session', 'escaped', 9999999999, 1, 1, '');
            """)
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        try Data("""
            [Install123]
            Default=../escape
            [Profile0]
            IsRelative=1
            Path=../escape
            """.utf8).write(to: root.appendingPathComponent("profiles.ini"))
        #expect(try BrowserCookies.firefoxCookieHeaders(home: home).isEmpty)
    }
}

@Test func firefoxFallbackSkipsSymlinkedDatabasesAndScopesRows() throws {
    try withTempHome { home in
        let profiles = home.appendingPathComponent("Library/Application Support/Firefox/Profiles")
        let real = profiles.appendingPathComponent("b.default")
        try makeFirefoxDatabase(at: real, rows: """
            INSERT INTO moz_cookies VALUES
                ('.chatgpt.com', '/', 'Session', 'live', 9999999999, 1, 1, ''),
                ('.chatgpt.com', '/', 'Old', 'expired', 1, 1, 1, ''),
                ('.chatgpt.com', '/deep', 'Deep', 'path', 9999999999, 1, 1, ''),
                ('grok.com', '/', 'Host', 'only', 9999999999, 1, 1, ''),
                ('.grok.com', '/', 'Container', 'boxed', 9999999999, 1, 1, '^userContextId=2'),
                ('.evil.test', '/', 'Other', 'nope', 9999999999, 1, 1, '');
            """)
        // "a.default" sorts first but only holds a symlink, so the fallback must skip it.
        let linked = profiles.appendingPathComponent("a.default")
        try FileManager.default.createDirectory(at: linked, withIntermediateDirectories: true)
        try FileManager.default.createSymbolicLink(at: linked.appendingPathComponent("cookies.sqlite"),
                                                   withDestinationURL: real.appendingPathComponent("cookies.sqlite"))
        #expect(try BrowserCookies.firefoxCookieHeaders(home: home) == ["chatgpt.com": "Session=live", "grok.com": "Host=only"])
    }
}
