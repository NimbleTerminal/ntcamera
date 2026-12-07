import AVFoundation
import Foundation
#if os(iOS)
import UIKit
#endif

// The numbers ntcam_take_buffer reports about a buffer, by their place in
// its layout array. avframe.go names the same places in the same order.
private enum LayoutSlot: Int, CaseIterable {
    case taken, format, width, height, stride, size, rotation, lock
}

// The rotation reported for a connection whose angle is not a finite
// number. avframe.go's avRotationNotFinite is the same.
private let rotationNotFinite = Int(Int32.min)

// Go serializes session operations. Only the sample delegate runs concurrently.
private final class Camera: NSObject, AVCaptureVideoDataOutputSampleBufferDelegate {
    let selector: String
    var selectedID: String?
    var position: Int32 = 0
    private var requestedPermission = false
    var session: AVCaptureSession?
    private let samples = DispatchQueue(label: "dev.nimbleterminal.camera.samples")
    private let lock = NSLock()
    private var latest: CVPixelBuffer?
    // The degrees the video connection turned latest, clockwise.
    private var latestRotation = 0
    // The running session's last interruption reason, an
    // AVCaptureSession.InterruptionReason raw value, or 0 once it ended, and
    // the session whose notices count. AVFoundation posts the notifications
    // on its own threads; lock guards both.
    private var interruptionReason = 0
    private weak var observed: AVCaptureSession?
    private var observers: [NSObjectProtocol] = []

    init(_ selector: String) { self.selector = selector }

    func start(width: Int, height: Int) -> Int32 {
        // Finding the camera needs no permission. Without one, as in the
        // Simulator, report it at once instead of prompting for nothing.
        let camera: AVCaptureDevice?
        if let id = selectedID {
            camera = AVCaptureDevice(uniqueID: id)
        } else if selector == "default" {
            camera = AVCaptureDevice.default(for: .video)
        } else {
            camera = AVCaptureDevice(uniqueID: selector)
        }
        guard let camera, camera.hasMediaType(.video) else { return 3 }
        if AVCaptureDevice.authorizationStatus(for: .video) == .notDetermined {
            if !requestedPermission {
                requestedPermission = true
                AVCaptureDevice.requestAccess(for: .video) { _ in }
            }
            return 1
        }
        requestedPermission = false
        switch AVCaptureDevice.authorizationStatus(for: .video) {
        case .authorized: break
        case .restricted: return 6
        default: return 2
        }
        selectedID = camera.uniqueID
        position = positionCode(camera)
        let sized = camera.formats.filter {
            let size = CMVideoFormatDescriptionGetDimensions($0.formatDescription)
            return size.width == width && size.height == height
        }
#if os(iOS)
        // Of the formats with that size, take an 8-bit 4:2:0 one, which
        // every iOS camera offers at each of its video sizes and the output
        // converts to BGRA, before any other, such as a RAW one, whose
        // buffers might never come in BGRA.
        let ordinary: [OSType] = [kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange, kCVPixelFormatType_420YpCbCr8BiPlanarFullRange]
        let preferred = sized.first { ordinary.contains(CMFormatDescriptionGetMediaSubType($0.formatDescription)) }
        guard let format = preferred ?? sized.first else { return 4 }
#else
        guard let format = sized.first else { return 4 }
#endif
        let session = AVCaptureSession()
        let output = AVCaptureVideoDataOutput()
        guard let input = try? AVCaptureDeviceInput(device: camera) else { return 5 }
        session.beginConfiguration()
        guard session.canAddInput(input) else { session.commitConfiguration(); return 5 }
        session.addInput(input)
        guard session.canAddOutput(output) else { session.commitConfiguration(); return 5 }
        session.addOutput(output)
        guard output.availableVideoPixelFormatTypes.contains(kCVPixelFormatType_32BGRA) else {
            session.commitConfiguration()
            return 5
        }
#if os(iOS)
        output.videoSettings = [kCVPixelBufferPixelFormatTypeKey as String: kCVPixelFormatType_32BGRA]
        output.automaticallyConfiguresOutputBufferDimensions = false
        output.deliversPreviewSizedOutputBuffers = false
#else
        // macOS negotiates the video output separately from the device's active format.
        output.videoSettings = [
            kCVPixelBufferPixelFormatTypeKey as String: kCVPixelFormatType_32BGRA,
            kCVPixelBufferWidthKey as String: width,
            kCVPixelBufferHeightKey as String: height
        ]
#endif
        output.alwaysDiscardsLateVideoFrames = true
        // Go's turn table and Mirror expect the sensor's own buffer, neither
        // mirrored nor rotated. Pin both instead of relying on defaults.
        if let connection = output.connection(with: .video) {
            if connection.isVideoMirroringSupported {
                connection.automaticallyAdjustsVideoMirroring = false
                connection.isVideoMirrored = false
            }
#if os(iOS)
            if #available(iOS 17.0, *), connection.isVideoRotationAngleSupported(0) {
                connection.videoRotationAngle = 0
            }
#endif
        }
        do {
            try camera.lockForConfiguration()
            camera.activeFormat = format
            camera.unlockForConfiguration()
        } catch {
            session.commitConfiguration()
            return 5
        }
        output.setSampleBufferDelegate(self, queue: samples)
        session.commitConfiguration()
#if os(iOS)
        // Ask for a fresh interface orientation while the session starts,
        // so the first upright frame need not wait long for it.
        InterfaceOrientation.shared.prime()
        observeInterruptions(session)
#endif
        session.startRunning()
        guard session.isRunning else {
            // Leave nothing behind that could still deliver or run.
            output.setSampleBufferDelegate(nil, queue: nil)
            session.stopRunning()
            samples.sync {}
            stopObserving()
            return 5
        }
        self.session = session
        return 0
    }

    func stop() {
        if let session {
            for case let output as AVCaptureVideoDataOutput in session.outputs {
                output.setSampleBufferDelegate(nil, queue: nil)
            }
            session.stopRunning()
            samples.sync {}
            self.session = nil
        }
        stopObserving()
        lock.lock()
        latest = nil
        lock.unlock()
    }

