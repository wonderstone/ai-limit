import Foundation
import Testing
@testable import AILimit

// MARK: - Helpers

private func record(_ json: String) throws -> Record {
    try JSONDecoder().decode(Record.self, from: Data(json.utf8))
}

private let fixedNow = Date(timeIntervalSince1970: 1_798_000_000) // 2026-12-23T07:06:40Z
private let futureISO = "2027-06-15T12:00:00Z"

private func view(_ language: String, period: String = "5h") -> ReadingPresentation {
    ReadingPresentation(labels: Labels(language: language), period: period, now: fixedNow)
}

private func pairs(_ lines: [QuotaLine]) -> [String] {
    lines.map { "\($0.label)=\($0.value)" }
}

/// Reference implementation (the pre-#41 per-call `DateFormatter`) used only to prove output parity.
private func reference(_ date: Date, _ pattern: String) -> String {
    let formatter = DateFormatter()
    formatter.calendar = Calendar(identifier: .gregorian)
    formatter.locale = Locale(identifier: "en_US_POSIX")
    formatter.timeZone = .current
    formatter.dateFormat = pattern
    return formatter.string(from: date)
}

private func batches(_ count: Int, grantType: String? = nil, sourced: Bool = false) -> String {
    (0..<count).map { index in
        var fields = [#""remaining":\#(index + 1)"#, #""expires_at":"2027-01-\#(10 + index)T12:00:00Z""#]
        if let grantType { fields.append(#""grant_type":"\#(grantType)""#) }
        if sourced { fields.append(#""source":"Src\#(index)""#) }
        return "{" + fields.joined(separator: ",") + "}"
    }.joined(separator: ",")
}

// MARK: - Labels date formatting (#41 zero-DateFormatter path)

@Test func labelsDayAndCompactDateMatchLegacyDateFormatterOutput() throws {
    let labels = Labels(language: "en")
    var samples: [Date] = [
        Date(timeIntervalSince1970: 1),
        Date(timeIntervalSince1970: 1_000_000_000),
        Date(timeIntervalSince1970: 1_798_000_000),
        Date(timeIntervalSince1970: 253_402_300_000), // 9999-12-31
    ]
    // Sweep a range of months, hours and minutes, including DST transitions in the current zone.
    var cursor = Date(timeIntervalSince1970: 1_767_225_600) // 2026-01-01T00:00:00Z
    for _ in 0..<400 {
        samples.append(cursor)
        cursor += 86_400 + 3_721 // +1d 1h 2m 1s so hour/minute digits drift
    }
    for date in samples {
        let value = JSONValue.number(date.timeIntervalSince1970)
        #expect(labels.day(value) == reference(date, "yyyy-MM-dd"))
        #expect(labels.compactDate(value) == reference(date, "MM/dd HH:mm"))
        #expect(Labels(language: "zh").day(value) == labels.day(value))
    }
    let iso = JSONValue.string("2027-03-04T05:06:00Z")
    let isoDate = try #require(iso.date)
    #expect(labels.day(iso) == reference(isoDate, "yyyy-MM-dd"))
    #expect(labels.compactDate(iso) == reference(isoDate, "MM/dd HH:mm"))
}

@Test func labelsDayAndCompactDateZeroPadAndHandleNonDates() throws {
    let labels = Labels(language: "en")
    // Midday UTC on 2027-01-05 stays on 01-05 for every zone from UTC-11 to UTC+11.
    let early = JSONValue.string("2027-01-05T12:00:00Z")
    let day = try #require(labels.day(early))
    #expect(day.count == 10)
    #expect(day.hasPrefix("2027-01-0"))
    let compact = try #require(labels.compactDate(early))
    #expect(compact.count == 11)
    #expect(compact.range(of: #"\A\d{2}/\d{2} \d{2}:\d{2}\z"#, options: .regularExpression) != nil)

    // Raw string passthrough for day(), nil for compactDate().
    #expect(labels.day(.string("not-a-date")) == "not-a-date")
    #expect(labels.compactDate(.string("not-a-date")) == nil)
    #expect(labels.day(nil) == nil)
    #expect(labels.compactDate(nil) == nil)
    #expect(labels.day(.null) == nil)
    #expect(labels.day(.string("")) == nil)
    #expect(labels.day(.bool(true)) == nil)
    #expect(labels.compactDate(.number(-5)) == nil)
}

@Test func labelsNumberAmountAndDateCoverBothLanguages() {
    let en = Labels(language: "en"), zh = Labels(language: "zh")
    #expect(en("Hi", "你好") == "Hi")
    #expect(zh("Hi", "你好") == "你好")
    #expect(en.number(1234) == "1,234")
    #expect(en.number(1.5, places: 2) == "1.50")
    #expect(en.amount(12.5, "USD") == "$12.50")
    #expect(en.amount(12.5, nil) == "12.50")
    #expect(en.amount(12.5, "US") == "12.50")
    #expect(en.date(.string("raw")) == "raw")
    #expect(en.date(nil) == nil)
    #expect(en.date(.string(futureISO))?.contains("Jun") == true)
}

// MARK: - ReadingPresentation.note

@Test func noteCoversEveryBranchInBothLanguages() throws {
    let en = view("en"), zh = view("zh")
    #expect(en.note([:]) == "Waiting for a reading")
    #expect(zh.note([:]) == "等待读数")
    #expect(en.note(try record(#"{"needs_human":true,"human_action":"Sign in again"}"#)) == "Sign in again")
    // needs_human without an action falls through to later branches.
    #expect(en.note(try record(#"{"needs_human":true,"error":"boom"}"#)) == "boom")
    #expect(en.note(try record(#"{"waiting_reset":true}"#)) == "Waiting for quota to reset")
    #expect(zh.note(try record(#"{"waiting_reset":true}"#)) == "等待额度重置")
    #expect(en.note(try record(#"{"error":"Network down","error_code":"binding_required"}"#)) == "Network down")
    #expect(en.note(try record(#"{"unavailable_reason":"Not offered"}"#)) == "Not offered")
    let codes: [(String, String, String)] = [
        ("binding_required", "Account binding required", "需要绑定账号"),
        ("platform_session_permission_required", "Platform session permission required", "需要授权使用平台登录态"),
        ("balance_unreported", "Balance unavailable", "余额未公布"),
        ("rate_limited_by_upstream", "rate limited by upstream", "rate limited by upstream"),
    ]
    for (code, english, chinese) in codes {
        let reading = try record(#"{"error_code":"\#(code)"}"#)
        #expect(en.note(reading) == english)
        #expect(zh.note(reading) == chinese)
    }
    #expect(en.note(try record(#"{"status":"ok"}"#)) == nil)
}

@Test func staleDetectionReadsStatusCacheAndFlag() throws {
    let en = view("en")
    #expect(en.isStale(try record(#"{"status":"stale_cache"}"#)))
    #expect(en.isStale(try record(#"{"cache":{"status":"stale"}}"#)))
    #expect(en.isStale(try record(#"{"cache_stale":true}"#)))
    #expect(!en.isStale(try record(#"{"status":"ok","cache":{"status":"stale"}}"#)))
    #expect(!en.isStale([:]))
}

// MARK: - ReadingPresentation.provider

@Test func claudeOrdersWindowsByPeriodAndShowsModelsAndCloudCredits() throws {
    let reading = try record("""
    {"5h_left":40,"7d_left":70,"5h_reset":"\(futureISO)","7d_reset":null,
     "weekly_models":[{"model":"Opus","remaining_percent":55},{"used_percent":30},{"model":"Bad","remaining_percent":150}],
     "cloud_session_credits":{"remaining":12.5,"expires_at":"\(futureISO)","locked_reason":"Org locked"}}
    """)
    let fiveFirst = view("en", period: "5h").provider(.claude, reading)
    #expect(pairs(fiveFirst) == [
        "5 hours=40%", "7 days=70%", "Opus=55%", "Remaining=70%",
        "Cloud sessions=$12.50", "Cloud sessions=Org locked",
    ])
    #expect(fiveFirst[0].percent == 40)
    #expect(fiveFirst[0].detail?.hasPrefix("Resets ") == true)
    #expect(fiveFirst[0].reset == JSONValue.string(futureISO).date)
    #expect(fiveFirst[1].detail == nil)
    #expect(fiveFirst[4].detail != nil)

    let sevenFirst = view("zh", period: "7d").provider(.claude, reading)
    #expect(sevenFirst.map(\.label) == ["7 天", "5 小时", "Opus", "剩余", "云端会话", "云端会话"])
    #expect(sevenFirst[3].value == "70%")
    #expect(sevenFirst[5].value == "Org locked")
    #expect(sevenFirst[1].detail?.hasSuffix(" 重置") == true)

    // Missing windows / cloud credits produce no rows.
    #expect(view("en").provider(.claude, try record(#"{"5h_left":-1}"#)).isEmpty)
}

@Test func codexShowsBucketsUnlimitedCreditsAndResetCredits() throws {
    let reading = try record("""
    {"5h_left":10,"7d_left":20,
     "buckets":[{"group_display_name":"GPT","display_name":"Spark","remaining_percent":50},
                {"window":"weekly","used_percent":10},{"label":"L","remaining_percent":1},
                {"name":"N","unlimited":true},{"remaining_percent":5}],
     "credits":{"unlimited":true},
     "rate_limit_reset_credits":{"available_count":3}}
    """)
    #expect(pairs(view("en").provider(.codex, reading)) == [
        "5 hours=10%", "7 days=20%", "GPT · Spark=50%", "weekly=90%", "L=1%", "N=Unlimited", "Quota=5%",
        "Codex credits=Unlimited", "Rate-limit reset credits=3",
    ])
    #expect(pairs(view("zh").provider(.codex, reading)) == [
        "5 小时=10%", "7 天=20%", "GPT · Spark=50%", "weekly=90%", "L=1%", "N=不限", "额度=5%",
        "Codex 积分=不限", "额度重置积分=3",
    ])
}

