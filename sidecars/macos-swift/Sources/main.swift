import AppKit
import Foundation

let args = CommandLine.arguments
var socketPath: String?
var testPID: UInt32?

var i = 1
while i < args.count {
    switch args[i] {
    case "--socket" where i + 1 < args.count:
        socketPath = args[i + 1]
        i += 2
    case "--test-window" where i + 1 < args.count:
        testPID = UInt32(args[i + 1])
        i += 2
    default:
        i += 1
    }
}

let app = NSApplication.shared
app.setActivationPolicy(.accessory)

if let pid = testPID {
    var frameCount = 0
    let engine = CaptureEngine(
        onNAL: { _, isKey, data in
            frameCount += 1
            if frameCount <= 5 || isKey {
                print("H264 NAL frame=\(frameCount) key=\(isKey) bytes=\(data.count)")
                fflush(stdout)
            }
            if frameCount >= 10 {
                exit(0)
            }
        },
        onStatus: { status in
            print("Window status: \(status)")
            fflush(stdout)
            if status != .ready {
                exit(2)
            }
        }
    )
    let req = StartCaptureReq(pid: pid, maxWidth: 1280, idleFps: 1, activeFps: 30, titleHint: "")
    engine.start(req: req)
    DispatchQueue.main.asyncAfter(deadline: .now() + 6) {
        print("Timed out waiting for frames (captured \(frameCount))")
        exit(frameCount > 0 ? 0 : 1)
    }
    app.run()
    exit(0)
}

guard let socketPath, let client = SocketClient(socketPath: socketPath) else {
    fputs("Usage: devcockpit-helper-macos --socket <unix-socket-path>\n", stderr)
    exit(1)
}

let indicator = OverlayIndicator()
let input = InputController {
    indicator.show(controlActive: false)
    client.sendFrame(type: .localActivity)
}

let capture = CaptureEngine(
    onNAL: { ptsNs, isKeyframe, annexB in
        client.sendVideoNAL(ptsNs: ptsNs, isKeyframe: isKeyframe, annexB: annexB)
    },
    onStatus: { status in
        if status == .ready {
            indicator.show(controlActive: false)
        } else {
            indicator.hide()
        }
        client.sendWindowStatus(status)
    }
)

client.readLoop(
    onFrame: { msgType, body in
        switch msgType {
        case .startCapture:
            if let req = StartCaptureReq.decode(from: body) {
                capture.start(req: req)
            }
        case .stopCapture:
            capture.stop()
            input.setControlEnabled(false, targetPID: 0)
            indicator.hide()
        case .setControl:
            let enabled = body.first == 1
            if enabled && !AXIsProcessTrusted() {
                InputController.promptAccessibilityIfNeeded()
                client.sendWindowStatus(.accessibilityDenied)
            }
            input.setControlEnabled(enabled, targetPID: capture.currentPID)
            indicator.show(controlActive: enabled)
        case .inputMouse:
            if let req = InputMouseReq.decode(from: body) {
                let bounds = capture.refreshWindowBounds()
                input.handleMouse(req, bounds: bounds)
            }
        case .inputKey:
            if let req = InputKeyReq.decode(from: body) {
                input.handleKey(req)
            }
        case .forceKeyframe:
            capture.requestKeyframe()
        }
    },
    onClose: {
        capture.stop()
        indicator.hide()
        exit(0)
    }
)

app.run()
