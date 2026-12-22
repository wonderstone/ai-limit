import AppKit

@MainActor
final class DashboardSurface: NSViewController {
    static let defaultSize = NSSize(width: 660, height: 850)
    private let scroll = DashboardScroll()

    override func loadView() { view = scroll }

    func update(_ content: DashboardContent, labels: Labels, version: String, routing: String?,
                routingByok: RoutingSummary.ByokSummary? = nil,
                status: String, actions: [ActionButton], emptyAction: ActionButton?,
                open: @escaping (URL) -> Void,
                detail: @escaping (DashboardContent.Source) -> Void = { _ in },
                menu: @escaping (DashboardContent.Source) -> NSMenu?) {
        _ = view
        scroll.canvas.update(content, labels: labels, version: version, routing: routing,
                             routingByok: routingByok, status: status,
                             actions: actions, emptyAction: emptyAction, open: open, detail: detail, menu: menu)
        scroll.layoutDashboard()
    }
}

private final class DashboardScroll: NSScrollView {
    let canvas = DashboardCanvas()

    init() {
        super.init(frame: NSRect(origin: .zero, size: DashboardSurface.defaultSize))
        drawsBackground = true
        backgroundColor = dashboardColor(0x15171c)
        scrollerStyle = .overlay
        scrollerKnobStyle = .light
        hasVerticalScroller = true
        autohidesScrollers = true
        documentView = canvas
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError("init(coder:) is unavailable") }

    override func layout() {
        super.layout()
        layoutDashboard()
    }

    func layoutDashboard() {
        guard contentSize.width >= 360 else { return }
        let offset = contentView.bounds.origin.y
        guard canvas.render(width: contentSize.width) else { return }
        let bottom = max(0, canvas.frame.height - contentSize.height)
        contentView.scroll(to: NSPoint(x: 0, y: max(0, min(offset, bottom))))
        reflectScrolledClipView(contentView)
    }
}

private class DashboardBox: NSView {
    override var isFlipped: Bool { true }
}

private final class DashboardCanvas: DashboardBox {
    private var content: DashboardContent?
    private var labels = Labels(language: "en")
    private var version = ""
    private var routing: String?
    private var routingByok: RoutingSummary.ByokSummary?
    private var status = ""
    private var actions: [ActionButton] = []
    private var emptyAction: ActionButton?
    private var contextMenu: ((DashboardContent.Source) -> NSMenu?)?
    private var openURL: ((URL) -> Void)?
    private var openDetail: ((DashboardContent.Source) -> Void)?
    private var renderedWidth: CGFloat?

    private let margin: CGFloat = 18
    private let columnGap: CGFloat = 14
    private let blockGap: CGFloat = 10
    private let muted: UInt32 = 0xa1a1aa
    private let divider: UInt32 = 0x2d313b

    func update(_ content: DashboardContent, labels: Labels, version: String, routing: String?,
                routingByok: RoutingSummary.ByokSummary? = nil,
                status: String, actions: [ActionButton], emptyAction: ActionButton?,
                open: @escaping (URL) -> Void,
                detail: @escaping (DashboardContent.Source) -> Void,
                menu: @escaping (DashboardContent.Source) -> NSMenu?) {
        self.content = content
        self.openURL = open
        self.openDetail = detail
        self.labels = labels
        self.version = version
        self.routing = routing
        self.routingByok = routingByok
        self.status = status
        self.actions = actions
        self.emptyAction = emptyAction
        self.contextMenu = menu
        renderedWidth = nil
    }

