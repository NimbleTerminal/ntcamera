# CHANGELOG

## v0.3.2 (2026-12-15)

A session read only through `FrameInto` no longer takes a new picture for each frame. The exported API and the wire protocol are unchanged.

- Require ntmediabox v0.4.0. The media protocol is unchanged. The message that carries a frame is now written without a buffer of its own.
- A native session with no frame callback borrows one picture from ntmediabox for every frame, so a program that takes frames only through `session.FrameInto` allocates no memory the size of a frame for each. With a callback, each frame is still a new picture that the callback owns. The session clears the borrowed picture once it has handled each frame, and now zeroes the copy it keeps for `FrameInto` on `Pause`, `Stop`, `Reconfigure` and `Close` with or without a callback.

## v0.3.1 (2026-12-15)

A dependency update. The exported API and the wire protocol are unchanged.

- Require ntconfine v0.4.0 and ntmediabox v0.3.0. The camera policies and the media protocol are unchanged. Once a worker exits, ntconfine now kills the rest of its process group before reaping it. Ship the confinement stage built from the same version as the host.
- Camera Lab uses ntimgui v0.4.0, ntgpuimage v0.7.0, ntpicture v0.3.1 and booba v0.14.0. Camera Lab and the picker use upstream Bubble Tea v2.3.0 in place of a fork.
- In a terminal that reports its cell size and recognizes pixel mouse reports (mode 1016), Camera Lab's sliders follow the pointer within a cell.

## v0.3.0 (2026-12-13)

Native sessions gain the browser's `FrameInto`, upright and mirrored frames, a frame-rate cap, camera position, permission as its own step, and, on iOS and iPadOS, an interruption status. A `Play` after `Pause` now starts a new generation, so no frame from before the `Pause` is delivered after it. iOS and iPadOS frames come at the size the camera delivers. A synthetic camera lets a program test its session path where there is no camera, and Camera Check runs the iOS checks on a device or in the Simulator.

### Upgrading from v0.2.0

The exported API only grew, but a program that changes no code can meet these:

- **`Session.Gen()` changes on a `Play` that turns the camera on again**, after `Pause`, or after `Stop` and `Reconfigure`. A program that saved `Gen()` once and keeps only frames of that generation now drops every frame after its first `Pause` and `Play`. Compare a frame's `Gen` with `session.Gen()` when the frame is used, never with a value saved once.
- **The frame callback gets fewer stale frames.** It no longer receives a frame of an older generation, nor one that arrives while the session is paused or stopped.
- **`State` reads `Loading` after such a `Play`** until the camera answers, where it read `Paused` until `Playing` arrived.
- **`Play` after `Pause` restarts a camera that had failed**, as `Reconfigure` does. Before, the session stayed `Failed`.
- **A plain `Play` on a failed session keeps the failure only with a worker from this release.** On Linux and macOS, a worker built before it still refuses that `Play` and replaces the reason with `ntcamera: open a capture mode before playing`, which matches none of `ErrPermissionDenied`, `ErrPermissionTimeout` and `ErrDeviceUnavailable`. Ship the worker built with the host.
- **On iOS and iPadOS, frames can come at another size or shape than the mode's**, or change size, where before such a buffer failed the session. On an iPhone 17 Pro Max with iOS 27.2.1, the front camera gave 720×1280 buffers for its 1280×720 mode. Size textures from each frame.
- **On iOS and iPadOS, rebuild `libNTCameraCapture.a` from the same revision as the Go code.** The bridge's frame call has a new name, so an archive built for v0.2.0 fails to link. Build it with Xcode 27 for upright frames turned by the rotation coordinator on iOS 27 and later; built with Xcode 26 it turns them by the table on every version.
- **`ListDevices` lists built-in wide-angle cameras first** on iOS, iPadOS and macOS, so the first camera in the list can differ from before. Use `"default"` or `FindDevice` to choose one.
- **`Device` has a third field, `Position`.** A `Device` literal without field names no longer compiles.
- **A missing camera fails at once** on iOS and macOS, without a permission prompt, and `ListModes`'s error for one now matches `ErrDeviceUnavailable`.

