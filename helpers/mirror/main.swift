// tabletdeck-mirror: the Mac side of window and screen mirroring.
//
//   tabletdeck-mirror list
//       Prints the windows and displays that can be mirrored, as JSON.
//   tabletdeck-mirror stream (--window ID | --app NAME | --display ID | --virtual WxH) [--audio] [--max WxH] [--scale 0.4-1] [--fps N] [--bitrate BPS]
//       --virtual adds a new display of WxH pixels (HiDPI, so WxH/2 points) that lives as long as the stream:
//       the tablet becomes a second monitor. Built with -import-objc-header VirtualDisplay.h.
//       Captures with ScreenCaptureKit, encodes H.264 (VideoToolbox) and Opus (AudioToolbox) and writes
//       packets to stdout: type (1 byte) | timestamp in µs (8, big endian) | length (4, big endian) | payload.
//       Types: 1 = H.264 access unit (Annex B), 2 = Opus packet (20 ms), 3 = JSON info,
//       4 = pointer position (JSON), 5 = pointer image (JSON). For a whole display the pointer is
//       left out of the video and sent as 4 and 5, so the tablet can draw it without video delay.
//       Reads JSON lines on stdin: {"t":"key"} asks for a key frame; click/down/move/up/wheel/text/keycode
//       are posted as mouse and keyboard events inside the mirrored window. EOF on stdin stops the stream.
//
// The agent (Go, no cgo) runs this helper; WebRTC lives in the agent.

import AVFoundation
import AppKit
import CoreMedia
import Foundation
import ScreenCaptureKit
import VideoToolbox

signal(SIGPIPE, SIG_IGN)

// MARK: - Output

let outLock = NSLock()
let stdoutHandle = FileHandle.standardOutput

func emit(_ type: UInt8, _ ts: UInt64, _ payload: Data) {
    var buf = Data(capacity: 13 + payload.count)
    buf.append(type)
    withUnsafeBytes(of: ts.bigEndian) { buf.append(contentsOf: $0) }
    withUnsafeBytes(of: UInt32(payload.count).bigEndian) { buf.append(contentsOf: $0) }
    buf.append(payload)
    outLock.lock()
    defer { outLock.unlock() }
    do { try stdoutHandle.write(contentsOf: buf) } catch { exit(0) }  // agent went away
}

func info(_ obj: [String: Any]) {
    if let d = try? JSONSerialization.data(withJSONObject: obj) { emit(3, 0, d) }
}

func fail(_ msg: String) -> Never {
    info(["error": msg])
    exit(1)
}

func micros(_ t: CMTime) -> UInt64 {
    let s = CMTimeGetSeconds(t)
    return s.isFinite && s > 0 ? UInt64(s * 1_000_000) : 0
}

func hostNow() -> CMTime { CMClockGetTime(CMClockGetHostTimeClock()) }

// MARK: - Shareable content

let permissionHelp = "TabletDeck needs the Screen Recording permission: System Settings → Privacy & Security → Screen & System Audio Recording → turn on tabletdeck, then try again."

func content() async throws -> SCShareableContent {
    if !CGPreflightScreenCaptureAccess() {
        _ = CGRequestScreenCaptureAccess()  // shows the system prompt once
        throw NSError(domain: "mirror", code: 1, userInfo: [NSLocalizedDescriptionKey: permissionHelp])
    }
    do {
        return try await SCShareableContent.excludingDesktopWindows(true, onScreenWindowsOnly: false)
    } catch {
        if (error as NSError).code == SCStreamError.userDeclined.rawValue {
            throw NSError(domain: "mirror", code: 1, userInfo: [NSLocalizedDescriptionKey: permissionHelp])
        }
        throw error
    }
}

let systemApps: Set<String> = ["com.apple.dock", "com.apple.WindowManager", "com.apple.controlcenter", "com.apple.notificationcenterui", "com.apple.Spotlight", "com.apple.wallpaper.agent"]

func mirrorable(_ w: SCWindow) -> Bool {
    guard w.windowLayer == 0, let app = w.owningApplication, !systemApps.contains(app.bundleIdentifier) else { return false }
    return w.frame.width >= 120 && w.frame.height >= 80
}

func listMode() async {
    do {
        let c = try await content()
        let wins = c.windows.filter(mirrorable).map { w -> [String: Any] in
            ["id": Int(w.windowID), "app": w.owningApplication?.applicationName ?? "", "bundle": w.owningApplication?.bundleIdentifier ?? "",
             "title": w.title ?? "", "w": Int(w.frame.width), "h": Int(w.frame.height), "onScreen": w.isOnScreen,
             "pid": Int(w.owningApplication?.processID ?? 0)]
        }
        let disps = c.displays.map { d -> [String: Any] in
            ["id": Int(d.displayID), "w": d.width, "h": d.height, "main": d.displayID == CGMainDisplayID()]
        }
        let d = try JSONSerialization.data(withJSONObject: ["windows": wins, "displays": disps])
        FileHandle.standardOutput.write(d)
        exit(0)
    } catch {
        FileHandle.standardOutput.write((try? JSONSerialization.data(withJSONObject: ["error": error.localizedDescription])) ?? Data())
        exit(1)
    }
}

// MARK: - H.264

final class H264Encoder {
    let session: VTCompressionSession
    var forceKey = true

