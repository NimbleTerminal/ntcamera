# ntcamera

`nimbleterminal.dev/ntcamera` gives a Go host live RGBA frames from an OS-confined camera helper. A Bubble Tea application can use the same ntmediabox frame and status callbacks it uses for other media. Browser applications import `nimbleterminal.dev/ntcamera/browser` to capture through the browser permission prompt.

| Target | Capture support |
| --- | --- |
| Linux amd64, arm64 | Pure-Go V4L2, single-planar MMAP, progressive YUYV and UYVY |
| js/wasm | Video-only `getUserMedia`, detached video element, bounded RGBA canvas readback |
| macOS, Windows | Native backend design below. `Start` returns `ErrUnsupported` for a valid mode. |

The root package owns the host API and media decoder. `cmd/ntcamera-worker` is the worker entry point, `internal/v4l2` owns Linux capture, and `browser` can be imported independently on js/wasm.

## Native host

Build the two static executables on Linux and install them beside the host. Explicit absolute paths can also be supplied in `WorkerConfig`.

```sh
CGO_ENABLED=0 go build -o ./bin/ntcamera-worker ./cmd/ntcamera-worker
CGO_ENABLED=0 go build -o ./bin/ntconfine-stage nimbleterminal.dev/ntconfine/cmd/ntconfine-stage
```

This example returns after receiving the first frame. A continuous consumer keeps the select in its update loop. In a TUI, hand frames to the UI through a bounded channel or a latest-frame slot. Callbacks run on the ntmediabox reader goroutine.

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

## Media protocol

ntcamera uses the v0.2.0 media protocol unchanged. The helper calls `ntmediabox.Serve` with a decoder factory. The client sends controls on fd 3 and receives interleaved status changes and pushed RGBA frames on the same connection.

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