@Test func codexNumericBalanceCapsBatchesAndShowsDayOnlyTranche() throws {
    let kinds = ["promotional_credit", "auto_recharge_credit", "other"]
    let list = (0..<10).map { index in
        #"{"remaining":\#(index == 0 ? "2.5" : String(index + 1)),"grant_type":"\#(kinds[index % 3])","expires_at":"2027-01-\#(10 + index)T12:00:00Z"}"#
    }.joined(separator: ",")
    let reading = try record("""
    {"credits":{"has_credits":true,"balance":1234,
      "batches":[\(list),{"remaining":9,"expired":true},{"remaining":0}],
      "next_expiring_tranche":{"remaining":7.25,"expires_at":"\(futureISO)"}}}
    """)
    let en = view("en")
    let rows = en.provider(.codex, reading)
    #expect(rows.first.map { "\($0.label)=\($0.value)" } == "Codex credits=1,234")
    let batchRows = Array(rows.dropFirst().prefix(9))
    #expect(batchRows.prefix(8).map(\.label) == [
        "Promo batch", "Purchased batch", "Credit batch", "Promo batch",
        "Purchased batch", "Credit batch", "Promo batch", "Purchased batch",
    ])
    #expect(batchRows[0].value == "2.50")
    #expect(batchRows[0].detail == en.labels.day(.string("2027-01-10T12:00:00Z")))
    #expect(batchRows[1].value == "2")
    #expect(batchRows[8].label == "More batches")
    #expect(batchRows[8].value == "+2 more")
    let tranche = try #require(rows.last)
    #expect(tranche.label == "Expiring next")
    #expect(tranche.value == "7.25")
    #expect(tranche.detail == en.labels.day(.string(futureISO)))

    let zhRows = view("zh").provider(.codex, reading)
    #expect(zhRows.contains(QuotaLine(label: "更多批次", value: "另有 2 批")))
    #expect(zhRows.first?.label == "Codex 积分")
    #expect(zhRows.dropFirst().first?.label == "赠金批次")
    #expect(zhRows.dropFirst(2).first?.label == "购金批次")
    #expect(zhRows.dropFirst(3).first?.label == "积分批次")
    #expect(zhRows.last?.label == "即将到期")

    // A single active batch is not broken out; has_credits without balance adds no row.
    let single = try record(#"{"credits":{"has_credits":true,"batches":[{"remaining":3}]}}"#)
    #expect(view("en").provider(.codex, single).isEmpty)
    // Balance without has_credits is still shown.
    #expect(pairs(view("en").provider(.codex, try record(#"{"credits":{"balance":0}}"#))) == ["Codex credits=0"])
}