    init(width: Int, height: Int, fps: Int, bitrate: Int) throws {
        let spec = [kVTVideoEncoderSpecification_EnableLowLatencyRateControl: kCFBooleanTrue] as CFDictionary
        var s: VTCompressionSession?
        let st = VTCompressionSessionCreate(allocator: nil, width: Int32(width), height: Int32(height), codecType: kCMVideoCodecType_H264,
                                            encoderSpecification: spec, imageBufferAttributes: nil, compressedDataAllocator: nil,
                                            outputCallback: nil, refcon: nil, compressionSessionOut: &s)
        guard st == noErr, let s else { throw NSError(domain: "mirror", code: Int(st), userInfo: [NSLocalizedDescriptionKey: "can't start the H.264 encoder (\(st))"]) }
        session = s
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_ProfileLevel, value: kVTProfileLevel_H264_ConstrainedBaseline_AutoLevel)
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_AllowFrameReordering, value: kCFBooleanFalse)
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_AverageBitRate, value: bitrate as CFNumber)
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_ExpectedFrameRate, value: fps as CFNumber)
        // Hand each frame out as soon as it's encoded, and favour speed: every millisecond here is delay.
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_MaxFrameDelayCount, value: 0 as CFNumber)
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_PrioritizeEncodingSpeedOverQuality, value: kCFBooleanTrue)
        // Key frames are large and arrive as a burst that the Wi-Fi needs a moment to carry. The tablet
        // asks for one when it loses data (PLI), so a long regular interval is enough.
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_MaxKeyFrameInterval, value: fps * 10 as CFNumber)
        VTSessionSetProperty(s, key: kVTCompressionPropertyKey_MaxKeyFrameIntervalDuration, value: 10 as CFNumber)
        VTCompressionSessionPrepareToEncodeFrames(s)
    }

    func encode(_ pb: CVPixelBuffer, pts: CMTime) {
        var props: CFDictionary?
        if forceKey {
            props = [kVTEncodeFrameOptionKey_ForceKeyFrame: kCFBooleanTrue] as CFDictionary
            forceKey = false
        }
        VTCompressionSessionEncodeFrame(session, imageBuffer: pb, presentationTimeStamp: pts, duration: .invalid,
                                        frameProperties: props, infoFlagsOut: nil) { status, _, sb in
            guard status == noErr, let sb, let d = annexB(sb) else { return }
            emit(1, micros(pts), d)
        }
    }

    func close() {
        VTCompressionSessionCompleteFrames(session, untilPresentationTimeStamp: .invalid)
        VTCompressionSessionInvalidate(session)
    }
}

// annexB turns VideoToolbox's length-prefixed NAL units into start-code form, with SPS and PPS
// in front of every key frame.
func annexB(_ sb: CMSampleBuffer) -> Data? {
    guard let bb = sb.dataBuffer else { return nil }
    let start: [UInt8] = [0, 0, 0, 1]
    var out = Data()
    let atts = CMSampleBufferGetSampleAttachmentsArray(sb, createIfNecessary: false) as? [[CFString: Any]]
    let notSync = atts?.first?[kCMSampleAttachmentKey_NotSync] as? Bool ?? false
    if !notSync, let fd = sb.formatDescription {
        var count = 0
        CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fd, parameterSetIndex: 0, parameterSetPointerOut: nil, parameterSetSizeOut: nil,
                                                           parameterSetCountOut: &count, nalUnitHeaderLengthOut: nil)
        for i in 0..<count {
            var p: UnsafePointer<UInt8>?
            var n = 0
            CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fd, parameterSetIndex: i, parameterSetPointerOut: &p, parameterSetSizeOut: &n,
                                                               parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil)
            if let p {
                out.append(contentsOf: start)
                out.append(p, count: n)
            }
        }
    }
    let len = CMBlockBufferGetDataLength(bb)
    var raw = [UInt8](repeating: 0, count: len)
    guard CMBlockBufferCopyDataBytes(bb, atOffset: 0, dataLength: len, destination: &raw) == noErr else { return nil }
    var i = 0
    while i + 4 <= len {
        let n = Int(raw[i]) << 24 | Int(raw[i + 1]) << 16 | Int(raw[i + 2]) << 8 | Int(raw[i + 3])
        i += 4
        guard n > 0, i + n <= len else { break }
        out.append(contentsOf: start)
        out.append(contentsOf: raw[i..<i + n])
        i += n
    }
    return out
}

// MARK: - Opus

final class OpusEncoder {
    static let frame = 960  // 20 ms at 48 kHz
    let pcmFormat = AVAudioFormat(commonFormat: .pcmFormatFloat32, sampleRate: 48000, channels: 2, interleaved: false)!
    let opusFormat: AVAudioFormat
    let converter: AVAudioConverter
    var left: [Float] = []
    var right: [Float] = []
    var ts: UInt64 = 0

    init() throws {
        var desc = AudioStreamBasicDescription(mSampleRate: 48000, mFormatID: kAudioFormatOpus, mFormatFlags: 0, mBytesPerPacket: 0,
                                               mFramesPerPacket: UInt32(OpusEncoder.frame), mBytesPerFrame: 0, mChannelsPerFrame: 2,
                                               mBitsPerChannel: 0, mReserved: 0)
        guard let f = AVAudioFormat(streamDescription: &desc), let c = AVAudioConverter(from: pcmFormat, to: f) else {
            throw NSError(domain: "mirror", code: 2, userInfo: [NSLocalizedDescriptionKey: "this Mac can't encode Opus audio"])
        }
        opusFormat = f
        converter = c
        converter.bitRate = 128_000
    }