### Native capture

- **`Session.FrameInto(dst *image.RGBA) (bool, error)`, as in the browser.** It copies the newest frame, as the frame callback receives it, into a picture the program keeps, reusing its memory while the frame fits and allocating nothing then. It never writes into a `SubImage`'s parent or past a slice's length. It returns `true` for a frame newer than the last it returned; `false, nil` with the picture untouched when there is none or the session is not `Playing`; `io.EOF` after `Close`; and the session's `Failure()` once it has failed. The session keeps frames for it only from its first call, so a program that never calls it pays nothing.
- **No frame from before a `Pause` after the `Play` that follows.** A `Play` that turns the camera on again, after `Pause` or after `Stop` and `Reconfigure`, now loads the selected mode afresh, as `Reconfigure` to that mode does, and starts a new generation. `FrameInto` never returns a frame taken before the `Pause`, and the frame callback no longer gets a frame of an older generation or one that arrives while the session is paused or stopped. A frame whose delivery began before `Pause` returned can still reach the callback; a callback that compares the frame's `Gen` with `session.Gen()` drops it too. The wire protocol is unchanged. An interruption is not a command, so the frame taken just before one can still arrive after `Interruption()` reports it.
- **`Play` on a failed session keeps the failure.** The worker now leaves a failed camera off and keeps its failure, so `Failure()` still says why. `Pause` and `Play`, or `Reconfigure`, start it again.
- **Upright and mirrored frames.** `StartSessionWithOptions(cfg, mode, SessionOptions{…}, onStatus, onFrame)`. With `Upright`, iOS and iPadOS frames are turned upright for the app's interface orientation at the moment each was taken: on iOS 27 and later by AVFoundation's rotation coordinator, with the bridge built with Xcode 27, and otherwise by a fixed table. No device running iOS 16 to 26 has been tried, and by reading, the table turns an iPhone 17 Pro Max's front camera onto its side there. `Mirror` flips frames left to right on every platform. Without options, frames arrive as before, in the sensor's orientation. The iOS Swift bridge now links UIKit.
- **Frames at the size the camera delivers.** On iOS and iPadOS each buffer is read at the size and row stride it came with and fitted into the output box, so a frame can have another size or shape than the mode's, swap its sides, or change size between frames. A buffer that cannot be read still fails the session, now with an error that names the fault. The bridge's frame call is now `ntcam_take_frame`. The iOS guide documents what a session gets from the front camera's dynamic aspect ratios and from Center Stage.
- **A frame-rate cap, and less memory per frame.** `SessionOptions.MaxFrameRate` caps the frames delivered a second, on average, dropping frames over it and never delaying them. On iOS and iPadOS a dropped frame is never converted; on Linux and macOS the host drops it on arrival. The AVFoundation conversion now reuses its buffer and takes about 4 ms for a 1080p frame on an M-series Mac, against about 6 ms.
- **Camera position.** `Device.Position` is `PositionFront`, `PositionBack`, `PositionExternal` or `PositionUnknown`, as AVFoundation reports it; Linux cameras read `PositionUnknown`. `FindDevice(devices, ntcamera.PositionFront)` picks the front camera without matching names.
- **Permission as its own step.** On iOS, iPadOS and macOS, `RequestPermission(ctx)` shows the camera prompt if the user has not been asked and waits for the answer without starting capture, and `CameraPermission()` reads the answer without asking. Both return a `Permission`. On macOS both run the signed worker; that path is built but not yet run on a Mac. Linux and other platforms return `ErrUnsupported`. A restricted camera fails capture with its own message, still matching `ErrPermissionDenied`.
- **A missing camera fails at once.** Capture looks for the camera before asking for permission on iOS and macOS. In the iOS Simulator, `ListDevices` returns an empty list and a session fails at once with `ErrDeviceUnavailable` and no prompt.
- **Interruption as a status.** `session.Interruption()` reports whether iOS has interrupted a playing session and why: in the background, by another app, by multitasking, by system pressure, or otherwise. An interrupted session still reads `Playing`, and frames return by themselves when the interruption ends. Other platforms always read `NotInterrupted`.
- **Reading a session never waits for a command.** `Interruption()`, `State()` and `Failure()` read the last status under a lock of their own, so a frame loop that polls them no longer waits while a command goes to the backend.
- **`Session.CaptureInfo()`, for diagnosis.** On iOS and iPadOS it returns, in numbers only, what the latest frame came from: the buffer's size and pixel format, the connection's turn, the rotation coordinator's angles, the interface orientation, and the turn applied with its `TurnSource`. The synthetic camera reports it too. What it holds may change between versions.
- **A synthetic camera, by request only.** `StartSyntheticSession` starts a session on a test pattern drawn in the program, on every platform, so a program's session path can be tested in the iOS Simulator or on a build machine. It is never listed by `ListDevices` and cannot be chosen by `StartSession`. `session.Synthetic()` returns its `*SyntheticCamera`, whose `Interrupt`, `EndInterruption` and `Fail` act as a camera's interruption and failure do, and whose `HoldFrame(ctx)` keeps the next frame on its way, as across a `Pause` and `Play`.
- **The Swift bridge by itself.** `scripts/ios-go.sh --bridge [OUT]`, or `task ios-bridge SDK=…` in a checkout, builds only the iOS capture bridge and prints its path, for an app's own build.
- **Device checks.** `cmd/ioscheck` builds and runs Camera Check, a test app, on a connected iPhone or iPad, or with `--simulator` (`task test-ios-simulator`) in a new iPad Simulator once per camera permission. Its plain run checks discovery, permission, live and front-camera capture, the frame-rate cap, the synthetic camera, and `Pause` and `Play` with a frame held across them; `--rotation`, `--multitask`, `--app-switch`, `--expect-permission` and `--ask` check more. Building it needs Xcode 26 or later. Camera Lab's `-check-pause`, run by `task test-macos-pause` and `task test-linux-pause`, checks `Pause` and `Play` through the worker.
- **Hardware verification.** At `9898dd5`, Camera Check's plain run passed on an iPhone 17 Pro Max with iOS 27.2.1 and an iPad Pro 13-inch (M5) with iPadOS 27.2.1, both development-signed, and `task test-macos-pause` passed with a MacBook Pro's built-in camera on macOS 27.2.1. With the code as at `09cd8dd`, `--rotation` and `--app-switch` passed on the iPhone, and `--multitask` on the iPad, where an interrupted session read `Playing` with no frames until frames returned by themselves. Not yet run: any device on iOS 16 to 26, upright frames on an iPad, `task test-linux-pause` with a camera, and permission through the macOS worker. [iOS hardware verification](https://nimbleterminal.github.io/ntcamera/docs/guide/ios/#hardware-verification)

### Browser capture

- **`Camera.FrameInto(dst *image.RGBA) (bool, error)`.** It copies the newest frame into the caller's picture, as `Frame` does, reusing its memory while the frame fits and resizing its bounds when the picture changes size, as when a phone turns. Go allocates nothing for a frame that fits; the browser still makes a new `ImageData` for each read.
- **`Pause` and `Close` clear the read-back canvas**, as do a failed `Resume` and a read that finds the stream lost, freeing its memory.
- **User activation, documented, and `UserActivation()`.** The browser guide explains that `go Request(…)` or `go Open(…)` from a `js.FuncOf` click handler asks for the camera within the click. `browser.UserActivation()` reads `navigator.userActivation`, for a program that wants to explain a refusal.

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
