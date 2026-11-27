import AppKit
import ApplicationServices
import CoreGraphics
import Foundation

final class InputController {
    static let magicUserData: Int64 = 0x4C495645 // "LIVE"

    private var eventTap: CFMachPort?
    private var runLoopSource: CFRunLoopSource?
    private var isControlEnabled = false
    private let onLocalActivity: () -> Void
    private var lastInjectedTimestamp: TimeInterval = 0

    private lazy var eventSource: CGEventSource? = {
        let src = CGEventSource(stateID: .combinedSessionState)
        src?.userData = Self.magicUserData
        return src
    }()

    static func promptAccessibilityIfNeeded() {
        let key = kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String
        let options = [key: true] as CFDictionary
        _ = AXIsProcessTrustedWithOptions(options)
    }

    init(onLocalActivity: @escaping () -> Void) {
        self.onLocalActivity = onLocalActivity
        if !AXIsProcessTrusted() {
            Self.promptAccessibilityIfNeeded()
            fputs("[devcockpit-helper] WARNING: Accessibility permissions not granted (AXIsProcessTrusted == false). Please grant Accessibility in System Settings -> Privacy & Security -> Accessibility to allow remote control.\n", stderr)
        }
    }

    func setControlEnabled(_ enabled: Bool, targetPID: pid_t) {
        isControlEnabled = enabled
        if enabled {
            focusWindow(pid: targetPID)
            startActivityMonitor()
        } else {
            stopActivityMonitor()
        }
    }

    func focusWindow(pid: pid_t) {
        var targetPid = pid
        if targetPid <= 0 {
            let runningApps = NSWorkspace.shared.runningApplications
            if let ideApp = runningApps.first(where: { app in
                let name = app.localizedName?.lowercased() ?? ""
                return name.contains("antigravity") || name.contains("code") || name.contains("cursor")
            }) {
                targetPid = ideApp.processIdentifier
            }
        }
        guard targetPid > 0 else { return }
        if let app = NSRunningApplication(processIdentifier: targetPid) {
            app.activate()
        }
        let appElem = AXUIElementCreateApplication(targetPid)
        var windowsRef: CFTypeRef?
        if AXUIElementCopyAttributeValue(appElem, kAXWindowsAttribute as CFString, &windowsRef) == .success,
           let windows = windowsRef as? [AXUIElement],
           let mainWin = windows.first {
            AXUIElementSetAttributeValue(mainWin, kAXMinimizedAttribute as CFString, kCFBooleanFalse)
            AXUIElementPerformAction(mainWin, kAXRaiseAction as CFString)
        }
    }

    func handleMouse(_ req: InputMouseReq, bounds: CGRect) {
        guard isControlEnabled, bounds.width > 0, bounds.height > 0 else { return }
        lastInjectedTimestamp = ProcessInfo.processInfo.systemUptime
        let clampedX = min(max(Double(req.xNorm), 0.0), 1.0)
        let clampedY = min(max(Double(req.yNorm), 0.0), 1.0)
        let pt = CGPoint(
            x: bounds.origin.x + clampedX * bounds.width,
            y: bounds.origin.y + clampedY * bounds.height
        )

        let cgButton: CGMouseButton = req.button == 1 ? .right : (req.button == 2 ? .center : .left)
        switch req.action {
        case 0: // move
            postMouse(type: .mouseMoved, point: pt, button: cgButton)
        case 1: // down
            postMouse(type: mouseDownType(cgButton), point: pt, button: cgButton)
        case 2: // up
            postMouse(type: mouseUpType(cgButton), point: pt, button: cgButton)
        case 3: // click
            postMouse(type: mouseDownType(cgButton), point: pt, button: cgButton)
            usleep(15000)
            postMouse(type: mouseUpType(cgButton), point: pt, button: cgButton)
        case 4: // wheel
            if let ev = CGEvent(scrollWheelEvent2Source: eventSource, units: .pixel, wheelCount: 1, wheel1: Int32(req.wheelDelta), wheel2: 0, wheel3: 0) {
                ev.location = pt
                ev.setIntegerValueField(.eventSourceUserData, value: Self.magicUserData)
                ev.post(tap: .cghidEventTap)
            }
        default:
            break
        }
    }

