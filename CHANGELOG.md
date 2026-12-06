# CHANGELOG

## Unreleased

### Native capture

- **Camera position.** `Device` gains `Position`: `PositionFront`, `PositionBack`, `PositionExternal` or `PositionUnknown`. AVFoundation reports it on iOS, iPadOS and macOS. Linux cameras read `PositionUnknown`. `FindDevice(devices, ntcamera.PositionFront)` picks the front camera without matching names. On iOS and iPadOS, `ListDevices` lists wide-angle cameras first, then ultra wide, telephoto, TrueDepth and external ones, so the first front camera is the usual one. Code that builds `Device` values without field names needs them now.
- **Permission as its own step.** On iOS, iPadOS and macOS, `RequestPermission(ctx)` shows the camera prompt if the user has not been asked, waits for the answer and never starts capture, so a program can ask while it loads. `CameraPermission()` reads the answer without prompting. Both return a `Permission`: `PermissionNotAsked`, `PermissionGranted`, `PermissionDenied` or `PermissionRestricted`. On macOS both run the signed worker, which gains `--camera-permission query|request` and `ServePermissionProbe`; that path is built but not yet run on a Mac. Linux and other platforms return `ErrUnsupported`. A restricted camera now fails capture with its own message, still matching `ErrPermissionDenied`.
- **Upright and mirrored frames.** `StartSessionWithOptions(cfg, mode, SessionOptions{Output, Upright, Mirror}, onStatus, onFrame)`. With `Upright`, iOS and iPadOS frames arrive turned upright for the app's interface orientation at the moment each was taken, so a frame's size says whether it is portrait or landscape. `Mirror` flips frames left to right on every platform. Without options frames arrive as before, in the sensor's orientation. Each start asks the main queue afresh for the interface orientation, and upright frames are dropped until it answers, so the first frame is never turned with a stale or missing orientation. The capture connection is pinned to the sensor's own buffer: mirroring off, and rotation zero on iOS 17 and later. The iOS Swift bridge now links UIKit, so an app that embeds Go as a C archive links UIKit too, as apps do. The AVFoundation conversion is also faster: about 4 ms for a 1080p frame on an M-series Mac, against about 6 ms, turned or not.
- **The iOS Simulator.** Capture there is a tested result: `ListDevices` returns an empty list, `ListModes` returns an error matching `ErrDeviceUnavailable`, and a session fails at once with `ErrDeviceUnavailable` and no permission prompt. Capture now looks for the camera before asking for permission, on iOS and macOS, so a system without a camera fails at once. `ListModes` errors for a missing camera now match `ErrDeviceUnavailable` on iOS and macOS, with the same text. `task test-ios-simulator` (`go run ./cmd/ioscheck --simulator`) runs the iOS checks in a new iPad Simulator once per camera permission and deletes it.
- **Stopping and multitasking, documented.** The iOS guide now states that a `Paused` or `Idle` status sent in answer to `Pause` or `Stop` comes only after the AVFoundation capture session has stopped. The sessions guide now says which statuses answer a call: `Stop` starts a new generation, while after `Play` `State` keeps returning the last `Paused` until `Playing` arrives, and statuses are sent only on change. The iOS guide also documents what a program sees when iOS interrupts capture, as on an iPad beside another app: `Playing` with no frames, and frames returning by themselves when the interruption ends. Both are read from the code and still to be measured on a device.
- **The Swift bridge by itself.** `scripts/ios-go.sh --bridge [OUT]` builds only the iOS capture bridge for `IOS_SDK`, copies it to `OUT` and prints its absolute path as the only line on standard output, without running `go`. `task ios-bridge SDK=…` does the same in a checkout, and `task ci` checks it for both SDKs. Before, an app's build script had to run a `go` command through the wrapper to get the archive.
- **Device checks.** `cmd/ioscheck` gains `--rotation`: upright and mirrored frames in portrait and both landscapes, compared with AVFoundation's rotation coordinator, the video connection's mirroring and rotation, and a tap on the side where the person's right hand appears. `--multitask` is a timed log of state, frames and interruptions through Split View, Slide Over or Stage Manager, which fails where the documented interruption behaviour does not hold. `--expect-permission` and `--ask` check what each permission does. Every live run checks that the capture session had stopped when `Paused` and `Idle` arrived, and discovery fails on a device that lists no camera. Camera Check now shows the frames it receives, supports every interface orientation, and logs scene and capture session events.

## v0.2.0 (2026-12-02)

Native arm64 apps on iOS and iPadOS 16 or later can now capture live RGBA frames through ntcamera’s existing Go session API. The opt-in AVFoundation backend runs inside the app.

### Details