    @discardableResult
    func render(width: CGFloat) -> Bool {
        guard let content, renderedWidth != width else { return false }
        renderedWidth = width
        subviews.forEach { $0.removeFromSuperview() }

        let innerWidth = width - 2 * margin
        var controlsX = width - margin
        for button in actions.reversed() {
            controlsX -= 24
            button.frame = NSRect(x: controlsX, y: margin, width: 24, height: 24)
            addSubview(button)
            controlsX -= 6
        }
        text("AI Limit", NSRect(x: margin, y: margin, width: 170, height: 24), size: 22, weight: .bold)
        if !version.isEmpty {
            text(version, NSRect(x: controlsX - 116, y: margin, width: 112, height: 24),
                 size: 11, weight: .medium, color: 0x8e8e93, alignment: .right)
        }

        var top = margin + 36
        if routing != nil || routingByok != nil {
            let banner = box("routing", NSRect(x: margin, y: top, width: innerWidth, height: 22),
                             fill: 0x1c2430, border: 0x2e3b4e, radius: 7)
            let pad: CGFloat = 9
            let usable = innerWidth - 2 * pad
            let gap: CGFloat = 8
            func fit(_ value: String, size: CGFloat, weight: NSFont.Weight) -> CGFloat {
                ceil(label(value, size: size, weight: weight).fittingSize.width)
            }
            if let routing, let byok = routingByok {
                let candidates = [byok.text, byok.compact, byok.badge].compactMap { $0 }
                let left10 = fit(routing, size: 10, weight: .medium)
                let left9 = fit(routing, size: 9, weight: .medium)
                var chosen: (leftSize: CGFloat, byokSize: CGFloat, byokText: String, byokWidth: CGFloat)?
                for candidate in candidates {
                    let w = fit(candidate, size: 9.5, weight: .semibold)
                    if left10 + gap + w <= usable {
                        chosen = (10, 9.5, candidate, w)
                        break
                    }
                }
                if chosen == nil {
                    for candidate in candidates {
                        let w = fit(candidate, size: 9, weight: .semibold)
                        if left9 + gap + w <= usable {
                            chosen = (9, 9, candidate, w)
                            break
                        }
                    }
                }
                let finalLeftSize = chosen?.leftSize ?? 9
                let finalByokSize = chosen?.byokSize ?? 9
                let finalByokText = chosen?.byokText ?? byok.badge
                let byokWidth = chosen?.byokWidth ?? min(fit(finalByokText, size: finalByokSize, weight: .semibold), usable * 0.42)
                let byokX = innerWidth - pad - byokWidth
                let leftWidth = max(0, byokX - pad - gap)
                let byokField = text(finalByokText, NSRect(x: byokX, y: 0, width: byokWidth, height: 22),
                                     size: finalByokSize, weight: .semibold, color: 0xfbbf24, alignment: .right, in: banner)
                byokField.identifier = NSUserInterfaceItemIdentifier("routingByok")
                byokField.toolTip = byok.tooltip
                if leftWidth > 0 {
                    let leftField = text(routing, NSRect(x: pad, y: 0, width: leftWidth, height: 22),
                                         size: finalLeftSize, weight: .medium, color: 0xcbd5e1, in: banner)
                    leftField.toolTip = routing
                }
            } else if let byok = routingByok {
                let byokField = text("⚡ \(byok.text)", NSRect(x: pad, y: 0, width: usable, height: 22),
                                     size: 9.5, weight: .semibold, color: 0xfbbf24, alignment: .left, in: banner)
                byokField.identifier = NSUserInterfaceItemIdentifier("routingByok")
                byokField.toolTip = byok.tooltip
            } else if let routing {
                let fits10 = fit(routing, size: 10, weight: .medium) <= usable
                let field = text(routing, NSRect(x: pad, y: 0, width: usable, height: 22),
                                 size: fits10 ? 10 : 9, weight: .medium, color: 0xcbd5e1, in: banner)
                field.toolTip = routing
            }
            top += 28
        }

        let twoColumns = width >= 470 && content.columns.allSatisfy { !$0.isEmpty }
        let columnWidth = twoColumns ? floor((innerWidth - columnGap) / 2) : innerWidth
        var bottom = top
        for (index, blocks) in content.columns.enumerated() {
            let x = margin + (twoColumns ? CGFloat(index) * (columnWidth + columnGap) : 0)
            var y = twoColumns ? top : bottom
            for block in blocks {
                y += drawBlock(block, x: x, y: y, width: columnWidth) + blockGap
            }
            if index == 0, twoColumns, !content.alerts.isEmpty {
                y += drawAlerts(content.alerts, x: x, y: y, width: columnWidth) + blockGap
            }
            bottom = max(bottom, y)
        }

        if !twoColumns, !content.alerts.isEmpty {
            bottom += drawAlerts(content.alerts, x: margin, y: bottom, width: innerWidth) + blockGap
        }
        if let emptyAction {
            emptyAction.frame = NSRect(x: margin, y: bottom, width: 190, height: 26)
            addSubview(emptyAction)
            bottom += 36
        }
        text(status, NSRect(x: margin, y: bottom, width: innerWidth, height: 16),
             size: 10, color: muted)
        setFrameSize(NSSize(width: width, height: bottom + 16 + margin))
        return true
    }

