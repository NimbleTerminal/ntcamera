---
title: "iOS and iPadOS"
weight: 85
---

# iOS and iPadOS

An arm64 iPhone or iPad app can use the native Go session API to receive RGBA frames. AVFoundation runs inside the foreground app. Pass an empty `ntcamera.WorkerConfig{}` to discovery and capture.

## Build the Go component

Use a Mac with Xcode and the iPhoneOS SDK. From an app module that requires a version of ntcamera containing the iOS backend, locate the wrapper in the selected module and run it with `sh`. The build wrapper targets iOS 16 or later, compiles the Swift capture bridge, and supplies the cgo compiler and linker settings. These commands link the package tests for a device and an Apple Silicon simulator:

```sh
go mod download nimbleterminal.dev/ntcamera
ntcamera_dir=$(go list -m -f '{{.Dir}}' nimbleterminal.dev/ntcamera)
sh "$ntcamera_dir/scripts/ios-go.sh" test -c -tags ntcamera_avfoundation -o /tmp/camera-device.test nimbleterminal.dev/ntcamera
IOS_SDK=iphonesimulator sh "$ntcamera_dir/scripts/ios-go.sh" test -c -tags ntcamera_avfoundation -o /tmp/camera-simulator.test nimbleterminal.dev/ntcamera
```

For a UIKit or SwiftUI host that embeds a Go `main` package as a C archive, keep the Swift bridge alongside the Go archive. Run the wrapper from your app module, substituting the path to your exported Go package:

```sh
mkdir -p build/iphoneos
IOS_BRIDGE_OUT=build/iphoneos/libNTCameraCapture.a sh "$ntcamera_dir/scripts/ios-go.sh" build \
    -buildmode=c-archive -tags ntcamera_avfoundation -o build/iphoneos/libapp.a ./cmd/app
```

Add **both** archives to the Xcode target’s link phase. Import the generated `libapp.h` for your Go entry points. Link AVFoundation, CoreMedia, CoreVideo and Foundation. If the app or another dependency uses Go’s native DNS resolver, also link `libresolv`. Build with the Swift runtime available at final link. For the simulator, use `IOS_SDK=iphonesimulator` and a separate output directory for both archives and the header.

For live capture, the containing app supplies a foreground UIKit or SwiftUI lifecycle and a camera usage description in its Info.plist. Use a description that explains the feature, for example:

```xml
<key>NSCameraUsageDescription</key>
<string>Show a live preview of the camera you select.</string>
```

## Open and control the camera

1. Call `ListDevices()` to show a picker, or use the device ID `"default"`, which is the back camera on an iPhone or iPad. For the front camera, call `ntcamera.FindDevice(devices, ntcamera.PositionFront)` and use its `ID`. Discovery leaves the camera off. It lists wide-angle cameras first, then ultra wide, telephoto, TrueDepth and, on iPadOS 17 and later, external cameras, which read `PositionExternal`. An iPad whose only front camera is an ultra wide still has a front camera to find.
2. Call `ListModes(ctx, cfg, id)` and pass the returned ranges to `ChooseMode(id, ranges, image.Pt(640, 480))`. Check the error and the selection boolean. AVFoundation reports discrete BGRA acquisition sizes.
3. After the user asks for capture, call `StartSession(cfg, mode, image.Point{}, onStatus, onFrame)`. The empty point delivers capture-size RGBA frames. For a preview, pass the view’s pixel bounds to reduce frame copies and memory use. Hand frames to the UI through a latest-frame slot or bounded channel. Send session commands outside callbacks and release shared UI locks before sending.
4. To ask for the camera while the app loads, call `ntcamera.RequestPermission(ctx)` before starting the session. It shows the system prompt only if the user has not been asked, waits for the answer and never starts capture, so the later `StartSession` shows no prompt. `ntcamera.CameraPermission()` reads the answer without prompting. See [Asking before the camera is needed](../permissions/#asking-before-the-camera-is-needed). Without that step, the first capture asks, and the session reports `Loading` while it waits. Handle `Failed` in the status callback. Test `errors.Is(ntcamera.StatusError(status), ntcamera.ErrPermissionDenied)` to identify a refusal or a restricted camera.
5. Pause when the app enters the background. Call `Play` when the user resumes capture and `Close` when the session ends. An interrupted session can temporarily stop delivering frames. If the session reports `Failed`, reopen the selected mode with `Reconfigure`. After a pause, call `Play` to resume. See [Session controls](../sessions/).

Native frames use capture coordinates. The backend applies no display rotation or selfie mirroring. Apply any portrait rotation or front-camera mirror in the preview.

## Sign and distribute the app

An ntcamera module release publishes source under a Go version tag and requires no Apple distribution certificate. The app publisher owns the bundle identifier, provisioning, and signing for the finished app, including the statically linked Go and Swift code.

Before distributing an app that embeds the native stack, review the dependency licenses, including the ntmediabox linking exception and commercial licensing option. [Permissions and confinement — Licenses](../permissions/#licenses)

In Xcode, select your app target, choose your Apple Developer team under **Signing & Capabilities**, and enable automatic signing if that fits your workflow. For TestFlight or the App Store, archive the app and use **Distribute App** in Organizer to upload it to App Store Connect. A TestFlight run is an optional end-to-end check of that app’s release configuration. [Apple’s distribution guide](https://developer.apple.com/documentation/xcode/distributing-your-app-for-beta-testing-and-releases)

## Hardware verification

At commit `92ffd44`, Camera Check passed discovery, paused-session resizing, successive RGBA frames at the selected size, explicit pause and resume, and close on an iPhone 17 Pro Max running iOS 27.2.1 and an iPad Pro 13-inch (M5). Both runs used a development-signed app.

On the iPhone, Camera Check also received live frames, entered the background, and reported a paused session. On returning to the foreground, it received no frames during the check before `Play`, then received a fresh frame after `Play`. The iPad run covered foreground capture. Remaining hardware checks include iPad app switching, external USB-C camera capture, and permission denial or revocation. TestFlight validation remains open.

### Run Camera Check on a device

From the repository root on a Mac with Go and Xcode, connect and unlock a paired device with Developer Mode enabled. Use an Apple Development signing identity from your keychain and a matching development provisioning profile that covers the device and bundle ID.

```sh
go run ./cmd/ioscheck --device "My iPhone" --profile "/path/to/CameraCheck.mobileprovision"
```

The runner installs a test app, requests camera access, runs the iOS package checks, and prints the device’s result and test log. Add `--app-switch` to exercise background recovery. When prompted, swipe Home, wait three seconds, and reopen Camera Check. The result stays on screen after the camera closes. Use `--identity` if you have multiple signing identities, or `--bundle-id` for a team-specific identifier allowed by the profile.

To use your own foreground test host, run `TestIOSLiveCapture` with camera access and `NTCAMERA_TEST_CAMERA=1`.
