import AppKit

final class OverlayIndicator {
    private var panel: NSPanel?
    private var label: NSTextField?
    private var dotView: NSView?

    func show(controlActive: Bool) {
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.ensurePanel()
            self.label?.stringValue = controlActive ? "DevCockpit • Remote Control Active" : "DevCockpit • Viewing IDE Window"
            self.dotView?.layer?.backgroundColor = (controlActive ? NSColor.systemRed : NSColor.systemOrange).cgColor
            self.panel?.orderFrontRegardless()
        }
    }

    func hide() {
        DispatchQueue.main.async { [weak self] in
            self?.panel?.orderOut(nil)
        }
    }

    private func ensurePanel() {
        if panel != nil { return }
        let width: CGFloat = 240
        let height: CGFloat = 32
        let screenFrame = NSScreen.main?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1200, height: 800)
        let origin = NSPoint(
            x: screenFrame.midX - width / 2,
            y: screenFrame.maxY - height - 8
        )

        let p = NSPanel(
            contentRect: NSRect(origin: origin, size: NSSize(width: width, height: height)),
            styleMask: [.borderless, .nonactivatingPanel],
            backing: .buffered,
            defer: false
        )
        p.level = .floating
        p.isOpaque = false
        p.backgroundColor = .clear
        p.ignoresMouseEvents = true
        p.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]

        let bg = NSView(frame: NSRect(x: 0, y: 0, width: width, height: height))
        bg.wantsLayer = true
        bg.layer?.backgroundColor = NSColor(calibratedWhite: 0.1, alpha: 0.88).cgColor
        bg.layer?.cornerRadius = 16
        bg.layer?.borderWidth = 1
        bg.layer?.borderColor = NSColor(calibratedWhite: 1.0, alpha: 0.18).cgColor

        let dot = NSView(frame: NSRect(x: 14, y: 11, width: 10, height: 10))
        dot.wantsLayer = true
        dot.layer?.cornerRadius = 5
        dot.layer?.backgroundColor = NSColor.systemOrange.cgColor

        let text = NSTextField(labelWithString: "DevCockpit • Viewing IDE Window")
        text.frame = NSRect(x: 32, y: 7, width: width - 44, height: 18)
        text.textColor = .white
        text.font = NSFont.systemFont(ofSize: 12, weight: .medium)

        bg.addSubview(dot)
        bg.addSubview(text)
        p.contentView = bg

        self.panel = p
        self.dotView = dot
        self.label = text
    }
}
