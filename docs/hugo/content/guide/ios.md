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

To build the Swift bridge by itself, for example from an app's own build script that runs `go` separately, pass `--bridge` and an output path. The wrapper compiles the bridge for the selected SDK, copies it there, runs no `go` command, and prints the archive's absolute path as the only line on standard output:

```sh
bridge=$(IOS_SDK=iphonesimulator sh "$ntcamera_dir/scripts/ios-go.sh" --bridge build/iphonesimulator/libNTCameraCapture.a)
```

Without a path it uses `IOS_BRIDGE_OUT`, or else `build/<sdk>/libNTCameraCapture.a` under the current directory. A path that is an existing directory gets `libNTCameraCapture.a` inside it. In an ntcamera checkout, `task ios-bridge SDK=iphonesimulator` does the same into `bin/ios/<sdk>/`, and `task ci` checks both SDKs.

Add **both** archives to the Xcode target’s link phase, built from the same ntcamera revision: when the call between them changes it changes its name, so an archive from another revision fails to link. Import the generated `libapp.h` for your Go entry points. Link AVFoundation, CoreMedia, CoreVideo, Foundation and UIKit. The Swift bridge reads the interface orientation from UIKit for upright frames. If the app or another dependency uses Go’s native DNS resolver, also link `libresolv`. Build with the Swift runtime available at final link. For the simulator, use `IOS_SDK=iphonesimulator` and a separate output directory for both archives and the header.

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

### Cameras before permission

Whether `ListDevices` lists the cameras before the user has been asked for the camera is **not yet settled on a device**. What is known:

- **From the code.** `ListDevices` asks AVFoundation's discovery session for the video cameras, in the app's process. It does not ask for permission, does not read it, and opens no camera. Nothing in ntcamera makes the list depend on the permission; whether iOS hides cameras from discovery until the user has answered is up to iOS.
- **From the Simulator.** The list is empty whatever the permission, because the Simulator has no camera, so it says nothing about this. It does show that listing leaves the permission as it was and shows no prompt.
- **From the earlier device runs.** Discovery listed the cameras, but those runs did not record the permission at the time, so they do not settle it either.

The safe order is to ask first: call `RequestPermission` while the program loads, then list and pick. A program that must list before asking can fall back like this when the list is empty:

```go
devices, err := ntcamera.ListDevices()
if err == nil && len(devices) == 0 {
	// Perhaps iOS lists no camera until the user has answered.
	if p, _ := ntcamera.CameraPermission(); p == ntcamera.PermissionNotAsked {
		var answer ntcamera.Permission
		answer, err = ntcamera.RequestPermission(ctx)
		if err == nil && answer == ntcamera.PermissionGranted {
			devices, err = ntcamera.ListDevices()
		}
	}
}
front, ok := ntcamera.FindDevice(devices, ntcamera.PositionFront)
if err != nil || !ok {
	// Listing or asking failed, there is no front camera here, or the
	// camera was refused: show a stand-in.
}
```

An empty list once the permission is granted means there is no camera, as in the Simulator. Camera Check settles the question on a device: run it on a fresh install with `--expect-permission "not asked"`. Its log then says `discovery before permission: N cameras listed before the user was asked`, or fails with `no cameras listed on a device before the user was asked`. Adding `--ask` also lists again after the answer.

## Upright and mirrored frames

By default a frame arrives as the camera's sensor gives it: landscape, and on an upright phone or tablet turned a quarter from the picture you would show. To have frames delivered upright and, for the front camera, mirrored, start the session with options:

```go
devices, err := ntcamera.ListDevices()
front, ok := ntcamera.FindDevice(devices, ntcamera.PositionFront)
// ListModes and ChooseMode for front.ID as above, then:
session, err := ntcamera.StartSessionWithOptions(ntcamera.WorkerConfig{}, mode, ntcamera.SessionOptions{
	Output:  image.Pt(1280, 1280), // bounds the longer side, whichever way the frame turns
	Upright: true,
	Mirror:  front.Position == ntcamera.PositionFront,
}, onStatus, onFrame)
```

- **`Upright`** turns each frame so it is upright for the app's interface orientation at the moment the frame was taken, not for gravity: a portrait-only app held sideways gets frames upright for its portrait interface. The turn is applied while the frame is sampled, so a frame and its turn always agree. Where the turn comes from is below. A frame's shape follows the camera's buffer turned upright, so it is usually portrait in a portrait interface and landscape in a landscape one, but a camera that delivers another shape (see [Frame size](#frame-size)) gives frames of that shape, upright. Its width and height can change when the interface turns, so size a texture from each frame.
- **`Mirror`** flips every frame left to right after it is turned, as a mirror shows a face. Set it for a front camera.
- **`Output`** bounds the frame as `StartSession`'s box does. A turned frame must fit the box, so pass a square to bound the longer side whichever way the frame turns. An empty `Output` with `Upright` is a square whose side is the capture size's longer side, so frames of the capture size arrive whole. An empty `Output` without `Upright` is the capture size itself. Either way the default box can shrink a frame: a camera that delivers larger buffers than its mode's (see [Frame size](#frame-size)) has them scaled down to fit, and without `Upright` a buffer with its sides swapped is scaled down to fit the mode's shape, so a 720×1280 buffer in a 1280×720 box arrives as 405×720. Pass a square as large as the frames you want to keep them whole.

The interface orientation is the foreground window scene's, read on the main queue without blocking capture. Each time the camera starts, the last reading is dropped and a fresh one is asked for. Until the main queue answers, upright frames from a front or back camera are dropped rather than turned with a guess, so the first frame can come one main-queue turn later. An app that blocks its main thread while it waits for that first frame waits forever. After the interface turns, a frame can be sampled with the previous orientation for up to one frame. When the app has no window scene, and in a process that is not an app, frames are turned as for portrait.

The capture code also sets the video connection to deliver the sensor's own buffer: mirroring off, and on iOS 17 and later a rotation angle of zero. The turns below and `Mirror` rely on that. On iOS 17 and later, should a buffer arrive turned all the same, the capture code reads the connection's angle with each buffer and turns it back first. On iOS 16 the rotation is neither set nor read, and counts as zero: the capture code relies on the connection's default. Apple's header documents that default as zero, the sensor's own orientation, on every device before the Spring 2024 iPads, which cannot run iOS 16.

How much to turn depends on how the camera is mounted, which only AVFoundation knows: its documentation says some cameras are upright with the device in portrait and others in landscape. For a front or back camera:

- **iOS 27 and later: the rotation coordinator.** The turn is AVFoundation's rotation coordinator's angle that makes the camera's frames upright for the interface orientation (`videoRotationAngleRelativeToDeviceOrientation`), read on the main queue with the interface orientation. It knows how the camera is mounted and does not follow gravity. It needs the Swift bridge built with the iOS 27 SDK, which comes with Xcode 27: a bridge built with Xcode 26 cannot read the angle, so its frames are turned by the table on every version, and `CaptureInfo()` reports `TurnTable`. Apple documents it as static, independent of how the device is held, so nothing has to settle after the coordinator is made; the capture code reads it afresh for each frame all the same. `session.CaptureInfo()` reports `TurnSource` as `TurnInterfaceAngle`.
- **iOS 16 to 26: the fixed table.** The table below gives the turn, as it always has, and `CaptureInfo()` reports `TurnTable`. The coordinator gives only a horizon-level angle on those versions (from iOS 17), which follows gravity rather than the interface, so it does not set the turn. The table is right for cameras mounted as phones long had them, and wrong for a camera mounted otherwise, such as the iPhone 17 Pro Max's front camera, whose buffer comes upright in a portrait interface: with the table a person saw its picture turned a quarter turn counterclockwise on iOS 27.2.1 (at `65185e7`); in a later run on iOS 27.2.1 the table's turn for it differed from the coordinator's by a quarter turn in each orientation tried; and by reading it comes the same way on iOS 26.