#if os(iOS)
    // Keeps the reason of the session's interruptions, which come only
    // with the notification, until the interruption ends. It starts from no
    // interruption, whatever an earlier session's notices left.
    private func observeInterruptions(_ session: AVCaptureSession) {
        lock.lock()
        observed = session
        interruptionReason = 0
        lock.unlock()
        let center = NotificationCenter.default
        observers = [
            center.addObserver(forName: AVCaptureSession.wasInterruptedNotification, object: session, queue: nil) { [weak self] note in
                let reason = (note.userInfo?[AVCaptureSessionInterruptionReasonKey] as? NSNumber)?.intValue ?? 0
                self?.setInterruption(reason == 0 ? -1 : reason, from: note.object)
            },
            center.addObserver(forName: AVCaptureSession.interruptionEndedNotification, object: session, queue: nil) { [weak self] note in
                self?.setInterruption(0, from: note.object)
            },
        ]
    }
#endif

    private func stopObserving() {
        for observer in observers {
            NotificationCenter.default.removeObserver(observer)
        }
        observers = []
        lock.lock()
        observed = nil
        interruptionReason = 0
        lock.unlock()
    }

    // Keeps a notice's reason only when it is about the session observed
    // now. A notice still being delivered while its observers were removed,
    // or one about another session, changes nothing.
    private func setInterruption(_ reason: Int, from object: Any?) {
        lock.lock()
        defer { lock.unlock() }
        guard let observed, (object as AnyObject?) === observed else { return }
        interruptionReason = reason
    }

    // Whether the running session is interrupted now, as an
    // AVCaptureSession.InterruptionReason raw value: 0 when it is not, and
    // -1 when it is but the notification with the reason has not arrived.
    func interruption() -> Int32 {
#if os(iOS)
        guard let session, session.isInterrupted else { return 0 }
        lock.lock()
        defer { lock.unlock() }
        return interruptionReason == 0 ? -1 : Int32(interruptionReason)
#else
        return 0
#endif
    }

    func captureOutput(_ output: AVCaptureOutput, didOutput sample: CMSampleBuffer,
                       from connection: AVCaptureConnection) {
        guard CMSampleBufferDataIsReady(sample), let image = CMSampleBufferGetImageBuffer(sample) else { return }
        // On iOS 17 and later start pins the rotation to zero, and Go
        // turns back whatever the connection did all the same. Before iOS
        // 17 the rotation is neither set nor read, and counts as zero. An
        // angle that is not a finite number is reported as such.
        var rotation = 0
#if os(iOS)
        if #available(iOS 17.0, *) {
            let angle = connection.videoRotationAngle
            rotation = angle.isFinite ? Int(min(max(angle, -1e9), 1e9).rounded()) : rotationNotFinite
        }
