# ntcamera

[Try Camera Lab in your browser](https://nimbleterminal.github.io/ntcamera/) · [Guide](https://nimbleterminal.github.io/ntcamera/docs/) · [Camera page for a phone](https://nimbleterminal.github.io/ntcamera/page/) · [API](https://pkg.go.dev/nimbleterminal.dev/ntcamera) · [Browser API](https://pkg.go.dev/nimbleterminal.dev/ntcamera/browser?GOOS=js&GOARCH=wasm)

`nimbleterminal.dev/ntcamera` brings live camera frames into Go applications. Capture targets include browsers, native Linux and macOS, and an opt-in iOS development backend. Desktop native capture runs in a confined worker and sends RGBA frames to the host. In a browser, the Go/WASM app requests access to the user’s camera and samples the video locally.

For the initial release, see the [v0.1.0 changelog](CHANGELOG.md#v010-2026-12-01).

The [native iOS guide](https://nimbleterminal.github.io/ntcamera/docs/guide/ios/) covers app integration and hardware verification.

## Use

| Target | Capture support |
| --- | --- |
| Linux amd64, arm64 | Pure-Go V4L2, single-planar MMAP, progressive YUYV and UYVY |
| js/wasm | Video-only `getUserMedia`, detached video element, bounded RGBA canvas readback |
| macOS | Development build of the Swift AVFoundation worker, which `task picker` and `task demo` build and sign. Live 640×480 capture verified with the built-in MacBook Pro camera on macOS 27.2. Distribution validation is pending. |
| iOS arm64 | Development backend using AVFoundation inside the app. Discovery, live RGBA frames, explicit pause and resume, and close verified on an iPhone 17 Pro Max (iOS 27.2.1) and an iPad Pro 13-inch (M5). The iPhone also passed background and foreground recovery. Camera position, permission ahead of capture, upright and mirrored frames, and the synthetic test camera are new and checked in the Simulator and by tests; of upright and mirrored frames a person has seen on a device only the iPhone 17 Pro Max's: the front camera on its side with the turn table (at `65185e7`), and the back and front cameras upright with the rotation coordinator in portrait and both landscapes, the front camera mirrored as a mirror is (with the code as at `09cd8dd`). The frame-rate cap is new and has run on both devices: 30 frames in three seconds capped at 10 a second. The interruption status is new; on the iPad it has read an interruption beside another app and in the background, with frames returning by themselves when it ended. Upright frames are turned by a fixed table on iOS 16 to 26, where no device has been tried, and by AVFoundation's rotation coordinator on iOS 27 and later; `CaptureInfo` says which. The front camera of the iPhone 17 Pro Max failed about a second after opening with `AVFoundation returned an unexpected pixel layout`, by reading most likely on a buffer of another size than its mode's; frames now come at whatever size the camera delivers, and each unreadable buffer fails with its own error, checked by unit tests and on that front camera, which in its 1280×720 mode has since been seen delivering 720×1280 buffers, the mode's sides swapped, as 720×1280 frames with no error. In the Simulator, which has no camera, capture fails at once with `ErrDeviceUnavailable`. |
| Windows | Future native backend. Use the browser for live capture. |

### Native iOS capture

Build the Go part of your iOS application with cgo and the `ntcamera_avfoundation` tag. The Xcode build wrapper compiles the Swift capture bridge for iOS 16 or later and supplies its library path to Go. To link the package tests for a device or an Apple Silicon simulator, run:

```sh
scripts/ios-go.sh test -c -tags ntcamera_avfoundation -o /tmp/camera-device.test .
IOS_SDK=iphonesimulator scripts/ios-go.sh test -c -tags ntcamera_avfoundation -o /tmp/camera-simulator.test .
```

Set `NSCameraUsageDescription` in the containing app’s Info.plist. From the foreground app, call `ListDevices`, select an ID, and use `ListModes` to choose a supported BGRA size. `FindDevice(devices, ntcamera.PositionFront)` picks the front camera. Call `StartSession` with an empty `WorkerConfig`. The app requests video access on first capture and receives RGBA frames. To ask earlier, while the app loads, call `RequestPermission`. To receive frames upright for the interface and mirrored for the front camera, call `StartSessionWithOptions` with `Upright` and `Mirror`; `MaxFrameRate` caps how many frames arrive a second, and frames over it are dropped before they are converted. Pause the session when the app enters the background and close it when finished. Run `task test-ios-simulator` to run the iOS checks in a Simulator. Where there is no camera, as in the Simulator, a program can test its session path on `StartSyntheticSession`, a test pattern it starts only by asking for it, and its handling of an interruption or a failure through `session.Synthetic()`. A program that draws from its own loop can take frames with `session.FrameInto`, as in the browser, instead of the callback.

ntcamera ships as a Go module. Publishing a module version requires no Apple distribution certificate. The team publishing the iOS app links the Go and Swift libraries, supplies the camera usage description, and signs the finished app under its own Apple Developer team. See the [iOS signing guide](https://nimbleterminal.github.io/ntcamera/docs/guide/ios/#sign-and-distribute-the-app).

### Terminal camera picker

Run `task picker` from a terminal on macOS or on Linux amd64/arm64. On macOS it builds and signs `bin/NTCamera.app`, then starts the picker in that terminal. On Linux the terminal program, capture worker, and confinement stage build into `bin/` and ship together in the Linux archive. The picker uses Kitty graphics when available and terminal glyphs elsewhere. It needs no GPU.

```sh
task picker
task picker -- --list
task picker -- --list-modes DEVICE_ID
```

Use **↑/↓** to highlight a device and **Enter** to preview it. The picker chooses a reported mode near 640×480. **←/→** cycles modes and **m** opens the mode list. The preview shows capture size, delivered size, and measured delivery FPS. **Esc** returns to the devices and releases the camera. **Enter** retries, **r** rescans, and **q** quits. For stepwise sizes, the picker offers common preview sizes on the device's grid plus its endpoints. `--list-modes` prints the full supported grid.

`ntcamera.ListDevices()` lists candidate video nodes and their system names without opening them. A Linux camera can expose additional metadata-only nodes. `ntcamera.ListModes(ctx, cfg, id)` checks a selected node using a short-lived confined worker with the inherited camera descriptor. It issues enumeration ioctls without starting acquisition. If a driver omits frame-size enumeration, the worker tries a non-streaming format negotiation with `TRY_FMT`. `ntcamera.ChooseMode` picks a supported size nearest a requested target. On macOS the signed worker uses AVFoundation to list camera names, unique IDs, and discrete BGRA sizes. Selecting a camera for preview can trigger the macOS Camera permission prompt.

### Linux capture

Build the two static executables on Linux and install them beside the host, or supply absolute paths in `ntcamera.WorkerConfig`.

```sh
CGO_ENABLED=0 go build -o ./bin/ntcamera-worker ./cmd/ntcamera-worker
CGO_ENABLED=0 go build -o ./bin/ntconfine-stage nimbleterminal.dev/ntconfine/cmd/ntconfine-stage
```

Import `nimbleterminal.dev/ntcamera` for capture and `nimbleterminal.dev/ntmediabox` for the callback types. This example returns after receiving the first frame. A continuous consumer keeps the select in its update loop. In a TUI, hand frames to the UI through a bounded channel or a latest-frame slot. Callbacks run on the ntmediabox reader goroutine.

```go
func firstFrame(ctx context.Context) (*image.RGBA, error) {
    frames := make(chan ntmediabox.Frame, 1)
    failures := make(chan string, 1)
    mode := ntcamera.Mode{Device: "video0", Format: "YUYV", Width: 640, Height: 480}
    client, err := ntcamera.Start(ntcamera.WorkerConfig{}, mode, func(s ntmediabox.Status) {
        if s.State == ntmediabox.Failed {
            select { case failures <- s.Err: default: }
        }
    }, func(f ntmediabox.Frame) {
        select { case frames <- f: default: }
    })
    if err != nil { return nil, err }
    defer client.Close()
    select {
    case f := <-frames:      return f.Image, nil
    case msg := <-failures:  return nil, errors.New(msg)
    case <-client.Dead():    return nil, client.Err()
    case <-ctx.Done():       return nil, ctx.Err()
    }
}
```

`Start` sends the handshake, output size, and initial open request. The driver negotiates the mode asynchronously. A successful return means the commands were sent. Watch both failed status and `Dead()` to detect startup or capture failure.

For a device-bound session, use `StartSession(cfg, mode, image.Pt(320, 180), onStatus, onFrame)`. The output box applies to the first frame and survives mode changes. An empty point uses capture size. Call `session.Reconfigure("UYVY", 1280, 720)` to change acquisition on the same device. Invalid dimensions or formats return locally and keep the current stream running. A driver rejection stops capture and reports `Failed` asynchronously. Submit a known working mode to recover. Filter callbacks by `session.Gen()` when changing modes. `Reconfigure` never turns the camera on. After `Pause` or `Stop` the new mode loads paused and `Play` starts it. `Play` after `Pause` loads the mode afresh in a new generation, so once it returns the session delivers no frame taken before the `Pause`, through `FrameInto` or the callback, on every native backend and with workers built before this change (checked by tests with stand-in and synthetic cameras in the test's process, and, by generation and by picture, with the cameras of an iPhone 17 Pro Max and an iPad Pro 13-inch (M5) and with a MacBook Pro's built-in camera through the macOS worker in its own process; not yet with a Linux camera or the Linux worker in its own process, where it rests on the tests and on reading the code; see [Limits](https://nimbleterminal.github.io/ntcamera/docs/guide/limits/#not-checked)); a callback that compares `Gen` where it shows a frame rules out one whose delivery began before `Pause` returned. [Frames from before a pause](https://nimbleterminal.github.io/ntcamera/docs/guide/sessions/#frames-from-before-a-pause)

`session.State()` returns what the worker last reported, for a camera indicator: `Playing` while capturing, `Paused` or `Idle` while off, `Loading` while AVFoundation waits for permission, and `Failed`. It reads `Loading` from each new request until the worker answers, because the camera may be live in between. `session.Failure()`, or `ntcamera.StatusError(status)` inside the status callback, gives the reason as an error. Test it with `errors.Is` against `ErrPermissionDenied`, `ErrPermissionTimeout`, and `ErrDeviceUnavailable`. On Linux a denied device open returns `ErrPermissionDenied` from `StartSession` directly.

### Browser capture

Call `browser.Open` in a goroutine from a user-initiated action on a secure origin. Supply a browser device ID to select a particular camera, or set `Facing` to `FacingUser` or `FacingEnvironment` to prefer a phone's front or rear camera, or leave both empty for the browser default. Width and height are acquisition preferences and output bounds. The bounds follow the picture's orientation: the longer one applies to its longer side, so an upright phone's 720×1280 picture fits bounds of 1280×720 whole. `FrameRate` is a preference too. `cam.Settings()` reports the size, rate, facing, device ID and label the browser gave. A phone delivers a portrait picture when held upright and changes the size when rotated, so read `Settings` again when the size matters. `cam.Video()` returns the playing video element for code that uploads it to a GPU texture itself. Poll `Frame` from the UI tick. It returns an owned image for each new camera frame, nil while waiting, or EOF when the stream ends. `FrameInto(&picture)` does the same into a picture the program keeps, reusing its memory. Close the camera when hiding or removing the source. Cancellation during a permission prompt also disposes of a late grant. `Open` returns once the first picture is ready, and `cam.Startup()` says how long that took.

To settle permission before the picture is needed, call `browser.Request`. It prompts the user and turns the camera off again at once. `cam.Pause()` turns an open camera off, which also clears the camera indicator, and `cam.Resume(ctx)` turns it on again with the same options. The video element stays the same across a pause. Measured on an iPhone, Safari did not prompt again for `Open` after `Request` in the same page load, and a resume took about 0.4 seconds.

Every failure is a returned error to test with `errors.Is`: `ErrPermissionDenied`, `ErrNoCamera`, `ErrCameraInUse` (both of those also match `ErrDeviceUnavailable`), `ErrInsecureContext` for a page that is not HTTPS or localhost, `ErrUnsupported`, and `ErrStreamLost` when the browser or device ends capture. A refused request is a `*browser.Error` carrying the DOM exception name. `cam.State()` can be polled each frame. It reports `StateStarting` during a resume, `StateLive`, `StateMuted` while capture is interrupted, `StateLost` when the browser or device ended it, `StatePaused`, or `StateEnded` after `Close`. An interrupted camera returns to live by itself, and the package plays the video again if the browser paused it meanwhile. `Resume` also restarts a lost camera. That an iPhone interrupts and resumes a backgrounded page this way has not been checked on a device. [Media Capture and Streams](https://www.w3.org/TR/mediacapture-streams/)

```go
cam, err := browser.Open(ctx, browser.Options{DeviceID: id, Width: 640, Height: 480})
if err != nil { return err }
defer cam.Close()
tick := time.NewTicker(time.Second / 30)
defer tick.Stop()
for {
    select {
    case <-ctx.Done():
        return ctx.Err()
    case <-tick.C:
        img, err := cam.Frame()
        if err != nil { return err }
        if img != nil { present(img) }
    }
}
```

To receive every frame with its time, call `Next` in a loop in place of polling. It waits for the next frame the browser presents and returns a `Sample`. `Sample.Time` is on the page's `performance.now()` timeline and `Sample.Kind` says what it measures: `TimeCapture` where the browser reports when the camera captured the frame, `TimePresentation` where it reports only when the frame reached the compositor, and `TimeDelivery` where it offers no per-frame callback and `Next` polls. `Sample.Dropped` counts frames the browser presented that the caller did not receive. A browser may pause or slow frame callbacks for a hidden page. When they stop arriving, `Next` polls until they resume, and the frames missed meanwhile are added to `Dropped` at the next callback.

Set `Options.Aspect` to crop the picture to a shape, given as width over height. The crop is the largest centered rectangle of that shape. `Options.Mirror` flips the picture left to right. By default a front camera is mirrored and any other is not. `Frame` and `Next` return pixels with both already applied, in one canvas draw.

A renderer that uploads to its own GPU texture can skip the copy. `cam.Latest()` describes the newest frame and copies nothing. Call it from the render loop:

```go
s, err := cam.Latest()
if err != nil { return err }
if s.Seq != 0 && s.Seq != last {
    last = s.Seq
    // Hand s.Source, the video element, to the browser whole. For WebGPU:
    // queue.copyExternalImageToTexture(
    //     {source: s.Source}, {texture}, [s.Width, s.Height])
    // Then draw with these texture coordinates. They select the crop and
    // run right to left when the picture is mirrored.
    left, top, right, bottom := s.TexCoords()
}
```

Upload the whole picture and crop when sampling. Copying only the crop rectangle, by giving `copyExternalImageToTexture` an origin and a smaller size, killed the page in Safari 27.2 on an iPhone. The whole-picture upload ran there at 30 frames a second and about 3.5 ms a call.

`Sample.Seq` goes up by one for each camera frame and `Sample.Width` and `Height` give the camera picture's size. `Latest` and `Next` describe a frame identically, so the crop and mirror a caller applies when sampling `Source` show the same picture as `Image`. The video element shows its newest frame at the moment of the upload, so upload in the same turn of the event loop as the `Latest` call. `ntcamera/browser` does not touch the GPU.

```go
for {
    s, err := cam.Next(ctx)
    if err != nil { return err }
    present(s.Image, s.Time)
}
```

## Media protocol

ntcamera uses the ntmediabox v0.4.0 media protocol unchanged. The helper calls `ntmediabox.Serve` with a decoder factory. The client sends controls on fd 3 and receives interleaved status changes and pushed RGBA frames on the same connection.

| Client operation | Camera behavior |
| --- | --- |
| `Handshake("camera-v1")` | Select the camera decoder and its open-name grammar. |
| `OpenMedia(req)` | Select the authorized device, native FOURCC and exact capture dimensions. `Mode.OpenRequest` encodes a bare name such as `video0.YUYV.640x480`. Autoplay requests immediate acquisition. |
| `Resize(w,h)` | Set the output box and enable frame delivery. The worker preserves aspect ratio, downsamples as needed and never upscales. |
| `Play()` / `Pause()` | Start acquisition / stop streaming and free MMAP buffers. Pause retains the selected mode. |
| `Stop()` | Unload the mode and release buffers. The helper retains its authorized descriptor for another open. |
| `Close()` | Close the connection, kill and reap the helper, and release the camera descriptor. |
| Seek, caption or track controls | Report unsupported operation. A fresh open clears the protocol's sticky failure status. |

To change capture format or resolution, call `Mode.OpenRequest` followed by `client.OpenMedia(req)`. Send `Resize` when the desired presentation size changes. Switching physical cameras requires closing the client and starting a helper for the new device. A received name can only select the descriptor granted at launch.

`Serve` polls the decoder at 30 Hz. A nonblocking dequeue returns no pixels when there is no sample. A successful dequeue produces tightly packed RGBA8 and the protocol adds command generation and frame sequence. Hosts that reopen a mode or stop should discard queued frames with an old `Gen`. Transport bounds and terminal-string sanitization stay in ntmediabox. The wire ceiling is 4096 pixels per side. [Media protocol source](https://github.com/NimbleTerminal/ntmediabox/blob/v0.4.0/pkg/mediabox/mediaproc.go)

## Camera Lab demo

Run `task demo-serve` and open [Camera Lab on localhost](http://localhost:8090/). The same static site can be served from `bin/web/` over HTTPS after `task demo-web`. The browser runs the Go program locally through Booba and ntwebterm.

Try the color bars first. The **Color** tab controls exposure, contrast, saturation, and mirroring. In **Effects**, adjust the blur radius, turn the swirl, and position its center with **Center X** and **Center Y**. In the browser you can also click or drag the marker anywhere on the preview. Both tabs apply together. Press **R** to reset all adjustments. **C** switches between the test signal and the camera. ntgpuimage uploads the selected input, runs the WGSL shader, and reads back the output. Each input has at most one waiting render job. Both input sources require a shader-capable WebGPU adapter. [Demo source](examples/cameralab)

### Native example

Run Camera Lab from the repository root. The native preview starts with color bars. ntpicture probes the terminal for Kitty graphics and displays both the preview and ntimgui controls as raster images when supported. Other terminals use glyphs for both. The status line shows the selected mode. Where the terminal reports its cell size and recognizes pixel mouse reports (mode 1016), the sliders follow the pointer within a cell.

```sh
task demo
```

On Linux amd64 and arm64, the task also builds the capture worker and confinement stage beside Camera Lab in `bin/`. Press **C** to probe `video0` and preview its compatible mode nearest 640×480. To select another camera, run `task demo -- -device video1`. On macOS, `task demo` builds and signs `bin/CameraLab.app` and launches its terminal executable. Press **C** to request video from the default camera or pass an AVFoundation unique ID with `task demo -- -device 'DEVICE_ID'`. Windows users can try the effects on color bars in the terminal and open the browser demo for live capture.

The macOS build uses Go, the Swift compiler and SDK selected by `xcrun`, and `codesign`. The camera policy comes from ntconfine v0.4.0, which the modules require. Set `NTCONFINE_DIR` to build against a local ntconfine checkout instead. A plain `go build` still returns `ErrUnsupported` on macOS: the build script enables the `ntcamera_macos` tag in the host and links Swift only into the worker. The default signature is ad hoc for local development. Set `MACOS_SIGN_IDENTITY` to sign with a specific identity.

## Camera page for a phone

The camera page is a plain web page for trying `ntcamera/browser` on a phone or tablet. It has no terminal. **Request** asks for permission and leaves the camera off. **Start** opens the camera, **Pause** turns it off, **Resume** turns it on again, and **Close** releases it. The page shows a preview cropped and mirrored as the package says, the camera's state, and the size, rate and facing the browser gave.

Choose how frames are taken and the page reports what each costs:

- **Next** and **Frame** copy every picture into Go memory.
- **Latest: whole video picture to a GPU texture** and **Latest: whole VideoFrame to a GPU texture** run a render loop on `Latest` and upload the picture with WebGPU's `copyExternalImageToTexture`. No pixels pass through Go. The upload is in the page's own script. `ntcamera/browser` does not touch the GPU.
- **Latest: crop as a partial copy** uploads only the crop rectangle. It is there to check a browser: it kills the page in Safari 27.2 on an iPhone.

The log records what the browser does to the stream: track mute and end, size changes, rotation, and the page being hidden. The page cannot see the permission prompt or the camera indicator, so it has buttons to record what you saw. **Send report** posts the log to the machine serving the page, which appends it to `bin/page-reports.jsonl`. [Camera page source](examples/camerapage)

```sh
task page-serve                              # http://localhost:8091 on this machine
task page-serve CERT=cert.pem KEY=key.pem    # https on port 8443 for other devices
```

A browser offers the camera only to a secure origin. `localhost` is one, so the first command needs no certificate and listens only on this machine. A phone needs HTTPS with a certificate it trusts for the name it opens. Two ways to get one:

- A private certificate authority such as [mkcert](https://github.com/FiloSottile/mkcert). Issue a certificate for the machine's network name, and install and trust the authority's root certificate on the phone.
- A public certificate for a name that reaches the machine, as some private network services issue for their devices.

Then open `https://NAME:8443/` on the phone. To run it as a home-screen app, use the browser's **Add to Home Screen**.

## Camera permissions

| Environment | Who grants access | What the demo does |
| --- | --- | --- |
| Browser | The browser checks the origin’s camera permission and applicable OS privacy settings. Use HTTPS or localhost. For a cross-origin iframe, the embedding site must delegate camera access through its Permissions Policy and iframe `allow="camera"`. | Requests video only when **Enable camera** is selected. Stop or hide the page to release the tracks. After denial, the user can change the site permission and retry. A remembered grant may skip the prompt. |
| Native Linux | The OS checks the host process’s read/write access to the selected device node, including its mode and ACL. On many desktops the active login session receives an ACL. | Opens one authorized device on demand and passes its descriptor to the confined helper. Closing the client releases the worker and device. On denial, inspect `ls -l /dev/video0` and `getfacl /dev/video0` for the user running the host. |
| Native iOS | The user grants video access to the app named in the system prompt. Include `NSCameraUsageDescription` in Info.plist. | `ntcamera.RequestPermission` asks ahead of time and leaves the camera off. `ntcamera.CameraPermission` reads the answer without asking. Otherwise first capture requests consent and reports `Loading` while waiting. |
| Native macOS | macOS checks the camera entitlement and the user’s Camera privacy grant. The bundle includes a usage description. | `ntcamera.RequestPermission` and `ntcamera.CameraPermission` ask or read through the worker without capture. Otherwise the worker asks AVFoundation for video authorization on first capture. Pending consent reports `Loading`. Pause or stop cancels pending acquisition, so a later grant only takes effect on a subsequent play or open. Pause or stop releases the capture session. Verify which app macOS attributes the request to when testing from a terminal. |

The picker and Camera Lab draw the camera picture to the terminal. Over SSH or in a shared terminal session, the picture goes wherever that terminal is displayed.

Stopping capture releases this demo’s use of the device. Revoking a remembered browser grant is a separate action in the browser’s site settings. [Browser camera access](https://developer.mozilla.org/en-US/docs/Web/API/MediaDevices/getUserMedia) · [Apple camera authorization](https://developer.apple.com/documentation/avfoundation/requesting-authorization-to-capture-and-save-media) · [Windows camera privacy](https://learn.microsoft.com/en-us/windows/apps/develop/camera/camera-privacy-setting)

## Linux device access

**Linux capture needs no camera grant from ntconfine.** Only the host needs filesystem access to the selected `/dev/videoN`. The `Policy.Camera` option belongs to the macOS backend, where AVFoundation discovers and opens the camera inside the confined worker.

The Linux host opens the device read/write with nonblocking I/O, close-on-exec and no symlink following. It verifies that the open descriptor refers to a video4linux character device (major 81), passes it to `StartMediaHelper` via `HelperConfig.ExtraFiles`, then closes its copy. The worker uses fd 4 for V4L2 ioctls and MMAP, converts the pixels to RGBA, and sends frames over the ntmediabox socket on fd 3. [Linux host and worker implementation](native_linux.go)

| Launch setting | Value |
| --- | --- |
| `Policy.ExecPaths` | Verified static worker executable |
| `Policy.ReadPaths`, `Policy.WritePaths` | Empty |
| `Policy.AllowUnsandboxed` | False |
| `HelperConfig.ExtraFiles[0]` | Authorized camera, inherited as fd 4 after the protocol socket |

Landlock associates `LANDLOCK_ACCESS_FS_IOCTL_DEV` with the device descriptor at open time. The inherited descriptor carries the host's access to that camera. The confined worker can issue device ioctls on it, including operations beyond the capture subset used here. Access to a camera driver is part of the trust decision when selecting a device. [Landlock file descriptor access rights](https://docs.kernel.org/userspace-api/landlock.html)

Moving the device open into the Linux worker would require a new ntconfine policy grant for `READ_FILE | WRITE_FILE | IOCTL_DEV` on the exact character node, with Landlock ABI 5 or newer for ioctl mediation. [ntconfine v0.4.0 Linux stage](https://github.com/NimbleTerminal/ntconfine/blob/v0.4.0/confine_linux.go)

`internal/v4l2` implements QUERYCAP, S_FMT, REQBUFS, QUERYBUF/MMAP, QBUF, STREAMON, DQBUF and STREAMOFF. It checks the negotiated layout, mapping sizes, returned index and bytes used before sampling a frame. Each poll drains superseded ready buffers so only the latest sample is converted, respects padded scanlines, and requeues buffers after copying. At most 16 mappings (64 MiB per buffer, 256 MiB total) bound device buffer use. The converter handles BT.601 and BT.709 Y′CbCr matrices at full or limited range. Cameras requiring MJPEG, multi-planar capture, or other colorimetry need an additional backend mode. [V4L2 streaming I/O](https://docs.kernel.org/userspace-api/media/v4l/mmap.html)

## Native backends

- **macOS.** The signed Go worker links Swift AVFoundation and serves the existing ntmediabox protocol on fd 3. Its capture delegate retains one latest BGRA sample, and the worker checks dimensions and row stride before returning RGBA. The `Camera` policy in ntconfine permits camera and privacy service lookups, the power-management connection CoreMediaIO needs for discovery, and IOSurface access for the sample buffers. The user's OS grant can cover multiple cameras. The worker pins the selected ID for the session, including across pause and resume. Validate capture and consent from the distribution-signed build before releasing native macOS support. [AVFoundation capture setup](https://developer.apple.com/documentation/avfoundation/capture-setup)
- **iOS.** The Swift capture session runs inside the app. A local socket pair carries commands and bounded RGBA frames. The camera's buffers are read at the size and row stride each one comes with, which can differ from the mode's; see [Frame size](https://nimbleterminal.github.io/ntcamera/docs/guide/ios/#frame-size).
- **Windows.** Initialize COM and Media Foundation in the worker, select an authorized video device by symbolic link and use an asynchronous Source Reader. Copy a bounded sample respecting stride and media-type changes. The same decoder interface can then publish RGBA. The released ntconfine Windows launcher has pipe transport and lacks OS policy enforcement. A confined native backend depends on Windows confinement support. [Microsoft capture guide](https://learn.microsoft.com/en-us/windows/win32/medfound/audio-video-capture-in-media-foundation)

Two protocol questions remain for broader device support. Should ntmediabox define typed capture options and report the negotiated mode and device ID? Should frames include acquisition timestamps or configurable pacing for cameras above 30 Hz? The existing `Seq` reports delivery order and `Gen` identifies a command generation. Neither measures the sensor's capture time.

## Validation

Run `task ci` for formatting, vet, tests, and cross-builds. The individual native and WASM test commands are below.

The [guide](https://nimbleterminal.github.io/ntcamera/docs/) is a Hugo site in `docs/hugo`, with its theme as a git submodule. `task docs:hugo:serve` serves it while editing, and `task site` builds what GitHub Pages publishes: Camera Lab, the camera page and the guide. Both need the extended build of Hugo.

```sh
go test -race ./...
GOOS=js GOARCH=wasm go test -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./browser
```

The default tests use an in-memory media connection, packed scanlines, and a mock browser media stream. On Linux with Landlock, run the opt-in capture test against a physical camera or a V4L2 virtual device producing the selected mode.

```sh
task test-linux-camera MODE=video0.YUYV.640x480
```

On a Mac, `task test-macos-worker` builds the app and checks the signed worker handshake, paused state and camera permission read under ntconfine. To request camera permission and receive two 640×480 RGBA frames, run `task test-macos-camera`. Both checks use the terminal. The hardware check discards the frames after validating their size. `task test-macos-pause`, and `task test-linux-pause` on Linux, pause and play the camera through the worker in its own process, the second time with a frame held across `Pause` and `Play` so that the frame taken before the `Pause` arrives after `Play`. They fail if `Play` leaves `Gen` unchanged, if a frame of an older generation reaches the callback after it, if no frame comes within 10 seconds, or if a frame after it is byte-identical to one from before the `Pause`, compared by hashes kept in memory. Keep the lens uncovered and the room lit. `task test-macos-pause` passed at `9898dd5` with a MacBook Pro's built-in camera on macOS 27.2.1; `task test-linux-pause` has not run yet. [macOS](https://nimbleterminal.github.io/ntcamera/docs/guide/macos/#check-it)

## License

Neomantra Corp. licenses ntcamera’s own source under MIT. The standalone `ntcamera/browser` package imports only the Go standard library. [MIT license](LICENSE)

Native capture uses ntmediabox and ntconfine. Both offer AGPL-3.0-only with the NimbleTerminal Open-Source Linking Exception, or a Neomantra commercial license. The exception covers qualifying local CLI and desktop use on the end user’s own device. Hosted services and closed-source commercial products using the native stack must comply with the applicable AGPL terms or obtain a commercial license. [ntmediabox license](https://github.com/NimbleTerminal/ntmediabox/blob/v0.2.0/LICENSE) · [ntconfine license](https://github.com/NimbleTerminal/ntconfine/blob/v0.3.0/LICENSE)

For native redistribution, run `GOARCH=amd64 task package-linux` or `GOARCH=arm64 task package-linux`. The archive in `bin/` includes the picker, worker, and confinement stage, ntcamera’s MIT license, and the dependency licenses, linking exceptions, and notices.