@Test func googleAndGeminiUseSummaryBucketsAndTopLevelTranche() throws {
    let reading = try record("""
    {"summary":{"remaining_percent":80,"reset_text":"in 3 days"},
     "buckets":[{"display_name":"Pro","remaining_percent":60,"resets_at":"\(futureISO)"}],
     "next_expiring_tranche":{"remaining":1.5,"expires_at":"\(futureISO)"}}
    """)
    for provider in [Provider.google, .gemini] {
        let rows = view("en").provider(provider, reading)
        #expect(pairs(rows) == ["Remaining=80%", "Pro=60%", "Expiring next=1.50"])
        #expect(rows[0].detail == "in 3 days")
        #expect(rows[1].detail?.hasPrefix("Resets ") == true)
        #expect(rows[2].detail == Labels(language: "en").date(.string(futureISO)))
    }
    #expect(pairs(view("zh").provider(.gemini, try record(#"{"used_percent":25}"#))) == ["剩余=75%"])
    #expect(pairs(view("en").provider(.google, try record(#"{"summary":{"unlimited":true}}"#))) == ["Remaining=Unlimited"])
    #expect(view("en").provider(.gemini, try record(#"{"remaining_percent":150}"#)).isEmpty)
    // Credits-nested tranche is used when the top-level one is absent.
    let nested = try record(#"{"credits":{"next_expiring_tranche":{"remaining":4}}}"#)
    #expect(pairs(view("en").provider(.google, nested)) == ["Expiring next=4.00"])
}

@Test func copilotShowsRequestsOverageAndUnlimited() throws {
    let reading = try record(#"{"remaining_percent":40,"remaining":120,"entitlement":300,"overage_permitted":true,"overage_count":7}"#)
    let en = view("en").provider(.copilot, reading)
    #expect(pairs(en) == ["Remaining=40%", "Requests left=120", "Overage requests=7"])
    #expect(en[1].detail == "of 300")
    let zh = view("zh").provider(.copilot, reading)
    #expect(pairs(zh) == ["剩余=40%", "剩余请求=120", "超额请求=7"])
    #expect(zh[1].detail == "总计 300")

    let noOverage = try record(#"{"remaining_percent":40,"remaining":120}"#)
    let plain = view("en").provider(.copilot, noOverage)
    #expect(pairs(plain) == ["Remaining=40%", "Requests left=120"])
    #expect(plain[1].detail == nil)
    #expect(pairs(view("en").provider(.copilot, try record(#"{"unlimited":true}"#))) == ["Remaining=Unlimited"])
    #expect(pairs(view("zh").provider(.copilot, try record(#"{"unlimited":true}"#))) == ["剩余=不限"])
}

@Test func grokShowsWeeklyLimitProductsAndPrepaidBalance() throws {
    let reading = try record("""
    {"summary":{"remaining_percent":60,"prepaid_balance_usd":5},
     "products":[{"display_name":"SuperGrok","remaining_percent":30},{"product":"api","used_percent":90},{"remaining_percent":1}]}
    """)
    #expect(pairs(view("en").provider(.grok, reading)) == [
        "Weekly limit=60%", "SuperGrok=30%", "api=10%", "Remaining=1%", "Prepaid credits=$5.00",
    ])
    let zh = view("zh").provider(.grok, reading)
    #expect(zh.map(\.label) == ["每周额度", "SuperGrok", "api", "剩余", "预付额度"])
    // Without a summary the top-level reading drives the weekly line.
    #expect(pairs(view("en").provider(.grok, try record(#"{"remaining_percent":9}"#))) == ["Weekly limit=9%"])
}

@Test func googleFlowShowsAllCreditKinds() throws {
    let reading = try record("""
    {"balance_total":1000,"reset_at":"\(futureISO)","subscription_credits":800,"top_up_credits":200,
     "daily_remaining":50,"monthly_allowance":12500}
    """)
    let en = view("en").provider(.googleFlow, reading)
    #expect(pairs(en) == [
        "Credits=1,000", "Subscription credits=800", "Top-up credits=200",
        "Daily remaining=50", "Monthly allowance=12,500",
    ])
    #expect(en[0].detail?.hasPrefix("Resets ") == true)
    #expect(en[0].reset == JSONValue.string(futureISO).date)
    #expect(view("zh").provider(.googleFlow, reading).map(\.label) == ["积分", "订阅积分", "充值积分", "每日剩余", "月度额度"])
    let fallback = view("en").provider(.googleFlow, try record(#"{"balance_total":5,"reset_time":"\#(futureISO)"}"#))
    #expect(fallback.first?.reset == JSONValue.string(futureISO).date)
    #expect(view("en").provider(.googleFlow, [:]).isEmpty)
}

@Test func deepseekShowsFundedCurrenciesAndFiltersEmptyOnes() throws {
    let reading = try record("""
    {"balances":[
      {"currency":"CNY","total_balance":"10.5","topped_up_balance":"8","granted_balance":"2.5"},
      {"currency":"USD","total_balance":"0","topped_up_balance":"0","granted_balance":"0"},
      {"currency":"USD","total_balance":"3","topped_up_balance":"3"}]}
    """)
    let en = Labels(language: "en")
    #expect(pairs(view("en").provider(.deepseek, reading)) == [
        "Balance=\(en.amount(10.5, "CNY"))", "Top-up=\(en.amount(8, "CNY"))", "Grants=\(en.amount(2.5, "CNY"))",
        "Balance=$3.00", "Top-up=$3.00",
    ])
    #expect(view("zh").provider(.deepseek, reading).map(\.label).prefix(3) == ["余额", "充值", "赠金"])
    // All-zero balances keep only the first; an empty currency falls back to a plain number.
    let empty = try record(#"{"balances":[{"currency":"","total_balance":0},{"currency":"USD","total_balance":0}]}"#)
    #expect(pairs(view("en").provider(.deepseek, empty)) == ["Balance=0.00"])
}

