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

    // MARK: - #41 self-contained coverage (temp home only; never real Chrome/Firefox/Keychain)

    private let neverCalled: (String, String) throws -> [BrowserCookie] = { _, _ in
        XCTFail("Refused export must never access the browser")
        return []
    }

    private func configURL(_ home: URL) -> URL {
        home.appendingPathComponent(".config/ai-limit/cookie-export.json")
    }

    private func decodeConfig(_ json: String) throws -> CookieExport.Config {
        try JSONDecoder().decode(CookieExport.Config.self, from: Data(json.utf8))
    }

    private func refusal(_ run: () throws -> Void) -> String? {
        do {
            try run()
            return nil
        } catch let error as CookieExport.Refusal {
            return error.reason
        } catch {
            return "unexpected"
        }
    }

    func testUnreadableConfigFailsClosedBeforeSource() throws {
        try withHome { home, secrets in
            let job = CookieExport.Job(profile: "Profile 3", domain: "youtube.com",
                                       out: secrets.appendingPathComponent("c.txt").path)
            let config = configURL(home)
            for broken in ["{not json", #"{"domains":"youtube.com"}"#, #"{"profiles":[1]}"#,
                           #"{"schedule":{"enabled":"yes"}}"#] {
                try Data(broken.utf8).write(to: config)
                let receipt = CookieExport.export(job, home: home, trigger: "manual", source: neverCalled)
                XCTAssertEqual(receipt.reason, "config_unreadable", broken)
                XCTAssertEqual(receipt.exit_code, 2)
                XCTAssertFalse(receipt.ok)
                XCTAssertFalse(receipt.wrote)
            }

            try Data(#"{"profiles":["Profile 3"],"output_dirs":["~/secrets"]}"#.utf8).write(to: config)
            XCTAssertEqual(chmod(config.path, 0o666), 0)
            XCTAssertEqual(CookieExport.export(job, home: home, trigger: "manual", source: neverCalled).reason,
                           "config_unreadable")
            XCTAssertThrowsError(try CookieExport.loadConfig(home: home))

            try FileManager.default.removeItem(at: config)
            let real = home.appendingPathComponent("real-config.json")
            try Data(#"{"profiles":["Profile 3"],"output_dirs":["~/secrets"]}"#.utf8).write(to: real)
            try FileManager.default.createSymbolicLink(at: config, withDestinationURL: real)
            XCTAssertEqual(CookieExport.export(job, home: home, trigger: "manual", source: neverCalled).reason,
                           "config_unreadable")

            // A missing config uses safe defaults: youtube.com only, but no profile is allowlisted.
            try FileManager.default.removeItem(at: config)
            let defaults = try CookieExport.loadConfig(home: home)
            XCTAssertNil(defaults.profiles)
            XCTAssertNil(defaults.schedule)
            XCTAssertEqual(CookieExport.export(job, home: home, trigger: "manual", source: neverCalled).reason,
                           "profile_not_allowlisted")
        }
    }

    func testConfigParsesScheduleAndAllowlistsProfiles() throws {
        try withHome { home, secrets in
            try Data("""
                {"profiles":["Profile 3"],"output_dirs":["~/secrets"],
                 "schedule":{"enabled":true,"interval_hours":12,
                   "jobs":[{"profile":"Profile 3","domain":"youtube.com","out":"~/secrets/c.txt"}]}}
                """.utf8).write(to: configURL(home))
            let config = try CookieExport.loadConfig(home: home)
            XCTAssertEqual(config.profiles, ["Profile 3"])
            XCTAssertEqual(config.schedule?.enabled, true)
            XCTAssertEqual(config.schedule?.interval_hours, 12)
            XCTAssertEqual(config.schedule?.jobs?.first?.out, "~/secrets/c.txt")

            let other = CookieExport.Job(profile: "Profile 9", domain: "youtube.com",
                                         out: secrets.appendingPathComponent("c.txt").path)
            let receipt = CookieExport.export(other, home: home, trigger: "schedule", source: neverCalled)
            XCTAssertEqual(receipt.reason, "profile_not_allowlisted")
            XCTAssertEqual(receipt.profile, "Chrome/Profile 9")
            XCTAssertEqual(receipt.trigger, "schedule")
            XCTAssertEqual(receipt.out, other.out)
        }
    }

    func testDomainRulesNormalizeDeduplicateAndRejectInvalidRules() throws {
        let config = try decodeConfig("""
            {"domains":["Example.com"," .other.org","youtube.com"],
             "domain_rules":{".Example.com":{"required_any":[]},
                             "example.com":{"required_any":[["auth","token"]],"min_cookies":2},
                             "other.org":{"required_any":[["ok"]],"min_cookies":0}}}
            """)
        let rule = try config.rule(for: "example.com")
        XCTAssertEqual(rule.required_any, [["auth", "token"]])
        XCTAssertEqual(rule.min_cookies, 2)
        XCTAssertEqual(try config.rule(for: "youtube.com").min_cookies, 5)
        XCTAssertEqual(refusal { _ = try config.rule(for: "other.org") }, "domain_has_no_auth_rule")
        XCTAssertEqual(refusal { _ = try config.rule(for: "Example.com") }, "domain_not_allowlisted")
        XCTAssertEqual(refusal { _ = try config.rule(for: "bad_domain!") }, "domain_not_allowlisted")
        XCTAssertEqual(refusal { _ = try config.rule(for: "missing.net") }, "domain_not_allowlisted")

        let defaults = try decodeConfig("{}")
        XCTAssertEqual(try defaults.rule(for: "youtube.com").required_any.count, 2)
        XCTAssertEqual(refusal { _ = try decodeConfig(#"{"domains":[]}"#).rule(for: "youtube.com") },
                       "domain_not_allowlisted")
        XCTAssertEqual(refusal { _ = try decodeConfig(#"{"domains":["example.com"]}"#).rule(for: "example.com") },
                       "domain_has_no_auth_rule")

        for invalid in [#"[]"#, #"[[]]"#, #"[["  "]]"#, #"[["a"],[]]"#] {
            let json = #"{"domains":["example.com"],"domain_rules":{"example.com":{"required_any":\#(invalid)}}}"#
            XCTAssertEqual(refusal { _ = try decodeConfig(json).rule(for: "example.com") },
                           "domain_has_no_auth_rule", invalid)
        }
    }

    func testOutputPathRefusalsNeverTouchTheBrowser() throws {
        try withHome { home, secrets in
            let open = secrets.appendingPathComponent("open", isDirectory: true)
            try FileManager.default.createDirectory(at: open, withIntermediateDirectories: true)
            XCTAssertEqual(chmod(open.path, 0o777), 0)
            let directoryTarget = secrets.appendingPathComponent("folder", isDirectory: true)
            try FileManager.default.createDirectory(at: directoryTarget, withIntermediateDirectories: true)
            let outside = home.appendingPathComponent("outside", isDirectory: true)
            try FileManager.default.createDirectory(at: outside, withIntermediateDirectories: true)

            let cases: [(String, String)] = [
                ("relative/cookies.txt", "output_not_absolute"),
                (secrets.appendingPathComponent(".hidden").path, "output_name_reserved"),
                (secrets.appendingPathComponent("cookies.txt.prev").path, "output_name_reserved"),
                (secrets.appendingPathComponent("cookies.tmp").path, "output_name_reserved"),
                (secrets.path + "/bad\u{0}name.txt", "output_name_reserved"),
                ("~/secrets/missing/deeper/cookies.txt", "output_dir_missing"),
                (outside.appendingPathComponent("cookies.txt").path, "output_dir_not_allowlisted"),
                (open.appendingPathComponent("cookies.txt").path, "output_dir_group_or_world_writable"),
                (directoryTarget.path, "output_not_regular_file"),
            ]
            for (out, reason) in cases {
                let job = CookieExport.Job(profile: "Profile 3", domain: "youtube.com", out: out)
                let receipt = CookieExport.export(job, home: home, trigger: "manual", source: neverCalled)
                XCTAssertEqual(receipt.reason, reason, out)
                XCTAssertEqual(receipt.exit_code, 2, out)
                XCTAssertFalse(receipt.wrote, out)
            }

            // Allowlist entries that are relative or contain NUL never match.
            let config = try decodeConfig(#"{"profiles":["Profile 3"],"output_dirs":["secrets","/tmp\u0000x"]}"#)
            let job = CookieExport.Job(profile: "Profile 3", domain: "youtube.com",
                                       out: secrets.appendingPathComponent("cookies.txt").path)
            XCTAssertEqual(CookieExport.export(job, home: home, trigger: "manual", config: config,
                                               source: neverCalled).reason, "output_dir_not_allowlisted")
            XCTAssertFalse(FileManager.default.fileExists(atPath: open.appendingPathComponent("cookies.txt").path))
        }
    }

    func testSourceErrorsMapToStableReasonsAndExitCodes() throws {
        struct Opaque: Error {}
        try withHome { home, secrets in
            let output = secrets.appendingPathComponent("cookies.txt")
            let job = CookieExport.Job(profile: "Profile 3", domain: "youtube.com", out: output.path)
            let cases: [(any Error, String, Int32)] = [
                (BrowserCookies.ReadError.missingProfile, "profile_not_found", 2),
                (BrowserCookies.ReadError.locked, "cookie_db_locked", 4),
                (BrowserCookies.ReadError.denied, "permission_denied", 4),
                (BrowserCookies.ReadError.unavailableKey, "browser_key_unavailable", 4),
                (Opaque(), "source_error", 4),
            ]
            for (error, reason, code) in cases {
                let receipt = CookieExport.export(job, home: home, trigger: "manual") { _, _ in throw error }
                XCTAssertEqual(receipt.reason, reason)
                XCTAssertEqual(receipt.exit_code, code)
                XCTAssertTrue(receipt.out.hasSuffix("/secrets/cookies.txt"))
                XCTAssertFalse(FileManager.default.fileExists(atPath: output.path))
            }
        }
    }

    func testJarValidationRefusesEmptySmallAndUnsafeJars() throws {
        try withHome { home, secrets in
            let output = secrets.appendingPathComponent("cookies.txt")
            let job = CookieExport.Job(profile: "Profile 3", domain: "youtube.com", out: output.path)
            func run(_ cookies: [BrowserCookie]) -> CookieExport.Receipt {
                CookieExport.export(job, home: home, trigger: "manual") { _, _ in cookies }
            }
            let empty = run([])
            XCTAssertEqual(empty.reason, "jar_empty")
            XCTAssertEqual(empty.exit_code, 3)
            XCTAssertEqual(empty.auth_groups, "0/2")

            let offDomain = run([
                cookie("SID", "x", ".notyoutube.com"),
                BrowserCookie(domain: ".youtube.com", path: "/", name: "SID", value: "x", expires: 1, secure: true, httpOnly: true),
                cookie("", "nameless"),
            ])
            XCTAssertEqual(offDomain.reason, "jar_empty")
            XCTAssertEqual(offDomain.cookie_count, 0)

            let small = run([cookie("SID"), cookie("SAPISID")])
            XCTAssertEqual(small.reason, "jar_too_small")
            XCTAssertEqual(small.exit_code, 3)
            XCTAssertEqual(small.auth_groups, "2/2")
            XCTAssertEqual(small.cookie_count, 2)

            let halfAuth = run([cookie("SID"), cookie("A"), cookie("B"), cookie("C"), cookie("D")])
            XCTAssertEqual(halfAuth.reason, "jar_missing_auth_cookies")
            XCTAssertEqual(halfAuth.auth_groups, "1/2")

            let unsafe = run(jar + [cookie("TAB", "a\tb")])
            XCTAssertEqual(unsafe.reason, "cookie_field_has_control_char")
            XCTAssertEqual(unsafe.exit_code, 3)
            XCTAssertFalse(unsafe.wrote)
            XCTAssertFalse(FileManager.default.fileExists(atPath: output.path))
        }
    }

    func testCustomDomainFirstExportWritesNetscapeWithoutBackup() throws {
        try withHome { home, secrets in
            let config = try decodeConfig("""
                {"domains":["example.com"],"profiles":["Chrome/Profile 3"],"output_dirs":["~/secrets"],
                 "domain_rules":{"example.com":{"required_any":[["token"]],"min_cookies":2}}}
                """)
            let job = CookieExport.Job(profile: " Profile 3 ", domain: " .Example.COM ", out: "~/secrets/example.txt")
            let future = Int64(Date().timeIntervalSince1970) + 86_400
            let receipt = CookieExport.export(job, home: home, trigger: "manual", config: config) { profile, domain in
                XCTAssertEqual(profile, "Chrome/Profile 3")
                XCTAssertEqual(domain, "example.com")
                return [
                    BrowserCookie(domain: "example.com", path: "", name: "token", value: "t", expires: future,
                                  secure: false, httpOnly: false),
                    BrowserCookie(domain: "api.example.com", path: "/v1", name: "aux", value: "", expires: 0,
                                  secure: true, httpOnly: false),
                    BrowserCookie(domain: ".evil-example.com", path: "/", name: "token", value: "x", expires: 0,
                                  secure: true, httpOnly: true),
                ]
            }
            XCTAssertTrue(receipt.ok, receipt.reason)
            XCTAssertEqual(receipt.reason, "exported")
            XCTAssertEqual(receipt.exit_code, 0)
            XCTAssertEqual(receipt.domain, "example.com")
            XCTAssertEqual(receipt.profile, "Chrome/Profile 3")
            XCTAssertEqual(receipt.cookie_count, 2)
            XCTAssertEqual(receipt.auth_groups, "1/1")
            XCTAssertTrue(receipt.wrote)
            XCTAssertFalse(receipt.kept_prev)
            XCTAssertTrue(receipt.out.hasPrefix("/"))
            XCTAssertTrue(receipt.out.hasSuffix("/secrets/example.txt"))

            let output = secrets.appendingPathComponent("example.txt")
            let lines = String(decoding: try Data(contentsOf: output), as: UTF8.self).split(separator: "\n")
            XCTAssertEqual(lines.first, "# Netscape HTTP Cookie File")
            XCTAssertEqual(Array(lines.suffix(2)), [
                "api.example.com\tFALSE\t/v1\tTRUE\t0\taux\t",
                "example.com\tFALSE\t/\tFALSE\t\(future)\ttoken\tt",
            ])
            XCTAssertFalse(FileManager.default.fileExists(atPath: output.path + ".prev"))
            let leftovers = try FileManager.default.contentsOfDirectory(atPath: secrets.path).filter { $0.hasSuffix(".tmp") }
            XCTAssertEqual(leftovers, [])

            let json = try JSONSerialization.jsonObject(with: JSONEncoder().encode(receipt)) as? [String: Any]
            XCTAssertEqual(Set(json?.keys.map { $0 } ?? []), [
                "at", "ok", "reason", "domain", "profile", "out", "cookie_count", "auth_groups",
                "wrote", "kept_prev", "exit_code", "trigger",
            ])
        }
    }

    func testRunCLIRejectsBadArgumentsWithoutExporting() {
        XCTAssertNil(CookieExport.runCLI([]))
        XCTAssertNil(CookieExport.runCLI(["status"]))
        XCTAssertEqual(CookieExport.runCLI(["export-cookies", "--help"]), 0)
        XCTAssertEqual(CookieExport.runCLI(["export-cookies", "-h"]), 0)
        let invalid: [[String]] = [
            ["export-cookies"],
            ["export-cookies", "--profile", "Profile 3"],
            ["export-cookies", "--profile", "Profile 3", "--domain", "youtube.com"],
            ["export-cookies", "--bogus", "x"],
            ["export-cookies", "--profile", "A", "--profile", "B"],
            ["export-cookies", "--profile", "--domain", "youtube.com"],
            ["export-cookies", "--profile"],
            ["export-cookies", "--help", "--profile", "x"],
        ]
        for args in invalid {
            XCTAssertEqual(CookieExport.runCLI(args), 2, args.joined(separator: " "))
        }
    }
}
