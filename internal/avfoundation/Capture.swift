import AVFoundation
import Foundation

// Go serializes session operations. Only the sample delegate runs concurrently.
private final class Camera: NSObject, AVCaptureVideoDataOutputSampleBufferDelegate {
    let selector: String
    var selectedID: String?
    private var requestedPermission = false
    var session: AVCaptureSession?
    private let samples = DispatchQueue(label: "dev.nimbleterminal.camera.samples")
    private let lock = NSLock()
    private var latest: CVPixelBuffer?

    init(_ selector: String) { self.selector = selector }

    func start(width: Int, height: Int) -> Int32 {
        if AVCaptureDevice.authorizationStatus(for: .video) == .notDetermined {
            if !requestedPermission {
                requestedPermission = true
                AVCaptureDevice.requestAccess(for: .video) { _ in }
            }
            return 1
        }
        requestedPermission = false
        guard AVCaptureDevice.authorizationStatus(for: .video) == .authorized else { return 2 }
        let camera: AVCaptureDevice?
        if let id = selectedID {
            camera = AVCaptureDevice(uniqueID: id)
        } else if selector == "default" {
            camera = AVCaptureDevice.default(for: .video)
        } else {
            camera = AVCaptureDevice(uniqueID: selector)
        }
        guard let camera, camera.hasMediaType(.video) else { return 3 }
        selectedID = camera.uniqueID
        guard let format = camera.formats.first(where: {
            let size = CMVideoFormatDescriptionGetDimensions($0.formatDescription)
            return size.width == width && size.height == height
        }) else { return 4 }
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
        // macOS negotiates the video output separately from the device's active format.
        output.videoSettings = [
            kCVPixelBufferPixelFormatTypeKey as String: kCVPixelFormatType_32BGRA,
            kCVPixelBufferWidthKey as String: width,
            kCVPixelBufferHeightKey as String: height
        ]
        output.alwaysDiscardsLateVideoFrames = true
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
        session.startRunning()
        guard session.isRunning else { return 5 }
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
        lock.lock()
        latest = nil
        lock.unlock()
    }

    func captureOutput(_ output: AVCaptureOutput, didOutput sample: CMSampleBuffer,
                       from connection: AVCaptureConnection) {
        guard CMSampleBufferDataIsReady(sample), let image = CMSampleBufferGetImageBuffer(sample) else { return }
        lock.lock()
        latest = image
        lock.unlock()
    }

    func take() -> CVPixelBuffer? {
        lock.lock()
        defer { lock.unlock() }
        let image = latest
        latest = nil
        return image
    }
}

@_cdecl("ntcam_create")
public func create(_ id: UnsafePointer<CChar>) -> UnsafeMutableRawPointer {
    Unmanaged.passRetained(Camera(String(cString: id))).toOpaque()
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
    Unmanaged<Camera>.fromOpaque(ptr).release()
}

// The retained buffer and read lock live only through one Go sampling operation.
@_cdecl("ntcam_take")
public func take(_ ptr: UnsafeMutableRawPointer, _ width: Int32, _ height: Int32,
                 _ base: UnsafeMutablePointer<UnsafeRawPointer?>, _ stride: UnsafeMutablePointer<Int>) -> UnsafeMutableRawPointer? {
    let device = camera(ptr)
    guard let image = device.take() else { return nil }
    guard CVPixelBufferGetPixelFormatType(image) == kCVPixelFormatType_32BGRA,
          CVPixelBufferGetWidth(image) == Int(width), CVPixelBufferGetHeight(image) == Int(height),
          CVPixelBufferLockBaseAddress(image, .readOnly) == kCVReturnSuccess else {
        stride.pointee = -1
        return nil
    }
    let row = CVPixelBufferGetBytesPerRow(image)
    guard let data = CVPixelBufferGetBaseAddress(image), row >= Int(width) * 4,
          row <= CVPixelBufferGetDataSize(image) / Int(height) else {
        CVPixelBufferUnlockBaseAddress(image, .readOnly)
        stride.pointee = -1
        return nil
    }
    base.pointee = UnsafeRawPointer(data)
    stride.pointee = row
    return Unmanaged.passRetained(image).toOpaque()
}

@_cdecl("ntcam_running")
public func running(_ ptr: UnsafeMutableRawPointer) -> Int32 {
    camera(ptr).session?.isRunning == true ? 1 : 0
}

@_cdecl("ntcam_return")
public func returnBuffer(_ ptr: UnsafeMutableRawPointer) {
    let image = Unmanaged<CVPixelBuffer>.fromOpaque(ptr).takeRetainedValue()
    CVPixelBufferUnlockBaseAddress(image, .readOnly)
}