@Test func veniceShowsUsdCreditsAndDiem() throws {
    let reading = try record("""
    {"total_usd":20,"usd":10,"bundled_credits":6,"earned_credits":4,"diem":12,"diem_remaining_percent":75}
    """)
    #expect(pairs(view("en").provider(.venice, reading)) == [
        "Balance=$20.00", "Purchased=$10.00", "Bundled credits=$6.00", "Earned credits=$4.00", "DIEM=12", "DIEM=75%",
    ])
    #expect(view("zh").provider(.venice, reading).map(\.label) == ["余额", "已购", "内含额度", "已获额度", "DIEM", "DIEM"])
}

@Test func runningHubShowsPointsMoneyTasksAndCappedBatches() throws {
    let reading = try record("""
    {"remain_points":5000,"remain_money":12.3,"currency":"CNY","current_task_counts":2,
     "point_batches":[\(batches(9, sourced: true))]}
    """)
    let en = Labels(language: "en")
    let rows = view("en").provider(.runninghub, reading)
    #expect(Array(pairs(rows).prefix(3)) == ["Points=5,000", "Balance=\(en.amount(12.3, "CNY"))", "Active tasks=2"])
    #expect(rows.dropFirst(3).prefix(8).map(\.label) == (0..<8).map { "Src\($0)" })
    #expect(rows[3].detail == en.day(.string("2027-01-10T12:00:00Z")))
    #expect(rows.last == QuotaLine(label: "More batches", value: "+1 more"))

    let zh = view("zh").provider(.runninghub, try record(#"{"remain_points":1,"point_batches":[\#(batches(2))]}"#))
    #expect(pairs(zh) == ["积分=1", "积分批次=1", "积分批次=2"])
    #expect(pairs(view("zh").provider(.runninghub, try record(#"{"point_batches":[\#(batches(9))]}"#))).last == "更多批次=另有 1 批")
}

@Test func runningHubStaleMismatchShowsSyncHintOnlyWithoutBatchesOrTranche() throws {
    let mismatch = try record("""
    {"remain_points":5000,"remain_money":12.3,"currency":"CNY",
     "points_expiry_source":"stale_mismatch","next_expiring_tranche":null,"points_next_expiry":null}
    """)
    let en = Labels(language: "en")
    #expect(pairs(view("en").provider(.runninghub, mismatch)) == [
        "Points=5,000", "Balance=\(en.amount(12.3, "CNY"))", "Points expiry=Open site to sync",
    ])
    let zh = Labels(language: "zh")
    #expect(pairs(view("zh").provider(.runninghub, mismatch)) == [
        "积分=5,000", "余额=\(zh.amount(12.3, "CNY"))", "积分到期=打开官网同步",
    ])

    // Do not show sync hint when active batches, tranche, or next expiry exist, or for cached_fifo.
    let withBatch = try record("""
    {"remain_points":5000,"points_expiry_source":"stale_mismatch",
     "point_batches":[{"remaining":5000,"expires_at":"\(futureISO)"}]}
    """)
    #expect(pairs(view("en").provider(.runninghub, withBatch)) == ["Points=5,000"])

    let withTranche = try record("""
    {"remain_points":5000,"points_expiry_source":"stale_mismatch",
     "next_expiring_tranche":{"remaining":1000,"expires_at":"\(futureISO)"}}
    """)
    #expect(pairs(view("en").provider(.runninghub, withTranche)) == ["Points=5,000", "Expiring next=1,000.00"])

    let withNextExpiry = try record("""
    {"remain_points":5000,"points_expiry_source":"stale_mismatch","points_next_expiry":"\(futureISO)"}
    """)
    #expect(pairs(view("en").provider(.runninghub, withNextExpiry)) == ["Points=5,000"])

    let cachedFifo = try record("""
    {"remain_points":5000,"points_expiry_source":"cached_fifo",
     "next_expiring_tranche":{"remaining":1000,"expires_at":"\(futureISO)"}}
    """)
    #expect(pairs(view("en").provider(.runninghub, cachedFifo)) == ["Points=5,000", "Expiring next=1,000.00"])

    // Invalid expiry dates under stale_mismatch must still show the sync hint and suppress broken tranches.
    let badNextExpiry = try record("""
    {"remain_points":5000,"points_expiry_source":"stale_mismatch","points_next_expiry":"bad-date"}
    """)
    #expect(pairs(view("en").provider(.runninghub, badNextExpiry)) == [
        "Points=5,000", "Points expiry=Open site to sync",
    ])
    #expect(pairs(view("zh").provider(.runninghub, badNextExpiry)) == [
        "积分=5,000", "积分到期=打开官网同步",
    ])

    let malformedTranche = try record("""
    {"remain_points":5000,"points_expiry_source":"stale_mismatch",
     "next_expiring_tranche":{"remaining":500,"expires_at":"bad-date","urgency":"red"}}
    """)
    #expect(pairs(view("en").provider(.runninghub, malformedTranche)) == [
        "Points=5,000", "Points expiry=Open site to sync",
    ])
    #expect(pairs(view("zh").provider(.runninghub, malformedTranche)) == [
        "积分=5,000", "积分到期=打开官网同步",
    ])

    // Non-stale_mismatch tranche with invalid date drops the broken date detail cleanly.
    let invalidNonStale = try record("""
    {"remain_points":5000,
     "next_expiring_tranche":{"remaining":500,"expires_at":"bad-date","urgency":"red"}}
    """)
    let invalidLines = view("en").provider(.runninghub, invalidNonStale)
    #expect(pairs(invalidLines) == ["Points=5,000", "Expiring next=500.00"])
    #expect(invalidLines.last?.detail == nil)
}

