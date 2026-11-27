import Foundation

enum InboundMsgType: UInt8 {
    case startCapture = 0x01
    case stopCapture  = 0x02
    case setControl   = 0x03
    case inputMouse   = 0x04
    case inputKey     = 0x05
    case forceKeyframe = 0x06
}

enum OutboundMsgType: UInt8 {
    case videoNAL      = 0x10
    case localActivity = 0x11
    case windowState   = 0x12
}

enum WindowStatus: UInt8 {
    case ready               = 1
    case windowNotFound      = 2
    case permissionDenied    = 3
    case accessibilityDenied = 4
}

struct StartCaptureReq {
    let pid: UInt32
    let maxWidth: UInt16
    let idleFps: UInt8
    let activeFps: UInt8
    let titleHint: String

    static func decode(from data: Data) -> StartCaptureReq? {
        guard data.count >= 10 else { return nil }
        let pid = data.readUInt32BE(at: 0)
        let maxWidth = data.readUInt16BE(at: 4)
        let idleFps = data[6]
        let activeFps = data[7]
        let titleLen = Int(data.readUInt16BE(at: 8))
        guard data.count >= 10 + titleLen else { return nil }
        let titleData = data.subdata(in: 10..<(10 + titleLen))
        let titleHint = String(data: titleData, encoding: .utf8) ?? ""
        return StartCaptureReq(
            pid: pid,
            maxWidth: maxWidth,
            idleFps: idleFps,
            activeFps: activeFps,
            titleHint: titleHint
        )
    }
}

struct InputMouseReq {
    let xNorm: Float
    let yNorm: Float
    let button: UInt8   // 0=left, 1=right, 2=middle
    let action: UInt8   // 0=move, 1=down, 2=up, 3=click, 4=wheel
    let wheelDelta: Float

    static func decode(from data: Data) -> InputMouseReq? {
        guard data.count >= 14 else { return nil }
        return InputMouseReq(
            xNorm: data.readFloat32BE(at: 0),
            yNorm: data.readFloat32BE(at: 4),
            button: data[8],
            action: data[9],
            wheelDelta: data.readFloat32BE(at: 10)
        )
    }
}

struct InputKeyReq {
    let keyCode: UInt16
    let modifiers: UInt8 // bit0=shift, bit1=ctrl, bit2=alt, bit3=cmd
    let action: UInt8    // 0=up, 1=down, 2=press
    let utf8: String

    static func decode(from data: Data) -> InputKeyReq? {
        guard data.count >= 6 else { return nil }
        let keyCode = data.readUInt16BE(at: 0)
        let modifiers = data[2]
        let action = data[3]
        let utf8Len = Int(data.readUInt16BE(at: 4))
        guard data.count >= 6 + utf8Len else { return nil }
        let utf8 = String(data: data.subdata(in: 6..<(6 + utf8Len)), encoding: .utf8) ?? ""
        return InputKeyReq(keyCode: keyCode, modifiers: modifiers, action: action, utf8: utf8)
    }
}

final class SocketClient {
    private let fd: Int32
    private let writeLock = NSLock()

    init?(socketPath: String) {
        let sock = Darwin.socket(AF_UNIX, SOCK_STREAM, 0)
        guard sock >= 0 else { return nil }
        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        let bytes = socketPath.utf8CString
        guard bytes.count <= MemoryLayout.size(ofValue: addr.sun_path) else {
            Darwin.close(sock)
            return nil
        }
        withUnsafeMutablePointer(to: &addr.sun_path) { ptr in
            ptr.withMemoryRebound(to: CChar.self, capacity: bytes.count) { dest in
                _ = bytes.withUnsafeBufferPointer { src in
                    memcpy(dest, src.baseAddress!, src.count)
                }
            }
        }
        let len = socklen_t(MemoryLayout<sockaddr_un>.size)
        let res = withUnsafePointer(to: &addr) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sockPtr in
                Darwin.connect(sock, sockPtr, len)
            }
        }
        guard res == 0 else {
            Darwin.close(sock)
            return nil
        }
        self.fd = sock
    }

    deinit {
        Darwin.close(fd)
    }

    func sendFrame(type: OutboundMsgType, payload: Data = Data()) {
        var header = Data(capacity: 5)
        header.append(type.rawValue)
        var beLen = UInt32(payload.count).bigEndian
        withUnsafeBytes(of: &beLen) { header.append(contentsOf: $0) }

        writeLock.lock()
        defer { writeLock.unlock() }
        writeAll(header)
        if !payload.isEmpty {
            writeAll(payload)
        }
    }

    func sendVideoNAL(ptsNs: UInt64, isKeyframe: Bool, annexB: Data) {
        var payload = Data(capacity: 9 + annexB.count)
        var bePts = ptsNs.bigEndian
        withUnsafeBytes(of: &bePts) { payload.append(contentsOf: $0) }
        payload.append(isKeyframe ? 1 : 0)
        payload.append(annexB)
        sendFrame(type: .videoNAL, payload: payload)
    }

    func sendWindowStatus(_ status: WindowStatus) {
        sendFrame(type: .windowState, payload: Data([status.rawValue]))
    }

    func readLoop(onFrame: @escaping (InboundMsgType, Data) -> Void, onClose: @escaping () -> Void) {
        DispatchQueue.global(qos: .userInteractive).async { [weak self] in
            guard let self else { return }
            while true {
                guard let header = self.readExact(5) else {
                    onClose()
                    return
                }
                guard let msgType = InboundMsgType(rawValue: header[0]) else {
                    onClose()
                    return
                }
                let length = Int(header.readUInt32BE(at: 1))
                if length > 16 * 1024 * 1024 {
                    onClose()
                    return
                }
                let body = length > 0 ? (self.readExact(length) ?? Data()) : Data()
                if length > 0 && body.count != length {
                    onClose()
                    return
                }
                onFrame(msgType, body)
            }
        }
    }

    private func readExact(_ n: Int) -> Data? {
        var buf = Data(count: n)
        var offset = 0
        while offset < n {
            let r = buf.withUnsafeMutableBytes { raw -> Int in
                let ptr = raw.baseAddress!.advanced(by: offset)
                return Darwin.read(fd, ptr, n - offset)
            }
            if r <= 0 { return nil }
            offset += r
        }
        return buf
    }

    private func writeAll(_ data: Data) {
        var offset = 0
        let total = data.count
        while offset < total {
            let w = data.withUnsafeBytes { raw -> Int in
                let ptr = raw.baseAddress!.advanced(by: offset)
                return Darwin.write(fd, ptr, total - offset)
            }
            if w <= 0 { break }
            offset += w
        }
    }
}

extension Data {
    func readUInt16BE(at offset: Int) -> UInt16 {
        UInt16(self[offset]) << 8 | UInt16(self[offset + 1])
    }

    func readUInt32BE(at offset: Int) -> UInt32 {
        (UInt32(self[offset]) << 24)
            | (UInt32(self[offset + 1]) << 16)
            | (UInt32(self[offset + 2]) << 8)
            | UInt32(self[offset + 3])
    }

    func readFloat32BE(at offset: Int) -> Float {
        Float(bitPattern: readUInt32BE(at: offset))
    }
}
