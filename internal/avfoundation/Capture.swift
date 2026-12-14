import AVFoundation
import Foundation
#if os(iOS)
import UIKit
#endif

// The numbers ntcam_take_frame reports about a buffer, by their place in
// its layout array. avframe.go names the same places in the same order.
private enum LayoutSlot: Int, CaseIterable {
    case taken, format, width, height, stride, size, rotation, lock, interface, horizonAngle, interfaceAngle
}

// The rotation reported for a connection whose angle is not a finite
// number. avframe.go's avRotationNotFinite is the same.
private let rotationNotFinite = Int(Int32.min)

// The angle reported where none was read. avframe.go's avAngleNone is the
// same.
private let angleNone = Int(Int32.min) + 1

// An angle in whole degrees, held within a billion so that it converts, or
// rotationNotFinite.
private func degrees(_ angle: CGFloat) -> Int {
    angle.isFinite ? Int(min(max(angle, -1e9), 1e9).rounded()) : rotationNotFinite
}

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
#if os(iOS)
    // What upright frames need from the main queue for this camera.
    let orientation = CameraOrientation()
#endif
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
        // Ask for a fresh interface orientation, and the rotation
        // coordinator's angles for this camera, while the session starts,
        // so the first upright frame need not wait long for them.
        orientation.prime(camera)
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
#if os(iOS)
        orientation.stop()
#endif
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
            rotation = degrees(connection.videoRotationAngle)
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
// connection turned it, the CVReturn of its read lock, and for an upright
// frame what the main queue last read for it (CameraOrientation), else 0
// and angleNone. The buffer comes back retained and locked, with base set
// to its base address, only when the lock succeeded. The retained buffer
// and read lock live only through one Go sampling operation, until
// ntcam_return. Each change to its arguments gives it a new name (it was
// ntcam_take, then ntcam_take_buffer), so that Go code and a bridge built
// from different revisions fail to link rather than disagree at run time.
@_cdecl("ntcam_take_frame")
public func take(_ ptr: UnsafeMutableRawPointer, _ upright: Int32, _ base: UnsafeMutablePointer<UnsafeRawPointer?>,
                 _ layout: UnsafeMutablePointer<Int>) -> UnsafeMutableRawPointer? {
    autoreleasepool {
        base.pointee = nil
        func set(_ slot: LayoutSlot, _ value: Int) { layout[slot.rawValue] = value }
        for slot in LayoutSlot.allCases { set(slot, 0) }
        set(.horizonAngle, angleNone)
        set(.interfaceAngle, angleNone)
        let device = camera(ptr)
        guard let taken = device.take() else { return nil }
        let (image, rotation) = taken
#if os(iOS)
        if upright != 0 {
            let read = device.orientation.current()
            set(.interface, read.interface)
            set(.horizonAngle, read.horizon)
            set(.interfaceAngle, read.relative)
        }
#endif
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
// What upright frames need from the main queue: the app's interface
// orientation, a UIInterfaceOrientation raw value (-1 until the main queue
// first answers after a prime, 0 when it finds no window scene), and from
// AVFoundation's rotation coordinator for the camera its angle relative to
// that interface orientation, on iOS 27 and later with a bridge built
// with the iOS 27 SDK, which Go turns the frame by, and its horizon-level capture angle, on iOS 17 and later, which
// follows gravity and is only reported. UIKit and the coordinator are
// touched only on the main queue, where the coordinator delivers its
// updates, and the coordinator is let go there too. A reader on another
// thread gets the last values read and queues a fresh read, so capture
// never waits for the main thread and cannot deadlock with it. Each prime
// and stop starts a new generation, and a read begun in an earlier one is
// discarded, so no value from before a restart outlives it. Outside an app
// bundle, as for a bare test binary, there is no interface to wait for: the
// interface is 0 and no angle is read.
private final class CameraOrientation {
    private let inApp = Bundle.main.bundleURL.pathExtension == "app"
    // lock guards everything but coordinator.
    private let lock = NSLock()
    private var interface = -1
    private var horizon = angleNone
    private var relative = angleNone
    private var pending = false
    private var generation = 0
    private weak var device: AVCaptureDevice?
    // An AVCaptureDevice.RotationCoordinator, touched only on the main queue.
    private var coordinator: AnyObject?

    deinit {
        // The last reference may go on any thread, as from ntcam_destroy;
        // the coordinator belongs to the main queue, so it is let go there.
        if let made = coordinator {
            DispatchQueue.main.async { withExtendedLifetime(made) {} }
        }
    }

    // Forgets the last values, which may be stale, and asks again for this
    // camera. Go drops upright frames from a front or back camera until the
    // answer comes.
    func prime(_ camera: AVCaptureDevice) {
        guard inApp else { return }
        lock.lock()
        generation &+= 1
        device = camera
        interface = -1
        horizon = angleNone
        relative = angleNone
        pending = true
        lock.unlock()
        DispatchQueue.main.async { self.refresh() }
    }

    // Lets the camera go when it stops: a read already begun is discarded,
    // and the coordinator is let go on the main queue.
    func stop() {
        guard inApp else { return }
        lock.lock()
        generation &+= 1
        device = nil
        lock.unlock()
        DispatchQueue.main.async { self.coordinator = nil }
    }

    func current() -> (interface: Int, horizon: Int, relative: Int) {
        guard inApp else { return (0, angleNone, angleNone) }
        lock.lock()
        let values = (interface, horizon, relative)
        let first = !pending
        pending = true
        lock.unlock()
        if first {
            DispatchQueue.main.async { self.refresh() }
        }
        return values
    }

    private func refresh() {
        lock.lock()
        let camera = device
        let asked = generation
        lock.unlock()
        let interface = Self.read()
        var horizon = angleNone, relative = angleNone
        if #available(iOS 17.0, *), let camera {
            let rotation: AVCaptureDevice.RotationCoordinator
            if let made = coordinator as? AVCaptureDevice.RotationCoordinator, made.device === camera {
                rotation = made
            } else {
                rotation = AVCaptureDevice.RotationCoordinator(device: camera, previewLayer: nil)
                coordinator = rotation
            }
            horizon = degrees(rotation.videoRotationAngleForHorizonLevelCapture)
            // The angle for the interface is in the iOS 27 SDK, which
            // comes with Swift 6.4 (Xcode 27). Built with an older SDK
            // the bridge never reads it, and Go turns by the table.
#if compiler(>=6.4)
            if #available(iOS 27.0, *) {
                // AVCaptureVideoOrientation and UIInterfaceOrientation
                // number the four orientations alike. An unknown interface
                // counts as portrait, as in Go's turn table.
                let toward = AVCaptureVideoOrientation(rawValue: interface) ?? .portrait
                relative = degrees(rotation.videoRotationAngleRelative(toDeviceOrientation: toward))
            }
#endif
        }
        lock.lock()
        if generation == asked {
            self.interface = interface
            self.horizon = horizon
            self.relative = relative
        }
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

// A reader with no camera, for ntcam_interface_orientation: the same code
// that reads the interface orientation for each camera's upright frames.
private let interfaceReader = CameraOrientation()
#endif

// The app's interface orientation as the capture code's reader last read
// it on the main queue (CameraOrientation): -1 until the main queue first
// answers, 0 without a window scene or outside an app, and always 0 on
// macOS. The device checks read it.
@_cdecl("ntcam_interface_orientation")
public func interfaceOrientation() -> Int32 {
#if os(iOS)
    Int32(interfaceReader.current().interface)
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
