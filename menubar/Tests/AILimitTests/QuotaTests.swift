import Foundation
import Testing
@testable import AILimit

@Test func displaysMixedWireValuesAndLabelsStaleReadings() throws {
    let quota = try JSONDecoder().decode(Quota.self, from: Data("""
    {
      "providers": {
        "codex": {
          "available": true, "5h_left": "24.5", "7d_left": 70,
          "credits": { "has_credits": true, "balance": "37" },
          "next_expiring_tranche": { "remaining": 7, "expires_at": "2026-12-21T12:00:00Z" },
          "cache": { "status": "stale-fallback" }
        },
        "google_flow": { "balance_total": 0, "reset_at": null, "reset_time": "2026-12-21T12:00:00Z" }
      },
      "api_credits": {
        "providers": {
          "openai": { "status": "stale", "total": "1.25", "currency": "USD" },
          "claude": { "status": "unknown", "total": null, "error_code": "binding_required" }
        }
      }
    }
    """.utf8))

    let view = ReadingPresentation(labels: Labels(language: "en"), period: "7d")
    let codex = try #require(quota.providers["codex"])
    #expect(view.isStale(codex))
    let rows = view.provider(.codex, codex)
    #expect(rows.map(\.percent) == [70, 24.5, nil, nil])
    #expect(rows[3].label == "Expiring next")

    let flow = view.provider(.googleFlow, try #require(quota.providers["google_flow"]))
    #expect(flow.first?.value == "0")
    #expect(flow.first?.detail?.hasPrefix("Resets ") == true)

    let openai = try #require(quota.apiCredits.providers["openai"])
    #expect(view.isStale(openai))
    #expect(view.credit(openai).first?.value == "$1.25")

    let claude = try #require(quota.apiCredits.providers["claude"])
    #expect(view.credit(claude).isEmpty)
    #expect(view.note(claude) == "Account binding required")
}

@Test func migratesLegacyDisplayPreferences() throws {
    let home = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
    try FileManager.default.createDirectory(at: home, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: home) }
    try Data(#"{"lang":"zh","global":"7d","services":["claude","codex"],"widget":true}"#.utf8)
        .write(to: home.appending(path: ".ai-limit-menubar.json"))

    let suite = "AILimitTests.\(UUID())"
    let defaults = try #require(UserDefaults(suiteName: suite))
    defer { defaults.removePersistentDomain(forName: suite) }

    var preferences = Preferences(defaults: defaults, home: home)
    #expect(preferences.language == "zh")
    #expect(preferences.period == "7d")
    #expect(preferences.openDashboard)
    #expect(preferences.includes(.claude as Provider))
    #expect(!preferences.includes(.gemini))
    preferences.set(.gemini, visible: true)
    #expect(Preferences(defaults: defaults, home: home).includes(.gemini))
}

@Test func detailPresentationIncludesGrantExpiriesAndMultiBatchBreakdowns() throws {
    let quota = try JSONDecoder().decode(Quota.self, from: Data("""
    {
      "providers": {
        "codex": {
          "available": true, "7d_left": 46,
          "credits": {
            "has_credits": true, "balance": "26268.3",
            "batches": [
              {"remaining": 23643.3, "expires_at": "2027-01-20T00:00:00Z", "grant_type": "promotional_credit"},
              {"remaining": 2625, "expires_at": "2027-09-14T21:41:57Z", "grant_type": "auto_recharge_credit"}
            ],
            "next_expiring_tranche": {"remaining": 23643.3, "expires_at": "2027-01-20T00:00:00Z"}
          }
        },
        "runninghub": {
          "available": true, "remain_points": 12551.98, "remain_money": 4.35, "currency": "USD",
          "point_batches": [
            {"remaining": 300, "expires_at": "2027-01-09T14:28:00Z", "source": "会员加赠"},
            {"remaining": 1195.4, "expires_at": "2027-04-17T22:31:32Z", "source": "旧付费RH币折算"}
          ]
        }
      },
      "api_credits": {
        "providers": {
          "claude": {
            "currency": "USD", "total": 140.95, "promotional_balance": 140.94, "purchased_balance": 0,
            "grants": [{"remaining": 140.94, "expires_at": "2027-01-11T00:00:00Z", "spendable": true, "expired": false}],
            "next_expiring_tranche": {"remaining": 140.94, "expires_at": "2027-01-11T00:00:00Z"}
          },
          "google": {
            "currency": "NZD", "promotional_balance": 207.95,
            "grants": [
              {"remaining": 0, "expires_at": "2027-04-07T04:39:41+00:00", "spendable": false, "expired": false},
              {"remaining": 29.95, "expires_at": "2027-11-22T11:37:16+00:00", "name": "Cloud grant A", "spendable": true},
              {"remaining": 178, "expires_at": "2027-11-25T19:29:59+00:00", "name": "Cloud grant B", "spendable": true}
            ],
            "next_expiring_tranche": {"remaining": 29.95, "expires_at": "2027-11-22T11:37:16+00:00"}
          }
        }
      }
    }
    """.utf8))

    let labels = Labels(language: "zh")
    let fixedNow = try #require(JSONValue.string("2026-12-21T20:00:00Z").date)
    let view = ReadingPresentation(labels: labels, period: "7d", now: fixedNow)

    let codexLines = view.provider(.codex, try #require(quota.providers["codex"]))
    #expect(codexLines.contains { $0.label == "赠金批次" && $0.detail == labels.day(.string("2027-01-20T00:00:00Z")) })
    #expect(codexLines.contains { $0.label == "购金批次" && $0.detail == labels.day(.string("2027-09-14T21:41:57Z")) })
    #expect(codexLines.contains { $0.label == "即将到期" && $0.detail == labels.day(.string("2027-01-20T00:00:00Z")) })

    let rhLines = view.provider(.runninghub, try #require(quota.providers["runninghub"]))
    #expect(rhLines.contains { $0.label == "会员加赠" && $0.detail == labels.day(.string("2027-01-09T14:28:00Z")) })
    #expect(rhLines.contains { $0.label == "旧付费RH币折算" && $0.detail == labels.day(.string("2027-04-17T22:31:32Z")) })

    let claudeLines = view.credit(try #require(quota.apiCredits.providers["claude"]))
    #expect(claudeLines.contains { $0.label == "赠金" && $0.detail == labels.day(.string("2027-01-11T00:00:00Z")) })

    let googleLines = view.credit(try #require(quota.apiCredits.providers["google"]))
    #expect(googleLines.contains { $0.label == "Cloud grant A" && $0.detail == labels.day(.string("2027-11-22T11:37:16+00:00")) })
    #expect(googleLines.contains { $0.label == "Cloud grant B" && $0.detail == labels.day(.string("2027-11-25T19:29:59+00:00")) })

    // Past-expired batches without an explicit `expired: true` flag are still excluded from activeGrants.
    let now = Date(timeIntervalSince1970: 1_800_000_000)
    let mixed: [Record] = [
        ["remaining": .number(100), "expires_at": .string("2026-01-01T00:00:00Z")],
        ["remaining": .number(50), "expires_at": .string("2028-01-01T00:00:00Z")],
    ]
    #expect(ReadingPresentation.activeGrants(mixed, now: now).count == 1)
}