    func feed(_ sb: CMSampleBuffer) {
        guard let fd = sb.formatDescription, var asbd = fd.audioStreamBasicDescription else { return }
        try? sb.withAudioBufferList { abl, _ in
            guard let fmt = AVAudioFormat(streamDescription: &asbd), !fmt.isInterleaved,
                  let pcm = AVAudioPCMBuffer(pcmFormat: fmt, bufferListNoCopy: abl.unsafePointer),
                  let ch = pcm.floatChannelData else { return }
            let n = Int(pcm.frameLength)
            if left.isEmpty { ts = micros(sb.presentationTimeStamp) }
            left += UnsafeBufferPointer(start: ch[0], count: n)
            right += UnsafeBufferPointer(start: ch[fmt.channelCount > 1 ? 1 : 0], count: n)
        }
        while left.count >= OpusEncoder.frame {
            encodeChunk()
            left.removeFirst(OpusEncoder.frame)
            right.removeFirst(OpusEncoder.frame)
            ts += 20_000
        }
    }

    private func encodeChunk() {
        guard let pcm = AVAudioPCMBuffer(pcmFormat: pcmFormat, frameCapacity: AVAudioFrameCount(OpusEncoder.frame)) else { return }
        pcm.frameLength = AVAudioFrameCount(OpusEncoder.frame)
        left.withUnsafeBufferPointer { pcm.floatChannelData![0].update(from: $0.baseAddress!, count: OpusEncoder.frame) }
        right.withUnsafeBufferPointer { pcm.floatChannelData![1].update(from: $0.baseAddress!, count: OpusEncoder.frame) }
        let out = AVAudioCompressedBuffer(format: opusFormat, packetCapacity: 1, maximumPacketSize: 1500)
        var fed = false
        var err: NSError?
        converter.convert(to: out, error: &err) { _, status in
            if fed {
                status.pointee = .noDataNow
                return nil
            }
            fed = true
            status.pointee = .haveData
            return pcm
        }
        if err == nil, out.packetCount > 0, out.byteLength > 0 {
            emit(2, ts, Data(bytes: out.data, count: Int(out.byteLength)))
        }
    }
}

// MARK: - Capture

struct Target {
    var windowID: CGWindowID?
    var displayID: CGDirectDisplayID?
    var pid: pid_t?

    // Current place on screen, in global points with a top-left origin (the CGEvent space).
    func frame() -> CGRect? {
        if let id = windowID {
            guard let list = CGWindowListCopyWindowInfo([.optionIncludingWindow], id) as? [[String: Any]],
                  let b = list.first?[kCGWindowBounds as String] as? NSDictionary else { return nil }
            return CGRect(dictionaryRepresentation: b)
        }
        if let d = displayID { return CGDisplayBounds(d) }
        return nil
    }
}

func fit(_ w: Double, _ h: Double, maxW: Double, maxH: Double) -> (Int, Int) {
    let long = max(maxW, maxH), short = min(maxW, maxH)
    let s = min(1, long / max(w, h), short / min(w, h))
    let even = { (v: Double) in max(2, Int(v * s) & ~1) }
    return (even(w), even(h))
}

// The "lighter stream" option: capture and encode a smaller picture than the target's size.
var captureScale = 1.0

func scaled(_ s: (Int, Int)) -> (Int, Int) {
    guard captureScale < 1 else { return s }
    return (max(2, Int(Double(s.0) * captureScale) & ~1), max(2, Int(Double(s.1) * captureScale) & ~1))
}

final class Capture: NSObject, SCStreamOutput, SCStreamDelegate {
    let target: Target
    let filter: SCContentFilter
    let fps: Int, fullBitrate: Int, maxW: Double, maxH: Double
    var bitrate: Int  // fullBitrate, less for the lighter stream
    // Bitrate now, lowered when the tablet reports loss and raised again when it's clean.
    var curBitrate = 0, cleanReports = 0
    let videoQ = DispatchQueue(label: "video"), audioQ = DispatchQueue(label: "audio")
    var stream: SCStream!
    var encoder: H264Encoder!
    var opus: OpusEncoder?
    var lastFrame: CVPixelBuffer?
    var size = (0, 0)
    var pointSize = CGSize.zero
    var timer: DispatchSourceTimer?
    var idleTimer: DispatchSourceTimer?
    var lastEncode = DispatchTime.now()
    // Sound for a window comes from a second stream that includes the app and its child
    // processes: browsers and Electron apps play audio from a helper process, not the one
    // that owns the window.
    let audioFilter: SCContentFilter?
    var audioStream: SCStream?

    init(target: Target, filter: SCContentFilter, audioFilter: SCContentFilter?, audio: Bool, fps: Int, bitrate: Int, maxW: Double, maxH: Double) throws {
        self.target = target
        self.filter = filter
        self.audioFilter = audioFilter
        self.fps = fps
        self.fullBitrate = bitrate
        self.bitrate = Int(Double(bitrate) * captureScale * captureScale)
        self.curBitrate = self.bitrate
        self.maxW = maxW
        self.maxH = maxH
        super.init()
        if audio { opus = try OpusEncoder() }
    }