An interface angle counts only if it is within ten degrees of a quarter turn; one that is not, or not a finite number, falls back to the table, and `CaptureInfo()` then reports `TurnTable` on iOS 27 too.

**No device on iOS 16 to 26 has been tried.** Upright and mirrored frames have been tried on a device only on one iPhone 17 Pro Max with iOS 27.2.1; see [Hardware verification](#hardware-verification). With the table, a person saw its front camera's picture turned a quarter turn counterclockwise. With the coordinator, a person saw the back and the front camera's pictures upright in portrait, with the top of the phone on the left, with it on the right, and in portrait again, and saw a right hand on the right with both cameras, so `Mirror` gave the front camera a mirror's picture. In that run the table's turn agreed with the coordinator's at every pose for the back camera, and differed by a quarter turn at every pose for the front camera. Not tried on a device: an iPad, portrait upside down, and external cameras. On iOS 16 to 26 the table's turns are checked by unit tests only, against Apple's image orientations and the coordinator's angles for cameras mounted as phones long had them, and nothing on those versions has been seen on hardware. A program that needs upright frames from a particular camera on those versions should check them on that device, and can log `session.CaptureInfo().TurnSource` to see which rule turned each frame.

To see what a camera delivers and how its frames were turned, call `session.CaptureInfo()`, for example once a second while frames come, and log what it returns. It is for diagnosis, and what it holds may change between versions. It holds numbers only: the buffer's size and pixel format as delivered, the connection's turn, the coordinator's angle for the interface and horizon-level angle as read (-1 where none was read, -2 where one was not a finite number, reported whether or not they set the turn), the interface orientation (-1 while not yet read, for an upright frame from an external camera, which does not wait for it), and the quarter turns given with where they came from (`TurnInterfaceAngle`, `TurnTable` or `TurnNone`). It reports nothing before the first frame, from `Pause` or `Stop` until `Play`, after `Play` or `Reconfigure` until a frame of the new run (one the capture code took after it had handled every such call, so not one taken before that arrives after the call returns), and on other platforms than iOS and iPadOS. After a failure it keeps the last frame's numbers until `Reconfigure`. The synthetic camera reports what an external camera's frames would: its buffer at the mode's size in `BGRA`, not turned, with no angle read.

| Interface orientation | Back camera | Front camera |
| --- | --- | --- |
| Portrait | 1 quarter turn clockwise | 1 quarter turn clockwise |
| Landscape right (top of the device on the left) | none | half turn |
| Landscape left (top of the device on the right) | half turn | none |
| Portrait upside down | 3 quarter turns clockwise | 3 quarter turns clockwise |

The table follows Apple's image orientations for the back and front cameras of phones mounted as they long were, before mirroring, and agrees with the coordinator's angles for such cameras. It is wrong for a camera mounted otherwise, such as the front camera of an iPhone 17 Pro Max, whose buffer comes upright in a portrait interface: no turn was applied to it there and a person saw the picture upright (see [Hardware verification](#hardware-verification)). On iOS 27 and later the coordinator's angle is used instead. That phone's back camera is mounted as the table assumes: in the same run the table's turn for it matched the coordinator's in each orientation tried. External cameras are left as they are, since they do not turn with the screen.

On a 1080p frame, turning costs nothing measurable over the plain conversion on an M-series Mac, about 4 ms either way. Mirroring is a second pass over the delivered frame on the host.

## Frame size

A mode names the size the camera is asked for. On macOS the video output is told to deliver that size and scales to it. On iOS and iPadOS it is told only the pixel format: it delivers the camera's buffers as AVFoundation makes them. Apple's documentation says that is the active format's size "in most configurations", and that for a format with dynamic aspect ratios, on iOS 26 and later, it is the camera's dynamic dimensions instead. So the capture code reads each buffer at the width, height and row stride it came with, whatever the mode, and fits it into the output box as it would a buffer of the mode's size. A frame can therefore have another size or shape than the mode's, have its sides swapped, or change size from one frame to the next. Size a texture from each frame. Until this change, a buffer of any size but the mode's failed the session with `AVFoundation returned an unexpected pixel layout`.

Of the camera's formats with the mode's size, the capture code takes an 8-bit 4:2:0 one before any other, such as a RAW format whose buffers might never come in BGRA. On macOS it takes the first format of that size, as before.

A buffer the capture code cannot read fails the session: `Failed`, with an error that names the fault and gives its numbers, never anything from the picture. Each begins as below, and each also gives the size asked for and the size delivered.

| Fault | The error begins | It also gives |
| --- | --- | --- |
| A pixel format other than BGRA | `ntcamera: AVFoundation delivered pixel format '420f', not 'BGRA'` | |
| A side of zero or over 16384 pixels | `ntcamera: AVFoundation delivered an unusable buffer size` | the pixel format |
| Rows shorter than their pixels, a buffer short of its rows, or over 256 MiB | `ntcamera: AVFoundation delivered an unusable row stride` | the pixel format, bytes a row and bytes in all |
| The read lock failed | `ntcamera: AVFoundation could not lock the camera buffer for reading` | the pixel format and the `CVReturn` |
| No base address | `ntcamera: AVFoundation gave no address for the camera buffer` | the pixel format |
| A connection turned by other than quarter turns (iOS 17 and later) | `ntcamera: AVFoundation turned the camera buffer by` and the degrees, or `by an angle that is not a finite number` | the pixel format |

A pixel format is written as its four characters, or in hexadecimal when they are not printable. For example: `ntcamera: AVFoundation delivered pixel format '420f', not 'BGRA' (asked for 1280x720, delivered 1280x720)`.

Checked by tests on a Mac with stand-in buffers: buffers as asked, with their sides swapped, four by three, square, smaller and larger, with padded rows, a size that changes from buffer to buffer, a connection that turned the buffer, each fault above, and a session that plays on through buffers of other sizes and fails, saying why, on a pixel format it cannot read. The bytes read are the delivered rows only, and nothing panics. On a device, one iPhone 17 Pro Max's front camera, which failed before this change, delivered frames for 40 s with no error after it, at `65185e7`. At `9898dd5` Camera Check logged that camera's buffers, on iOS 27.2.1, in its 1280×720 mode: the video output said it delivers 720×1280, and the buffers came 720×1280, the mode's sides swapped, and arrived as 720×1280 frames with no error. In the same runs the front camera of an iPad Pro 13-inch (M5), with iPadOS 27.2.1, delivered 1280×720 in its 1280×720 mode, and in a later run the iPhone's back camera delivered 1280×720 in its own. A buffer whose size changes during a session has been tried only with stand-ins. See [Hardware verification](#hardware-verification).

### The front camera's changing shape on recent phones

On iOS 26 and later a camera format can list *dynamic aspect ratios* (1:1, 16:9, 9:16, 4:3 and 3:4), which let an app change the shape of the camera's picture without changing the format, and Center Stage can pan and zoom to keep people in frame. ntcamera asks for neither: it never sets a dynamic aspect ratio, never starts the smart framing monitor that recommends one, and never changes who controls Center Stage or whether it is on.

What a session gets by default, as read in the AVFoundation headers of the iOS 27.2 SDK (`AVCaptureDevice.h` and `AVCaptureVideoDataOutput.h`), not seen on a device:

- **The format's first aspect ratio.** A camera's `dynamicAspectRatio` "is initialized to the first `AVCaptureAspectRatio` listed in the device's activeFormat's `supportedDynamicAspectRatios`", and is nil for a format that lists none. `setDynamicAspectRatio(_:completionHandler:)` is "the only way of setting" it, and needs the camera locked for configuration; ntcamera never calls it, and locks the camera only to set the active format. So a session on such a format gets the ratio the format lists first, and nothing in ntcamera changes it while the session runs. The headers do not say which ratio a given camera lists first.
- **Buffers of that shape.** A camera's `dynamicDimensions` are "the output dimensions of the video buffer based on the device's dynamic aspect ratio", and zero for a format with none. Otherwise the video output delivers buffers of the active format's size "in most configurations". ntcamera turns off the output's own sizing and preview-sized buffers and, on iOS, does not tell it a size. So by reading, a buffer can come at another size and shape than the mode's: for a format whose first ratio is 9:16 or 3:4, a portrait buffer for a landscape mode. That is not the only way: the one portrait buffer for a landscape mode seen on a device came from a format that listed no dynamic aspect ratios (below).
- **Center Stage is the person's.** Unless an app takes control of it, which ntcamera does not, the person can turn Center Stage on or off in Control Center while the app uses the camera. While it is active, "the field of view may pan, tighten or widen as needed", and the zoom and frame-rate ranges narrow. The headers do not say that it changes the buffer's size.

What a program gets, whatever arrives: frames made from the buffers as they come, at their own size and shape, fitted whole into the output box with their shape kept, and with `Upright` turned by the rule in [Upright and mirrored frames](#upright-and-mirrored-frames) from the buffer as it came. ntcamera does not crop a native frame: `SessionOptions` has no aspect to crop to (the browser package's `Options.Aspect` does crop), so a buffer of another shape gives frames of that shape, which can differ from the mode's and from one mode to another. Size textures from each frame, pass a square `Output` as large as the frames you want, and log `session.CaptureInfo()` to see the buffer size a camera delivers.

If the shape changes during a session, with no call from the program, each frame still reaches the frame callback as a new picture of its own size, mirrored and turned at that size. `FrameInto` gives the picture the new frame's bounds, stride and length and writes every pixel inside them, so no row of the old shape is left in the picture. It never writes past the picture's length, a larger frame gets new memory, and the bytes between a smaller frame's length and the old one keep what they held, so read the picture through its bounds, not through a slice kept from before the call. Checked on a Mac with a stand-in backend whose frames change size with no command, through the callback and `FrameInto` with and without a callback and `Mirror`, and in the browser package with a mock video that changes size, through `Frame` and `FrameInto`.

On hardware, the runs in [Hardware verification](#hardware-verification) are all there is for this camera, the front camera of one iPhone 17 Pro Max with iOS 27.2.1: before frames came at the size the camera delivers, the session failed about a second after it opened with `AVFoundation returned an unexpected pixel layout` (at `b74ef50`); after that, frames came for 40 s with no error, and a person saw the picture a quarter turn counterclockwise with the fixed turn table (at `65185e7`); in a later run a person saw it upright with the turn from the rotation coordinator (the iOS 27 path); and at `9898dd5` Camera Check logged it in its 1280×720 mode. That run saw a buffer of another size than the one asked for: the video output said it delivers 720×1280, and the buffers and the frames came 720×1280, the mode's sides swapped, with no error. It also saw that the format listed no dynamic aspect ratios and none was current, and that Center Stage was neither enabled nor active. So no dynamic aspect ratio was in effect and Center Stage was off, and neither made that buffer portrait; what did, the run does not say. A later `--rotation` run, with the code as at `09cd8dd`, saw the same: 720×1280 buffers in that mode in every orientation tried, and in a portrait interface, with no turn applied, a picture a person saw upright, so the buffer comes upright in portrait, as was worked back from `65185e7`. Still inferred, not seen: that a buffer of another size caused the failure at `b74ef50`, since that error covered several faults, though it agrees with what the camera has since delivered. Not yet seen on a device: a format that lists dynamic aspect ratios, which one such a format lists first, Center Stage turned on, and a ratio that changes while a session runs.

The iPad Pro 13-inch (M5) with iPadOS 27.2.1 is the only other device whose front camera has been logged. In the same runs, its front camera in its 1280×720 mode delivered 1280×720 buffers, as asked, from a format that listed no dynamic aspect ratios, with Center Stage neither enabled nor active. On both devices the logs read a camera's dynamic dimensions as its format's own size where the format listed no dynamic aspect ratios, where the header says they are zero: on the iPad 1280×720 for the front camera and 640×480 for the default camera in its 640×480 mode, and on the iPhone, in the `--rotation` run, 1280×720 for the back and front cameras in their 1280×720 modes, for the front camera against 720×1280 buffers.

Camera Check logs, as each session starts, the active format, its dynamic aspect ratios and which one is current, the dynamic dimensions, and whether Center Stage is enabled and active, which settles these for a given camera.

## Frame rate and memory

The capture code samples the camera at most 30 times a second, and every frame it delivers to the frame callback is a new picture that the program owns: it can keep it, hand it to another goroutine, or upload it later without copying it. A session with no callback, read through `session.FrameInto`, takes no such picture for each frame (see below). A 720×1280 frame is 3.7 MB. A program that uses fewer frames than that, such as one that redraws a scene 15 times a second, sets `MaxFrameRate`:

```go
session, err := ntcamera.StartSessionWithOptions(ntcamera.WorkerConfig{}, mode, ntcamera.SessionOptions{
	Output:       image.Pt(1280, 1280),
	Upright:      true,
	Mirror:       true,
	MaxFrameRate: 15,
}, onStatus, onFrame)
```

- On iOS and iPadOS the capture code skips a frame over the cap before it converts it, so a skipped frame costs no conversion, no copy and no memory. On Linux and macOS the worker runs in another process and cannot be told the cap: it still converts and sends every frame, and the host drops those over the cap as they arrive.
- The cap is an average over the capture code's 30-a-second tick. Frames are dropped, never delayed or queued. A cap of 15 delivers every other tick; a cap of 20 delivers two ticks in three, so two frames can be a thirtieth of a second apart. The first frame after `Play` resumes a paused session, and the first frame of a new mode from `Reconfigure`, come at once: the capture code starts its gate afresh when the camera starts, and on Linux and macOS the host's gate starts afresh on `Play` and on a new generation.
- On ticks the cap skips, the capture code still asks AVFoundation whether the session is running, so a camera that stops by itself is noticed within a thirtieth of a second, whatever the cap, and reads `Failed` a tick later, when the status goes out.
- A negative, infinite or NaN rate, or one below one frame an hour, is an error from `StartSessionWithOptions`. Zero means no cap.

A delivered frame took three frame-sized buffers: the conversion from the camera's buffer, the message that carries it to the host, and the host's picture. The conversion reuses its buffer from frame to frame. With ntmediabox v0.4.0 the message is written without a buffer of its own, and a session with no frame callback borrows one picture from ntmediabox for every frame, so a program that takes frames only through `session.FrameInto` allocates no memory the size of a frame for each; with a callback, each frame is still a new picture that the callback owns. See [FrameInto](../native/#frameinto-the-newest-frame-into-your-picture). Measured on a Mac by a test on the synthetic camera, whose capture code runs in the program's process as AVFoundation's does: under a kilobyte allocated a 640×480 frame without a callback, and one picture a frame with one. Not measured on a device. By arithmetic: with a callback, at 30 frames a second, one 3.7 MB picture a frame for 720×1280 comes to about 110 MB allocated a second, and with a cap of 15 to about 55 MB; with ntmediabox v0.3.0 and no reuse it was three buffers a frame, about 330 MB.

Checked by tests on a Mac with stand-in cameras: the cap's average and its handling of a late tick or a gap, that a capped session asks its camera for no more frames than it delivers, and that the reused buffer gives the same pixels with no allocation per frame. On a device, the plain Camera Check run counts the frames from the default camera over three seconds uncapped and capped at 10, and fails unless the capped count is 24 to 32 and below the uncapped one. At `9898dd5` it counted 72 uncapped and 30 capped on an iPhone 17 Pro Max with iOS 27.2.1, and 71 and 30 on an iPad Pro 13-inch (M5) with iPadOS 27.2.1; each of the iPad's two `--multitask` runs, and the iPhone's `--rotation` and `--app-switch` runs, counted 72 and 30. The rest is checked on a Mac only.

## Pause, stop and the camera indicator

`Pause`, `Stop` and `Close` stop the AVFoundation capture session before the worker reports the new state. The app's capture code handles commands in order. For each of these it removes its frame callback and calls `AVCaptureSession.stopRunning`, which returns once the session has stopped. Then it drains the frames in flight and drops the session. Only then does it send a status, within a thirtieth of a second. `Close` returns after the capture code has finished. So a `Paused` status sent in answer to `Pause`, or an `Idle` status sent in answer to `Stop`, means the capture session is not running.

Which status answers the call:

- `Stop` starts a new generation. `session.State()` reads `Loading` from the call until the worker reports for it, so `Idle` with the new `Gen` always answers `Stop`.
- `Pause` keeps the generation, and `Play` after `Pause` starts a new one, so within a generation nothing turns the camera on again once it is paused. A `Paused` status with the session's `Gen` therefore means the capture session is not running, whether it answers a `Pause` or a mode loaded paused. A session that has failed stays `Failed` through `Pause`.
- After `Play`, `session.State()` reads `Loading` while the camera starts, until `Playing` arrives.
- A frame the capture code took before it handled the `Pause` carries the generation before the `Play`, and the session does not deliver it after. See [Frames from before a pause](../sessions/#frames-from-before-a-pause).

iOS draws the camera indicator itself and turns it off a moment after the session stops. `TestIOSStopsCapture` in Camera Check checks that the session had stopped by the time `Paused` and `Idle` arrived, measures how long that took from the call, and asks the person to watch the indicator. Between its `Pause` and its `Stop` it also calls `Play`, then pauses and plays again with a frame held in the frame callback across the two calls, so that the frame the capture code took before the `Pause` reaches the session after `Play`. It checks each new run on the device's camera by generation and by picture, and logs whether `State` read `Loading` before `Playing` without failing on it. See [Run Camera Check on a device](#run-camera-check-on-a-device).

It passed on an iPhone 17 Pro Max with iOS 27.2.1 and an iPad Pro 13-inch (M5) with iPadOS 27.2.1, from the default camera at 640×480, in the runs recorded in [Hardware verification](#hardware-verification): the plain run on each at `9898dd5`, on the iPad again within each `--multitask` run, at `9898dd5` and `09cd8dd`, and on the iPhone again within its `--rotation` and `--app-switch` runs, with the code as at `09cd8dd`. Every `Paused` and `Idle` arrived with the capture session already stopped. After the first `Play`, the one the log times, `State` read `Loading`, then `Playing`. After each `Play`, `Gen` changed, the first frame was of the new generation, the frame callback got no frame of another, no picture was byte-identical to one from the second before the `Pause`, and `FrameInto` gave none from before the `Pause`. In each held cycle one or two frames taken between the held frame and the first after `Play` did not reach the callback, so a frame was on its way across the `Pause` and `Play`. The times for `Paused` and `Idle` are from the call, the first frame's from the start of the session, and the rest from the return of `Play`:

| Run | `Paused` | `Idle` | First frame | `Playing` after `Play` | First frame after `Play`, then after the held `Play` | Frames that did not reach the callback |
| --- | --- | --- | --- | --- | --- | --- |
| iPhone 17 Pro Max, plain run | 119 ms | 110 ms | 206 ms | 290 ms | 304 ms, 382 ms | 2 |
| iPad Pro 13-inch (M5), plain run | 97 ms | 107 ms | 270 ms | 224 ms | 231 ms, 248 ms | 2 |
| iPad, first `--multitask` run | 78 ms | 82 ms | 236 ms | 217 ms | 235 ms, 249 ms | 1 |
| iPad, second `--multitask` run (`09cd8dd`) | 89 ms | 95 ms | 236 ms | 219 ms | 224 ms, 216 ms | 2 |
| iPhone, `--rotation` run (`09cd8dd`) | 133 ms | 139 ms | 203 ms | 283 ms | 285 ms, 345 ms | 2 |
| iPhone, `--app-switch` run (`09cd8dd`) | 102 ms | 120 ms | 206 ms | 277 ms | 279 ms, 382 ms | 2 |

So `Paused` and `Idle` came 78 to 139 ms after the call, and a camera turned on again by `Play` gave its first frame 216 to 382 ms after it, against 203 to 270 ms after the session first started. How soon the indicator goes out is not checked: no one reported what it did.

## App switching and multitasking

iOS can take the camera from a session without the app asking. This happens when the app goes to the background, when another app uses the camera, and on an iPad when another app shares the screen in Split View, Slide Over or Stage Manager. AVFoundation calls this an interruption. Reading the code, a program sees this:

| What happens | What the session reports | `session.Interruption()` |
| --- | --- | --- |
| iOS interrupts the session | `Playing`, with no frames. No status change and no failure. | Why, within a thirtieth of a second: `InterruptedInBackground`, `InterruptedByAnotherApp`, `InterruptedByMultitasking`, `InterruptedBySystemPressure`, or `InterruptedOther` |
| The interruption ends | Frames return by themselves, without `Play`. | `NotInterrupted` |
| The program called `Pause` meanwhile | `Paused`. Frames return only after `Play`. | `NotInterrupted`, as for every session that is not `Playing` |
| The session stops with an error instead | `Failed`, matching `ErrDeviceUnavailable`, with the text `the capture session stopped`. `Reconfigure` with the mode starts it again. | `NotInterrupted` |

`session.Interruption()` tells an interrupted session from a camera that is slow to send frames. Poll it with `session.State()`, for example from the UI tick or the frame loop, and show it. Neither waits for a `Pause`, `Play`, `Stop` or `Reconfigure` under way on another goroutine:

```go
if session.State() == ntmediabox.Playing {
	if why := session.Interruption(); why != ntcamera.NotInterrupted {
		showBadge("Camera paused by the system: " + why.String())
	}
}
```

It is a reading, not an event: an interruption shorter than the time between two polls can pass unseen, and the frames that stop and return are what a program waits on. AVFoundation gives the reason only in its interruption notice, so the capture code keeps the reason from that notice and asks the session itself whether it is still interrupted. When the session is interrupted before the notice arrives, it reads `InterruptedOther`. An interruption for audio cannot happen, since nothing captures audio, and a reason newer than iOS 27 reads `InterruptedOther`. Other platforms always read `NotInterrupted`, and so does the synthetic camera unless the program interrupts it, to test this handling without a device (see [Interruptions and failures on request](#interruptions-and-failures-on-request)).

By reading the code, a session started while iOS would interrupt it, as on an iPad beside another app, fails with `AVFoundation could not start the capture session` if AVFoundation reports it not running right after `startRunning`, rather than starting interrupted. That is not checked on a device. ntcamera does not turn on `AVCaptureSession.isMultitaskingCameraAccessEnabled`, so an iPad app beside another app can lose the camera while it plays. On one iPad it did: in a window beside another app, Camera Check kept the camera while it was the active app, and lost it when the other app became active. It did not get the camera back when its own scene became active again, only in the last step, as the other app was closed or Camera Check made full screen (below).

The interruption reasons and their mapping are checked by unit tests, and a stand-in camera checks that a playing session reports what its camera says and that a paused or closed one reads `NotInterrupted`. On a device, `--multitask` in Camera Check checks that AVFoundation's notices reach `session.Interruption()`. It fails if a session interrupted for a whole second reads anything but `Playing`, delivers more than one frame or has `Interruption()` read `NotInterrupted`; if `Interruption()` still reads interrupted once the interruption has ended; or if frames do not come back by themselves. It has run twice on an iPad Pro 13-inch (M5) with iPadOS 27.2.1, from the default camera (see [Hardware verification](#hardware-verification)):

- **Beside another app**, at `09cd8dd`: AVFoundation interrupted capture as the other app became active, with its reason for several apps in the foreground. For the 72 whole seconds the check judged, the session read `Playing` with no frames, and `Interruption()` read `InterruptedByMultitasking`. When the interruption ended, frames came back by themselves within a second, with no `Play`, and `Interruption()` read `NotInterrupted`.
- **In the background**, at `9898dd5`: AVFoundation interrupted capture five times with its reason for the background. In the next second's report after four of them, `Interruption()` read `InterruptedInBackground`; the fifth lasted 0.22 s and ended between two reports, as a reading can miss. Each time frames came back by themselves when the interruption ended, with no `Play`. The check's assertions on interrupted seconds did not run in that run, because of a fault in the check that `09cd8dd` fixed, so this is from its log.

In both, the session stayed `Playing` and nothing called `Pause`: the interruption alone stopped the frames, and its end brought them back. An app that pauses when it goes to the background is another case, which `--app-switch` checks: it calls `Pause` once the app has entered the background, and once the app is back in the foreground fails on any frame in the half second before it calls `Play`, then waits for a frame after it. Checked on an iPhone 17 Pro Max, at `92ffd44` and again, with iOS 27.2.1, with the code as at `09cd8dd`: the app paused when it went to the background, and frames stayed paused until `Play`. Not checked: an iPad's app switching with `--app-switch`; Split View, Slide Over and Stage Manager, each by name; an interruption because another app uses the camera, or for system pressure; `Pause` called while interrupted; and interruptions on an iPhone.

## In the Simulator

The iOS Simulator has no camera. Capture there gives these results, so a program can fall back to a stand-in picture and its tests can run without a device:

| Call | Result in the Simulator |
| --- | --- |
| `ListDevices()` | An empty list and no error. `FindDevice` finds nothing. |
| `ListModes(ctx, cfg, "default")` | An error matching `ErrDeviceUnavailable`. |
| `CameraPermission()` | The app's permission. `xcrun simctl privacy DEVICE grant camera BUNDLE_ID` sets it, and `revoke` and `reset` likewise, though `simctl help privacy` does not list `camera`. |
| `RequestPermission(ctx)` | The answer at once if there is one. If not, the system prompt, as on a device. |
| `StartSession` | A `Failed` status matching `ErrDeviceUnavailable`, in about 35 ms. No permission prompt and no frame. |

Capture looks for the camera before it asks for permission, so a system without one fails at once whatever the permission is. A program can test for that without knowing it is in the Simulator:

```go
devices, err := ntcamera.ListDevices()
if err == nil && len(devices) == 0 {
	// No camera here: show a stand-in picture.
}
```

### A synthetic camera for testing

To test a program's session path where there is no camera, start a session on the synthetic camera. It is a test pattern that ntcamera draws in the program, and it runs in the Simulator, on a device, and on any other platform, including a build machine's tests:

```go
var session *ntcamera.Session
if useTestPattern { // the program's own switch: a flag, a build tag, a test
	session, err = ntcamera.StartSyntheticSession(
		ntcamera.Mode{Device: ntcamera.SyntheticDevice, Format: "BGRA", Width: 1280, Height: 720},
		opts, onStatus, onFrame)
} else {
	session, err = ntcamera.StartSessionWithOptions(ntcamera.WorkerConfig{}, mode, opts, onStatus, onFrame)
}
```

- **Only by asking for it.** Nothing switches to the synthetic camera by itself. `ListDevices` never lists it, so `FindDevice` never returns it. `StartSession` given its name looks for a camera with that ID like any other, finds none and fails with `ErrDeviceUnavailable` without asking for permission. A program decides, in its own code, when to use it.
- **Plainly not a camera.** Each frame shows seven color bars over the word SYNTHETIC, a black square that moves a step each frame, and along the bottom a strip of 16 cells that counts the frames delivered in binary, white for one.
- **The same session.** It returns a `*Session` like any other. It reads `Playing` once started, `Paused` after `Pause`, `Idle` after `Stop`; it delivers frames at most 30 a second tagged with the generation; `Reconfigure` accepts any BGRA size up to 4096 a side; `Close` ends it. `Output`, `Mirror` and `MaxFrameRate` apply as for a camera, and `Upright` leaves the pattern as drawn, as for an external camera. It never asks for permission, and is never interrupted and never fails by itself; the program can make it do either (below). A program's handling of a refusal or a missing camera is tested with the real `StartSession` in the Simulator.

Checked by `TestSyntheticSession` on a Mac and by `TestIOSSyntheticSession` inside Camera Check in the Simulator: start, frames showing the pattern with an advancing counter, pause with no frame after `Paused`, play, a new size, stop and close, and that `StartSession` given the name fails with `ErrDeviceUnavailable`.

#### Interruptions and failures on request

`session.Synthetic()` returns the synthetic camera behind a synthetic session, and `nil` for any other, on which its calls do nothing. Its calls make the session report what a camera's session reports when iOS interrupts the camera, when the interruption ends, and when capture fails, through the same calls and statuses, and can hold a frame late, so a program's tests can drive its handling of each:

```go
cam := session.Synthetic()
cam.Interrupt(ntcamera.InterruptedByAnotherApp)
// Playing, no frames, session.Interruption() == InterruptedByAnotherApp
cam.EndInterruption()
// frames return by themselves; session.Interruption() == NotInterrupted
cam.Fail(nil)
// Failed; errors.Is(session.Failure(), ntcamera.ErrDeviceUnavailable)
session.Reconfigure("BGRA", 1280, 720) // starts it again
```

| Call | What the session reports, as for a camera on iOS |
| --- | --- |
| `Interrupt(reason)` | `Playing`, with no frames; `Interruption()` reads the reason within a thirtieth of a second, or `InterruptedOther` for a reason with no name. The interruption lasts until `EndInterruption`, through `Pause`, `Play`, `Stop` and `Reconfigure`, as the system's lasts while its cause does, and a session started while interrupted plays interrupted; whenever the session is not `Playing`, `Interruption()` reads `NotInterrupted`. That differs from what iOS does, by reading the code, with a session started while it would interrupt it: that session fails to start (see [App switching and multitasking](#app-switching-and-multitasking)). To test that case, call `Fail` while the session is off, with the error a failed start gives. |
| `EndInterruption()`, or `Interrupt(NotInterrupted)` | Frames return by themselves, without `Play`; `Interruption()` reads `NotInterrupted`. |
| `Fail(err)` | `Failed`, with `err`'s text in the status and in `Failure()`; `StatusError` and `Failure` match `ErrPermissionDenied`, `ErrPermissionTimeout` and `ErrDeviceUnavailable` by the text `err` begins with, as for a worker's error. The text is what the media protocol can carry: valid UTF-8 (each run of invalid bytes becomes U+FFFD), each control character and each Unicode line, paragraph or direction control a space, and at most 1024 bytes; `Failure()` reads that text. `Fail(nil)`, or an error with no text, fails as an iOS camera that stops by itself does: `ntcamera: camera unavailable: the capture session stopped`, matching `ErrDeviceUnavailable`. The camera is off and `Reconfigure` starts it again, as does `Play` after `Pause`. It fails while playing, interrupted or not, within two thirtieths of a second whatever `MaxFrameRate` is (noticed on one tick, reported on the next). Called while the camera is off, it is taken by the camera's next start, before the session reads `Playing`, as a camera that cannot start fails. The camera starts on `Play` after `Pause`, on `Play` after `Stop` and a `Reconfigure`, and on `Reconfigure` of a session the program has not paused or stopped, as after a failure; `Reconfigure` of a paused or stopped session loads the mode paused without starting the camera, so the failure waits for the `Play` after it. For example, `Fail(errors.New("AVFoundation could not start the capture session"))` then `Play` is what iOS gives, by reading the code, for a session started while it would interrupt it. |
| `HoldFrame(ctx)` | Nothing for a while: the camera takes its next frame and the backend keeps it on its way, sending nothing and handling no command, until the returned `release` is called. Commands sent meanwhile return as usual while the backend reads them ahead, about 17 of them, and it handles them in order once the frame has gone; the next one waits until `release`, until `Close`, or until the five-second write timeout ends the connection, which lets the frame go. A frame held across `Pause` and `Play` is one taken before the `Pause` that reaches the session after the `Play`, as behind a slow frame callback, and the session delivers it neither to `FrameInto` nor to the callback (see [Frames from before a pause](../sessions/#frames-from-before-a-pause)). `HoldFrame` returns once the frame is taken (at the next tick, or under `MaxFrameRate` up to one interval of the cap later), or with `ctx`'s error, holding nothing, while the camera is off. It holds one frame at a time, and `Close` lets the frame go. |

Its calls are safe from any goroutine. Checked by `TestSyntheticSessionInterruption`, `TestSyntheticSessionFailure`, `TestSyntheticHoldFrame` and `TestSyntheticFrameFromBeforePauseIsNotDeliveredAfterPlay` on a Mac and under Node as WebAssembly (`task test-wasm`). The interruption and failure checks also ran inside Camera Check in the Simulator as part of `TestIOSSyntheticSession`, which now includes the held frame's check too. That passed in the Simulator at `9898dd5` (below), and inside Camera Check on an iPhone 17 Pro Max and an iPad Pro 13-inch (M5) at the same commit.

`task test-ios-simulator` checks all of this. It creates an iPad Simulator, installs Camera Check, runs the package tests inside it once with the camera permission not asked, denied and granted (set with `xcrun simctl privacy`), and once more to see `RequestPermission` give up on an unanswered prompt, then deletes the Simulator. It needs no device and no signing identity. Measured at commit `e4549fa` with Xcode 27.2 and the iOS 27.2 runtime (24B8117) on an iPad Pro 13-inch (M5) Simulator, ad hoc signed: every result in the table above, a failed session in 34 ms, `RequestPermission` giving up after 3.001 seconds on the unanswered prompt, the interface orientation read as portrait, the camera permission the same before and after `ListDevices` under each permission, and the synthetic camera's session path passing in 0.40 to 0.44 s under each permission, with `StartSession` given its name failing with `ErrDeviceUnavailable`. Run again at commit `9898dd5` with Xcode 27.2 (27B52) and the iOS 27.2 runtime (24B8117), on an iPad Pro 13-inch (M5) Simulator it created and deleted: all four runs passed, and `TestIOSSyntheticSession`, now with the held frame's check, took 3.66 to 3.67 s in each.

## Sign and distribute the app

An ntcamera module release publishes source under a Go version tag and requires no Apple distribution certificate. The app publisher owns the bundle identifier, provisioning, and signing for the finished app, including the statically linked Go and Swift code.

Before distributing an app that embeds the native stack, review the dependency licenses, including the ntmediabox linking exception and commercial licensing option. [Permissions and confinement — Licenses](../permissions/#licenses)

In Xcode, select your app target, choose your Apple Developer team under **Signing & Capabilities**, and enable automatic signing if that fits your workflow. For TestFlight or the App Store, archive the app and use **Distribute App** in Organizer to upload it to App Store Connect. A TestFlight run is an optional end-to-end check of that app’s release configuration. [Apple’s distribution guide](https://developer.apple.com/documentation/xcode/distributing-your-app-for-beta-testing-and-releases)

## Hardware verification

At commit `92ffd44`, Camera Check passed discovery, paused-session resizing, successive RGBA frames at the selected size, explicit pause and resume, and close on an iPhone 17 Pro Max running iOS 27.2.1 and an iPad Pro 13-inch (M5). Both runs used a development-signed app.

On the iPhone, Camera Check also received live frames, entered the background, and reported a paused session. On returning to the foreground, it received no frames during the check before `Play`, then received a fresh frame after `Play`. The iPad run covered foreground capture. What remains to check is at the end of this section.

Checked in the Simulator only, at commit `e4549fa` with Xcode 27.2 and the iOS 27.2 runtime on an iPad Pro 13-inch (M5) Simulator, ad hoc signed: an empty camera list, the permission read as not asked, denied and granted and left unchanged by listing, `RequestPermission` giving up on an unanswered prompt, capture failing at once with `ErrDeviceUnavailable`, and the synthetic camera's session path. Again at commit `9898dd5` with Xcode 27.2 (27B52) and the same runtime, where the synthetic camera's checks included a frame held across `Pause` and `Play`. See [In the Simulator](#in-the-simulator).

At commit `b74ef50`, an app on an iPhone 17 Pro Max running iOS 27.2.1, held in portrait with the camera permission granted, opened the front camera (`Front Camera`, of six listed) and failed about a second after it started, with `AVFoundation returned an unexpected pixel layout`. That text covered any of a pixel format other than BGRA, a buffer of another size than the mode's, a failed read lock and a bad row stride. By reading the code and Apple's documentation, a buffer of another size is the likely one: see [Frame size](#frame-size). The capture code now delivers such buffers and gives each other fault its own error; with it, the same front camera's frames came with no error at `65185e7` (below), at a size nothing logged then, and at `9898dd5` (below) Camera Check logged them at 720×1280 in the camera's 1280×720 mode. A plain Camera Check run captures from the front camera in its mode nearest 1280×720 and logs the size of the frames it delivers, and every run logs, when a session starts, the camera's active format, the size and pixel format the video output says it delivers, the format's dynamic aspect ratios and the camera's dynamic dimensions on iOS 26 and later, and whether Center Stage is enabled and active.

At commit `65185e7`, the same app on the same iPhone 17 Pro Max (iPhone18,2, iOS 27.2.1), in a portrait interface held upright in portrait, started the front camera with `Upright` and a 960-pixel square box, mirroring the frames itself for display. Frames came for the whole 40 s, with no error, but the person appeared turned a quarter turn counterclockwise, the head toward the left edge. By the code at that commit, since nothing logged it, the capture code had turned the buffer one quarter turn clockwise, the table's turn for a front camera in portrait, with the connection pinned to zero. Working back through that turn and the app's left-to-right mirror, which keeps up as up, the buffer came already upright, the top of the picture at the top of the buffer; whether it was mirrored the run cannot say, nor its size, which nothing logged. Since then, on iOS 27 and later, the turn comes from the rotation coordinator's angle for the interface, and a later run saw that buffer, 720×1280, upright in a portrait interface with no turn applied (below).

Later, with that turn from the rotation coordinator, a person using the same iPhone 17 Pro Max with iOS 27.2.1 saw the front camera's picture upright. That is all this guide records of that run: not its revision or signing, the interface orientations held, the buffer's size, nor the coordinator's angles.

At commit `9898dd5`, on 2026-12-13, the maintainer ran the plain Camera Check run on an iPhone 17 Pro Max (iPhone18,2) with iOS 27.2.1 (24B156) and an iPad Pro 13-inch (M5) (iPad17,3) with iPadOS 27.2.1 (24B156), each with a development-signed app. The camera permission had already been granted, and no prompt appeared. Every check passed on both: the interface orientation, pause, play and stop, the frame-rate cap, discovery (six cameras on the iPhone; on the iPad four, back, front, front ultra wide and front TrueDepth), a paused session, live capture, capture from the front camera, the permission, and the synthetic camera's session path with a frame held across `Pause` and `Play`. The checks that need a person, and the one for a system without a camera, were skipped. They showed:

- **Pause, stop and play**, from the default camera at 640×480. Every `Paused` and `Idle` came with the capture session already stopped, and each `Play` started a new generation, with no frame of another reaching the callback and no picture from before the `Pause`; the times are in [Pause, stop and the camera indicator](#pause-stop-and-the-camera-indicator). No one reported what the camera indicator did.
- **The frame-rate cap.** In three seconds, 72 frames uncapped and 30 capped at 10 a second on the iPhone, and 71 and 30 on the iPad.
- **The front camera's buffers.** In its 1280×720 mode, the iPhone's front camera delivered 720×1280 buffers, the mode's sides swapped, as 720×1280 frames with no error, from a format with no dynamic aspect ratios and with Center Stage neither enabled nor active. The iPad's delivered 1280×720. See [Frame size](#frame-size).

At the same commit the maintainer ran Camera Check with `--multitask` on the iPad, capturing from the default camera at 640×480 with `Upright`. Every check passed, the plain ones again among them. Camera Check never shared the screen with another active app in that run: the maintainer did not get Stage Manager working, and Camera Check went to the background instead. Its scene went inactive and active again several times at full-screen size with no interruption, frames coming at 24 a second. AVFoundation interrupted capture five times, each with reason 1, the camera not available in the background. The session read `Playing` throughout, and nothing called `Pause`. In the next second's report after four of the interruptions, no capture session was running and `session.Interruption()` read `InterruptedInBackground`; the fifth lasted 0.22 s and ended between two reports. Each time the interruption ended, the capture session started again and frames returned by themselves, with no `Play`. The check's assertions on interrupted seconds never ran: its own interrupted flag was cleared by the capture session's stop notice, which iOS posts at the same moment as the interruption, so no second counted as interrupted. What that run shows of the interruptions is from its log, not its assertions.

At commit `09cd8dd`, which changed only that check, so that its flag lasts until the interruption ends or capture starts again and it logs how many seconds it judged, the maintainer ran `--multitask` on the same iPad again the same day, and every check passed. Camera Check was in a window beside another app, 847×498 points, and frames came at 24 a second while it was the active app. When its scene went inactive, as the maintainer tapped the other app, AVFoundation interrupted capture 7 ms later, with reason 4, the camera not available with several apps in the foreground, and the capture session stopped. For 72 whole seconds, each judged by the check, the session read `Playing`, received no frames and had no capture session running, and `session.Interruption()` read `InterruptedByMultitasking`. Camera Check's scene read active again about 5 s into the interruption, and capture stayed interrupted. In the last step, which asks for the other app to be closed or Camera Check made full screen, the interruption ended and the capture session started at once; frames came back by themselves, 10 in that second and 24 a second after, with no `Play`, and `Interruption()` read `NotInterrupted`. The plain checks passed again; in their first pause cycle 19 pictures were flat and left out, so that cycle compared 6. Neither run records which of Split View, Slide Over or Stage Manager, if any, arranged the windows.

On the same day, with the code as at `09cd8dd` (only documentation changed after it), the maintainer ran Camera Check with `--rotation` on the iPhone 17 Pro Max (iPhone18,2) with iOS 27.2.1 (24B156), development-signed, and every check passed. For the back camera and then the front, each in its 1280×720 mode with `Upright`, and the front camera with `Mirror`, the maintainer held the phone in portrait, with its top on the left (interface orientation landscape right), with its top on the right (landscape left), and in portrait again. At every pose the maintainer said the picture was upright, and in portrait saw a right hand on the right with both cameras. The video connection read mirroring off, not mirroring by itself, and rotation 0, for both. Every turn came from the rotation coordinator's angle for the interface, and every frame had the interface's shape. The quarter turns applied, with the table's in brackets:

| Camera | Buffer | Portrait | Top on the left | Top on the right | Portrait again |
| --- | --- | --- | --- | --- | --- |
| Back | 1280×720 | 1 (1) | 0 (0) | 2 (2) | 1 (1) |
| Front | 720×1280 | 0 (1) | 1 (2) | 3 (0) | 0 (1) |

The coordinator's angle for the interface and its horizon-level angle read the same at each pose: 90°, 0°, 180° and 90° for the back camera, and 0°, 90°, 270° and 0° for the front. For the back camera the table agreed with the coordinator at every pose. For the front camera it differed by a quarter turn at every pose, so the table, which turns frames on iOS 16 to 26, would have left each of its pictures a quarter turn off, as a person saw in portrait at `65185e7`. That camera's buffer came upright in a portrait interface: no turn was applied, and the picture was upright. Each pose's line was written 1.063 to 1.087 s after the check saw the interface turn, 27 to 32 frames later; the check waits a second of that on purpose, so this is not how long the first frame in the new orientation took. For the front camera the format and the camera's dynamic dimensions read 1280×720, and the video output 720×1280, the size its buffers came at. The plain checks passed again (see [Pause, stop and the camera indicator](#pause-stop-and-the-camera-indicator)), the cap counted 72 frames uncapped and 30 capped, and the front camera again delivered 720×1280 frames in its 1280×720 mode.

On the same day, with the code as at `09cd8dd`, the maintainer ran Camera Check with `--app-switch` on the same iPhone, development-signed, and every check passed. `TestIOSAppSwitch` took 16.09 s, with the maintainer swiping Home, waiting and reopening Camera Check. It captures from the default camera in its mode nearest 640×480 and needs two frames first. It calls `Pause` itself once the app has entered the background, and waits for `Paused`. Once the app is back in the foreground it fails on any frame in the next half second, then calls `Play` and waits for a frame. It does not check that the capture session stopped, nor generations or pictures; the plain checks do. In that run the capture session started at 306 ms. Camera Check's scene went inactive at 8.21 s and into the background at 10.815 s, and the capture session stopped at 10.934 s, 119 ms after the background. Whether iOS also interrupted capture there is not recorded, since the run's full log was not saved. The scene entered the foreground at 15.221 s and was active at 15.516 s. No frame came before `Play`; the capture session started again at 16.014 s, after the check's `Play`, a frame came, and the session stopped at 16.096 s as the check ended. This is an explicit pause and play around a background and foreground transition, as at `92ffd44`, not an interruption left to end by itself as in `--multitask`. The plain checks passed again (see [Pause, stop and the camera indicator](#pause-stop-and-the-camera-indicator)), the cap counted 72 frames uncapped and 30 capped, and the front camera again gave 720×1280 frames.

Checked by unit tests only, on a Mac, and not yet on a device: the reused conversion buffer, the interruption reasons other than the background and several apps in the foreground, and a buffer that changes size during a session. The turn from the rotation coordinator has been seen on a device only as above, on one iPhone 17 Pro Max.

Still to check on a device: upright and mirrored frames on an iPad, and in portrait upside down, with `--rotation`; app switching on an iPad with `--app-switch`; Split View, Slide Over and Stage Manager, each by name, with `--multitask`; the camera indicator after `Pause` and `Stop`; external USB-C cameras; permission denial or revocation, with `--expect-permission`; whether discovery lists cameras before the user is asked, with a fresh install and `--expect-permission "not asked"`; and any device running iOS or iPadOS 16 to 26. TestFlight validation remains open.

### Run Camera Check on a device

From the repository root on a Mac with Go and Xcode 26 or later, connect and unlock a paired device with Developer Mode enabled. Camera Check reads the camera's iOS 26 dynamic aspect ratio properties, so building it needs the iOS 26 SDK or later, which comes with Xcode 26. Built with Xcode 26, it checks upright frames against the table, not the rotation coordinator; `--rotation` needs Xcode 27 to check the coordinator's turn. Use an Apple Development signing identity from your keychain and a matching development provisioning profile that covers the device and bundle ID.

```sh
go run ./cmd/ioscheck --device "My iPhone" --profile "/path/to/CameraCheck.mobileprovision"
```

The runner installs a test app, requests camera access, runs the iOS package checks, and prints the device’s result and test log. The log includes the cameras found and where each points, with the camera permission at the time. It fails if a device lists no camera. It also shows the video connection's mirroring and rotation and, when each session starts, its camera's active format, the size and pixel format the video output says it delivers, the format's dynamic aspect ratios and the camera's dynamic dimensions on iOS 26 and later, and whether Center Stage is enabled and active. It captures from the front camera too, in its mode nearest 1280×720, and logs the size of the frames that camera delivers beside the mode's. For `Pause` and `Stop` it shows how long each took, and it fails unless the capture session itself said it was not running when `Paused` or `Idle` arrived. Between them it calls `Play`, then calls `Pause` and `Play` again back to back while it holds a frame in the frame callback, so the capture code is left sending a frame it took before that `Pause`, which reaches the session only after `Play` has returned. Before each `Pause` it keeps, in memory only, a hash of each picture from the last second, after letting the stream run two seconds before the first, so frames a camera gives as a stream starts are not kept. Flat pictures, whose sampled pixels are all the same, such as blank frames, are left out of the comparison and counted. It logs how long the first frame took after the session started and after each `Play` returned, `Gen` before each `Pause` and after each `Play`, whether `State` read `Loading` before `Playing`, the held frame's number and the first after `Play` (a gap between them is a frame that was in flight and refused; with no gap it says the race was not exercised, without failing), and how many frames and `FrameInto` pictures came after each `Play`, compared with the pictures from before the `Pause`. It fails unless each `Play` changed `Gen`, a frame came within 10 seconds and the first was of the new generation, and the frame callback got no frame of another generation once `Play` had returned. It also fails if a frame after `Play` is byte-identical to one from before the `Pause`, or if `FrameInto` gives no picture after `Play`, or one the callback did not get after `Play`, or one from before the `Pause`; `FrameInto` is judged by its pixels, not by a generation. A camera that repeats frames before the `Pause`, or gives only flat ones, as with its lens covered or in the dark, makes the picture comparisons, of the callback's frames and of `FrameInto`'s pictures, say nothing, and the log says so, so keep the lens uncovered and the room lit. The log has counts and timings, never a picture or a hash. It does not fail if `State` never read `Loading`, since a camera that answers at once skips it. These pause checks passed at `9898dd5` on an iPhone 17 Pro Max and an iPad Pro 13-inch (M5); see [Pause, stop and the camera indicator](#pause-stop-and-the-camera-indicator). It counts the frames in three seconds uncapped and with `MaxFrameRate: 10`, and runs the synthetic camera's session path. While the camera is on, Camera Check shows the frames it receives. It does not store them. The result stays on screen after the camera closes. Use `--identity` if you have multiple signing identities, or `--bundle-id` for a team-specific identifier allowed by the profile.

Each option adds a check that needs a person holding the device:

| Option | What to do | What the log shows |
| --- | --- | --- |
| `--app-switch` | When prompted, swipe Home, wait three seconds, and reopen Camera Check. | Background and foreground. The check calls `Pause` once the app has entered the background and waits for `Paused`; back in the foreground, it fails on any frame in the half second before it calls `Play`, then waits for a frame after `Play`. It does not check that the capture session stopped, nor generations or pictures. |
| `--rotation` | For the back camera and then the front, hold the device in portrait, then with its top on the left, then on the right, then in portrait again, as the screen says. At each pose, tap the right half of the screen if the picture is upright, the left half if not, and check that it is mirrored for the front camera. In portrait, put your right hand where the screen says and tap the side of the screen where it appears. | The video connection's mirroring and rotation, which must be off and zero. For each pose, the size of a frame taken after the interface turned, how long after the check saw the turn it wrote the line and how many frames had come by then (it waits for two frames, then a second more before it reads the horizon-level angle, so this is not how long the first frame took), the quarter turns the capture code applies to the buffer by its own rule and where they came from (the coordinator's angle for the interface, or the table), the table's turn, AVFoundation's rotation coordinator angles (horizon-level, and on iOS 27 and later for the interface), the size of the camera's buffer against the mode, whether the frame has the interface's shape, and your answer whether the picture is upright. The side your hand appeared on, which must be the right for both cameras. The check fails if you say a picture is not upright or the hand is on the wrong side; a turn that differs from the table or the coordinator's angles is logged, not failed. A frame of the other shape is logged, not failed, since a camera may deliver its buffers with their sides swapped. The coordinator gives only an angle, so the tap is what catches a mirrored picture. |
| `--multitask` | On an iPad, follow the four timed steps: another app beside or over Camera Check, the other app active, Camera Check active, Camera Check alone. | Each second, the session state, the frames received, whether capture is interrupted, what `session.Interruption()` reads and the running capture sessions, with every scene and interruption event and its reason. The check fails if a session interrupted for a whole second reads anything but `Playing`, delivers more than one frame or has `Interruption()` read `NotInterrupted`, if it fails, if capture is still interrupted at the end or `Interruption()` still reads interrupted, or if frames do not come back by themselves within 10 seconds. At the end it says how many times iOS interrupted capture and for how many whole seconds it judged those rows, or that iOS never interrupted it. |
| `--expect-permission denied` | First turn off the camera for Camera Check in Settings. Also `"not asked"`, `granted` or `restricted`. | The permission, that `RequestPermission` repeats it at once without a prompt, and what a refused session reports. Only `granted` also captures. |
| `--expect-permission "not asked" --ask` | Delete Camera Check first, so it has not been asked. Answer the prompt within 30 seconds. | The prompt appears; the log shows your answer, or that `RequestPermission` gave up after 30 seconds. |

To check the same package tests without a device, run `task test-ios-simulator`.

To use your own foreground test host, run `TestIOSLiveCapture` with camera access and `NTCAMERA_TEST_CAMERA=1`.