    private func drawBlock(_ block: DashboardContent.Block, x: CGFloat, y: CGFloat, width: CGFloat) -> CGFloat {
        switch block.layout {
        case .balances: return drawBalances(block, x: x, y: y, width: width)
        case .keys: return drawKeys(block, x: x, y: y, width: width)
        case .standard: break
        }
        let container = box(block.title, NSRect(x: x, y: y, width: width, height: 0),
                            fill: block.framed ? 0x1c1f26 : nil, border: block.framed ? divider : nil, radius: 10)
        let inset: CGFloat = block.framed ? 14 : 4
        let inner = width - 2 * inset
        var top: CGFloat = block.framed ? 6 : 0

        heading(block.title, badge: block.badge,
                frame: NSRect(x: inset, y: top, width: inner, height: block.framed ? 22 : 20),
                size: block.framed ? 14 : 12, color: block.color, in: container)
        top += block.framed ? 24 : 20

        for (index, section) in block.sections.enumerated() {
            let body = DashboardBox(frame: NSRect(x: inset, y: top, width: inner, height: 0))
            body.menu = contextMenu?(section.source)
            container.addSubview(body)
            var rowTop: CGFloat = 0
            if let title = section.title {
                body.identifier = NSUserInterfaceItemIdentifier(title)
                if index > 0 { line(x: 0, y: 0, width: inner, in: body) }
                heading(title, badge: section.badge,
                        frame: NSRect(x: 0, y: 1, width: inner, height: 19),
                        size: 10, color: muted, in: body)
                rowTop += 20
            } else {
                container.menu = body.menu
                if block.badge == nil {
                    // The free-standing sections use a divider to the right of their name.
                    line(x: inner * 0.56, y: 10, width: inner * 0.44, in: container)
                }
            }

            // Percent-only ring sections use a tight value column; one wide value (e.g. "Unlimited")
            // widens the whole section so its rings stay aligned.
            let wideRing = section.rows.contains {
                $0.ring && ceil(label($0.value, size: 11, weight: .bold).fittingSize.width) > 38
            }
            let ringValueWidth: CGFloat = wideRing ? 54 : 38
            let ringGap: CGFloat = wideRing ? 26 : 22
            for row in section.rows {
                rowTop += drawRow(row, y: rowTop, width: inner, ringValueWidth: ringValueWidth, ringGap: ringGap, in: body)
            }
            if let notice = section.notice {
                let pillWidth: CGFloat = section.signIn == nil ? 0 : 64
                let height: CGFloat = section.signIn == nil ? 16 : 20
                let field = text(notice, NSRect(x: 0, y: rowTop,
                                                width: inner - pillWidth - (pillWidth > 0 ? 6 : 0), height: height),
                                 size: 10, color: 0xfda4af, in: body)
                if let detail = section.noticeDetail { field.toolTip = detail }
                if let url = section.signIn {
                    signInButton(labels("Sign in", "去登录"), url: url,
                                 frame: NSRect(x: inner - pillWidth, y: rowTop, width: pillWidth, height: height), in: body)
                }
                rowTop += height + 2
            }
            body.setFrameSize(NSSize(width: inner, height: rowTop))
            if let menu = body.menu {
                body.subviews.forEach { $0.menu = menu }
                if section.title == nil { container.subviews.filter { $0 !== body }.forEach { $0.menu = menu } }
            }
            top += rowTop
        }
        if block.framed { top += 6 }
        container.setFrameSize(NSSize(width: width, height: top))
        return top
    }

