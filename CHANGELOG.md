# CHANGELOG

## Unreleased

- Add native arm64 iOS capture through in-process AVFoundation. Foreground discovery, frame delivery, explicit pause and resume, and close passed on iPhone and iPad. The iPhone also resumed capture after an app switch and explicit play.
- Add `task fuzz` for mode selection on V4L2 grids, discrete AVFoundation sizes, and clipping V4L2 driver ranges to supported dimensions.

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