@Test func cloudflareShowsTotalAndPerAccountBalances() throws {
    let reading = try record("""
    {"total_usd":20,"accounts":[{"account_name":"Main","total_usd":15},{"balance_usd":5},{"account_name":"Empty"}]}
    """)
    #expect(pairs(view("en").provider(.cloudflare, reading)) == ["Balance=$20.00", "Main=$15.00", "Balance=$5.00"])
    #expect(view("zh").provider(.cloudflare, reading).map(\.label) == ["余额", "Main", "余额"])
}

@Test func llmAPIShowsCostBalanceWarningsAndUnavailable() throws {
    let reading = try record("""
    {"balances":{"providers":[
      {"configured":true,"display_name":"OpenRouter","balance":{"amount":12,"currency":"USD"},"warning_level":"warning","warning_message":"Low"},
      {"configured":true,"display_name":"Cost","balance":{"breakdown":{"financial_metric_type":"cost","display_amount":3.5,"display_currency":"USD"}},"warning_level":"critical","warning_message":"Hot"},
      {"configured":true,"display_name":"CostDefault","balance":{"breakdown":{"financial_metric_type":"cost","display_amount":1}}},
      {"configured":true,"display_name":"Msg","balance":{"message":"Rate limited"},"warning_level":"info","warning_message":"ignored"},
      {"configured":true,"display_name":"None","balance":{}},
      {"configured":false,"display_name":"Off","balance":{"amount":1,"currency":"USD"}},
      {"configured":true,"balance":{"amount":1,"currency":"USD"}}
    ]}}
    """)
    let en = view("en").provider(.llmAPI, reading)
    #expect(pairs(en) == [
        "OpenRouter=$12.00", "Cost=Spend $3.50", "CostDefault=Spend $1.00", "Msg=Rate limited", "None=Unavailable",
    ])
    #expect(en.map(\.detail) == ["Low", "Hot", nil, nil, nil])
    let zh = view("zh").provider(.llmAPI, reading)
    #expect(zh[1].value.hasPrefix("消耗 "))
    #expect(zh[4].value == "不可用")
    #expect(view("en").provider(.llmAPI, [:]).isEmpty)
}

@Test func everyProviderRendersEmptyReadingWithoutCrashing() {
    for provider in Provider.allCases {
        for language in ["en", "zh"] {
            #expect(view(language).provider(provider, [:]).allSatisfy { !$0.label.isEmpty })
        }
    }
}

// MARK: - ReadingPresentation.credit

