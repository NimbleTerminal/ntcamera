---
title: "iOS and iPadOS"
weight: 85
---

# iOS and iPadOS

An arm64 iPhone or iPad app can use the native Go session API to receive RGBA frames. AVFoundation runs inside the foreground app. Pass an empty `ntcamera.WorkerConfig{}` to discovery and capture.

## Build the Go component

From a checkout containing the iOS backend, use a Mac with Xcode and the iPhoneOS SDK. The build wrapper targets iOS 16 or later, compiles the Swift capture bridge, and supplies the cgo compiler and linker settings. These commands link the package tests for a device and an Apple Silicon simulator:

```sh
scripts/ios-go.sh test -c -tags ntcamera_avfoundation -o /tmp/camera-device.test .
IOS_SDK=iphonesimulator scripts/ios-go.sh test -c -tags ntcamera_avfoundation -o /tmp/camera-simulator.test .
```

For a UIKit or SwiftUI host that embeds a Go `main` package as a C archive, keep the Swift bridge alongside the Go archive. Run the wrapper from your app module, substituting the path to your exported Go package:

```sh
mkdir -p build/iphoneos
IOS_BRIDGE_OUT=build/iphoneos/libNTCameraCapture.a /path/to/ntcamera/scripts/ios-go.sh build \
    -buildmode=c-archive -tags ntcamera_avfoundation -o build/iphoneos/libapp.a ./cmd/app
```

Add **both** archives to the Xcode target’s link phase. Import the generated `libapp.h` for your Go entry points. Link AVFoundation, CoreMedia, CoreVideo and Foundation, and include `libresolv` for the Go networking dependency. Build with the Swift runtime available at final link. For the simulator, use `IOS_SDK=iphonesimulator` and a separate output directory for both archives and the header.

For live capture, the containing app supplies a foreground UIKit or SwiftUI lifecycle and a camera usage description in its Info.plist. Use a description that explains the feature, for example:

```xml
<key>NSCameraUsageDescription</key>
<string>Show a live preview of the camera you select.</string>
```

## Open and control the camera

1. Call `ListDevices()` to show a picker, or use the device ID `"default"`. Discovery leaves the camera off.
2. Call `ListModes(ctx, cfg, id)` and pass the returned ranges to `ChooseMode(id, ranges, image.Pt(640, 480))`. Check the error and the selection boolean. AVFoundation reports discrete BGRA acquisition sizes.
3. After the user asks for capture, call `StartSession(cfg, mode, image.Point{}, onStatus, onFrame)`. The empty point delivers capture-size RGBA frames. For a preview, pass the view’s pixel bounds to reduce frame copies and memory use. Hand frames to the UI through a latest-frame slot or bounded channel. Send session commands outside callbacks and release shared UI locks before sending.
4. While the app awaits permission, the session can report `Loading`. Handle `Failed` in the status callback. Test `errors.Is(ntcamera.StatusError(status), ntcamera.ErrPermissionDenied)` to identify a refusal.
5. Pause when the app enters the background. Call `Play` when the user resumes capture and `Close` when the session ends. An interrupted session can temporarily stop delivering frames. If the session reports `Failed`, reopen the selected mode with `Reconfigure`. After a pause, call `Play` to resume. See [Session controls](../sessions/).

Native frames use capture coordinates. The backend applies no display rotation or selfie mirroring and exposes only the camera ID and name. Apply any portrait rotation or front-camera mirror in the preview. On iPadOS 17 and later discovery also requests external cameras.

## Hardware verification

Foreground discovery, successive RGBA frames at the selected size, pause, resume with a fresh frame, and close passed in a development-signed app on an iPhone 17 Pro Max running iOS 27.2.1 and an iPad Pro 13-inch (M5). The package includes `TestIOSDiscovery` and the opt-in `TestIOSLiveCapture`. The live test requires a signed foreground test host with camera access and `NTCAMERA_TEST_CAMERA=1`. Device installation also requires Developer Mode and a development provisioning profile covering the device.

Permission denial, app background and foreground transitions, and distribution signing still need hardware validation.
