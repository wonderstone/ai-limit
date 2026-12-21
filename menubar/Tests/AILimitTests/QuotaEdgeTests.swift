import Darwin
import Foundation
import Testing
@testable import AILimit

// MARK: - JSONValue.number / JSONValue.date

@Test func jsonNumberRejectsNonFiniteValuesAndParsesTrimmedStrings() {
    #expect(JSONValue.number(42.5).number == 42.5)
    #expect(JSONValue.string(" 37 ").number == 37)
    #expect(JSONValue.number(.nan).number == nil)
    #expect(JSONValue.number(.infinity).number == nil)
    #expect(JSONValue.number(-.infinity).number == nil)
    for text in ["NaN", "nan", "inf", "Infinity", "-Infinity"] {
        #expect(JSONValue.string(text).number == nil, "\(text) must not surface as a number")
    }
    #expect(JSONValue.string("12abc").number == nil)
    #expect(JSONValue.string("").number == nil)
    #expect(JSONValue.bool(true).number == nil)
    #expect(JSONValue.null.number == nil)
}

@Test func jsonDateAcceptsIsoWithAndWithoutFractionsAndOffsets() throws {
    // 100_000 s after the epoch is 1970-01-02T03:46:40Z.
    let plain = try #require(JSONValue.string("1970-01-02T03:46:40Z").date)
    #expect(plain.timeIntervalSince1970 == 100_000)
    let fractional = try #require(JSONValue.string("1970-01-02T03:46:40.250Z").date)
    #expect(abs(fractional.timeIntervalSince1970 - 100_000.25) < 0.001)
    let offset = try #require(JSONValue.string("1970-01-02T11:46:40+08:00").date)
    #expect(offset == plain)

    let modern = try #require(JSONValue.string("2026-12-21T12:00:00Z").date)
    let modernFraction = try #require(JSONValue.string("2026-12-21T12:00:00.123Z").date)
    #expect(abs(modernFraction.timeIntervalSince(modern) - 0.123) < 0.001)
}

@Test func jsonDateAcceptsUnixEpochNumbersAndStrings() {
    #expect(JSONValue.number(1_700_000_000).date == Date(timeIntervalSince1970: 1_700_000_000))
    #expect(JSONValue.number(1_700_000_000.5).date == Date(timeIntervalSince1970: 1_700_000_000.5))
    #expect(JSONValue.string("1700000000").date == Date(timeIntervalSince1970: 1_700_000_000))
    #expect(JSONValue.string(" 1700000000 ").date == Date(timeIntervalSince1970: 1_700_000_000))
    // Largest accepted instant is the second before year 10000.
    #expect(JSONValue.number(253_402_300_799).date == Date(timeIntervalSince1970: 253_402_300_799))
    #expect(JSONValue.number(1).date == Date(timeIntervalSince1970: 1))
}

@Test func jsonDateRejectsOutOfRangeMalformedAndNonFiniteValues() {
    for value in [0, -1, -1_700_000_000, 253_402_300_800, 1e300] as [Double] {
        #expect(JSONValue.number(value).date == nil, "epoch \(value) must be rejected")
    }
    #expect(JSONValue.number(.nan).date == nil)
    #expect(JSONValue.number(.infinity).date == nil)
    for text in ["0", "-5", "253402300800", "NaN", "Infinity", "", "not a date",
                 "2026-12-21", "12:00:00Z"] {
        #expect(JSONValue.string(text).date == nil, "\(text.debugDescription) must not parse as a date")
    }
    #expect(JSONValue.null.date == nil)
    #expect(JSONValue.bool(true).date == nil)
    #expect(JSONValue.object([:]).date == nil)
    #expect(JSONValue.array([.number(1_700_000_000)]).date == nil)
}

@Test func jsonDateDecodesMixedWireValues() throws {
    let record = try JSONDecoder().decode(Record.self, from: Data("""
    {"epoch":1700000000,"text":"1700000000","iso":"2023-11-14T22:13:20Z","bad":"soon","zero":0,"none":null}
    """.utf8))
    let expected = Date(timeIntervalSince1970: 1_700_000_000)
    #expect(record["epoch"]?.date == expected)
    #expect(record["text"]?.date == expected)
    #expect(record["iso"]?.date == expected)
    #expect(record["bad"]?.date == nil)
    #expect(record["zero"]?.date == nil)
    #expect(record["none"]?.date == nil)
    let explicitNull = record.value("none") != nil
    #expect(!explicitNull)
}

