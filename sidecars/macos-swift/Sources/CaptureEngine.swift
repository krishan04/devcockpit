import CoreGraphics
import CoreMedia
import CoreVideo
import Foundation
import ScreenCaptureKit
import VideoToolbox

final class CaptureEngine: NSObject, SCStreamOutput, SCStreamDelegate {
    private var stream: SCStream?
    private var vtSession: VTCompressionSession?
    private var targetWindow: SCWindow?
    private let outputQueue = DispatchQueue(label: "dev.devcockpit.capture", qos: .userInteractive)
    private let onNAL: (UInt64, Bool, Data) -> Void
    private let onStatus: (WindowStatus) -> Void

    private(set) var currentWindowBounds: CGRect = .zero
    private(set) var currentPID: pid_t = 0
    private(set) var currentWindowID: CGWindowID = 0
    private var forceNextKeyframe: Bool = true

    init(
        onNAL: @escaping (UInt64, Bool, Data) -> Void,
        onStatus: @escaping (WindowStatus) -> Void
    ) {
        self.onNAL = onNAL
        self.onStatus = onStatus
    }

    func requestKeyframe() {
        self.forceNextKeyframe = true
    }

    func start(req: StartCaptureReq) {
        stop()
        Task {
            do {
                let content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: false)
                guard let window = selectWindow(from: content.windows, pid: pid_t(req.pid), titleHint: req.titleHint) else {
                    onStatus(.windowNotFound)
                    return
                }

                self.targetWindow = window
                self.currentWindowBounds = window.frame
                self.currentPID = window.owningApplication?.processID ?? pid_t(req.pid)
                self.currentWindowID = window.windowID

                let (outW, outH) = scaledEvenDimensions(frame: window.frame, maxWidth: Int(req.maxWidth))
                try setupVideoToolbox(width: outW, height: outH, fps: max(Int(req.activeFps), 1))

                let filter = SCContentFilter(desktopIndependentWindow: window)
                let config = SCStreamConfiguration()
                config.width = outW
                config.height = outH
                config.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange
                config.showsCursor = true
                config.queueDepth = 3
                config.minimumFrameInterval = CMTime(
                    value: 1,
                    timescale: CMTimeScale(max(Int32(req.activeFps), 1))
                )

                let stream = SCStream(filter: filter, configuration: config, delegate: self)
                try stream.addStreamOutput(self, type: .screen, sampleHandlerQueue: outputQueue)
                try await stream.startCapture()
                self.stream = stream
                onStatus(.ready)
            } catch {
                let nsErr = error as NSError
                if nsErr.domain == SCStreamErrorDomain {
                    onStatus(.permissionDenied)
                } else {
                    onStatus(.windowNotFound)
                }
            }
        }
    }

    func stop() {
        if let stream {
            stream.stopCapture { _ in }
            self.stream = nil
        }
        if let vtSession {
            VTCompressionSessionCompleteFrames(vtSession, untilPresentationTimeStamp: .invalid)
            VTCompressionSessionInvalidate(vtSession)
            self.vtSession = nil
        }
        targetWindow = nil
    }

    func refreshWindowBounds() -> CGRect {
        guard currentWindowID != 0 else { return currentWindowBounds }
        if let infoList = CGWindowListCopyWindowInfo([.optionIncludingWindow], currentWindowID) as? [[String: Any]],
           let first = infoList.first,
           let boundsDict = first[kCGWindowBounds as String] as? NSDictionary,
           let rect = CGRect(dictionaryRepresentation: boundsDict) {
            currentWindowBounds = rect
        }
        return currentWindowBounds
    }

    private func selectWindow(from windows: [SCWindow], pid: pid_t, titleHint: String) -> SCWindow? {
        // 1. If pid > 0, check windows belonging to that PID
        if pid > 0 {
            let pidCandidates = windows.filter { w in
                guard let app = w.owningApplication else { return false }
                return app.processID == pid && w.frame.width >= 100 && w.frame.height >= 100
            }
            if !titleHint.isEmpty {
                if let exact = pidCandidates.first(where: { ($0.title ?? "").localizedCaseInsensitiveContains(titleHint) }) {
                    return exact
                }
            }
            if let best = pidCandidates.max(by: { ($0.frame.width * $0.frame.height) < ($1.frame.width * $1.frame.height) }) {
                return best
            }
        }

        // 2. Try titleHint across all windows
        if !titleHint.isEmpty {
            let titleCandidates = windows.filter { w in
                guard w.frame.width >= 100 && w.frame.height >= 100 else { return false }
                return (w.title ?? "").localizedCaseInsensitiveContains(titleHint)
            }
            if let best = titleCandidates.max(by: { ($0.frame.width * $0.frame.height) < ($1.frame.width * $1.frame.height) }) {
                return best
            }
        }

        // 3. Fallback to active IDE application names
        let ideCandidates = windows.filter { w in
            guard let app = w.owningApplication, w.frame.width >= 200 && w.frame.height >= 200 else { return false }
            let name = app.applicationName.lowercased()
            return name.contains("antigravity") || name.contains("code") || name.contains("cursor") || name.contains("windsurf")
        }
        if let best = ideCandidates.max(by: { ($0.frame.width * $0.frame.height) < ($1.frame.width * $1.frame.height) }) {
            return best
        }

        // 4. Fallback to largest on-screen window
        return windows.filter { $0.frame.width >= 300 && $0.frame.height >= 200 }
            .max(by: { ($0.frame.width * $0.frame.height) < ($1.frame.width * $1.frame.height) })
    }

    private func scaledEvenDimensions(frame: CGRect, maxWidth: Int) -> (Int, Int) {
        let rawW = max(Int(frame.width * 2), 2)
        let rawH = max(Int(frame.height * 2), 2)
        let capW = maxWidth > 0 ? min(rawW, maxWidth) : rawW
        let scale = Double(capW) / Double(rawW)
        let evenW = max((capW / 2) * 2, 2)
        let evenH = max((Int(Double(rawH) * scale) / 2) * 2, 2)
        return (evenW, evenH)
    }

    private func setupVideoToolbox(width: Int, height: Int, fps: Int) throws {
        var session: VTCompressionSession?
        let selfPtr = Unmanaged.passUnretained(self).toOpaque()
        let callback: VTCompressionOutputCallback = { outputRefCon, _, status, _, sampleBuffer in
            guard status == noErr,
                  let outputRefCon,
                  let sampleBuffer,
                  CMSampleBufferDataIsReady(sampleBuffer) else { return }
            let engine = Unmanaged<CaptureEngine>.fromOpaque(outputRefCon).takeUnretainedValue()
            engine.handleEncodedSample(sampleBuffer)
        }

        let status = VTCompressionSessionCreate(
            allocator: kCFAllocatorDefault,
            width: Int32(width),
            height: Int32(height),
            codecType: kCMVideoCodecType_H264,
            encoderSpecification: nil,
            imageBufferAttributes: nil,
            compressedDataAllocator: nil,
            outputCallback: callback,
            refcon: selfPtr,
            compressionSessionOut: &session
        )
        guard status == noErr, let session else {
            throw NSError(domain: "devcockpit.vt", code: Int(status))
        }

        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_AllowFrameReordering, value: kCFBooleanFalse)
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_ProfileLevel, value: kVTProfileLevel_H264_Baseline_AutoLevel)
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_ExpectedFrameRate, value: fps as CFNumber)
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_MaxKeyFrameInterval, value: (fps * 2) as CFNumber)
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_AverageBitRate, value: (2_500_000) as CFNumber)
        VTCompressionSessionPrepareToEncodeFrames(session)
        self.vtSession = session
    }

    func stream(_ stream: SCStream, didOutputSampleBuffer sampleBuffer: CMSampleBuffer, of type: SCStreamOutputType) {
        guard type == .screen,
              let vtSession,
              let imageBuffer = CMSampleBufferGetImageBuffer(sampleBuffer) else { return }
        let pts = CMSampleBufferGetPresentationTimeStamp(sampleBuffer)
        let duration = CMSampleBufferGetDuration(sampleBuffer)

        var frameProps: CFDictionary? = nil
        if forceNextKeyframe {
            forceNextKeyframe = false
            let dict: [CFString: Any] = [kVTEncodeFrameOptionKey_ForceKeyFrame: kCFBooleanTrue as Any]
            frameProps = dict as CFDictionary
        }

        VTCompressionSessionEncodeFrame(
            vtSession,
            imageBuffer: imageBuffer,
            presentationTimeStamp: pts,
            duration: duration,
            frameProperties: frameProps,
            sourceFrameRefcon: nil,
            infoFlagsOut: nil
        )
    }

    func stream(_ stream: SCStream, didStopWithError error: Error) {
        onStatus(.windowNotFound)
    }

    private func handleEncodedSample(_ sampleBuffer: CMSampleBuffer) {
        var isKeyframe = true
        if let attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, createIfNecessary: false) as? [[CFString: Any]],
           let first = attachments.first,
           let notSync = first[kCMSampleAttachmentKey_NotSync] as? Bool {
            isKeyframe = !notSync
        }

        var annexB = Data()
        let startCode: [UInt8] = [0x00, 0x00, 0x00, 0x01]

        if isKeyframe, let desc = CMSampleBufferGetFormatDescription(sampleBuffer) {
            var spsPtr: UnsafePointer<UInt8>?
            var spsSize = 0
            var ppsPtr: UnsafePointer<UInt8>?
            var ppsSize = 0
            if CMVideoFormatDescriptionGetH264ParameterSetAtIndex(desc, parameterSetIndex: 0, parameterSetPointerOut: &spsPtr, parameterSetSizeOut: &spsSize, parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil) == noErr,
               let spsPtr {
                annexB.append(contentsOf: startCode)
                annexB.append(spsPtr, count: spsSize)
            }
            if CMVideoFormatDescriptionGetH264ParameterSetAtIndex(desc, parameterSetIndex: 1, parameterSetPointerOut: &ppsPtr, parameterSetSizeOut: &ppsSize, parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil) == noErr,
               let ppsPtr {
                annexB.append(contentsOf: startCode)
                annexB.append(ppsPtr, count: ppsSize)
            }
        }

        guard let blockBuffer = CMSampleBufferGetDataBuffer(sampleBuffer) else { return }
        var totalLength = 0
        var dataPointer: UnsafeMutablePointer<Int8>?
        guard CMBlockBufferGetDataPointer(blockBuffer, atOffset: 0, lengthAtOffsetOut: nil, totalLengthOut: &totalLength, dataPointerOut: &dataPointer) == noErr,
              let dataPointer else { return }

        var offset = 0
        while offset + 4 <= totalLength {
            var nalLenBE: UInt32 = 0
            memcpy(&nalLenBE, dataPointer.advanced(by: offset), 4)
            let nalLen = Int(UInt32(bigEndian: nalLenBE))
            offset += 4
            guard offset + nalLen <= totalLength else { break }
            annexB.append(contentsOf: startCode)
            dataPointer.advanced(by: offset).withMemoryRebound(to: UInt8.self, capacity: nalLen) { ptr in
                annexB.append(ptr, count: nalLen)
            }
            offset += nalLen
        }

        let pts = CMSampleBufferGetPresentationTimeStamp(sampleBuffer)
        let ptsNs = UInt64(max(CMTimeGetSeconds(pts), 0) * 1_000_000_000)
        onNAL(ptsNs, isKeyframe, annexB)
    }
}