    private func drawBalances(_ block: DashboardContent.Block, x: CGFloat, y: CGFloat, width: CGFloat) -> CGFloat {
        let container = box(block.title, NSRect(x: x, y: y, width: width, height: 0),
                            fill: 0x1c1f26, border: divider, radius: 10)
        let inner = width - 28
        heading(block.title, badge: nil, frame: NSRect(x: 14, y: 6, width: inner, height: 22),
                size: 14, color: block.color, in: container)
        var top: CGFloat = 30
        for section in block.sections {
            guard let reading = section.rows.first else { continue }
            let height: CGFloat = 22
            let body = box(section.title, NSRect(x: 14, y: top, width: inner, height: height), in: container)
            let pillWidth: CGFloat = section.signIn == nil ? 0 : 52
            let valueRight = inner - (pillWidth > 0 ? pillWidth + 6 : 0)
            let name = text(reading.title, NSRect(x: 0, y: 0, width: 88, height: height), size: 11,
                            weight: .semibold, color: section.tint ?? 0xf4f4f5, in: body)
            let value = text(reading.value, NSRect(x: 0, y: 0, width: valueRight, height: height), size: 11,
                             weight: .bold, color: reading.color, alignment: .right, in: body)
            value.font = .monospacedDigitSystemFont(ofSize: 11, weight: .bold)
            let valueWidth = min(valueRight - 92, ceil(value.fittingSize.width))
            value.frame.origin.x = valueRight - valueWidth
            value.frame.size.width = valueWidth
            let tooltip = [reading.detail, section.noticeDetail].compactMap { $0 }.joined(separator: "\n")
            name.toolTip = tooltip
            value.toolTip = tooltip
            if let notice = section.notice, value.frame.minX - 98 >= 24 {
                text(notice, NSRect(x: 92, y: 0, width: value.frame.minX - 98, height: height),
                     size: 9, color: 0xfda4af, in: body)
            }
            if let url = section.signIn {
                signInButton(labels("Sign in", "去登录"), url: url,
                             frame: NSRect(x: inner - pillWidth, y: 2, width: pillWidth, height: 18), in: body)
            }
            if let menu = contextMenu?(section.source) {
                body.menu = menu
                body.subviews.forEach { $0.menu = menu }
            }
            top += height
            for row in section.rows.dropFirst() {
                let subrow = box("balanceDetail", NSRect(x: 14, y: top, width: inner, height: 16), in: container)
                let title = [row.title, row.detail].compactMap { $0 }.joined(separator: " · ")
                let caption = text(title, subrow.bounds, size: 10, color: row.urgent ? row.color : muted, in: subrow)
                if !row.value.isEmpty {
                    let amount = text(row.value, subrow.bounds, size: 10, weight: .semibold,
                                      color: row.color, alignment: .right, in: subrow)
                    amount.font = .monospacedDigitSystemFont(ofSize: 10, weight: .semibold)
                    amount.frame.size.width = ceil(amount.fittingSize.width)
                    amount.frame.origin.x = inner - amount.frame.width
                    caption.frame.size.width = max(0, amount.frame.minX - 6)
                }
                subrow.menu = body.menu
                subrow.toolTip = tooltip
                subrow.subviews.forEach {
                    $0.menu = body.menu
                    $0.toolTip = tooltip
                }
                top += subrow.frame.height
            }
        }
        top += 6
        container.setFrameSize(NSSize(width: width, height: top))
        return top
    }