    func config() -> SCStreamConfiguration {
        let rect = filter.contentRect
        let scale = Double(filter.pointPixelScale)
        pointSize = rect.size
        size = scaled(virtualPixels ?? fit(rect.width * scale, rect.height * scale, maxW: maxW, maxH: maxH))
        let c = SCStreamConfiguration()
        c.width = size.0
        c.height = size.1
        c.minimumFrameInterval = CMTime(value: 1, timescale: CMTimeScale(fps))
        c.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange
        c.showsCursor = target.displayID == nil  // a display's pointer goes separately (see Pointer)
        c.queueDepth = 3  // fewer frames waiting between capture and encoder
        if opus != nil && audioFilter == nil { setAudio(c) }
        return c
    }

    func setAudio(_ c: SCStreamConfiguration) {
        c.capturesAudio = true
        c.sampleRate = 48000
        c.channelCount = 2
        c.excludesCurrentProcessAudio = true
    }

    func start() async throws {
        let c = config()
        encoder = try H264Encoder(width: size.0, height: size.1, fps: fps, bitrate: curBitrate)
        stream = SCStream(filter: filter, configuration: c, delegate: self)
        try stream.addStreamOutput(self, type: .screen, sampleHandlerQueue: videoQ)
        if opus != nil && audioFilter == nil { try stream.addStreamOutput(self, type: .audio, sampleHandlerQueue: audioQ) }
        try await stream.startCapture()
        if opus != nil, let af = audioFilter {
            let ac = SCStreamConfiguration()
            ac.width = 2
            ac.height = 2
            ac.minimumFrameInterval = CMTime(value: 1, timescale: 1)
            setAudio(ac)
            let s = SCStream(filter: af, configuration: ac, delegate: nil)
            try s.addStreamOutput(self, type: .audio, sampleHandlerQueue: audioQ)
            try await s.startCapture()
            audioStream = s
        }
        info(["size": [size.0, size.1], "points": [Int(pointSize.width), Int(pointSize.height)]])
        watchResize()
        keepAlive()
    }

    // When the window changes size, capture and encode at the new size so nothing is stretched.
    func watchResize() {
        guard target.windowID != nil else { return }
        let t = DispatchSource.makeTimerSource(queue: videoQ)
        t.schedule(deadline: .now() + 1, repeating: 1)
        t.setEventHandler { [weak self] in
            guard let self, let f = self.target.frame() else { return }
            if abs(f.width - self.pointSize.width) < 2 && abs(f.height - self.pointSize.height) < 2 { return }
            let scale = Double(self.filter.pointPixelScale)
            self.pointSize = f.size
            let s = scaled(fit(f.width * scale, f.height * scale, maxW: self.maxW, maxH: self.maxH))
            guard s != self.size, let enc = try? H264Encoder(width: s.0, height: s.1, fps: self.fps, bitrate: self.curBitrate) else { return }
            let c = self.config()
            c.width = s.0
            c.height = s.1
            self.size = s
            self.encoder.close()
            self.encoder = enc
            self.lastFrame = nil
            self.stream.updateConfiguration(c) { _ in }
            info(["size": [s.0, s.1], "points": [Int(f.width), Int(f.height)]])
        }
        t.resume()
        timer = t
    }

    // ScreenCaptureKit sends nothing while the screen is still. Resend the last frame (a tiny
    // P-frame) every ~66 ms then: some tablet decoders only show a frame once the next one
    // arrives, so a still screen otherwise showed each change late.
    func keepAlive() {
        let t = DispatchSource.makeTimerSource(queue: videoQ)
        let gap = max(1.0 / Double(fps), 0.033) * 2
        t.schedule(deadline: .now() + gap, repeating: gap / 2)
        t.setEventHandler { [weak self] in
            guard let self, let pb = self.lastFrame,
                  DispatchTime.now().uptimeNanoseconds - self.lastEncode.uptimeNanoseconds > UInt64(gap * 1e9) else { return }
            self.lastEncode = .now()
            self.encoder.encode(pb, pts: hostNow())
        }
        t.resume()
        idleTimer = t
    }

    // React to a receiver report from the tablet. Loss means the Wi-Fi is full and packets are
    // queuing somewhere, which shows as delay: send less straight away. After a few clean
    // reports, creep back up towards the configured bitrate.
    func adapt(loss: Double) {
        videoQ.async {
            let floor = max(1_500_000, self.bitrate / 6)
            var next = self.curBitrate
            if loss > 0.02 {
                next = max(floor, Int(Double(self.curBitrate) * 0.75))
                self.cleanReports = 0
            } else if loss == 0 {
                self.cleanReports += 1
                if self.cleanReports >= 3 { next = min(self.bitrate, Int(Double(self.curBitrate) * 1.15)); self.cleanReports = 0 }
            } else {
                self.cleanReports = 0
            }
            guard next != self.curBitrate else { return }
            self.curBitrate = next
            VTSessionSetProperty(self.encoder.session, key: kVTCompressionPropertyKey_AverageBitRate, value: next as CFNumber)
        }
    }

