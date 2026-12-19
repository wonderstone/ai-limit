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