    private func drawKeys(_ block: DashboardContent.Block, x: CGFloat, y: CGFloat, width: CGFloat) -> CGFloat {
        let container = box(block.title, NSRect(x: x, y: y, width: width, height: 0),
                            fill: 0x1c1f26, border: divider, radius: 10)
        guard let section = block.sections.first else { return 0 }
        let inner = width - 28
        let total = section.rows.first
        let badge = box("badge", NSRect(x: 14, y: 8, width: 58, height: 18), fill: 0x1e3a5f, radius: 9, in: container)
        text("API Keys", NSRect(x: 0, y: 0, width: 58, height: 18), size: 10, weight: .semibold,
             color: block.color, alignment: .center, in: badge)

        let detailWidth: CGFloat = 44
        let open = openDetail
        let source = section.source
        let button = ActionButton(labels("Details", "明细")) { _ in open?(source) }
        button.identifier = NSUserInterfaceItemIdentifier("detail")
        style(button, frame: NSRect(x: width - 14 - detailWidth, y: 8, width: detailWidth, height: 18), fill: 0x334155)
        container.addSubview(button)

        let summary = text(total?.value ?? "—", NSRect(x: 80, y: 6, width: width - 100 - detailWidth, height: 22),
                           size: 11, weight: .bold, color: total?.color ?? muted, in: container)
        if let detail = total?.detail { summary.toolTip = detail }
        var top: CGFloat = 30

        let warnings = section.rows.dropFirst()
        if !warnings.isEmpty {
            let line = NSMutableAttributedString()
            let font = NSFont.systemFont(ofSize: 10, weight: .medium)
            for warning in warnings {
                if line.length > 0 {
                    line.append(NSAttributedString(string: "  ·  ", attributes: [
                        .font: font, .foregroundColor: dashboardColor(muted),
                    ]))
                }
                line.append(NSAttributedString(string: "\(warning.title) \(warning.value)", attributes: [
                    .font: font, .foregroundColor: dashboardColor(warning.color),
                ]))
            }
            let field = text(line.string, NSRect(x: 14, y: top, width: inner, height: 16), size: 10,
                             weight: .medium, in: container)
            field.attributedStringValue = line
            field.identifier = NSUserInterfaceItemIdentifier("warnings")
            field.toolTip = warnings.map { "\($0.title) · \($0.detail ?? $0.value)" }.joined(separator: "\n")
            top += 16
        }
        if let notice = section.notice {
            let field = text(notice, NSRect(x: 14, y: top, width: inner, height: 16),
                             size: 10, color: 0xfda4af, in: container)
            if let detail = section.noticeDetail { field.toolTip = detail }
            top += 16
        }
        top += 4
        container.setFrameSize(NSSize(width: width, height: top))
        return top
    }

    private func drawRow(_ row: DashboardContent.Row, y: CGFloat, width: CGFloat,
                         ringValueWidth: CGFloat, ringGap: CGFloat, in body: NSView) -> CGFloat {
        if row.freshness {
            text("\(row.title) · \(row.value)", NSRect(x: 0, y: y, width: width, height: 16),
                 size: 10, weight: .medium, color: row.color, in: body)
            return 16
        }

        // Label, ring and value share the middle line of this slot.
        let height: CGFloat = row.ring ? 22 : 20
        let valueWidth: CGFloat = row.ring ? ringValueWidth : min(106, width * 0.40)
        let valueX = width - valueWidth
        let ringX = valueX - ringGap
        let labelWidth = (row.ring ? ringX : valueX) - 8
        let name = text(row.title, NSRect(x: 0, y: y, width: labelWidth, height: height),
                        size: 10, weight: row.urgent ? .medium : .regular,
                        color: row.urgent ? row.color : 0xd4d4d8, in: body)
        if let detail = row.detail {
            let suffix = row.ring ? "  ↻ \(detail)" : " · \(detail)"
            let font = name.font ?? .systemFont(ofSize: 10)
            if ((row.title + suffix) as NSString).size(withAttributes: [.font: font]).width <= labelWidth - 4 {
                name.stringValue += suffix
            } else if let compact = row.compactDetail {
                let short = row.ring ? " ↻ \(compact)" : " · \(compact)"
                if ((row.title + short) as NSString).size(withAttributes: [.font: font]).width <= labelWidth - 4 {
                    name.stringValue += short
                }
            }
            name.toolTip = row.title + suffix
        }
        if row.ring {
            let ring = DashboardRing(title: row.title, value: row.value, percent: row.percent, color: row.color)
            ring.frame.origin = NSPoint(x: ringX, y: y + (height - ring.frame.height) / 2)
            body.addSubview(ring)
        }
        text(row.value, NSRect(x: valueX, y: y, width: valueWidth, height: height),
             size: 11, weight: .bold, color: row.color, alignment: .right, in: body)
        return height
    }