    // Switch between the full picture and the lighter stream while streaming, without stopping:
    // a restart would remove a virtual display and move its windows. A smaller picture needs
    // fewer bits for the same quality, so the bitrate follows the area.
    func setScale(_ s: Double) {
        videoQ.async {
            captureScale = min(max(s, 0.4), 1)
            let sc = Double(self.filter.pointPixelScale), points = self.pointSize
            let ns = scaled(virtualPixels ?? fit(points.width * sc, points.height * sc, maxW: self.maxW, maxH: self.maxH))
            guard ns != self.size else { return }
            self.bitrate = Int(Double(self.fullBitrate) * captureScale * captureScale)
            self.curBitrate = self.bitrate
            guard let enc = try? H264Encoder(width: ns.0, height: ns.1, fps: self.fps, bitrate: self.curBitrate) else { return }
            let c = self.config()
            self.pointSize = points
            c.width = ns.0
            c.height = ns.1
            self.size = ns
            self.encoder.close()
            self.encoder = enc
            self.lastFrame = nil
            self.stream.updateConfiguration(c) { _ in }
            info(["size": [ns.0, ns.1], "points": [Int(points.width), Int(points.height)]])
        }
    }

    func requestKeyFrame() {
        videoQ.async {
            self.encoder.forceKey = true
            if let pb = self.lastFrame { self.encoder.encode(pb, pts: hostNow()) }  // a still window sends no new frames
        }
    }

    func stream(_ s: SCStream, didOutputSampleBuffer sb: CMSampleBuffer, of type: SCStreamOutputType) {
        switch type {
        case .screen:
            guard let atts = CMSampleBufferGetSampleAttachmentsArray(sb, createIfNecessary: false) as? [[SCStreamFrameInfo: Any]],
                  let raw = atts.first?[.status] as? Int, SCFrameStatus(rawValue: raw) == .complete,
                  let pb = sb.imageBuffer else { return }
            guard CVPixelBufferGetWidth(pb) == size.0, CVPixelBufferGetHeight(pb) == size.1 else { return }  // mid-resize
            lastFrame = pb
            lastEncode = .now()
            encoder.encode(pb, pts: sb.presentationTimeStamp)
        case .audio:
            opus?.feed(sb)
        default:
            break
        }
    }

    func stream(_ s: SCStream, didStopWithError error: Error) {
        info(["ended": target.windowID != nil ? "The window was closed." : error.localizedDescription])
        exit(0)
    }
}

// MARK: - Input

struct InputEvent: Decodable {
    let t: String
    var x: Double?
    var y: Double?
    var dx: Double?
    var dy: Double?
    var b: Int?  // 0 left, 1 right
    var s: String?
    var k: String?
    var f: Double?  // loss: share of packets lost, 0…1
}

let keyCodes: [String: CGKeyCode] = [
    "enter": 36, "tab": 48, "space": 49, "backspace": 51, "escape": 53,
    "left": 123, "right": 124, "down": 125, "up": 126, "delete": 117, "home": 115, "end": 119, "pageup": 116, "pagedown": 121,
]

final class Input {
    let target: Target
    let src = CGEventSource(stateID: .hidSystemState)
    var lastClick = (time: 0.0, point: CGPoint.zero, count: 0)
    var dragging = false
    var pressCount = 1  // click count of the press in progress, so press-and-release can double-click

    init(target: Target) { self.target = target }

    func point(_ e: InputEvent) -> CGPoint? {
        guard let f = target.frame(), let x = e.x, let y = e.y, (0...1).contains(x), (0...1).contains(y) else { return nil }
        return CGPoint(x: f.minX + x * f.width, y: f.minY + y * f.height)
    }