// MARK: - SignIn

private func reading(_ json: String) throws -> Record {
    try JSONDecoder().decode(Record.self, from: Data(json.utf8))
}

@Test func signInSeparatesLocalAccessProblemsFromSignedOutAccounts() throws {
    // Local access is blocked, but the account itself is fine: no sign-in button.
    let denied = try reading(#"{"available":false,"status":"error","error_class":"permission_denied"}"#)
    #expect(SignIn.isAccessProblem(denied))
    #expect(!SignIn.required(denied))

    // Keychain/browser-key failures need the user and are also access problems.
    for code in ["keychain_locked", "browser_key_unavailable"] {
        let record = try reading(#"{"available":false,"error_code":"\#(code)"}"#)
        #expect(SignIn.required(record), "\(code) needs the user")
        #expect(SignIn.isAccessProblem(record), "\(code) is a local access problem")
    }

    // An expired session is a sign-in problem, not an access problem.
    let expired = try reading(#"{"available":false,"error_code":"session_expired"}"#)
    #expect(SignIn.required(expired))
    #expect(!SignIn.isAccessProblem(expired))

    // Access problems are only read from error_class / error_code.
    let refreshOnly = try reading(#"{"available":false,"refresh_error_code":"permission_denied"}"#)
    #expect(!SignIn.isAccessProblem(refreshOnly))
}

@Test func signInLeavesPlatformPermissionAndAccessDeniedToTheErrorNote() throws {
    // `platform_session_permission_required` is a consent prompt shown through the
    // reading note, not a sign-in button and not a local access problem.
    let platform = try reading(#"{"available":false,"status":"error","error_code":"platform_session_permission_required"}"#)
    #expect(!SignIn.required(platform))
    #expect(!SignIn.isAccessProblem(platform))
    let view = ReadingPresentation(labels: Labels(language: "en"), period: "7d")
    #expect(view.note(platform) == "Platform session permission required")

    // A bare upstream `access_denied` is neither a sign-in nor a local access problem.
    let upstream = try reading(#"{"available":false,"status":"error","error_class":"access_denied"}"#)
    #expect(!SignIn.required(upstream))
    #expect(!SignIn.isAccessProblem(upstream))
    // ...unless the backend message itself says the user is signed out.
    let upstreamLogin = try reading(#"{"available":false,"error_class":"access_denied","error":"Unauthorized: please sign in"}"#)
    #expect(SignIn.required(upstreamLogin))
}

@Test func signInWaitingResetAndTimeoutsOverrideLoginWordsInMessages() throws {
    for code in ["waiting_reset", "timeout", "upstream_error"] {
        let record = try reading(#"{"available":false,"status":"error","error_class":"\#(code)","error":"login page returned 401 unauthorized"}"#)
        #expect(!SignIn.required(record), "\(code) must not ask the user to sign in")
    }
    // An auth code wins over a non-auth code in another field.
    let mixed = try reading(#"{"error_class":"timeout","refresh_error_code":"token_expired"}"#)
    #expect(SignIn.required(mixed))
}

@Test func signInWaitsForASecondAuthFailureBeforeAskingTheUser() throws {
    #expect(try !SignIn.required(reading(#"{"error_class":"auth_expired","auth_failure_streak":0}"#)))
    #expect(try !SignIn.required(reading(#"{"error_class":"auth_expired","auth_failure_streak":1}"#)))
    #expect(try !SignIn.required(reading(#"{"error_class":"auth_expired","auth_failure_streak":"1"}"#)))
    #expect(try SignIn.required(reading(#"{"error_class":"auth_expired","auth_failure_streak":2}"#)))
    #expect(try SignIn.required(reading(#"{"error_class":"auth_expired","auth_failure_streak":5}"#)))
    #expect(try SignIn.required(reading(#"{"error_class":"auth_expired"}"#)))
    // needs_human always wins, even on a first failure.
    #expect(try SignIn.required(reading(#"{"needs_human":true,"auth_failure_streak":1}"#)))
    // A non-finite streak is ignored rather than treated as "below 2".
    #expect(try SignIn.required(reading(#"{"error_class":"auth_expired","auth_failure_streak":"NaN"}"#)))
}

// MARK: - RoutingSummary.load

private let routingNow = Date(timeIntervalSince1970: 100_000)
private let validRouting = #"{"generated_ts":100000,"resources":{"primary_dev":"claude","byok_credit_pools":["openai-api(182USD/8天)"]}}"#

private func withRoutingHome(_ run: (_ home: URL, _ dir: URL) throws -> Void) throws {
    let home = FileManager.default.temporaryDirectory
        .appending(path: "ai-limit-routing-test-" + UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: home) }
    let dir = home.appending(path: ".global-jade/ops-console")
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    try run(home, dir)
}

private func loaded(_ home: URL, now: Date = routingNow) -> Bool {
    RoutingSummary.load(home: home, now: now).summary(Labels(language: "en")) != nil
}

@Test func routingLoadAcceptsAFreshRegularStateFile() throws {
    try withRoutingHome { home, dir in
        #expect(!loaded(home), "missing state.json yields an empty summary")
        try Data(validRouting.utf8).write(to: dir.appending(path: "state.json"))
        #expect(loaded(home))
        #expect(RoutingSummary.load(home: home, now: routingNow).byokCreditPools == ["openai-api(182USD/8天)"])
    }
}

@Test func routingLoadRejectsSymlinkedOpsConsoleDirectory() throws {
    try withRoutingHome { home, dir in
        let real = home.appending(path: "elsewhere")
        try FileManager.default.createDirectory(at: real, withIntermediateDirectories: true)
        try Data(validRouting.utf8).write(to: real.appending(path: "state.json"))
        try FileManager.default.removeItem(at: dir)
        try FileManager.default.createSymbolicLink(at: dir, withDestinationURL: real)
        #expect(!loaded(home))
    }
}

@Test func routingLoadRejectsSymlinkedFifoAndDirectoryStateFiles() throws {
    try withRoutingHome { home, dir in
        let file = dir.appending(path: "state.json")
        let target = home.appending(path: "target.json")
        try Data(validRouting.utf8).write(to: target)
        try FileManager.default.createSymbolicLink(at: file, withDestinationURL: target)
        #expect(!loaded(home), "O_NOFOLLOW must refuse a symlinked state.json")

        try FileManager.default.removeItem(at: file)
        #expect(mkfifo(file.path, 0o600) == 0)
        #expect(!loaded(home), "a FIFO must be refused without blocking")

        try FileManager.default.removeItem(at: file)
        try FileManager.default.createDirectory(at: file, withIntermediateDirectories: false)
        #expect(!loaded(home), "a directory is not a regular file")
    }
}

@Test func routingLoadEnforcesThe512KiBLimitExactly() throws {
    try withRoutingHome { home, dir in
        let head = #"{"generated_ts":100000,"resources":{"primary_dev":"claude"},"pad":""#
        let tail = #""}"#
        let maximum = 512 * 1024
        let padding = maximum - head.utf8.count - tail.utf8.count
        let file = dir.appending(path: "state.json")

        try Data((head + String(repeating: "x", count: padding) + tail).utf8).write(to: file)
        let size = try FileManager.default.attributesOfItem(atPath: file.path)[.size] as? Int
        #expect(size == maximum)
        #expect(loaded(home), "exactly 512 KiB is accepted")

        try Data((head + String(repeating: "x", count: padding + 1) + tail).utf8).write(to: file)
        #expect(!loaded(home), "one byte over 512 KiB is refused")
    }
}

@Test func routingLoadRejectsMalformedAndUnstampedState() throws {
    try withRoutingHome { home, dir in
        let file = dir.appending(path: "state.json")
        for json in ["", "{", "[]", "null", #""text""#,
                     #"{"resources":{"primary_dev":"claude"}}"#,
                     #"{"generated_ts":"soon","resources":{"primary_dev":"claude"}}"#,
                     #"{"generated_ts":"NaN","resources":{"primary_dev":"claude"}}"#] {
            try Data(json.utf8).write(to: file)
            #expect(!loaded(home), "\(json.debugDescription) must be refused")
        }
        // An ISO8601 generated_at is accepted when generated_ts is absent.
        try Data(#"{"generated_at":"1970-01-02T03:46:40Z","resources":{"primary_dev":"claude"}}"#.utf8).write(to: file)
        #expect(loaded(home))
    }
}

@Test func routingLoadRejectsStaleAndFutureSkewedState() throws {
    try withRoutingHome { home, dir in
        let file = dir.appending(path: "state.json")
        func write(age: Double, staleAfter: Double? = nil) throws {
            let ttl = staleAfter.map { #","stale_after_sec":\#($0)"# } ?? ""
            try Data(#"{"generated_ts":\#(100_000 - age)\#(ttl),"resources":{"primary_dev":"claude"}}"#.utf8).write(to: file)
        }
        // Default TTL is 900 s; the boundary itself is still fresh.
        try write(age: 900); #expect(loaded(home))
        try write(age: 901); #expect(!loaded(home))
        // Future skew up to 60 s is tolerated.
        try write(age: -60); #expect(loaded(home))
        try write(age: -61); #expect(!loaded(home))
        // A configured TTL is honoured...
        try write(age: 3000, staleAfter: 3600); #expect(loaded(home))
        try write(age: 3601, staleAfter: 3600); #expect(!loaded(home))
        // ...but clamped to [60, 7200].
        try write(age: 7200, staleAfter: 999_999); #expect(loaded(home))
        try write(age: 7201, staleAfter: 999_999); #expect(!loaded(home))
        try write(age: 60, staleAfter: 1); #expect(loaded(home))
        try write(age: 61, staleAfter: 1); #expect(!loaded(home))
        try write(age: 61, staleAfter: -5); #expect(!loaded(home))
    }
}

// MARK: - RoutingSummary BYOK pools

private func byokRouting(_ pools: String) throws -> RoutingSummary {
    var result = RoutingSummary()
    try withRoutingHome { home, dir in
        try Data(#"{"generated_ts":100000,"resources":{"byok_credit_pools":\#(pools)}}"#.utf8)
            .write(to: dir.appending(path: "state.json"))
        result = RoutingSummary.load(home: home, now: routingNow)
    }
    return result
}

@Test func byokPoolsAreCappedAtEightEntries() throws {
    let items = (0..<10).map { #""p\#($0)-api(\#($0)USD/\#($0)d)""# }.joined(separator: ",")
    let routing = try byokRouting("[\(items)]")
    #expect(routing.byokCreditPools == (0..<8).map { "p\($0)-api(\($0)USD/\($0)d)" })
    let summary = try #require(routing.byokSummary(Labels(language: "en")))
    #expect(summary.text == "BYOK p0-api(0USD/0d) +7")
    #expect(summary.compact == "BYOK p0(0d)+7")
    #expect(summary.badge == "BYOK ×8")
    #expect(!summary.tooltip.contains("p8-api"))
}

@Test func byokPoolsSkipNonStringNullAndBlankEntries() throws {
    let routing = try byokRouting(#"[null, 42, true, {"a":1}, [], "", "   ", "  claude-api(141USD/21天)\n"]"#)
    #expect(routing.byokCreditPools == ["claude-api(141USD/21天)"])
    let zh = try #require(routing.byokSummary(Labels(language: "zh")))
    #expect(zh.text == "BYOK赠金 claude-api(141USD/21天)")
    #expect(zh.compact == "BYOK赠金 claude(21天)")
    #expect(zh.badge == "BYOK赠金 ×1")
    #expect(zh.tooltip == "BYOK 赠金：claude-api(141USD/21天)")

    for pools in ["null", #""openai-api(1USD/1d)""#, #"{"openai":1}"#, "[]", "[null, 1, \"\"]"] {
        let empty = try byokRouting(pools)
        #expect(empty.byokCreditPools.isEmpty, "\(pools) yields no pools")
        #expect(empty.byokSummary(Labels(language: "en")) == nil)
    }
}

@Test func byokMalformedLabelsDropCompactFormButKeepTextAndBadge() throws {
    let labels = Labels(language: "en")
    for label in ["openai-api", "openai-api(182USD)", "openai)x(", "(182USD/8d)", "-api(182USD/8d)", "openai-api(182USD/)"] {
        let encoded = try String(decoding: JSONEncoder().encode(label), as: UTF8.self)
        let routing = try byokRouting("[\(encoded), \"venice(5USD/3d)\"]")
        let summary = try #require(routing.byokSummary(labels), "\(label) still renders")
        #expect(summary.compact == nil, "\(label) has no compact form")
        #expect(summary.text == "BYOK \(label) +1")
        #expect(summary.badge == "BYOK ×2")
    }
    // A provider without the -api suffix keeps its full name.
    let plain = try #require(try byokRouting(#"["venice(5USD/3d)"]"#).byokSummary(labels))
    #expect(plain.compact == "BYOK venice(3d)")
    // The expiry is everything after the last slash inside the outermost parentheses.
    let nested = try #require(try byokRouting(#"["x-api(a/b(c)/9d)"]"#).byokSummary(labels))
    #expect(nested.compact == "BYOK x(9d)")
}
