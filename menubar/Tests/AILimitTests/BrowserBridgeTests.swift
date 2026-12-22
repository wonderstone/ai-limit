import Darwin
import Foundation
import Testing
@testable import AILimit

@Suite(.serialized)
struct BrowserBridgeTests {
    private static let failed = BrowserBridge.Result(ok: false, pages: nil)

    private func makeRoot() throws -> URL {
        let root = FileManager.default.temporaryDirectory
            .appendingPathComponent("ai-limit-bridge-test-" + UUID().uuidString, isDirectory: true)
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        return root
    }

    /// Writes an executable `/bin/sh` stub helper (no Python) into `root`.
    private func stub(_ body: String, in root: URL) throws -> URL {
        let script = root.appendingPathComponent("bridge-stub")
        try Data(("#!/bin/sh\n" + body + "\n").utf8).write(to: script)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: script.path)
        return script
    }

    /// Default timeout is loose: first exec of a fresh script can take ~0.4s on macOS.
    private func bridge(_ executable: URL, root: URL, timeout: TimeInterval = 5) -> BrowserBridge {
        BrowserBridge(bundleURL: root,
                      requireInstalledBundle: false,
                      executableURL: executable,
                      readTimeout: timeout,
                      configDirectory: root.appendingPathComponent("config", isDirectory: true),
                      profileProvider: { _, _ in [] })
    }

    private func pid(in file: URL) throws -> pid_t {
        let text = try String(contentsOf: file, encoding: .utf8).trimmingCharacters(in: .whitespacesAndNewlines)
        return try #require(pid_t(text))
    }

    private func isGone(_ pid: pid_t) -> Bool {
        kill(pid, 0) == -1 && errno == ESRCH
    }

    @Test func defaultBridgeOnlyRunsFromInstalledApp() async {
        #expect(Bundle.main.bundleURL.path != "/Applications/ai-limit.app")
        #expect(await BrowserBridge().refresh(force: false) == nil)
    }

    @Test func lineProtocolRoundTripReusesRunningHelper() async throws {
        let root = try makeRoot()
        defer { try? FileManager.default.removeItem(at: root) }
        let pidFile = root.appendingPathComponent("pid")
        let script = try stub("""
        echo $$ > '\(pidFile.path)'
        n=0
        while IFS= read -r line; do
          n=$((n+1))
          case "$line" in *'"force":true'*) ;; *) echo '{"ok":false}'; continue ;; esac
          if [ "$n" -eq 1 ]; then echo '{"ok":true,"pages":{"openai":true}}'
          else echo '{"ok":true,"pages":{"openai":true,"reused":true}}'; fi
        done
        """, in: root)
        let bridge = bridge(script, root: root)

        #expect(await bridge.refresh(force: true) == .init(ok: true, pages: ["openai": true]))
        let first = try pid(in: pidFile)
        #expect(await bridge.refresh(force: true) == .init(ok: true, pages: ["openai": true, "reused": true]))
        #expect(try pid(in: pidFile) == first)
    }

    @Test func hungHelperTimesOutIsReapedAndRecovers() async throws {
        let root = try makeRoot()
        defer { try? FileManager.default.removeItem(at: root) }
        let pidFile = root.appendingPathComponent("pid")
        let marker = root.appendingPathComponent("hung-once")
        let script = try stub("""
        echo $$ > '\(pidFile.path)'
        if [ ! -e '\(marker.path)' ]; then
          : > '\(marker.path)'
          exec sleep 30
        fi
        while IFS= read -r line; do echo '{"ok":true,"pages":{"openai":true}}'; done
        """, in: root)
        let bridge = bridge(script, root: root, timeout: 1.0)

        let clock = ContinuousClock()
        let started = clock.now
        #expect(await bridge.refresh(force: false) == Self.failed)
        #expect(clock.now - started < .milliseconds(1500))
        #expect(isGone(try pid(in: pidFile)))

        #expect(await bridge.refresh(force: false) == .init(ok: true, pages: ["openai": true]))
    }

    @Test func helperIgnoringSIGTERMIsKilled() async throws {
        let root = try makeRoot()
        defer { try? FileManager.default.removeItem(at: root) }
        let pidFile = root.appendingPathComponent("pid")
        let script = try stub("""
        trap '' TERM
        echo $$ > '\(pidFile.path)'
        while :; do sleep 1; done
        """, in: root)
        // Generous timeout: a brand-new script can take a moment to exec, and the
        // trap must be installed before the bridge sends SIGTERM.
        let bridge = bridge(script, root: root, timeout: 1.5)

        #expect(await bridge.refresh(force: false) == Self.failed)
        #expect(isGone(try pid(in: pidFile)))
    }

    @Test(arguments: [
        "read -r line; printf '%600s\\n' x",
        "read -r line; echo 'not json'",
        "exit 0",
    ])
    func badRepliesResetAndFailClosed(body: String) async throws {
        let root = try makeRoot()
        defer { try? FileManager.default.removeItem(at: root) }
        let pidFile = root.appendingPathComponent("pid")
        let script = try stub("echo $$ > '\(pidFile.path)'\n" + body, in: root)
        let bridge = bridge(script, root: root, timeout: 2)

        #expect(await bridge.refresh(force: false) == Self.failed)
        #expect(isGone(try pid(in: pidFile)))
        // A fresh helper is started on the next call rather than reusing a broken one.
        try FileManager.default.removeItem(at: pidFile)
        #expect(await bridge.refresh(force: false) == Self.failed)
        #expect(FileManager.default.fileExists(atPath: pidFile.path))
    }

    @Test func billingBindingsAreBoundedAndSymlinkSafe() async throws {
        let root = try makeRoot()
        defer { try? FileManager.default.removeItem(at: root) }
        let dir = root.appendingPathComponent("config/ai-limit", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let file = dir.appendingPathComponent("api-credit-profiles.json")
        let bridge = bridge(URL(fileURLWithPath: "/usr/bin/false"), root: root)

        #expect(await bridge.billingBindings().isEmpty)

        try Data(#"{"claude":{"profile":"Default","organization_id":"org-1"},"google":{"profile":"Profile 2","reuse_platform_session":true}}"#.utf8)
            .write(to: file)
        let bindings = await bridge.billingBindings()
        #expect(bindings["claude"] == .init(profile: "Default", organization_id: "org-1", reuse_platform_session: nil))
        #expect(bindings["google"] == .init(profile: "Profile 2", organization_id: nil, reuse_platform_session: true))

        let padded = #"{"claude":{"profile":"Default","organization_id":"org-1"}}"# + String(repeating: " ", count: 16_400)
        try Data(padded.utf8).write(to: file)
        #expect(await bridge.billingBindings().isEmpty)

        try FileManager.default.removeItem(at: file)
        let target = root.appendingPathComponent("elsewhere.json")
        try Data(#"{"claude":{"profile":"Default","organization_id":"org-1"}}"#.utf8).write(to: target)
        try FileManager.default.createSymbolicLink(at: file, withDestinationURL: target)
        #expect(await bridge.billingBindings().isEmpty)
    }
}