    // The on-screen window under p, front to back (nil when nothing is there).
    func windowAt(_ p: CGPoint) -> Int? {
        let list = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] ?? []
        for w in list where (w[kCGWindowLayer as String] as? Int) == 0 {
            if let bd = w[kCGWindowBounds as String] as? NSDictionary, let r = CGRect(dictionaryRepresentation: bd), r.contains(p) {
                return w[kCGWindowNumber as String] as? Int
            }
        }
        return nil
    }

    // Owner of the frontmost normal window, which is where typing goes.
    func frontPID() -> pid_t? {
        let list = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] ?? []
        return list.first { ($0[kCGWindowLayer as String] as? Int) == 0 }?[kCGWindowOwnerPID as String] as? pid_t
    }

    func axRaise(_ pid: pid_t) -> Bool {
        guard let f = target.frame() else { return false }
        let app = AXUIElementCreateApplication(pid)
        var value: CFTypeRef?
        guard AXUIElementCopyAttributeValue(app, kAXWindowsAttribute as CFString, &value) == .success, let wins = value as? [AXUIElement] else { return false }
        for w in wins {
            var pos: CFTypeRef?, sz: CFTypeRef?
            var pt = CGPoint.zero, size = CGSize.zero
            AXUIElementCopyAttributeValue(w, kAXPositionAttribute as CFString, &pos)
            AXUIElementCopyAttributeValue(w, kAXSizeAttribute as CFString, &sz)
            if let pos { AXValueGetValue(pos as! AXValue, .cgPoint, &pt) }
            if let sz { AXValueGetValue(sz as! AXValue, .cgSize, &size) }
            if abs(pt.x - f.minX) < 3 && abs(pt.y - f.minY) < 3 && abs(size.width - f.width) < 3 {
                AXUIElementSetAttributeValue(w, kAXMainAttribute as CFString, kCFBooleanTrue)
                AXUIElementPerformAction(w, kAXRaiseAction as CFString)
                return true
            }
        }
        return false
    }

    // Input must land on the mirrored window. If it is covered, or on another desktop (Space),
    // bring it forward first; macOS switches to its desktop. If that fails, drop the event
    // rather than click whatever is at that spot now.
    func bringForward(at p: CGPoint?, typing: Bool = false) -> Bool {
        guard let wid = target.windowID, let pid = target.pid, let f = target.frame() else { return true }  // whole screen: anything goes
        let p = p ?? CGPoint(x: f.midX, y: f.midY)
        // A click focuses the window by itself; typing needs its app in front already.
        let ready = { self.windowAt(p) == Int(wid) && (!typing || self.frontPID() == pid) }
        if ready() { return true }
        let app = NSRunningApplication(processIdentifier: pid)
        if let url = app?.bundleURL {
            let cfg = NSWorkspace.OpenConfiguration()
            cfg.activates = true
            NSWorkspace.shared.openApplication(at: url, configuration: cfg)
        } else {
            app?.activate()
        }
        let deadline = Date().addingTimeInterval(2)
        var raised = false
        while Date() < deadline {
            if !raised { raised = axRaise(pid) }  // AX only sees the window once its desktop is showing
            if ready() {
                usleep(120_000)  // let the desktop switch finish before the click
                return true
            }
            usleep(50_000)
        }
        info(["notice": "Couldn't bring that window forward on the Mac. Switch the Mac to the desktop it's on and try again."])
        return false
    }

    func post(_ e: CGEvent?) { e?.post(tap: .cghidEventTap) }

    func mouse(_ type: CGEventType, _ p: CGPoint, _ button: CGMouseButton, clicks: Int = 1) {
        let e = CGEvent(mouseEventSource: src, mouseType: type, mouseCursorPosition: p, mouseButton: button)
        e?.setIntegerValueField(.mouseEventClickState, value: Int64(clicks))
        post(e)
    }

    func key(_ code: CGKeyCode, text: String? = nil) {
        for down in [true, false] {
            let e = CGEvent(keyboardEventSource: src, virtualKey: code, keyDown: down)
            if let text {
                let u = Array(text.utf16)
                e?.keyboardSetUnicodeString(stringLength: u.count, unicodeString: u)
            }
            post(e)
        }
    }

    func handle(_ e: InputEvent) {
        let right = e.b == 1
        switch e.t {
        case "click":
            guard let p = point(e), bringForward(at: p) else { return }
            let now = Date().timeIntervalSince1970
            let near = hypot(p.x - lastClick.point.x, p.y - lastClick.point.y) < 8
            let count = !right && near && now - lastClick.time < 0.4 ? min(lastClick.count + 1, 3) : 1
            lastClick = (now, p, count)
            mouse(right ? .rightMouseDown : .leftMouseDown, p, right ? .right : .left, clicks: count)
            mouse(right ? .rightMouseUp : .leftMouseUp, p, right ? .right : .left, clicks: count)
        case "down":
            guard let p = point(e), bringForward(at: p) else { return }
            let now = Date().timeIntervalSince1970
            let near = hypot(p.x - lastClick.point.x, p.y - lastClick.point.y) < 8
            pressCount = near && now - lastClick.time < 0.4 ? min(lastClick.count + 1, 3) : 1
            lastClick = (now, p, pressCount)
            dragging = true
            mouse(.leftMouseDown, p, .left, clicks: pressCount)
        case "move":
            guard dragging, let p = point(e) else { return }
            mouse(.leftMouseDragged, p, .left, clicks: pressCount)
        case "up":
            guard dragging, let p = point(e) else { return }
            dragging = false
            mouse(.leftMouseUp, p, .left, clicks: pressCount)
        case "wheel":
            guard let p = point(e), bringForward(at: p), let f = target.frame() else { return }
            mouse(.mouseMoved, p, .left)
            let dy = Int32(((e.dy ?? 0) * f.height).rounded()), dx = Int32(((e.dx ?? 0) * f.width).rounded())
            let w = CGEvent(scrollWheelEvent2Source: src, units: .pixel, wheelCount: 2, wheel1: dy, wheel2: dx, wheel3: 0)
            w?.location = p
            w?.post(tap: .cghidEventTap)
        case "text":
            guard let s = e.s, s.count <= 1000, bringForward(at: nil, typing: true) else { return }
            for ch in s {
                if ch == "\n" { key(36) } else { key(0, text: String(ch)) }
            }
        case "keycode":
            if let k = e.k, let code = keyCodes[k], bringForward(at: nil, typing: true) { key(code) }
        default:
            break
        }
    }
}

func parentPID(_ pid: pid_t) -> pid_t {
    var info = kinfo_proc()
    var size = MemoryLayout<kinfo_proc>.stride
    var mib: [Int32] = [CTL_KERN, KERN_PROC, KERN_PROC_PID, pid]
    return sysctl(&mib, 4, &info, &size, nil, 0) == 0 ? info.kp_eproc.e_ppid : 0
}

// MARK: - Stream mode

// MARK: - Pointer