@Test func creditShowsBalancesExpiriesBatchesAndOrganization() throws {
    let reading = try record("""
    {"currency":"USD","total":100,"promotional_balance":30,"purchased_balance":70,
     "grants":[{"name":"Welcome","remaining":30,"expires_at":"\(futureISO)"},
               {"remaining":5,"expired":true},{"remaining":5,"spendable":false},
               {"remaining":5,"expires_at":"2020-01-01T00:00:00Z"}],
     "purchased_grants":[\(batches(10))],
     "next_expiring_tranche":{"remaining":2,"expires_at":"\(futureISO)"},
     "next_expiry":"not-a-date","next_grant_at":"2027-02-01T12:00:00Z",
     "organization_identity":{"name":"Acme"}}
    """)
    let en = view("en")
    let rows = en.credit(reading)
    let day = en.labels.day(.string(futureISO))
    #expect(rows[0] == QuotaLine(label: "Balance", value: "$100.00"))
    #expect(rows[1] == QuotaLine(label: "Promotional", value: "$30.00", detail: day))
    #expect(rows[2] == QuotaLine(label: "Purchased", value: "$70.00"))
    #expect(rows[3] == QuotaLine(label: "Expiring next", value: "$2.00", detail: day))
    #expect(rows[4...11].map(\.label) == Array(repeating: "Purchased batch", count: 8))
    #expect(rows[4].value == "$1.00")
    #expect(rows[12] == QuotaLine(label: "More batches", value: "+2 more"))
    #expect(Array(pairs(Array(rows.suffix(3)))) == [
        "Next expiry=not-a-date", "Next grant=\(en.labels.day(.string("2027-02-01T12:00:00Z")) ?? "")", "Organization=Acme",
    ])

    let zh = view("zh").credit(reading)
    #expect(zh.map(\.label).prefix(4) == ["余额", "赠金", "已购", "即将到期"])
    #expect(zh.map(\.label).suffix(3) == ["下次到期", "下次发放", "组织"])
    #expect(zh.contains(QuotaLine(label: "更多批次", value: "另有 2 批")))
    #expect(zh[4].label == "购金批次")
}

@Test func creditBreaksOutMultiplePromoGrantsAndSkipsPartialCoverage() throws {
    let reading = try record("""
    {"currency":"USD","promotional_balance":10,"purchased_balance":50,
     "grants":[{"name":"A","remaining":4,"expires_at":"2027-03-01T12:00:00Z"},{"remaining":6}],
     "purchased_grants":[{"remaining":20,"expires_at":"\(futureISO)"}]}
    """)
    let rows = view("en").credit(reading)
    // Promo: two grants, so no single-expiry detail on the total line; breakdown sorted by expiry.
    #expect(rows[0] == QuotaLine(label: "Promotional", value: "$10.00"))
    // Purchased: single grant does not cover the whole balance, so no expiry is claimed.
    #expect(rows[1] == QuotaLine(label: "Purchased", value: "$50.00"))
    #expect(rows[2].label == "A")
    #expect(rows[2].detail == Labels(language: "en").day(.string("2027-03-01T12:00:00Z")))
    #expect(rows[3] == QuotaLine(label: "Grant batch", value: "$6.00"))
    #expect(view("zh").credit(reading)[3].label == "赠金批次")
    #expect(view("en").credit([:]).isEmpty)
}

// MARK: - Preferences

private func withPrefs(_ run: (UserDefaults, URL) throws -> Void) throws {
    let home = FileManager.default.temporaryDirectory.appending(path: "ai-limit-prefs-" + UUID().uuidString)
    try FileManager.default.createDirectory(at: home, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: home) }
    let suite = "AILimitTests.Prefs.\(UUID())"
    let defaults = try #require(UserDefaults(suiteName: suite))
    defer { defaults.removePersistentDomain(forName: suite) }
    try run(defaults, home)
}

private func writeLegacy(_ json: String, home: URL) throws {
    try Data(json.utf8).write(to: home.appending(path: ".ai-limit-menubar.json"))
}