    private func drawAlerts(_ alerts: [DashboardContent.Alert], x: CGFloat, y: CGFloat, width: CGFloat) -> CGFloat {
        let title = labels("Needs attention", "需要注意")
        let body = box(title, NSRect(x: x, y: y, width: width, height: 0))
        text(title, NSRect(x: 4, y: 0, width: width - 8, height: 22), size: 15, weight: .bold, in: body)
        var top: CGFloat = 26
        for alert in alerts {
            let foreground: UInt32 = alert.critical ? 0xfecdd3 : 0xfde68a
            let pill = box("alert", NSRect(x: 0, y: top, width: width, height: 28),
                           fill: alert.critical ? 0x3f1d25 : 0x3a2c16,
                           border: alert.critical ? 0x7f1d1d : 0x854d0e, radius: 8, in: body)
            let symbol = alert.critical ? "exclamationmark.triangle.fill" : "exclamationmark.circle.fill"
            let icon = NSImageView(frame: NSRect(x: 10, y: (pill.frame.height - 16) / 2, width: 16, height: 16))
            icon.image = NSImage(systemSymbolName: symbol, accessibilityDescription: nil)
            icon.contentTintColor = dashboardColor(foreground)
            pill.addSubview(icon)
            let valueFont = NSFont.systemFont(ofSize: 12, weight: .bold)
            let valueWidth = min(width * 0.4, ceil((alert.value as NSString).size(withAttributes: [.font: valueFont]).width) + 4)
            let trailing: CGFloat = alert.signIn == nil ? valueWidth : 72
            let titleWidth = width - trailing - 48
            let titleFont = NSFont.systemFont(ofSize: 11, weight: .medium)
            let compact = (alert.title as NSString).size(withAttributes: [.font: titleFont]).width + 4 > titleWidth
            text(alert.title, NSRect(x: 34, y: 0, width: titleWidth, height: pill.frame.height),
                 size: compact ? 10 : 11, weight: .medium, color: foreground, in: pill)
            if let url = alert.signIn {
                // The whole row is clickable; the pill on top of it shows that it is.
                let row = signInButton("", url: url, frame: pill.bounds, filled: false, in: pill)
                row.setAccessibilityElement(false)
                signInButton(labels("Sign in ↗", "去登录 ↗"), url: url,
                             frame: NSRect(x: width - trailing - 6, y: (pill.frame.height - 20) / 2,
                                           width: trailing, height: 20), in: pill)
            } else {
                text(alert.value, NSRect(x: width - valueWidth - 12, y: 0, width: valueWidth, height: pill.frame.height),
                     size: 12, weight: .bold, color: foreground, alignment: .right, in: pill)
            }
            top += 32
        }
        body.setFrameSize(NSSize(width: width, height: top))
        return top
    }

    @discardableResult
    private func signInButton(_ title: String, url: URL, frame: NSRect, filled: Bool = true,
                              in parent: NSView) -> ActionButton {
        let open = openURL
        let button = ActionButton(title) { _ in open?(url) }
        button.identifier = NSUserInterfaceItemIdentifier(filled ? "signIn" : "signInRow")
        button.toolTip = url.absoluteString
        if filled {
            style(button, frame: frame, fill: 0x2563eb)
        } else {
            button.isBordered = false
            button.frame = frame
        }
        parent.addSubview(button)
        return button
    }

    private func style(_ button: NSButton, frame: NSRect, fill: UInt32) {
        let centered = NSMutableParagraphStyle()
        centered.alignment = .center
        button.isBordered = false
        button.frame = frame
        button.wantsLayer = true
        button.layer?.backgroundColor = dashboardColor(fill).cgColor
        button.layer?.cornerRadius = frame.height / 2
        button.attributedTitle = NSAttributedString(string: button.title, attributes: [
            .font: NSFont.systemFont(ofSize: 10, weight: .semibold),
            .foregroundColor: dashboardColor(0xffffff),
            .paragraphStyle: centered,
        ])
    }

    private func heading(_ title: String, badge: RoutingSummary.Badge?, frame: NSRect,
                         size: CGFloat, color: UInt32, in parent: NSView) {
        guard let badge else {
            text(title, frame, size: size, weight: size >= 12 ? .bold : .medium, color: color, in: parent)
            return
        }
        let weight: NSFont.Weight = size >= 12 ? .bold : .medium
        let font = NSFont.systemFont(ofSize: size, weight: weight)
        let nameWidth = min(frame.width * 0.56, ceil((title as NSString).size(withAttributes: [.font: font]).width) + 5)
        text(title, NSRect(x: frame.minX, y: frame.minY, width: nameWidth, height: frame.height),
             size: size, weight: weight, color: color, in: parent)
        text(badge.text, NSRect(x: frame.minX + nameWidth + 6, y: frame.minY + 1,
                                width: frame.width - nameWidth - 6, height: frame.height),
             size: 10, weight: .medium, color: badge.color, alignment: .right, in: parent)
    }