var activePointer: Pointer?  // kept for the life of the stream; a local would stop its timer

// The Mac's pointer, sent apart from the video for whole-display streams. Drawn into the video it
// reaches the tablet only after capture, encoding and decoding (tens of milliseconds); sent as a
// position about 120 times a second it arrives in a few, and the tablet draws it itself.
final class Pointer {
    let display: CGDirectDisplayID
    let q = DispatchQueue(label: "pointer")
    var timer: DispatchSourceTimer?
    var last = CGPoint(x: -9, y: -9)
    var lastImage = Data()
    var ticks = 0

    init(display: CGDirectDisplayID) { self.display = display }

    func start() {
        let t = DispatchSource.makeTimerSource(queue: q)
        t.schedule(deadline: .now(), repeating: .milliseconds(8), leeway: .milliseconds(1))
        t.setEventHandler { [weak self] in self?.tick() }
        t.resume()
        timer = t
    }

    func tick() {
        guard let loc = CGEvent(source: nil)?.location else { return }
        let f = CGDisplayBounds(display)
        var p = CGPoint(x: -1, y: -1)  // off this display: the tablet hides its pointer
        if f.contains(loc) { p = CGPoint(x: (loc.x - f.minX) / f.width, y: (loc.y - f.minY) / f.height) }
        ticks += 1
        // Sent when it moves, and once a second anyway for a tablet that has just connected.
        if abs(p.x - last.x) > 0.0002 || abs(p.y - last.y) > 0.0002 || ticks % 125 == 0 {
            last = p
            let s = String(format: "{\"x\":%.5f,\"y\":%.5f}", p.x, p.y)
            emit(4, micros(hostNow()), Data(s.utf8))
        }
        // The pointer's shape (arrow, text beam, resize…): checked ~6 times a second, and sent again
        // every 2 s even when unchanged, so a tablet that connects later still gets it.
        if ticks % 20 == 0 { let force = ticks % 240 == 0; DispatchQueue.main.async { self.sendImage(force: force) } }
    }

    func sendImage(force: Bool) {
        guard let cur = NSCursor.currentSystem, let tiff = cur.image.tiffRepresentation,
              let rep = NSBitmapImageRep(data: tiff), let png = rep.representation(using: .png, properties: [:]) else { return }
        if png == lastImage && !force { return }
        lastImage = png
        let f = CGDisplayBounds(display), size = cur.image.size
        guard size.width > 0, size.height > 0, f.width > 0 else { return }
        let msg: [String: Any] = [
            "img": "data:image/png;base64," + png.base64EncodedString(),
            "hx": cur.hotSpot.x / size.width, "hy": cur.hotSpot.y / size.height,
            "w": size.width / f.width, "h": size.height / f.height,
        ]
        if let d = try? JSONSerialization.data(withJSONObject: msg) { emit(5, micros(hostNow()), d) }
    }
}

// MARK: - Virtual display (second monitor)

// Kept for the life of the process: releasing it removes the display, and macOS moves its
// windows back to the other screens.
var virtualDisplay: CGVirtualDisplay?
// Its size in pixels. ScreenCaptureKit can report a new display at 1x for a while, so the capture
// uses this size instead of the filter's scale.
var virtualPixels: (Int, Int)?

func makeVirtualDisplay(width: Int, height: Int) -> CGDirectDisplayID {
    guard NSClassFromString("CGVirtualDisplay") != nil else {
        fail("This version of macOS doesn't offer virtual displays, so the tablet can't be a second monitor.")
    }
    let desc = CGVirtualDisplayDescriptor()
    desc.queue = DispatchQueue.main
    desc.name = "TabletDeck"
    desc.maxPixelsWide = UInt32(width)
    desc.maxPixelsHigh = UInt32(height)
    // About 250 pixels per inch, like a tablet screen; macOS uses this for its default scaling.
    desc.sizeInMillimeters = CGSize(width: Double(width) / 10, height: Double(height) / 10)
    desc.vendorID = 0x7464  // "td"
    desc.productID = 0x0001
    desc.serialNum = 1
    let vd = CGVirtualDisplay(descriptor: desc)
    let settings = CGVirtualDisplaySettings()
    settings.hiDPI = 1
    settings.modes = [CGVirtualDisplayMode(width: UInt(width / 2), height: UInt(height / 2), refreshRate: 60)]
    guard vd.apply(settings), vd.displayID != 0 else { fail("macOS refused to add the virtual display.") }
    virtualDisplay = vd
    return vd.displayID
}

