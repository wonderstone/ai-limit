import AppKit

@MainActor
final class ActionButton: NSButton {
    private let actionBlock: (ActionButton) -> Void

    init(_ title: String, systemImage: String? = nil, kind: NSButton.ButtonType = .momentaryPushIn,
         action: @escaping (ActionButton) -> Void) {
        self.actionBlock = action
        super.init(frame: .zero)
        self.title = title
        font = .systemFont(ofSize: 11, weight: .medium)
        bezelStyle = .rounded
        setButtonType(kind)
        if let systemImage {
            image = NSImage(systemSymbolName: systemImage, accessibilityDescription: nil)
            imagePosition = .imageLeading
        }
        target = self
        self.action = #selector(performAction(_:))
        setContentCompressionResistancePriority(.required, for: .horizontal)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError("init(coder:) is unavailable") }

    @objc private func performAction(_ sender: NSButton) { actionBlock(self) }
}

@MainActor
func label(_ value: String, size: CGFloat = 12, weight: NSFont.Weight = .regular,
           color: NSColor = .labelColor, wrapping: Bool = false) -> NSTextField {
    let field = wrapping ? NSTextField(wrappingLabelWithString: value) : NSTextField(labelWithString: value)
    field.font = .systemFont(ofSize: size, weight: weight)
    field.textColor = color
    if !wrapping {
        field.lineBreakMode = .byTruncatingTail
        field.maximumNumberOfLines = 1
    }
    field.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
    return field
}

@MainActor
func verticalStack(spacing: CGFloat, edge: NSEdgeInsets = NSEdgeInsetsZero,
                   scrolling: Bool = false) -> NSStackView {
    let stack = scrolling ? ScrollStack() : NSStackView()
    stack.orientation = .vertical
    stack.alignment = .leading
    stack.spacing = spacing
    stack.edgeInsets = edge
    return stack
}

private final class ScrollStack: NSStackView {
    override var isFlipped: Bool { true }
}

@MainActor
func horizontalStack(_ views: [NSView], spacing: CGFloat = 8) -> NSStackView {
    let stack = NSStackView(views: views)
    stack.orientation = .horizontal
    stack.alignment = .centerY
    stack.spacing = spacing
    return stack
}

@MainActor
extension NSStackView {
    func addFullWidth(_ view: NSView) {
        addArrangedSubview(view)
        view.widthAnchor.constraint(equalTo: widthAnchor, constant: -edgeInsets.left - edgeInsets.right).isActive = true
    }

    func removeRows() {
        for row in arrangedSubviews {
            removeArrangedSubview(row)
            row.removeFromSuperview()
        }
    }
}

@MainActor
final class QuotaSurface: NSViewController {
    private let scroll = NSScrollView()
    private let rows = verticalStack(spacing: 10,
                                     edge: NSEdgeInsets(top: 12, left: 14, bottom: 14, right: 14),
                                     scrolling: true)
    private let controls = horizontalStack([], spacing: 6)
    private let heading = label("ai-limit", size: 19, weight: .semibold)
    private let status = label("", size: 11, color: .secondaryLabelColor, wrapping: true)
    private let footer = horizontalStack([], spacing: 6)
    private let content = verticalStack(spacing: 0)

    override func loadView() {
        let body = NSView()
        view = body
        body.addSubview(content)
        content.translatesAutoresizingMaskIntoConstraints = false
        NSLayoutConstraint.activate([
            content.leadingAnchor.constraint(equalTo: body.leadingAnchor),
            content.trailingAnchor.constraint(equalTo: body.trailingAnchor),
            content.topAnchor.constraint(equalTo: body.topAnchor),
            content.bottomAnchor.constraint(equalTo: body.bottomAnchor),
        ])

        let header = verticalStack(spacing: 5, edge: NSEdgeInsets(top: 12, left: 14, bottom: 12, right: 14))
        let space = NSView()
        space.setContentHuggingPriority(.defaultLow, for: .horizontal)
        let title = horizontalStack([heading, space, controls])
        header.addFullWidth(title)
        header.addFullWidth(status)
        content.addFullWidth(header)
        separator(in: content)
        content.addFullWidth(scroll)
        scroll.hasVerticalScroller = true
        scroll.autohidesScrollers = true
        scroll.drawsBackground = false
        scroll.setContentHuggingPriority(.defaultLow, for: .vertical)
        scroll.setContentCompressionResistancePriority(.defaultLow, for: .vertical)
        let minScrollHeight = scroll.heightAnchor.constraint(greaterThanOrEqualToConstant: 420)
        minScrollHeight.priority = .defaultHigh
        let minBodyWidth = body.widthAnchor.constraint(greaterThanOrEqualToConstant: 400)
        minBodyWidth.priority = .defaultHigh
        NSLayoutConstraint.activate([minScrollHeight, minBodyWidth])
        scroll.documentView = rows
        rows.translatesAutoresizingMaskIntoConstraints = false
        NSLayoutConstraint.activate([
            rows.leadingAnchor.constraint(equalTo: scroll.contentView.leadingAnchor),
            rows.topAnchor.constraint(equalTo: scroll.contentView.topAnchor),
            rows.widthAnchor.constraint(equalTo: scroll.contentView.widthAnchor),
        ])
        separator(in: content)
        footer.edgeInsets = NSEdgeInsets(top: 8, left: 14, bottom: 8, right: 14)
        content.addFullWidth(footer)
    }

