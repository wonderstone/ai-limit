import AppKit
import Testing
@testable import AILimit

@MainActor
private func withMenu(language: String, quota json: String, visible: Bool = false,
                      configure: (inout Preferences) -> Void = { _ in },
                      _ test: (NSMenu, () -> [ClassicMenu.Command]) throws -> Void) throws {
    _ = NSApplication.shared
    let suite = "AILimitTests.\(UUID())"
    let defaults = try #require(UserDefaults(suiteName: suite))
    defer { defaults.removePersistentDomain(forName: suite) }
    var preferences = Preferences(defaults: defaults, home: FileManager.default.temporaryDirectory)
    preferences.language = language
    preferences.period = "7d"
    configure(&preferences)
    let quota = try JSONDecoder().decode(Quota.self, from: Data(json.utf8))
    let menu = NSMenu()
    var commands: [ClassicMenu.Command] = []
    ClassicMenu(preferences: preferences, quota: quota, dashboardVisible: visible,
                loginAvailable: true, loginEnabled: true).populate(menu) { commands.append($0) }
    try test(menu) { commands }
}

@MainActor
private func titles(_ menu: NSMenu) -> [String] {
    menu.items.map { $0.isSeparatorItem ? "-" : $0.title }
}

@MainActor
private func click(_ item: NSMenuItem) throws {
    let action = try #require(item.action)
    #expect(NSApplication.shared.sendAction(action, to: item.target, from: item))
}

private let healthy = """
{
  "providers": {
    "claude": {"available":true, "plan":"Ultra", "5h_left":42, "7d_left":81},
    "codex": {"available":true, "7d_left":57},
    "google": {"available":true, "error_class":"waiting_reset"}
  },
  "api_credits": {"providers": {"google": {"status":"ok", "promotional_balance":21.50, "currency":"NZD"}}}
}
"""

@MainActor
@Test func classicMenuMatchesTheLegacyChineseLayoutWithoutQuotaRows() throws {
    try withMenu(language: "zh", quota: healthy) { menu, commands in
        let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String
        let project = version.map { "ai-limit \($0)" } ?? "ai-limit"
        #expect(titles(menu) == [
            "打开独立额度浮窗", "立即刷新", "同步官网读数…", "导入已复制的官网读数", "-",
            "默认窗口（7 天）", "语言（中文）", "监控服务（全部）", "开机自启", "-",
            "打开 CodeX 分析页", "打开 Claude 用量页", "打开 Claude API 账单页", "打开 OpenAI API 账单页",
            "打开 DeepSeek 用量页", "打开 Venice API 页", "打开 RunningHub", "打开 Cloudflare 额度页",
            "打开 Google 配额说明页", "打开 Google API 赠金页", "打开 Gemini App 用量页", "打开 Google Flow",
            "打开 Copilot 用量页", "打开 Grok 用量页", "-",
            "项目信息（\(project)）", "-", "退出",
        ])
        #expect(menu.item(withTitle: "开机自启")?.state == .on)

        try click(try #require(menu.item(withTitle: "打开 Google API 赠金页")))
        let about = try #require(menu.items.first { $0.title.hasPrefix("项目信息") }?.submenu)
        try click(try #require(about.item(withTitle: "打开项目仓库")))
        let windows = try #require(menu.item(withTitle: "默认窗口（7 天）")?.submenu)
        #expect(windows.items.map(\.state) == [.off, .on])
        try click(try #require(windows.items.first))

        let sent = commands()
        #expect(sent.count == 3)
        guard sent.count == 3, case .open(let credits) = sent[0], case .open(let repository) = sent[1],
              case .period(let period) = sent[2] else { Issue.record("unexpected commands"); return }
        #expect(credits.absoluteString == "https://me.developers.google.com/benefits")
        #expect(repository.absoluteString == "https://github.com/wonderstone/ai-limit")
        #expect(period == "5h")
    }
}

@MainActor
@Test func classicMenuUsesLegacyEnglishLabels() throws {
    try withMenu(language: "en", quota: healthy, visible: true,
                 configure: { $0.set(Provider.gemini, visible: false) }) { menu, _ in
        #expect(Array(titles(menu).prefix(4)) == [
            "Hide quota widget", "Refresh now", "Sync website readings…", "Import copied website reading",
        ])
        #expect(menu.item(withTitle: "Default window (7 days)") != nil)
        #expect(menu.item(withTitle: "Open Venice API dashboard") != nil)
        let services = try #require(menu.items.first { $0.title.hasPrefix("Services (Claude Code, CodeX, ") }?.submenu)
        #expect(services.item(withTitle: "Gemini App")?.state == .off)
        #expect(services.item(withTitle: "Claude Code")?.state == .on)
        #expect(services.item(withTitle: "Google AI Studio")?.state == .on)
    }
}

@MainActor
@Test func classicMenuPutsSignInActionsOnTopOnlyForMonitoredFailures() throws {
    let failing = """
    {
      "providers": {
        "copilot": {"available":false, "error":"GitHub Copilot sign-in not found"},
        "grok": {"available":false, "needs_human":true, "error_class":"auth_expired"},
        "venice": {"available":false, "error":"HTTP 502"}
      },
      "api_credits": {"providers": {"claude": {"status":"error", "error_code":"auth_unavailable"}}}
    }
    """
    try withMenu(language: "zh", quota: failing, configure: { $0.set(Provider.grok, visible: false) }) { menu, commands in
        #expect(Array(titles(menu).prefix(4)) == ["⚠️ 重新登录 Copilot…", "⚠️ 重新登录 Claude API…", "-", "打开独立额度浮窗"])
        try click(menu.items[0])
        try click(menu.items[1])
        let urls = commands().compactMap { command -> URL? in
            if case .open(let url) = command { url } else { nil }
        }
        #expect(urls == [Provider.copilot.dashboard, Billing.claude.url])
    }
    try withMenu(language: "en", quota: failing) { menu, _ in
        #expect(Array(titles(menu).prefix(3)) == ["⚠️ Sign in to Copilot…", "⚠️ Sign in to Grok…", "⚠️ Sign in to Claude API…"])
    }
}