@Test func preferencesRoundTripEveryPersistedSetting() throws {
    try withPrefs { defaults, home in
        var prefs = Preferences(defaults: defaults, home: home)
        #expect(prefs.period == "5h")
        #expect(!prefs.openDashboard)
        #expect(Provider.allCases.allSatisfy(prefs.includes))
        #expect(Billing.allCases.allSatisfy(prefs.includes))

        let flipped = prefs.language == "zh" ? "en" : "zh"
        prefs.language = flipped
        prefs.period = "7d"
        prefs.openDashboard = true
        prefs.set(.grok, visible: false)
        prefs.set(.venice, visible: false)
        prefs.set(.venice, visible: true)
        prefs.set(Billing.openai, visible: false)
        prefs.set(Billing.claude, visible: false)
        prefs.set(Billing.claude, visible: true)

        let reloaded = Preferences(defaults: defaults, home: home)
        #expect(reloaded.language == flipped)
        #expect(reloaded.labels.language == flipped)
        #expect(reloaded.period == "7d")
        #expect(reloaded.openDashboard)
        #expect(!reloaded.includes(.grok))
        #expect(reloaded.includes(.venice))
        #expect(reloaded.includes(.claude as Provider))
        #expect(!reloaded.includes(Billing.openai))
        #expect(reloaded.includes(Billing.claude))
        #expect(reloaded.includes(Billing.google))

        // Stored values win over a legacy file appearing later.
        try writeLegacy(#"{"lang":"en","global":"5h","services":["claude"]}"#, home: home)
        let stillStored = Preferences(defaults: defaults, home: home)
        #expect(stillStored.period == "7d")
        #expect(stillStored.includes(.codex))
    }
}

@Test func preferencesFallBackCleanlyFromCorruptStoredData() throws {
    try withPrefs { defaults, home in
        let baseline = Preferences(defaults: defaults, home: home)
        for corrupt in [Data("not json".utf8), Data(#"{"language":1}"#.utf8), Data()] {
            defaults.set(corrupt, forKey: "AILimit.Preferences")
            let prefs = Preferences(defaults: defaults, home: home)
            #expect(prefs.language == baseline.language)
            #expect(prefs.period == "5h")
            #expect(!prefs.openDashboard)
            #expect(Provider.allCases.allSatisfy(prefs.includes))
        }
        // A non-Data value under the key is ignored as well.
        defaults.set("string", forKey: "AILimit.Preferences")
        #expect(Preferences(defaults: defaults, home: home).period == "5h")
        // Corrupt defaults still allow the legacy migration to run.
        defaults.set(Data("x".utf8), forKey: "AILimit.Preferences")
        try writeLegacy(#"{"global":"7d"}"#, home: home)
        var migrated = Preferences(defaults: defaults, home: home)
        #expect(migrated.period == "7d")
        migrated.period = "5h"
        #expect(Preferences(defaults: defaults, home: home).period == "5h")
    }
}

@Test func legacyMigrationIgnoresInvalidValuesAndKeepsLLMAPIVisible() throws {
    try withPrefs { defaults, home in
        let baselineLanguage = Preferences(defaults: defaults, home: home).language
        try writeLegacy(#"{"lang":"klingon","global":"30d","services":["claude","codex","unknown"],"widget":true}"#, home: home)
        let prefs = Preferences(defaults: defaults, home: home)
        #expect(prefs.language == baselineLanguage)
        #expect(prefs.period == "5h")
        #expect(prefs.openDashboard)
        #expect(prefs.includes(.claude as Provider))
        #expect(prefs.includes(.codex))
        #expect(prefs.includes(.llmAPI))
        for hidden in Provider.allCases where ![.claude, .codex, .llmAPI].contains(hidden) {
            #expect(!prefs.includes(hidden))
        }
        #expect(Billing.allCases.allSatisfy(prefs.includes))
    }
}

@Test func legacyMigrationAcceptsValidValuesAndEmptyServices() throws {
    try withPrefs { defaults, home in
        let flipped = Preferences(defaults: defaults, home: home).language == "zh" ? "en" : "zh"
        try writeLegacy(#"{"lang":"\#(flipped)","global":"7d","services":[]}"#, home: home)
        let prefs = Preferences(defaults: defaults, home: home)
        #expect(prefs.language == flipped)
        #expect(prefs.period == "7d")
        #expect(!prefs.openDashboard)
        #expect(Provider.allCases.allSatisfy(prefs.includes))
    }
}

@Test func loginItemRefusesOutsideTheInstalledAppWithoutTouchingLaunchd() throws {
    // The test runner is never /Applications/ai-limit.app, so set(_:) must fail before any plist or launchctl IO.
    try #require(!LoginItem.available)
    #expect(throws: CocoaError.self) { try LoginItem.set(true) }
    #expect(throws: CocoaError.self) { try LoginItem.set(false) }
}

// MARK: - LoginItemStore (temp home + fake launchctl; never runs /bin/launchctl)

private final class LaunchctlRecorder: @unchecked Sendable {
    struct Failure: Error, Equatable { let operation: String }
    private let lock = NSLock()
    private var recorded: [String] = []
    private let failing: Set<String>

    init(failing: Set<String> = []) { self.failing = failing }

    var calls: [String] { lock.withLock { recorded } }

    func run(_ operation: String, _ target: String) throws {
        lock.withLock { recorded.append("\(operation) \(target)") }
        if failing.contains(operation) { throw Failure(operation: operation) }
    }
}

private let installedExecutable = "/Applications/ai-limit.app/Contents/MacOS/ai-limit"

private func withLoginStore(
    executablePath: String? = installedExecutable,
    failing: Set<String> = [],
    _ run: (LoginItemStore, LaunchctlRecorder, URL) throws -> Void
) throws {
    let home = FileManager.default.temporaryDirectory.appending(path: "ai-limit-login-" + UUID().uuidString)
    try FileManager.default.createDirectory(at: home, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: home) }
    let recorder = LaunchctlRecorder(failing: failing)
    let store = LoginItemStore(home: home, executablePath: executablePath, uid: 501, runLaunchctl: recorder.run)
    try run(store, recorder, home)
}

@Test func loginItemStoreProductionDefaultsAreUnavailableInTheTestRunner() {
    let store = LoginItemStore()
    #expect(!store.available)
    #expect(store.uid == getuid())
    #expect(store.home == FileManager.default.homeDirectoryForCurrentUser)
    #expect(store.target == "gui/\(getuid())/com.zhuchenxi.ai-limit")
}

@Test func loginItemStoreIsAvailableOnlyForTheInstalledExecutable() throws {
    for path in [nil, "", "/Applications/ai-limit.app/Contents/MacOS/ai-limit2", "/tmp/ai-limit", installedExecutable + "/"] as [String?] {
        try withLoginStore(executablePath: path) { store, recorder, home in
            #expect(!store.available)
            #expect(throws: CocoaError(.featureUnsupported)) { try store.set(true) }
            #expect(throws: CocoaError(.featureUnsupported)) { try store.set(false) }
            #expect(recorder.calls.isEmpty)
            #expect(!store.enabled)
            #expect(!FileManager.default.fileExists(atPath: home.appending(path: "Library").path))
        }
    }
    try withLoginStore { store, _, _ in #expect(store.available) }
}

@Test func loginItemStoreEnableWritesPlistAndEnablesTarget() throws {
    try withLoginStore { store, recorder, home in
        #expect(!store.enabled)
        try store.set(true)
        #expect(store.enabled)
        #expect(store.plist == home.appending(path: "Library/LaunchAgents/com.zhuchenxi.ai-limit.plist"))
        #expect(recorder.calls == ["enable gui/501/com.zhuchenxi.ai-limit"])

        let data = try Data(contentsOf: store.plist)
        #expect(String(decoding: data.prefix(5), as: UTF8.self) == "<?xml")
        var format = PropertyListSerialization.PropertyListFormat.binary
        let plist = try #require(
            try PropertyListSerialization.propertyList(from: data, options: [], format: &format) as? [String: Any])
        #expect(format == .xml)
        let log = home.appending(path: ".ai-limit-launchd.log").path
        #expect(plist["Label"] as? String == "com.zhuchenxi.ai-limit")
        #expect(plist["ProgramArguments"] as? [String] == [installedExecutable])
        #expect(plist["RunAtLoad"] as? Bool == true)
        #expect(plist["KeepAlive"] as? Bool == false)
        #expect(plist["StandardOutPath"] as? String == log)
        #expect(plist["StandardErrorPath"] as? String == log)
        #expect(log.hasPrefix(home.path))
        #expect(plist.count == 6)

        // Re-enabling overwrites the existing plist in place.
        try store.set(true)
        #expect(store.enabled)
        #expect(recorder.calls.count == 2)
    }
}

@Test func loginItemStoreEnableRemovesPlistWhenLaunchctlFails() throws {
    try withLoginStore(failing: ["enable"]) { store, recorder, _ in
        #expect(throws: LaunchctlRecorder.Failure(operation: "enable")) { try store.set(true) }
        #expect(!store.enabled)
        #expect(recorder.calls == ["enable gui/501/com.zhuchenxi.ai-limit"])
    }
}

@Test func loginItemStoreEnableFailsBeforeLaunchctlWhenLaunchAgentsIsUnwritable() throws {
    try withLoginStore { store, recorder, home in
        // A regular file where the Library directory should be blocks directory creation.
        try Data().write(to: home.appending(path: "Library"))
        #expect(throws: (any Error).self) { try store.set(true) }
        #expect(!store.enabled)
        #expect(recorder.calls.isEmpty)
    }
}

@Test func loginItemStoreDisableRunsLaunchctlThenRemovesPlist() throws {
    try withLoginStore { store, recorder, _ in
        try store.set(true)
        try store.set(false)
        #expect(!store.enabled)
        #expect(recorder.calls == ["enable gui/501/com.zhuchenxi.ai-limit", "disable gui/501/com.zhuchenxi.ai-limit"])
    }
}

@Test func loginItemStoreDisableRollsBackWhenPlistRemovalFails() throws {
    try withLoginStore { store, recorder, _ in
        #expect(!store.enabled)
        #expect(throws: CocoaError.self) { try store.set(false) }
        #expect(recorder.calls == ["disable gui/501/com.zhuchenxi.ai-limit", "enable gui/501/com.zhuchenxi.ai-limit"])
    }
    // A failing rollback is swallowed; the original removal error still propagates.
    try withLoginStore(failing: ["enable"]) { store, recorder, _ in
        #expect(throws: CocoaError.self) { try store.set(false) }
        #expect(recorder.calls == ["disable gui/501/com.zhuchenxi.ai-limit", "enable gui/501/com.zhuchenxi.ai-limit"])
    }
}

@Test func loginItemStoreDisableKeepsPlistWhenLaunchctlDisableFails() throws {
    try withLoginStore(failing: ["disable"]) { store, recorder, _ in
        try store.set(true)
        #expect(throws: LaunchctlRecorder.Failure(operation: "disable")) { try store.set(false) }
        #expect(store.enabled)
        #expect(recorder.calls == ["enable gui/501/com.zhuchenxi.ai-limit", "disable gui/501/com.zhuchenxi.ai-limit"])
    }
}

@Test func legacyMigrationRejectsOversizedAndMalformedFiles() throws {
    try withPrefs { defaults, home in
        let baselineLanguage = Preferences(defaults: defaults, home: home).language
        let flipped = baselineLanguage == "zh" ? "en" : "zh"
        let padding = String(repeating: " ", count: 32 * 1024)
        try writeLegacy(#"{"lang":"\#(flipped)","global":"7d","services":["claude"],"widget":true}"# + padding, home: home)
        let oversized = Preferences(defaults: defaults, home: home)
        #expect(oversized.language == baselineLanguage)
        #expect(oversized.period == "5h")
        #expect(!oversized.openDashboard)
        #expect(oversized.includes(.grok))

        try writeLegacy(#"{"lang":"#, home: home)
        let malformed = Preferences(defaults: defaults, home: home)
        #expect(malformed.period == "5h")
        #expect(malformed.includes(.grok))

        try writeLegacy(#"{"global":7}"#, home: home)
        #expect(Preferences(defaults: defaults, home: home).period == "5h")
    }
}
