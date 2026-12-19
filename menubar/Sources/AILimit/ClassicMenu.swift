import AppKit

@MainActor
struct ClassicMenu {
    enum Command {
        case dashboard, refresh, pageSync, importReading, login, settings, quit
        case period(String), language(String), service(Provider), credit(Billing), open(URL)
    }

    private static let services: [Provider] = [
        .claude, .codex, .deepseek, .venice, .cloudflare, .runninghub,
        .google, .gemini, .googleFlow, .copilot, .grok, .llmAPI,
    ]
    private static let credits: [Billing] = [.openai, .claude, .google]

    let preferences: Preferences
    let quota: Quota?
    let status: String
    let apiUnavailable: Bool
    let pageFailures: Set<String>
    let dashboardVisible: Bool
    let loginAvailable: Bool
    let loginEnabled: Bool

    private var labels: Labels { preferences.labels }
    private var presentation: ReadingPresentation {
        ReadingPresentation(labels: labels, period: preferences.period)
    }

    func populate(_ menu: NSMenu, perform: @escaping (Command) -> Void) {
        menu.removeAllItems()
        menu.autoenablesItems = false
        menu.minimumWidth = 290

        func action(_ title: String, _ command: Command, checked: Bool = false) -> NSMenuItem {
            let item = MenuAction(title) { perform(command) }
            item.state = checked ? .on : .off
            return item
        }

        let services = Self.services.filter { preferences.includes($0) }
        let credits = Self.credits.filter { preferences.includes($0) }

        if let quota {
            let providers = services.compactMap { provider in
                quota.providers[provider.rawValue].map { (provider, $0) }
            }
            if !providers.isEmpty {
                menu.addItem(heading(labels("Provider quotas", "服务额度")))
                for (provider, reading) in providers {
                    let view = providerItems(provider, reading)
                    if let url = provider.dashboard {
                        view.header.submenu?.addItem(action(labels("Open \(name(provider))", "打开 \(name(provider)) 官网"), .open(url)))
                    }
                    menu.addItem(view.header)
                    view.rows.forEach(menu.addItem)
                }
                menu.addItem(.separator())
            }

            let balances = credits.compactMap { billing in
                quota.apiCredits.providers[billing.rawValue].map { (billing, $0) }
            }
            if !balances.isEmpty {
                menu.addItem(heading(labels("API credits", "API 额度")))
                for (billing, reading) in balances {
                    let item = creditItem(billing, reading)
                    item.submenu?.addItem(action(labels("Open billing", "打开账单页"), .open(billing.url)))
                    menu.addItem(item)
                }
                menu.addItem(.separator())
            }
        }

        menu.addItem(info(status))
        menu.addItem(action(dashboardVisible ? labels("Close quota widget", "关闭独立额度浮窗")
                                               : labels("Open quota widget", "打开独立额度浮窗"), .dashboard))
        menu.addItem(action(labels("Refresh now", "立即刷新"), .refresh))
        menu.addItem(action(labels("Sync website readings…", "同步官网读数…"), .pageSync))
        menu.addItem(action(labels("Import copied website reading", "导入已复制的官网读数"), .importReading))
        menu.addItem(.separator())

        let fiveHours = labels("5 hours", "5 小时")
        let sevenDays = labels("7 days", "7 天")
        let period = preferences.period == "5h" ? fiveHours : sevenDays
        let language = labels("English", "中文")
        menu.addItem(submenu(labels("Default window (\(period))", "默认窗口（\(period)）"), [
            action(fiveHours, .period("5h"), checked: preferences.period == "5h"),
            action(sevenDays, .period("7d"), checked: preferences.period == "7d"),
        ]))
        menu.addItem(submenu(labels("Language (\(language))", "语言（\(language)）"), [
            action("中文", .language("zh"), checked: preferences.language == "zh"),
            action("English", .language("en"), checked: preferences.language == "en"),
        ]))
        let selection: String
        if services.count == Self.services.count {
            selection = labels("All", "全部")
        } else if services.count <= 3 && !services.isEmpty {
            selection = services.map(name).joined(separator: ", ")
        } else {
            selection = labels("\(services.count) enabled", "已选 \(services.count) 项")
        }
        let serviceActions = Self.services.map { action(name($0), .service($0), checked: preferences.includes($0)) }
        let creditActions = Self.credits.map { action(name($0), .credit($0), checked: preferences.includes($0)) }
        menu.addItem(submenu(labels("Services (\(selection))", "监控服务（\(selection)）"),
                             serviceActions + [.separator()] + creditActions))

        let login = action(labels("Launch at Login", "开机自启"), .login, checked: loginEnabled)
        login.isEnabled = loginAvailable
        login.toolTip = loginAvailable ? nil : labels("Available in the installed app", "安装到“应用程序”后可设置登录启动")
        menu.addItem(login)
        menu.addItem(.separator())

        let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? ""
        let build = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String ?? ""
        let project = version.isEmpty ? "ai-limit" : "ai-limit \(version)"
        let repository = URL(string: "https://github.com/zhuchenxi113/ai-limit")!
        menu.addItem(submenu(labels("Project (\(project))", "项目信息（\(project)）"), [
            action(labels("Settings…", "设置…"), .settings),
            action(labels("Open project repository", "打开项目仓库"), .open(repository)),
            info(build.isEmpty ? project : "\(project) (\(build))"),
        ]))
        menu.addItem(.separator())
        menu.addItem(action(labels("Quit", "退出"), .quit))
    }

