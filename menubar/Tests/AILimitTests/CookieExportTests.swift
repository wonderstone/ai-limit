import Darwin
import Foundation
import SQLite3
import XCTest
@testable import AILimit

final class CookieExportTests: XCTestCase {
    private func withHome(_ run: (URL, URL) throws -> Void) throws {
        let root = FileManager.default.temporaryDirectory
            .appendingPathComponent("ai-limit-cookie-test-" + UUID().uuidString, isDirectory: true)
        let secrets = root.appendingPathComponent("secrets", isDirectory: true)
        let config = root.appendingPathComponent(".config/ai-limit", isDirectory: true)
        try FileManager.default.createDirectory(at: secrets, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        defer { try? FileManager.default.removeItem(at: root) }
        try FileManager.default.createDirectory(at: config, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        try Data(#"{"profiles":["Profile 3"],"output_dirs":["~/secrets"]}"#.utf8)
            .write(to: config.appendingPathComponent("cookie-export.json"))
        try run(root, secrets)
    }

    private func cookie(_ name: String, _ value: String = "fixture-value", _ domain: String = ".youtube.com") -> BrowserCookie {
        BrowserCookie(domain: domain, path: "/", name: name, value: value, expires: 0, secure: true, httpOnly: true)
    }

    private var jar: [BrowserCookie] {
        [cookie("SID"), cookie("SAPISID"), cookie("PREF"), cookie("LOGIN_INFO"), cookie("YSC")]
    }

    func testWritesPrivateBackupAndRejectsDegradedJar() throws {
        try withHome { home, secrets in
            let output = secrets.appendingPathComponent("cookies.txt")
            let backup = secrets.appendingPathComponent("cookies.txt.prev")
            try Data("old".utf8).write(to: output)
            let job = CookieExport.Job(profile: "Profile 3", domain: "youtube.com", out: output.path)
            let receipt = CookieExport.export(job, home: home, trigger: "manual") { profile, domain in
                XCTAssertEqual(profile, "Chrome/Profile 3")
                XCTAssertEqual(domain, "youtube.com")
                return jar + [cookie("SIBLING", "other-origin", ".notyoutube.com")]
            }
            XCTAssertTrue(receipt.ok)
            XCTAssertTrue(receipt.kept_prev)
            XCTAssertEqual(receipt.auth_groups, "2/2")
            XCTAssertEqual(receipt.cookie_count, 5)
            XCTAssertEqual(try Data(contentsOf: backup), Data("old".utf8))
            let contents = try Data(contentsOf: output)
            let text = String(decoding: contents, as: UTF8.self)
            XCTAssertTrue(text.contains("#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t0\tSID\tfixture-value"))
            XCTAssertFalse(text.contains("other-origin"))
            let receiptData = try JSONEncoder().encode(receipt)
            XCTAssertFalse(String(decoding: receiptData, as: UTF8.self).contains("fixture-value"))
            for file in [output, backup] {
                let attributes = try FileManager.default.attributesOfItem(atPath: file.path)
                XCTAssertEqual(attributes[.posixPermissions] as? Int, 0o600)
            }

            let degraded = CookieExport.export(job, home: home, trigger: "manual") { _, _ in
                [cookie("SID", ""), cookie("SAPISID"), cookie("PREF"), cookie("LOGIN_INFO"), cookie("YSC")]
            }
            XCTAssertEqual(degraded.exit_code, 3)
            XCTAssertEqual(degraded.reason, "jar_missing_auth_cookies")
            XCTAssertEqual(try Data(contentsOf: output), contents)
        }
    }

    func testRefusesSymlinkAndUnlistedDomainBeforeSource() throws {
        try withHome { home, secrets in
            let output = secrets.appendingPathComponent("cookies.txt")
            let target = home.appendingPathComponent("elsewhere.txt")
            try Data("untouched".utf8).write(to: target)
            try FileManager.default.createSymbolicLink(at: output, withDestinationURL: target)
            let job = CookieExport.Job(profile: "Profile 3", domain: "youtube.com", out: output.path)
            let outside = CookieExport.Job(profile: "Profile 3", domain: "example.com", out: target.path)
            let unexpected: (String, String) throws -> [BrowserCookie] = { _, _ in
                XCTFail("Denied export must never access the browser")
                return []
            }
            XCTAssertEqual(CookieExport.export(job, home: home, trigger: "manual", source: unexpected).reason,
                           "output_is_symlink")
            XCTAssertEqual(CookieExport.export(outside, home: home, trigger: "manual", source: unexpected).reason,
                           "domain_not_allowlisted")
            XCTAssertEqual(try Data(contentsOf: target), Data("untouched".utf8))
        }
    }

    func testChromeDatabaseScopesUnpartitionedCookiesToTheirHosts() throws {
        try withHome { home, _ in
            let folder = home.appendingPathComponent("Library/Application Support/Google/Chrome/Profile 3/Network")
            try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
            var database: OpaquePointer?
            XCTAssertEqual(sqlite3_open(folder.appendingPathComponent("Cookies").path, &database), SQLITE_OK)
            defer { sqlite3_close(database) }
            let sql = """
                CREATE TABLE meta (key TEXT, value TEXT);
                INSERT INTO meta VALUES ('version', '24');
                CREATE TABLE cookies (
                    host_key TEXT, path TEXT, name TEXT, value TEXT, encrypted_value BLOB,
                    expires_utc INTEGER, is_secure INTEGER, is_httponly INTEGER, top_frame_site_key TEXT
                );
                INSERT INTO cookies VALUES
                    ('.google.com', '/', 'Parent', 'parent-fixture', '', 0, 1, 1, ''),
                    ('google.com', '/', 'HostOnly', 'host-only-fixture', '', 0, 1, 1, ''),
                    ('flow.google.com', '/', 'Exact', 'exact-fixture', '', 0, 1, 1, ''),
                    ('flow.google.com', '/other', 'OtherPath', 'path-fixture', '', 0, 1, 1, ''),
                    ('flow.google.com', '/', 'Unsupported', '', x'7632300000', 0, 1, 1, ''),
                    ('.notgoogle.com', '/', 'OtherHost', 'sibling-fixture', '', 0, 1, 1, ''),
                    ('.google.com', '/', 'Expired', 'expired-fixture', '', 1, 1, 1, ''),
                    ('flow.google.com', '/', 'Partitioned', 'partition-fixture', '', 0, 1, 1, 'https://site.test');
                """
            XCTAssertEqual(sqlite3_exec(database, sql, nil, nil, nil), SQLITE_OK)
            let hosts = ["flow.google.com", "accounts.google.com"]
            let rows = try BrowserCookies.scopedCookies(for: "Profile 3", hosts: hosts, home: home)
            XCTAssertEqual(Set(rows.map(\.name)), ["Parent", "Exact", "OtherPath"])
            let headers = BrowserCookies.cookieHeaders(rows, hosts: hosts)
            XCTAssertEqual(headers["flow.google.com"], "Exact=exact-fixture; Parent=parent-fixture")
            XCTAssertEqual(headers["accounts.google.com"], "Parent=parent-fixture")
        }
    }

    func testFirefoxUsesItsDefaultProfileAndKeepsContainerCookiesSeparate() throws {
        try withHome { home, _ in
            let root = home.appendingPathComponent("Library/Application Support/Firefox")
            let folder = root.appendingPathComponent("Profiles/active.default-release")
            try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
            let config = """
                [Install123]
                Default=Profiles/active.default-release
                [Profile0]
                Default=1
                IsRelative=1
                Path=Profiles/inactive
                [Profile1]
                IsRelative=1
                Path=Profiles/active.default-release
                """
            try Data(config.utf8).write(to: root.appendingPathComponent("profiles.ini"))
            var database: OpaquePointer?
            XCTAssertEqual(sqlite3_open(folder.appendingPathComponent("cookies.sqlite").path, &database), SQLITE_OK)
            defer { sqlite3_close(database) }
            let sql = """
                CREATE TABLE moz_cookies (
                    host TEXT, path TEXT, name TEXT, value TEXT, expiry INTEGER, isSecure INTEGER,
                    isHttpOnly INTEGER, originAttributes TEXT
                );
                INSERT INTO moz_cookies VALUES
                    ('.chatgpt.com', '/', 'Session', 'codex-fixture', 9999999999, 1, 1, ''),
                    ('.grok.com', '/', 'Session', 'grok-fixture', 9999999999, 1, 1, ''),
                    ('.grok.com', '/', 'Container', 'container-fixture', 9999999999, 1, 1, '^userContextId=1'),
                    ('.platform.claude.com', '/', 'Session', 'claude-fixture', 9999999999, 1, 1, '');
                """
            XCTAssertEqual(sqlite3_exec(database, sql, nil, nil, nil), SQLITE_OK)
            XCTAssertEqual(try BrowserCookies.firefoxCookieHeaders(home: home),
                           ["chatgpt.com": "Session=codex-fixture", "grok.com": "Session=grok-fixture"])
        }
    }
}