#endif
        lock.lock()
        latest = image
        latestRotation = rotation
        lock.unlock()
    }

    func take() -> (CVPixelBuffer, Int)? {
        lock.lock()
        defer { lock.unlock() }
        guard let image = latest else { return nil }
        latest = nil
        return (image, latestRotation)
    }
}

@_cdecl("ntcam_create")
public func create(_ id: UnsafePointer<CChar>) -> UnsafeMutableRawPointer {
    autoreleasepool { Unmanaged.passRetained(Camera(String(cString: id))).toOpaque() }
}

private func camera(_ pointer: UnsafeMutableRawPointer) -> Camera {
    Unmanaged<Camera>.fromOpaque(pointer).takeUnretainedValue()
}

@_cdecl("ntcam_start")
public func start(_ ptr: UnsafeMutableRawPointer, _ width: Int32, _ height: Int32) -> Int32 {
    autoreleasepool { camera(ptr).start(width: Int(width), height: Int(height)) }
}

@_cdecl("ntcam_stop")
public func stop(_ ptr: UnsafeMutableRawPointer) {
    autoreleasepool { camera(ptr).stop() }
}

@_cdecl("ntcam_destroy")
public func destroy(_ ptr: UnsafeMutableRawPointer) {
    autoreleasepool { Unmanaged<Camera>.fromOpaque(ptr).release() }
}

// Hands over the latest buffer, as it came, for Go to check and read: its
// size need not be the one asked for. layout receives one number for each
// LayoutSlot: 1 if there was a buffer (else 0 and nothing more), its pixel
// format, width, height, bytes per row and data size, the degrees the
// connection turned it, and the CVReturn of its read lock. The buffer comes back retained and
// locked, with base set to its base address, only when the lock succeeded.
// The retained buffer and read lock live only through one Go sampling
// operation, until ntcam_return. It replaces ntcam_take, which took the
// size asked for, under a new name so that Go code and a bridge built from
// different revisions fail to link rather than disagree at run time.
@_cdecl("ntcam_take_buffer")
public func take(_ ptr: UnsafeMutableRawPointer, _ base: UnsafeMutablePointer<UnsafeRawPointer?>,
                 _ layout: UnsafeMutablePointer<Int>) -> UnsafeMutableRawPointer? {
    autoreleasepool {
        base.pointee = nil
        func set(_ slot: LayoutSlot, _ value: Int) { layout[slot.rawValue] = value }
        for slot in LayoutSlot.allCases { set(slot, 0) }
        guard let taken = camera(ptr).take() else { return nil }
        let (image, rotation) = taken
        set(.taken, 1)
        set(.format, Int(CVPixelBufferGetPixelFormatType(image)))
        set(.width, CVPixelBufferGetWidth(image))
        set(.height, CVPixelBufferGetHeight(image))
        set(.stride, CVPixelBufferGetBytesPerRow(image))
        set(.size, CVPixelBufferGetDataSize(image))
        set(.rotation, rotation)
        let locked = CVPixelBufferLockBaseAddress(image, .readOnly)
        set(.lock, Int(locked))
        guard locked == kCVReturnSuccess else { return nil }
        base.pointee = UnsafeRawPointer(CVPixelBufferGetBaseAddress(image))
        return Unmanaged.passRetained(image).toOpaque()
    }
}

