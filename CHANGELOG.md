# CHANGELOG

## Unreleased

- Update Camera Lab to Booba v0.13.1, and Camera Lab and the picker to Bubble Tea v2.2.0 with the fork commit Booba v0.13.1 uses. The gogpu packages stay at the versions ntgpuimage v0.6.0 builds with.
- Require the ntconfine commit that will be v0.3.0, pinned by commit until that release is tagged. It carries the macOS camera policy, so `task picker`, `task demo` and `task test-macos-worker` no longer need an ntconfine checkout beside this one. `task test-macos-camera` received two 640×480 frames through the confined macOS worker with it. Ship the confinement stage built from the same version as the host: the v0.3 stage rejects fields it does not know. Until the tag exists each `go.mod` replaces `ntconfine/pkg/confine` v0.3.0 with that commit, and a module that imports the native package needs the same line. One that imports only `ntcamera/browser` does not.
- Add `Sample.TexCoords`, which places the crop in a texture holding the whole picture and reverses it for a mirrored one. Upload the whole video picture and crop when sampling: a partial `copyExternalImageToTexture` killed the page in Safari 27.2 on an iPhone.
- The browser output bounds now follow the picture's orientation. The longer of `Width` and `Height` bounds the picture's longer side, so an upright phone's portrait picture is no longer shrunk to fit landscape bounds. A caller that gave portrait bounds for a landscape camera now gets a larger image.
- Add `browser.StateLost` for a camera the browser or device ended. `StateEnded` now means only a closed camera. `Resume` restarts a lost camera. The package plays the video again when the browser paused it during an interruption.
- Add `Options.Aspect` to center-crop the browser picture and `Options.Mirror` to flip it. A camera the browser reports as front-facing is now mirrored by default, which changes what `Frame` returns on a phone. Set `MirrorOff` to keep the old picture. `Frame` and `Next` return pixels with both applied. Add `Camera.Latest`, which describes the newest frame without copying it, for callers that upload the video element to a GPU texture. `Sample` gains `Seq`, `Source`, `Width`, `Height`, `Crop` and `Mirrored`.
- `Frame` in the browser now returns each camera frame once where the browser reports frames. It used to return a picture again whenever the playback time moved.
- Add `browser.Request` to settle camera permission ahead of time, and `Camera.Pause`, `Camera.Resume` and `Camera.Startup`. `Open` now returns once the first picture is ready. Add `ErrNoCamera`, `ErrCameraInUse`, `ErrInsecureContext`, `ErrUnsupported` and `ErrStreamLost`, and the states `StatePaused` and `StateStarting`. `ErrDeviceUnavailable` still matches a missing or busy camera. A stream the browser ended now returns `ErrStreamLost`, which also matches `io.EOF`.
- Add a plain camera page for phones in `examples/camerapage`, with `task page-serve` to host it on localhost or over HTTPS. It drives the camera's lifecycle, measures each way of taking a frame, and logs what the browser does to the stream.
- Add `Facing` and `FrameRate` to `browser.Options` to prefer a front or rear camera and a capture rate. Add `Camera.Settings` to report the size, rate, facing, device ID and label the browser gave, and `Camera.Video` to return the playing video element.
- `Session.Reconfigure` no longer turns on a paused or stopped camera. The new mode loads paused. Call `Play` to start it.
- Add `Session.State` and `Session.Failure` for a camera indicator, and `StatusError` to turn a failed status into an error. Failures match `ErrPermissionDenied`, `ErrPermissionTimeout`, or `ErrDeviceUnavailable` with `errors.Is` on Linux and macOS.
- `browser.Open` returns a `*browser.Error` that matches `browser.ErrPermissionDenied` or `browser.ErrDeviceUnavailable`. Add `Camera.State` to report a live, muted, or ended camera.
- Add `Camera.Next` to `ntcamera/browser`. It waits for each frame the browser presents and returns it with a capture or presentation time and a count of dropped frames. Browsers without per-frame callbacks fall back to polling. `Frame` is unchanged.
- Add the `ntcamera` terminal picker and text listings on Linux and macOS. Linux probes the selected camera descriptor. On macOS `task picker` runs the signed AVFoundation picker using the sibling ntconfine checkout. Camera Lab now chooses a reported Linux mode near 640×480.
- Add device-bound native sessions with validated reconfiguration and an independent initial preview size. Pause and stop now take effect while the macOS permission prompt is open.

- Show the native Camera Lab preview and controls with Kitty raster graphics on supported terminals and glyphs elsewhere.
- Add a CLI-built macOS Camera Lab development bundle with a Swift AVFoundation worker. The build uses the camera policy from the sibling ntconfine checkout. Run `task test-macos-worker` to check the signed worker or `task test-macos-camera` for the live hardware check.
- Fix native macOS camera discovery after permission is granted and request the selected dimensions on the AVFoundation output. Verified two 640×480 RGBA frames from the built-in MacBook Pro camera.

## v0.1.0 (2026-11-18)

- Capture live RGBA frames on Linux amd64 and arm64 with a CGO-free V4L2 worker. Select a progressive YUYV or UYVY mode and pass one open camera descriptor to the worker under ntconfine.
- Stream frames and status through ntmediabox. Hosts can pause and resume capture, change the output size, or reopen the same camera with a different capture mode.
- Capture video in Go browser applications through `ntcamera/browser`. Request a camera with `getUserMedia`, sample bounded RGBA frames, and release the tracks with `Close`.
- Add Camera Lab for native terminals and Booba in the browser. Try the GPU effects on color bars before enabling a camera. The ntimgui controls adjust exposure, contrast, saturation, mirroring, blur, and swirl with a movable center.
- Package the Linux worker and confinement stage together with their license notices using `task package-linux`. ntcamera’s own source is MIT-licensed.