    func handleKey(_ req: InputKeyReq) {
        guard isControlEnabled else { return }
        lastInjectedTimestamp = ProcessInfo.processInfo.systemUptime
        var flags: CGEventFlags = []
        if req.modifiers & 0x01 != 0 { flags.insert(.maskShift) }
        if req.modifiers & 0x02 != 0 { flags.insert(.maskControl) }
        if req.modifiers & 0x04 != 0 { flags.insert(.maskAlternate) }
        if req.modifiers & 0x08 != 0 { flags.insert(.maskCommand) }

        let sendKey: (Bool) -> Void = { [weak self] isDown in
            guard let self else { return }
            if let ev = CGEvent(keyboardEventSource: self.eventSource, virtualKey: CGKeyCode(req.keyCode), keyDown: isDown) {
                ev.flags = flags
                if !req.utf8.isEmpty && req.keyCode == 0 {
                    var chars = Array(req.utf8.utf16)
                    ev.keyboardSetUnicodeString(stringLength: chars.count, unicodeString: &chars)
                }
                ev.setIntegerValueField(.eventSourceUserData, value: Self.magicUserData)
                ev.post(tap: .cghidEventTap)
            }
        }

        switch req.action {
        case 0: sendKey(false)
        case 1: sendKey(true)
        case 2:
            sendKey(true)
            usleep(15000)
            sendKey(false)
        default: break
        }
    }

    private func postMouse(type: CGEventType, point: CGPoint, button: CGMouseButton) {
        guard let ev = CGEvent(mouseEventSource: eventSource, mouseType: type, mouseCursorPosition: point, mouseButton: button) else { return }
        ev.setIntegerValueField(.eventSourceUserData, value: Self.magicUserData)
        ev.post(tap: .cghidEventTap)
    }

    private func mouseDownType(_ b: CGMouseButton) -> CGEventType {
        switch b {
        case .right: return .rightMouseDown
        case .center: return .otherMouseDown
        default: return .leftMouseDown
        }
    }

    private func mouseUpType(_ b: CGMouseButton) -> CGEventType {
        switch b {
        case .right: return .rightMouseUp
        case .center: return .otherMouseUp
        default: return .leftMouseUp
        }
    }

    private func startActivityMonitor() {
        guard eventTap == nil else { return }
        let mask: CGEventMask =
            (1 << CGEventType.leftMouseDown.rawValue) |
            (1 << CGEventType.rightMouseDown.rawValue) |
            (1 << CGEventType.keyDown.rawValue) |
            (1 << CGEventType.scrollWheel.rawValue)

        let selfPtr = Unmanaged.passUnretained(self).toOpaque()
        let callback: CGEventTapCallBack = { _, _, event, refcon in
            guard let refcon else { return Unmanaged.passUnretained(event) }
            let controller = Unmanaged<InputController>.fromOpaque(refcon).takeUnretainedValue()
            let now = ProcessInfo.processInfo.systemUptime
            if now - controller.lastInjectedTimestamp < 0.35 {
                return Unmanaged.passUnretained(event)
            }
            if event.getIntegerValueField(.eventSourceUserData) != InputController.magicUserData && controller.isControlEnabled {
                controller.isControlEnabled = false
                controller.onLocalActivity()
            }
            return Unmanaged.passUnretained(event)
        }

        if let tap = CGEvent.tapCreate(
            tap: .cgSessionEventTap,
            place: .headInsertEventTap,
            options: .listenOnly,
            eventsOfInterest: mask,
            callback: callback,
            userInfo: selfPtr
        ) {
            self.eventTap = tap
            let source = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, tap, 0)
            self.runLoopSource = source
            CFRunLoopAddSource(CFRunLoopGetMain(), source, .commonModes)
            CGEvent.tapEnable(tap: tap, enable: true)
        }
    }

    private func stopActivityMonitor() {
        if let tap = eventTap {
            CGEvent.tapEnable(tap: tap, enable: false)
            if let src = runLoopSource {
                CFRunLoopRemoveSource(CFRunLoopGetMain(), src, .commonModes)
            }
            CFMachPortInvalidate(tap)
        }
        eventTap = nil
        runLoopSource = nil
    }
}
