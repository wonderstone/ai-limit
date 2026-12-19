import AppKit
import Testing
@testable import AILimit

@MainActor
@Test func classicMenuShowsWindowAndCreditRowsWithWorkingSubmenus() throws {
    let suite = "AILimitTests.\(UUID())"
    let defaults = try #require(UserDefaults(suiteName: suite))
    defer { defaults.removePersistentDomain(forName: suite) }
    var preferences = Preferences(defaults: defaults, home: FileManager.default.temporaryDirectory)
    preferences.language = "zh"
    preferences.period = "7d"
    preferences.set(Provider.gemini, visible: false)

    let quota = try JSONDecoder().decode(Quota.self, from: Data("""
    {
      "providers": {
        "claude": {"available":true, "plan":"Ultra", "5h_left":42, "7d_left":81, "7d_reset":"2026-12-22T14:00:00Z"},
        "codex": {"available":true, "7d_left":57, "buckets":[{"display_name":"Extra","remaining_percent":60}]},
        "gemini": {"available":true, "remaining_percent":34}
      },
      "api_credits": {"providers": {
        "google": {"status":"ok", "promotional_balance":21.50, "currency":"NZD"}
      }}
    }
    """.utf8))
    let menu = NSMenu()
    var selectedPeriod: String?
    ClassicMenu(preferences: preferences, quota: quota, status: "上次刷新: 12:34:56",
                apiUnavailable: false, pageFailures: [], dashboardVisible: false,
                loginAvailable: true, loginEnabled: true).populate(menu) { command in
        if case .period(let period) = command { selectedPeriod = period }
    }

    let titles = menu.items.map(\.title)
    let claude = try #require(titles.firstIndex(of: "Claude Code 方案：Ultra"))
    #expect(titles[claude + 1].hasPrefix("  7d\t81% 剩余\t↻"))
    #expect(titles[claude + 2] == "  5h\t42% 剩余\t↻ ?")
    #expect(!titles.contains(where: { $0.hasPrefix("Gemini App") }))
    #expect(titles.contains(where: { $0.hasPrefix("Google AI Studio\t") && $0.contains("21.50") }))
    #expect(titles.contains("同步官网读数…"))
    #expect(menu.item(withTitle: "开机自启")?.state == .on)
    #expect(titles.last == "退出")

    let windows = try #require(menu.item(withTitle: "默认窗口（7 天）")?.submenu)
    #expect(windows.items.map(\.state) == [.off, .on])
    let firstWindow = try #require(windows.items.first)
    let selectWindow = try #require(firstWindow.action)
    #expect(NSApplication.shared.sendAction(selectWindow, to: firstWindow.target, from: firstWindow))
    #expect(selectedPeriod == "5h")
    let services = try #require(menu.items.first(where: { $0.title.hasPrefix("监控服务") })?.submenu)
    #expect(services.item(withTitle: "Gemini App")?.state == .off)
    #expect(services.item(withTitle: "Claude Code")?.state == .on)
}

@MainActor
@Test func allServicesFitWithinCompactMenuHeight() throws {
    _ = NSApplication.shared
    let suite = "AILimitTests.\(UUID())"
    let defaults = try #require(UserDefaults(suiteName: suite))
    defer { defaults.removePersistentDomain(forName: suite) }
    let preferences = Preferences(defaults: defaults, home: FileManager.default.temporaryDirectory)
    let providers = Dictionary(uniqueKeysWithValues: Provider.allCases.map {
        ($0.rawValue, ["available": JSONValue.bool(true), "5h_left": .number(80), "7d_left": .number(64)])
    })
    let credits = Dictionary(uniqueKeysWithValues: Billing.allCases.map {
        ($0.rawValue, ["total": JSONValue.number(12.5), "currency": .string("USD")])
    })
    let quota = Quota(providers: providers, apiCredits: .init(providers: credits), generatedAt: nil)
    let menu = NSMenu()
    ClassicMenu(preferences: preferences, quota: quota, status: "Last refresh: 12:34:56",
                apiUnavailable: false, pageFailures: [], dashboardVisible: false,
                loginAvailable: true, loginEnabled: true).populate(menu) { _ in }

    #expect(menu.items.allSatisfy { $0.view == nil })
    let height = menu.size.height
    #expect(height > 0 && height < 860, "Full menu height: \(height) pt")
}