func streamMode(_ args: [String]) async {
    var windowID: CGWindowID?, displayID: CGDirectDisplayID?, appName: String?
    var audio = false, fps = 30, bitrate = 6_000_000, maxW = 1920.0, maxH = 1200.0
    var virtualSize: (Int, Int)?
    var i = 2
    func next() -> String? {
        i += 1
        return i < args.count ? args[i] : nil
    }
    while i < args.count {
        switch args[i] {
        case "--window": windowID = next().flatMap { CGWindowID($0) }
        case "--display": displayID = next().flatMap { CGDirectDisplayID($0) }
        case "--virtual":
            let p = (next() ?? "").split(separator: "x").compactMap { Int($0) }
            guard p.count == 2, (640...7680).contains(p[0]), (480...7680).contains(p[1]) else { fail("--virtual needs a size like 2560x1600") }
            virtualSize = (p[0] & ~1, p[1] & ~1)
        case "--app": appName = next()
        case "--audio": audio = true
        case "--scale": captureScale = next().flatMap { Double($0) }.map { min(max($0, 0.4), 1) } ?? 1
        case "--fps": fps = next().flatMap { Int($0) }.map { min(max($0, 5), 60) } ?? fps
        case "--bitrate": bitrate = next().flatMap { Int($0) }.map { min(max($0, 500_000), 40_000_000) } ?? bitrate
        case "--max":
            let p = (next() ?? "").split(separator: "x").compactMap { Double($0) }
            if p.count == 2, p[0] >= 320, p[1] >= 240 { maxW = min(p[0], 3840); maxH = min(p[1], 3840) }
        default: fail("unknown option \(args[i])")
        }
        i += 1
    }

    if let (w, h) = virtualSize {
        displayID = makeVirtualDisplay(width: w, height: h)
        virtualPixels = (w, h)
        // Stream it at its full size: text has to stay sharp on a monitor.
        maxW = Double(max(w, h)); maxH = Double(min(w, h))
        // 60 fps halves the wait for the next frame; text needs the extra bits at this size.
        if !args.contains("--bitrate") { bitrate = 16_000_000 }
        if !args.contains("--fps") { fps = 60 }
    }

    var c: SCShareableContent
    do { c = try await content() } catch { fail(error.localizedDescription) }
    // A new display takes a moment to show up for ScreenCaptureKit.
    if let id = displayID, virtualSize != nil {
        for _ in 0..<40 where !c.displays.contains(where: { $0.displayID == id }) {
            try? await Task.sleep(nanoseconds: 100_000_000)
            if let again = try? await content() { c = again }
        }
        info(["display": Int(id)])
    }

    var target = Target()
    let filter: SCContentFilter
    var audioFilter: SCContentFilter?
    if let name = appName {
        let n = name.lowercased()
        let wins = c.windows.filter { mirrorable($0) && ($0.owningApplication?.applicationName.lowercased() == n || $0.owningApplication?.bundleIdentifier.lowercased() == n) }
        let best = wins.filter(\.isOnScreen).max { $0.frame.width * $0.frame.height < $1.frame.width * $1.frame.height }
            ?? wins.max { $0.frame.width * $0.frame.height < $1.frame.width * $1.frame.height }
        guard let w = best else { fail("\(name) has no open window to mirror. Open it first.") }
        windowID = w.windowID
    }
    if let id = windowID {
        guard let w = c.windows.first(where: { $0.windowID == id }) else { fail("That window is closed.") }
        target = Target(windowID: id, pid: w.owningApplication?.processID)
        filter = SCContentFilter(desktopIndependentWindow: w)
        if audio, let pid = target.pid {
            let apps = c.applications.filter { $0.processID == pid || parentPID($0.processID) == pid }
            let d = c.displays.first { $0.frame.intersects(w.frame) } ?? c.displays.first
            if let d, !apps.isEmpty { audioFilter = SCContentFilter(display: d, including: apps, exceptingWindows: []) }
        }
    } else {
        let id = displayID ?? CGMainDisplayID()
        guard let d = c.displays.first(where: { $0.displayID == id }) else { fail("That display is not connected.") }
        target = Target(displayID: id)
        filter = SCContentFilter(display: d, excludingApplications: [], exceptingWindows: [])
    }

    let capture: Capture
    do {
        capture = try Capture(target: target, filter: filter, audioFilter: audioFilter, audio: audio, fps: fps, bitrate: bitrate, maxW: maxW, maxH: maxH)
        try await capture.start()
    } catch {
        fail(error.localizedDescription)
    }

    let input = Input(target: target)
    if let id = target.displayID { activePointer = Pointer(display: id); activePointer?.start() }
    let inputQ = DispatchQueue(label: "input")
    Thread.detachNewThread {
        let dec = JSONDecoder()
        while let line = readLine() {
            guard let e = try? dec.decode(InputEvent.self, from: Data(line.utf8)) else { continue }
            if e.t == "key" {
                capture.requestKeyFrame()
            } else if e.t == "scale" {
                capture.setScale(e.f ?? 1)
            } else if e.t == "loss" {
                capture.adapt(loss: e.f ?? 0)
            } else if e.t == "stop" {
                break
            } else {
                inputQ.async { input.handle(e) }
            }
        }
        capture.stream.stopCapture { _ in exit(0) }
        DispatchQueue.main.asyncAfter(deadline: .now() + 1) { exit(0) }
    }
}

// MARK: - Main

// ScreenCaptureKit and CGEvent need a window-server connection, which a plain command-line
// tool doesn't have until NSApplication sets one up. No Dock icon, no menu bar.
NSApplication.shared.setActivationPolicy(.prohibited)

let args = CommandLine.arguments
switch args.count > 1 ? args[1] : "" {
case "list":
    Task { await listMode() }
case "stream":
    Task { await streamMode(args) }
default:
    FileHandle.standardError.write("usage: tabletdeck-mirror list | stream (--window ID | --app NAME | --display ID | --virtual WxH) [--audio] [--max WxH] [--scale 0.4-1] [--fps N] [--bitrate BPS]\n".data(using: .utf8)!)
    exit(2)
}
dispatchMain()