`Serve` polls the decoder at 30 Hz. A nonblocking dequeue returns no pixels when there is no sample. A successful dequeue produces tightly packed RGBA8 and the protocol adds command generation and frame sequence. Hosts that reopen a mode or stop should discard queued frames with an old `Gen`. Transport bounds and terminal-string sanitization stay in ntmediabox. The wire ceiling is 4096 pixels per side. [Media protocol source](https://github.com/NimbleTerminal/ntmediabox/blob/v0.2.0/pkg/mediabox/mediaproc.go)

## Linux device access

The host opens exactly `/dev/videoN` with read/write access, nonblocking I/O, close-on-exec and no symlink following. It checks the open descriptor for a video4linux character device (major 81). `StartMediaHelper` passes it via `HelperConfig.ExtraFiles` and the host closes its copy after launch. All V4L2 ioctls, MMAP and pixel conversion take place inside the helper.

| Launch setting | Value |
| --- | --- |
| `Policy.ExecPaths` | Verified static worker executable |
| `Policy.ReadPaths`, `Policy.WritePaths` | Empty |
| `Policy.AllowUnsandboxed` | False |
| `HelperConfig.ExtraFiles[0]` | Authorized camera, inherited as fd 4 after the protocol socket |

Landlock associates `LANDLOCK_ACCESS_FS_IOCTL_DEV` with the device descriptor at open time. The inherited descriptor carries the host's access to that camera. The confined worker can issue device ioctls on it, including operations beyond the capture subset used here. Access to a camera driver is part of the trust decision when selecting a device. [Landlock file descriptor access rights](https://docs.kernel.org/userspace-api/landlock.html)

For a future worker that opens device paths itself, ntconfine would need a per-device policy grant for `READ_FILE | WRITE_FILE | IOCTL_DEV` on the exact character node, with ABI 5 or newer for ioctl mediation. v0.2.0's read and write path lists cannot express that grant. The descriptor approach works with the released API. [ntconfine stage](https://github.com/NimbleTerminal/ntconfine/blob/v0.2.0/confine_linux.go)

`internal/v4l2` implements QUERYCAP, S_FMT, REQBUFS, QUERYBUF/MMAP, QBUF, STREAMON, DQBUF and STREAMOFF. It checks the negotiated layout, mapping sizes, returned index and bytes used before sampling a frame. It respects padded scanlines and requeues buffers after copying. Four mappings of at most 64 MiB each bound device buffer use. The converter handles BT.601 and BT.709 Y′CbCr matrices at full or limited range. Cameras requiring MJPEG, multi-planar capture, or other colorimetry need an additional backend mode. [V4L2 streaming I/O](https://docs.kernel.org/userspace-api/media/v4l/mmap.html)

## Browser

Call `browser.Open` in a goroutine from a user-initiated action on a secure origin. Supply a browser device ID to select a particular camera or leave it empty for the browser default. Width and height are acquisition preferences and hard output bounds. Poll `Frame` from the UI tick. It returns an owned image for a new playback time, nil while waiting, or EOF when the stream ends. Close the camera when hiding or removing the source. Cancellation during a permission prompt also disposes of a late grant. [Media Capture and Streams](https://www.w3.org/TR/mediacapture-streams/)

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

## Native backend designs

- **macOS.** Use an AVFoundation worker with a host-authorized capture device unique ID. Configure an `AVCaptureSession` with a video device input and an `AVCaptureVideoDataOutput` delegate on a serial queue. Retain at most one latest sample, respect the CVPixelBuffer row stride, and convert BGRA to RGBA for `Frame`. Test permission attribution, the camera usage description and the exact camera service grants in the signed host/helper deployment before enabling this backend under ntconfine. [AVFoundation capture setup](https://developer.apple.com/documentation/avfoundation/capture-setup)
- **Windows.** Initialize COM and Media Foundation in the worker, select an authorized video device by symbolic link and use an asynchronous Source Reader. Copy a bounded sample respecting stride and media-type changes. The same decoder interface can then publish RGBA. The released ntconfine Windows launcher has pipe transport and lacks OS policy enforcement. A confined native backend depends on Windows confinement support. [Microsoft capture guide](https://learn.microsoft.com/en-us/windows/win32/medfound/audio-video-capture-in-media-foundation)

Two protocol questions remain for broader device support. Should ntmediabox define typed capture options and report the negotiated mode and device ID? Should frames include acquisition timestamps or configurable pacing for cameras above 30 Hz? The existing `Seq` reports delivery order and `Gen` identifies a command generation. Neither measures the sensor's capture time.

## Verification

Run `task ci` for formatting, vet, tests, and cross-builds. The individual native and WASM test commands are below.

```sh
go test -race ./...
GOOS=js GOARCH=wasm go test -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./browser
```

The default tests use an in-memory media connection, packed scanlines, and a mock browser media stream. On Linux with Landlock, run the opt-in capture test against a physical camera or a V4L2 virtual device producing the selected mode.

```sh
NTCAMERA_TEST_MODE=video0.YUYV.640x480 \
NTCAMERA_TEST_WORKER="$PWD/bin/ntcamera-worker" \
NTCAMERA_TEST_STAGE="$PWD/bin/ntconfine-stage" \
go test -run '^TestConfinedCamera$' -count=1 .
```

## License

Neomantra Corp. licenses ntcamera’s own source under MIT. The standalone `ntcamera/browser` package imports only the Go standard library. [MIT license](LICENSE)

Native capture uses ntmediabox and ntconfine. Both offer AGPL-3.0-only with the NimbleTerminal Open-Source Linking Exception, or a Neomantra commercial license. The exception covers qualifying local CLI and desktop use on the end user’s own device. Hosted services and closed-source commercial products using the native stack must comply with the applicable AGPL terms or obtain a commercial license. [ntmediabox license](https://github.com/NimbleTerminal/ntmediabox/blob/v0.2.0/LICENSE) · [ntconfine license](https://github.com/NimbleTerminal/ntconfine/blob/v0.2.0/LICENSE)

For native redistribution, run `GOARCH=amd64 task package-linux` or `GOARCH=arm64 task package-linux`. The archive in `dist/` includes both executables, ntcamera’s MIT license, and the dependency licenses, linking exceptions, and notices.