- **App integration.** Use `scripts/ios-go.sh` to build for device or simulator. When embedding Go as a C archive, set `IOS_BRIDGE_OUT` and link the Swift bridge alongside the Go archive. The app publisher supplies the camera usage description and signs the app. [iOS integration guide](https://nimbleterminal.github.io/ntcamera/docs/guide/ios/)
- **Hardware verification.** At `92ffd44`, a development-signed app passed discovery, live capture, explicit pause and resume, and close on an iPhone 17 Pro Max and an iPad Pro 13-inch (M5). After an app switch on iPhone, frames stayed paused until `Play`.
- **Test coverage.** CI builds the iOS fallback and links device and simulator tests on macOS. `task fuzz` covers V4L2 and AVFoundation mode selection and V4L2 range clipping.

## v0.1.0 (2026-12-01)

First release. ntcamera's own source is MIT-licensed.

### Native capture

- Capture live RGBA frames on Linux amd64 and arm64 with a CGO-free V4L2 worker. Select a progressive YUYV or UYVY mode and pass one open camera descriptor to the worker under ntconfine.
- Capture on macOS with a Swift AVFoundation worker in a signed development bundle, built by `task picker` and `task demo`. A plain `go build` returns `ErrUnsupported` on macOS. Run `task test-macos-worker` to check the signed worker or `task test-macos-camera` for the live hardware check, which received two 640×480 RGBA frames through the confined worker.
- Stream frames and status through ntmediabox. Hosts can pause and resume capture, change the output size, or reopen the same camera with a different capture mode.
- Add device-bound sessions with `StartSession`, validated reconfiguration and an independent initial preview size. `Session.Reconfigure` never turns on a paused or stopped camera: the new mode loads paused, and `Play` starts it. Pause and stop take effect while the macOS permission prompt is open.
- Add `Session.State` and `Session.Failure` for a camera indicator, and `StatusError` to turn a failed status into an error. Failures match `ErrPermissionDenied`, `ErrPermissionTimeout`, or `ErrDeviceUnavailable` with `errors.Is` on Linux and macOS.
- Require ntconfine v0.3.0 and ntmediabox v0.2.0. ntconfine v0.3.0 carries the macOS camera policy. Ship the confinement stage built from the same version as the host: the v0.3 stage rejects fields it does not know.

### Browser capture

- Capture video in Go browser applications through `ntcamera/browser`, which uses only the standard library. `Open` requests a camera with `getUserMedia` and returns once the first picture is ready. `Close` releases the tracks.
- Choose the camera and picture with `Options`: `DeviceID`, `Facing` for a front or rear camera, `Width`, `Height`, `FrameRate`, `Aspect` to center-crop, and `Mirror`. A camera the browser reports as front-facing is mirrored unless `Mirror` is `MirrorOff`. The longer of `Width` and `Height` bounds the picture's longer side, so an upright phone's portrait picture is not shrunk to fit landscape bounds.
- Control the camera with `Request`, which settles permission ahead of time, and `Camera.Pause`, `Camera.Resume` and `Camera.Startup`. `Camera.Settings` reports the size, rate, facing, device ID and label the browser gave, and `Camera.Video` returns the playing video element.
- Report failures as values: `ErrPermissionDenied`, `ErrNoCamera`, `ErrCameraInUse`, `ErrInsecureContext`, `ErrUnsupported` and `ErrStreamLost`, with `*browser.Error` carrying the browser's reason. `ErrDeviceUnavailable` matches a missing or busy camera. `ErrStreamLost` also matches `io.EOF`.
- Report the camera's state with `Camera.State`: live, muted, paused, starting, ended for a closed camera, and lost for one the browser or device ended. `Resume` restarts a lost camera. The package plays the video again when the browser paused it during an interruption.
- Take frames three ways. `Frame` returns each camera frame once where the browser reports frames. `Next` waits for each frame the browser presents and returns it with a capture or presentation time and a count of dropped frames; browsers without per-frame callbacks fall back to polling. `Latest` describes the newest frame without copying it, for callers that upload the video element to a GPU texture. `Frame` and `Next` return pixels with the crop and mirror applied.
- Add `Sample.TexCoords`, which places the crop in a texture holding the whole picture and reverses it for a mirrored one. Upload the whole video picture and crop when sampling: a partial `copyExternalImageToTexture` killed the page in Safari 27.2 on an iPhone.

### Programs

- Add the `ntcamera` terminal picker and text listings on Linux and macOS. Linux probes the selected camera descriptor. The picker uses Kitty graphics when available and terminal glyphs elsewhere.
- Add Camera Lab for native terminals and Booba in the browser. Try the GPU effects on color bars before enabling a camera. The ntimgui controls adjust exposure, contrast, saturation, mirroring, blur, and swirl with a movable center. The native preview and controls use Kitty raster graphics on supported terminals and glyphs elsewhere.
- Add a plain camera page for phones in `examples/camerapage`, with `task page-serve` to host it on localhost or over HTTPS. It drives the camera's lifecycle, measures each way of taking a frame, and logs what the browser does to the stream.
- Package the Linux picker, worker and confinement stage together with their license notices using `task package-linux`.
- Add a guide at <https://nimbleterminal.github.io/ntcamera/docs/>, published to GitHub Pages with Camera Lab and the camera page. `task site` builds all three.