    func update(title: String, message: String, actions: [NSView], cards: [NSView], footerActions: [NSView]) {
        _ = view
        heading.stringValue = title
        status.stringValue = message
        controls.removeRows()
        for action in actions { controls.addArrangedSubview(action) }
        footer.removeRows()
        for action in footerActions { footer.addArrangedSubview(action) }
        let oldOffset = scroll.contentView.bounds.origin
        rows.removeRows()
        for card in cards { rows.addFullWidth(card) }
        view.layoutSubtreeIfNeeded()
        let maxY = max(0, rows.frame.height - scroll.contentView.bounds.height)
        scroll.contentView.scroll(to: NSPoint(x: 0, y: min(oldOffset.y, maxY)))
        scroll.reflectScrolledClipView(scroll.contentView)
    }

    private func separator(in stack: NSStackView) {
        let divider = NSBox()
        divider.boxType = .separator
        stack.addFullWidth(divider)
        divider.heightAnchor.constraint(equalToConstant: 1).isActive = true
    }
}

@MainActor
func quotaCard(title: String, subtitle: String?, lines: [QuotaLine], notice: String?,
               stale: Bool, actions: [NSView] = []) -> NSView {
    let card = verticalStack(spacing: 7, edge: NSEdgeInsets(top: 9, left: 10, bottom: 9, right: 10))
    card.wantsLayer = true
    card.layer?.cornerRadius = 8
    card.layer?.borderWidth = 1
    card.layer?.borderColor = NSColor.separatorColor.cgColor
    let titleLabel = label(title, size: 13, weight: .semibold)
    let spacer = NSView()
    var headerItems: [NSView] = [titleLabel, spacer]
    if let subtitle {
        headerItems.append(label(subtitle, size: 10, weight: .medium,
                                 color: stale ? .systemOrange : .secondaryLabelColor))
    }
    headerItems += actions
    card.addFullWidth(horizontalStack(headerItems))

    for line in lines {
        let number = label(line.value, size: 13, weight: .semibold,
                           color: stale ? .secondaryLabelColor : .labelColor)
        number.font = .monospacedDigitSystemFont(ofSize: 13, weight: .semibold)
        number.alignment = .right
        number.setContentCompressionResistancePriority(.required, for: .horizontal)
        card.addFullWidth(horizontalStack([label(line.label, wrapping: true), NSView(), number]))
        if let percentage = line.percent {
            let track = NSView()
            let fill = NSView()
            track.wantsLayer = true
            fill.wantsLayer = true
            track.layer?.cornerRadius = 2
            fill.layer?.cornerRadius = 2
            track.layer?.backgroundColor = NSColor.separatorColor.cgColor
            let tint: NSColor = stale ? .tertiaryLabelColor
                : percentage <= 10 ? .systemRed : percentage <= 25 ? .systemOrange : .controlAccentColor
            fill.layer?.backgroundColor = tint.cgColor
            fill.translatesAutoresizingMaskIntoConstraints = false
            track.addSubview(fill)
            card.addFullWidth(track)
            NSLayoutConstraint.activate([
                track.heightAnchor.constraint(equalToConstant: 4),
                fill.leadingAnchor.constraint(equalTo: track.leadingAnchor),
                fill.topAnchor.constraint(equalTo: track.topAnchor),
                fill.bottomAnchor.constraint(equalTo: track.bottomAnchor),
                fill.widthAnchor.constraint(equalTo: track.widthAnchor, multiplier: CGFloat(percentage / 100)),
            ])
            track.setAccessibilityElement(true)
            track.setAccessibilityRole(.progressIndicator)
            track.setAccessibilityLabel(line.label)
            track.setAccessibilityValue(percentage)
        }
        if let detail = line.detail {
            card.addFullWidth(label(detail, size: 10, color: .secondaryLabelColor, wrapping: true))
        }
    }
    if let notice {
        card.addFullWidth(label(notice, size: 11, color: .secondaryLabelColor, wrapping: true))
    }
    return card
}