@_cdecl("ntcam_running")
public func running(_ ptr: UnsafeMutableRawPointer) -> Int32 {
    autoreleasepool {
        guard let session = camera(ptr).session else { return 0 }
#if os(iOS)
        // A temporary interruption can suspend frames until the app resumes.
        if !session.isRunning { return session.isInterrupted ? 1 : 0 }
        return 1
#else
        return session.isRunning ? 1 : 0
#endif
    }
}

// The running session's interruption: 0 for none, an
// AVCaptureSession.InterruptionReason raw value, or -1 when the reason has
// not arrived. Always 0 on macOS.
@_cdecl("ntcam_interruption")
public func interruption(_ ptr: UnsafeMutableRawPointer) -> Int32 {
    autoreleasepool { camera(ptr).interruption() }
}

@_cdecl("ntcam_return")
public func returnBuffer(_ ptr: UnsafeMutableRawPointer) {
    autoreleasepool {
        let image = Unmanaged<CVPixelBuffer>.fromOpaque(ptr).takeRetainedValue()
        CVPixelBufferUnlockBaseAddress(image, .readOnly)
    }
}

// The raw AVAuthorizationStatus for video. Reading it never prompts.
@_cdecl("ntcam_authorization")
public func authorization() -> Int32 {
    Int32(AVCaptureDevice.authorizationStatus(for: .video).rawValue)
}

// Shows the system prompt when the user has not been asked and returns at
// once. Go polls ntcam_authorization for the answer. Nothing here starts
// capture, so a late answer turns no camera on.
@_cdecl("ntcam_request_access")
public func requestAccess() {
    AVCaptureDevice.requestAccess(for: .video) { _ in }
}

// Where a camera points, numbered as Go's Position constants: 0 unknown,
// 1 front, 2 back, 3 external. A camera that is not part of the device counts
// as external whatever position it reports.
private func positionCode(_ camera: AVCaptureDevice) -> Int32 {
#if os(iOS)
    if #available(iOS 17.0, *), camera.deviceType == .external { return 3 }
#else
    if #available(macOS 14.0, *) {
        if camera.deviceType == .external || camera.deviceType == .continuityCamera { return 3 }
    } else if camera.deviceType == .externalUnknown {
        return 3
    }
#endif
    switch camera.position {
    case .front: return 1
    case .back: return 2
    default: return 0
    }
}

private let positionNames = ["", "front", "back", "external"]

// The started camera's position code, or 0 before a start.
@_cdecl("ntcam_position")
public func cameraPosition(_ ptr: UnsafeMutableRawPointer) -> Int32 {
    camera(ptr).position
}

#if os(iOS)
// The app's interface orientation as a UIInterfaceOrientation raw value:
// -1 while the main queue has not answered since the last prime, and 0 when
// it found no window scene. UIKit is read only on the main queue. A reader
// on another thread gets the last value read and queues a fresh read, so
// capture never waits for the main thread and cannot deadlock with it.
// Outside an app bundle, as for a bare test binary, there is no interface
// to wait for and the value is 0.
private final class InterfaceOrientation {
    static let shared = InterfaceOrientation()
    private let inApp = Bundle.main.bundleURL.pathExtension == "app"
    private let lock = NSLock()
    private var value = -1
    private var pending = false

