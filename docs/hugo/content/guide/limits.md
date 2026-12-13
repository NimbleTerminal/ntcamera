---
title: "Limits"
weight: 110
---

# Limits

What ntcamera does not do, and what has not been checked. Read this before depending on it.

## Not supported

- **Windows native capture.** There is no backend. Use the browser.
- **Audio.** Capture is video only, everywhere.
- **Linux formats other than YUYV and UYVY.** A camera that offers only MJPEG, or multi-planar capture, is not usable natively.
- **Interlaced video.** Linux capture is progressive only.
- **Capture times on native frames.** A native frame carries a sequence number and a generation, not when it was captured. The browser's `Next` does report a time.
- **More than 30 frames a second natively.** The worker delivers at most 30 a second and skips the rest. `SessionOptions.MaxFrameRate` can lower that, not raise it.
- **Native frames delivered without a new picture each.** Each native frame arrives from the backend as a new picture, with the message that carried it, both allocated by ntmediabox. `session.FrameInto`, like the browser's, copies the newest frame into a picture the program keeps and allocates nothing for a frame that fits it, but the delivery's allocations remain. `MaxFrameRate` reduces how many.
- **Frames larger than 4096 pixels a side** natively.
- **A process-wide stop.** Each session and each browser camera is closed by itself. There is no single call that stops every camera in a program.
- **Installing with `go install`.** The picker and Camera Lab are separate modules built from a checkout. On Linux, use the release archive.

## Not checked

- **Linux capture on real hardware under ntconfine v0.3.0.** The sandbox's refusals and the worker's startup were checked in a container, which has no camera.
- **macOS from a distribution-signed build.** Capture and consent were checked with the development build only. See [macOS](../macos/#what-is-pending).
- **On an iOS or iPadOS device: permission denial or revocation, upright frames beyond one front camera seen by a person, the front camera's mirror, the camera indicator after a pause or stop, iPad app switching and multitasking, and external USB-C camera capture.** The [device checks](../ios/#hardware-verification) cover foreground capture on both devices and background recovery on iPhone, and Camera Check has options for the rest. The permission states and capture without a camera were checked [in the Simulator](../ios/#in-the-simulator).
- **A camera that delivers buffers of another size than its mode's, on a device.** On iOS and iPadOS, frames now come at the size the camera delivers, fitted into the box, and a buffer that cannot be read fails with an error naming the fault. That is checked with stand-in buffers on a Mac. On an iPhone 17 Pro Max with iOS 27.2.1 the front camera failed about a second after opening before this change, at `b74ef50`, with an error that covered several faults; after it, at `65185e7`, its frames came for 40 s with no error, but nothing logged the size of its buffers, so that they differ from the mode's is still inferred. See [Frame size](../ios/#frame-size).
- **Whether iOS lists cameras before the user is asked.** `ListDevices` does not depend on the permission, but iOS may. See [Cameras before permission](../ios/#cameras-before-permission) for what to do meanwhile.
- **The upright turn from AVFoundation's rotation coordinator, on a device.** On iOS 27 and later frames are turned by the coordinator's angle for the interface; checked by unit tests, and on a device only by a person seeing one iPhone 17 Pro Max's front camera upright with it, on iOS 27.2.1, in orientations not recorded. On iOS 16 to 26 a fixed turn table still turns them, and no device on those versions has been tried at all; the table turned that front camera's picture a quarter turn counterclockwise on iOS 27.2.1, as a person saw at `65185e7`, and by reading does the same on iOS 26, so that phone needs iOS 27 for upright frames from that camera. `session.CaptureInfo().TurnSource` says which rule turned a frame, and `--rotation` shows the turn and the coordinator's angles at each pose. See [Upright and mirrored frames](../ios/#upright-and-mirrored-frames).
- **The front camera's dynamic aspect ratio on recent phones.** ntcamera does not set one. By Apple's headers a session gets the first ratio its format lists, and buffers of that shape; frames keep whatever shape arrives, uncropped. On hardware there are only the recorded runs of one iPhone 17 Pro Max's front camera with iOS 27.2.1: a failure about a second after opening, before frames came at the delivered size (`b74ef50`); frames for 40 s with no error after it, which a person saw on their side with the turn table (`65185e7`); and, in a later run, a picture a person saw upright with the rotation coordinator. That its buffers come at another size than asked, and already upright, is inferred; no run logged a buffer's size or aspect ratio. See [The front camera's changing shape](../ios/#the-front-cameras-changing-shape-on-recent-phones).
- **A stalled or interrupted camera.** A camera that stops delivering frames without reporting an error still reads as on. On iOS and iPadOS, `session.Interruption()` says when iOS has interrupted a playing session and why, for example on an iPad beside another app; that it follows AVFoundation's notices is checked by unit tests only, not yet on a device. A stall without an interruption, and every interruption on other platforms, shows only as frames that stop. See [App switching and multitasking](../ios/#app-switching-and-multitasking).
- **Starting a session while iOS would interrupt it.** By reading the code, it fails rather than starting interrupted, if AVFoundation reports it not running right after it starts. Not checked on a device.
- **No frame from before a `Pause` after `Play`, with a Linux camera.** Checked by tests with stand-in cameras and the synthetic camera, in the test's process, on a Mac, and with cameras at `9898dd5`: on an iPhone 17 Pro Max with iOS 27.2.1 and an iPad Pro 13-inch (M5) with iPadOS 27.2.1, in the app's process, by the plain [Camera Check run](../ios/#run-camera-check-on-a-device), and with a MacBook Pro's built-in camera on macOS 27.2.1, through the worker in its own process, by Camera Lab's `-check-pause` (`task test-macos-pause`). Each holds a frame in the frame callback across a `Pause` and a `Play`, so the frame taken before the `Pause` reaches the session after `Play`, and judges what comes after `Play` by generation and by picture. In every run each `Play` changed `Gen`, the first frame after it was of the new generation, the frame callback got no frame of another, and no picture after it was byte-identical to one from the second before the `Pause`, compared by hash; on iOS and iPadOS, `FrameInto` gave none from before the `Pause` either. In the held cycle one or two frames taken between the held frame and the first after `Play` did not reach the callback, on each device. Not checked with a Linux camera, nor with the Linux worker in its own process: `task test-linux-pause` runs the same check there and has not run. On Linux, that a new run's frames are new pictures rests on reading the capture code, where stopping the stream drops the buffers queued in the driver. See [Frames from before a pause](../sessions/#frames-from-before-a-pause).
- **Android browsers**, and a phone's camera indicator after `Pause`. See [Phones](../phones/#not-yet-checked).

## Known behavior worth knowing

- **A browser's frame callbacks slow or stop on a hidden page.** `Next` falls back to polling and counts what was missed.
- **Safari and Firefox report times in whole milliseconds.**
- **On Linux the worker can issue any device control on the camera it was given**, not only the ones capture needs. Choosing a camera means trusting its driver.
- **The frame taken just before an interruption can arrive after it is reported.** An interruption is not a command and starts no generation, and native frames carry no capture time.