    private func providerItems(_ provider: Provider, _ reading: Record) -> (header: NSMenuItem, rows: [NSMenuItem]) {
        let failed = provider == .grok && pageFailures.contains(provider.rawValue)
        let stale = failed || apiUnavailable || presentation.isStale(reading)
        let allRows = presentation.provider(provider, reading)
        let note = failed ? labels("Website sync failed", "官网读数同步失败") : presentation.note(reading)
        let plan = reading.text("plan_label") ?? reading.text("plan").flatMap {
            $0 == "?" ? nil : $0.replacingOccurrences(of: "_", with: " ").capitalized
        }
        let title = name(provider) + (plan.map { labels(" Plan: \($0)", " 方案：\($0)") } ?? "")
        let warning = allRows.isEmpty || (note != nil && !reading.flag("available")) ? " ⚠️" : ""
        let staleSuffix = stale ? labels(" · Stale", " · 旧数据") : ""
        let isWindowed = provider == .claude || provider == .codex
        let detailRows = allRows.map { row($0, monthly: provider == .copilot) }
        var details = metadata(reading, note: note)
        details.append(contentsOf: detailRows)

        if isWindowed {
            let header = submenu(title + warning + staleSuffix, details)
            let windows = [preferences.period, preferences.period == "5h" ? "7d" : "5h"].compactMap { key -> NSMenuItem? in
                guard let remaining = reading.number("\(key)_left"), (0...100).contains(remaining) else { return nil }
                let value = QuotaLine(label: key, value: "\(labels.number(remaining))%", percent: remaining,
                                      reset: reading["\(key)_reset"]?.date)
                return row(value, showUnknownReset: true)
            }
            return (header, windows.isEmpty ? [info("  " + short(note ?? labels("Quota unavailable", "额度暂不可用")))] : windows)
        }

        if let plan { details.insert(info(labels("Plan: \(plan)", "方案：\(plan)")), at: 0) }
        if stale { details.insert(info(labels("Stale reading", "旧数据")), at: 0) }
        let header = submenu(name(provider) + warning + staleSuffix, details)
        if let summary = allRows.first {
            let detail = stale ? labels("Stale", "旧数据") : dateDetail(summary, monthly: provider == .copilot)
            setColumns(header, [name(provider) + warning, short(value(summary), limit: 30), short(detail ?? "")])
        }
        return (header, [])
    }

    private func creditItem(_ billing: Billing, _ reading: Record) -> NSMenuItem {
        let failed = billing == .openai && pageFailures.contains(billing.rawValue)
        let stale = failed || apiUnavailable || presentation.isStale(reading)
        let note = failed ? labels("Website sync failed", "官网读数同步失败") : presentation.note(reading)
        let lines = presentation.credit(reading)
        let details = metadata(reading, note: note) + lines.map { row($0) }
        let item = submenu(name(billing), details)
        let amount = reading.number("total") ?? reading.number("promotional_balance") ?? reading.number("purchased_balance")
        let balance = amount.map { labels.amount($0, reading.text("currency")) } ?? labels("Unavailable", "不可用")
        let expiry = reading.value("next_expiry") ?? reading.object("next_expiring_tranche").value("expires_at")
        let detail = stale ? labels("Stale", "旧数据")
            : labels.date(expiry).map { labels("Expires \($0)", "\($0) 到期") }
        setColumns(item, [name(billing), balance, detail ?? ""])
        return item
    }

    private func metadata(_ reading: Record, note: String?) -> [NSMenuItem] {
        let source = reading.text("source").map {
            switch $0 {
            case "web", "claude.ai": "browser live"
            case "snapshot": "local snapshot"
            case "live": "codex app-server"
            default: $0
            }
        }
        let observed = labels.date(reading.value("observed_at"))
        return [
            source.map { labels("Source: \($0)", "来源：\($0)") },
            observed.map { labels("Last read: \($0)", "最近读取：\($0)") },
            note,
        ].compactMap { $0 }.map { info(short($0)) }
    }

    private func name(_ provider: Provider) -> String {
        switch provider {
        case .codex: "CodeX"
        case .google: "Google"
        case .gemini: "Gemini App"
        case .copilot: "Copilot"
        default: provider.name
        }
    }

    private func name(_ billing: Billing) -> String {
        billing == .google ? "Google AI Studio" : billing.name
    }

    private func value(_ line: QuotaLine) -> String {
        line.percent == nil ? line.value : labels("\(line.value) left", "\(line.value) 剩余")
    }