    // Forgets the last answer, which may be stale, and asks again. Go drops
    // upright frames until the answer comes.
    func prime() {
        guard inApp else { return }
        lock.lock()
        value = -1
        lock.unlock()
        schedule()
    }

    func current() -> Int {
        guard inApp else { return 0 }
        lock.lock()
        let value = self.value
        lock.unlock()
        schedule()
        return value
    }

    private func schedule() {
        lock.lock()
        let first = !pending
        pending = true
        lock.unlock()
        if first {
            DispatchQueue.main.async { self.refresh() }
        }
    }

    private func refresh() {
        let value = Self.read()
        lock.lock()
        self.value = value
        pending = false
        lock.unlock()
    }

    // The foreground scene's orientation. A process that is not an app,
    // such as a bare test binary, has no shared application.
    private static func read() -> Int {
        guard let app = UIApplication.value(forKey: "sharedApplication") as? UIApplication else { return 0 }
        let scenes = app.connectedScenes.compactMap { $0 as? UIWindowScene }
        let scene = scenes.first { $0.activationState == .foregroundActive }
            ?? scenes.first { $0.activationState == .foregroundInactive }
            ?? scenes.first
        return scene?.effectiveGeometry.interfaceOrientation.rawValue ?? 0
    }
}
#endif

@_cdecl("ntcam_interface_orientation")
public func interfaceOrientation() -> Int32 {
#if os(iOS)
    Int32(InterfaceOrientation.shared.current())
#else
    0
#endif
}

// A nil selector lists devices. A supplied selector lists its unique sizes.
// Both queries run in the worker and leave the capture session unopened.
@_cdecl("ntcam_discover")
public func discover(_ selector: UnsafePointer<CChar>?) -> UnsafeMutablePointer<CChar>? {
    autoreleasepool {
        let reply: [String: Any]
        if let selector {
            let id = String(cString: selector)
            let device = id == "default" ? AVCaptureDevice.default(for: .video) : AVCaptureDevice(uniqueID: id)
            if let device, device.hasMediaType(.video) {
                var seen = Set<UInt64>()
                let sizes = device.formats.compactMap { format -> [String: Int32]? in
                    let size = CMVideoFormatDescriptionGetDimensions(format.formatDescription)
                    guard size.width > 0, size.height > 0 else { return nil }
                    let key = UInt64(size.width) << 32 | UInt64(size.height)
                    guard seen.insert(key).inserted else { return nil }
                    return ["X": size.width, "Y": size.height]
                }
                reply = ["Sizes": sizes]
            } else {
                reply = ["Error": "The selected camera is unavailable. Reconnect it and rescan."]
            }
        } else {
            var types: [AVCaptureDevice.DeviceType] = [.builtInWideAngleCamera]
#if os(iOS)
            types += [.builtInUltraWideCamera, .builtInTelephotoCamera, .builtInTrueDepthCamera]
            if #available(iOS 17.0, *) { types.append(.external) }
#else
            if #available(macOS 14.0, *) {
                types += [.external, .continuityCamera]
            } else {
                types.append(.externalUnknown)
            }
#endif
            // List each position's basic wide-angle camera before its other
            // built-in cameras, whatever order the session returns them in.
            let rank = { (camera: AVCaptureDevice) in types.firstIndex(of: camera.deviceType) ?? types.count }
            let cameras = AVCaptureDevice.DiscoverySession(deviceTypes: types, mediaType: .video, position: .unspecified)
                .devices.enumerated()
                .sorted { (rank($0.element), $0.offset) < (rank($1.element), $1.offset) }
                .map(\.element)
            reply = ["Devices": cameras.map { ["ID": $0.uniqueID, "Name": $0.localizedName, "Position": positionNames[Int(positionCode($0))]] }]
        }
        guard let json = try? JSONSerialization.data(withJSONObject: reply),
              let string = String(data: json, encoding: .utf8) else { return nil }
        return strdup(string)
    }
}