    private func line(x: CGFloat, y: CGFloat, width: CGFloat, in parent: NSView) {
        _ = box(nil, NSRect(x: x, y: y, width: width, height: 1), fill: divider, in: parent)
    }

    @discardableResult
    private func box(_ identifier: String?, _ frame: NSRect, fill: UInt32? = nil, border: UInt32? = nil,
                     radius: CGFloat = 0, in parent: NSView? = nil) -> NSView {
        let box = DashboardBox(frame: frame)
        if let identifier { box.identifier = NSUserInterfaceItemIdentifier(identifier) }
        if fill != nil || border != nil {
            box.wantsLayer = true
            box.layer?.backgroundColor = fill.map { dashboardColor($0).cgColor }
            box.layer?.cornerRadius = radius
            box.layer?.borderColor = border.map { dashboardColor($0).cgColor }
            box.layer?.borderWidth = border == nil ? 0 : 1
        }
        (parent ?? self).addSubview(box)
        return box
    }

    /// Centres one line in `slot`. NSTextField draws from the top of its frame, so a frame
    /// taller than the line would look shifted upwards.
    @discardableResult
    private func text(_ string: String, _ slot: NSRect, size: CGFloat, weight: NSFont.Weight = .regular,
                      color: UInt32 = 0xf4f4f5, alignment: NSTextAlignment = .left,
                      in parent: NSView? = nil) -> NSTextField {
        let field = label(string, size: size, weight: weight, color: dashboardColor(color))
        field.alignment = alignment
        let height = ceil(field.fittingSize.height)
        field.frame = NSRect(x: slot.minX, y: slot.minY + floor((slot.height - height) / 2),
                             width: slot.width, height: height)
        field.toolTip = string
        (parent ?? self).addSubview(field)
        return field
    }
}

final class DashboardRing: NSView {
    private let percent: Double?
    private let tint: NSColor

    init(title: String, value: String, percent: Double?, color: UInt32) {
        self.percent = percent
        self.tint = dashboardColor(color)
        super.init(frame: NSRect(x: 0, y: 0, width: 16, height: 16))
        toolTip = "\(title) · \(value)"
        setAccessibilityElement(true)
        setAccessibilityRole(.progressIndicator)
        setAccessibilityLabel(title)
        setAccessibilityValue(value)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError("init(coder:) is unavailable") }

    override func draw(_ dirtyRect: NSRect) {
        let trackBounds = bounds.insetBy(dx: 3, dy: 3)
        let track = NSBezierPath(ovalIn: trackBounds)
        track.lineWidth = 3
        dashboardColor(percent == nil ? 0x52525b : 0x3a3a40).setStroke()
        track.stroke()
        guard let percent else { return }

        let center = NSPoint(x: bounds.midX, y: bounds.midY)
        let radius = trackBounds.width / 2
        tint.setStroke()
        tint.setFill()
        if percent == 0 {
            NSBezierPath(ovalIn: NSRect(x: center.x - 1.5, y: center.y + radius - 1.5, width: 3, height: 3)).fill()
        } else if percent == 100 {
            track.stroke()
        } else {
            let arc = NSBezierPath()
            arc.appendArc(withCenter: center, radius: radius, startAngle: 90,
                          endAngle: 90 - 360 * percent / 100, clockwise: true)
            arc.lineWidth = 3
            arc.lineCapStyle = .round
            arc.stroke()
        }
    }
}

@MainActor
func dashboardColor(_ hex: UInt32) -> NSColor {
    NSColor(srgbRed: CGFloat((hex >> 16) & 255) / 255, green: CGFloat((hex >> 8) & 255) / 255,
            blue: CGFloat(hex & 255) / 255, alpha: 1)
}

@MainActor
final class DashboardMenuItem: NSMenuItem {
    private let perform: () -> Void

    init(_ title: String, perform: @escaping () -> Void) {
        self.perform = perform
        super.init(title: title, action: #selector(invoke), keyEquivalent: "")
        target = self
    }

    @available(*, unavailable)
    required init(coder: NSCoder) { fatalError("init(coder:) is unavailable") }

    @objc private func invoke() { perform() }
}