    private func row(_ line: QuotaLine, monthly: Bool = false, showUnknownReset: Bool = false) -> NSMenuItem {
        let item = MenuAction("") {}
        let detail = dateDetail(line, monthly: monthly) ?? (showUnknownReset ? "↻ ?" : "")
        setColumns(item, ["  " + short(line.label, limit: 36), short(value(line), limit: 36), short(detail)])
        return item
    }

    private func dateDetail(_ line: QuotaLine, monthly: Bool) -> String? {
        if let reset = line.reset { return "↻ " + labels.menuReset(reset, monthly: monthly) }
        return line.detail
    }

    private func setColumns(_ item: NSMenuItem, _ columns: [String]) {
        let font = NSFont.menuFont(ofSize: 0)
        let style = NSMutableParagraphStyle()
        // AppKit uses the same tab positions in both languages for standard windows.
        let width = (columns[0] as NSString).size(withAttributes: [.font: font]).width
        let valueWidth = (columns[1] as NSString).size(withAttributes: [.font: font]).width
        let valueColumn = max(138, ceil(width) + 12)
        style.tabStops = [
            NSTextTab(textAlignment: .left, location: valueColumn),
            NSTextTab(textAlignment: .left, location: valueColumn + max(94, ceil(valueWidth) + 12)),
        ]
        let title = columns.joined(separator: "\t")
        item.title = title
        item.attributedTitle = NSAttributedString(string: title, attributes: [.font: font, .paragraphStyle: style])
    }

    private func short(_ text: String, limit: Int = 60) -> String {
        let line = text.split(whereSeparator: \.isNewline).joined(separator: " ")
        return line.count > limit ? String(line.prefix(limit - 1)) + "…" : line
    }

    private func heading(_ title: String) -> NSMenuItem {
        let item = info(title)
        item.attributedTitle = NSAttributedString(string: title, attributes: [
            .font: NSFont.systemFont(ofSize: NSFont.smallSystemFontSize, weight: .semibold),
            .foregroundColor: NSColor.secondaryLabelColor,
        ])
        return item
    }

    private func info(_ title: String) -> NSMenuItem {
        let item = NSMenuItem(title: title, action: nil, keyEquivalent: "")
        item.isEnabled = false
        return item
    }

    private func submenu(_ title: String, _ items: [NSMenuItem]) -> NSMenuItem {
        let item = NSMenuItem(title: title, action: nil, keyEquivalent: "")
        item.submenu = makeMenu(items)
        return item
    }

    private func makeMenu(_ items: [NSMenuItem]) -> NSMenu {
        let menu = NSMenu()
        menu.autoenablesItems = false
        items.forEach(menu.addItem)
        return menu
    }
}

@MainActor
private final class MenuAction: NSMenuItem {
    private let handler: () -> Void

    init(_ title: String, handler: @escaping () -> Void) {
        self.handler = handler
        super.init(title: title, action: #selector(invoke(_:)), keyEquivalent: "")
        target = self
    }

    @available(*, unavailable)
    required init(coder: NSCoder) { fatalError("init(coder:) is unavailable") }

    @objc private func invoke(_ sender: NSMenuItem) { handler() }
}

extension Labels {
    func menuReset(_ reset: Date, monthly: Bool = false, now: Date = Date()) -> String {
        var calendar = Calendar(identifier: .iso8601)
        calendar.timeZone = .current
        let today = calendar.startOfDay(for: now)
        let target = calendar.startOfDay(for: reset)
        let days = calendar.dateComponents([.day], from: today, to: target).day ?? 0
        let nextWeek = calendar.dateInterval(of: .weekOfYear, for: today)?.end
        let time = reset.formatted(.dateTime.hour(.twoDigits(amPM: .omitted)).minute(.twoDigits).locale(Locale(identifier: "en_GB")))
        let chinese = language == "zh"
        let monthDay = reset.formatted(.dateTime.month(chinese ? .twoDigits : .abbreviated).day().locale(Locale(identifier: chinese ? "zh_CN" : "en_US")))

        if monthly {
            let year = calendar.component(.year, from: reset)
            let date = calendar.component(.year, from: now) == year ? monthDay : self("\(monthDay), \(year)", "\(year)年\(monthDay)")
            let relative = days <= 0 ? self("today", "今天")
                : days == 1 ? self("tomorrow", "明天") : self("in \(days) days", "\(days) 天后")
            return "\(date) \(time) · \(relative)"
        }

        let day: String
        switch days {
        case 0: day = self("today", "今天")
        case 1: day = self("tomorrow", "明天")
        case 2: day = self("2 days", "后天")
        default:
            let weekday = reset.formatted(.dateTime.weekday(.abbreviated).locale(Locale(identifier: chinese ? "zh_CN" : "en_US")))
            if let nextWeek, target >= nextWeek {
                let isNext = calendar.isDate(nextWeek, equalTo: target, toGranularity: .weekOfYear)
                day = isNext ? self("next \(weekday)", "下\(weekday)") : monthDay
            } else {
                day = weekday
            }
        }
        return chinese ? day.padding(toLength: max(3, day.count), withPad: "　", startingAt: 0) + " " + time
            : "\(time)  \(day)"
    }
}
