---
title: "Permissions and confinement"
weight: 90
---

# Permissions and confinement

## Who grants the camera

| Where | Who decides | What a refusal looks like |
| --- | --- | --- |
| Browser | The browser, per site, and the operating system's privacy settings. | `browser.ErrPermissionDenied` |
| Linux | File permissions and ACLs on `/dev/videoN`, for the user running the host. | `ntcamera.ErrPermissionDenied` from `StartSession` |
| macOS | The Camera privacy setting, for the signed app. | `PermissionDenied` from `CameraPermission`, and a `Failed` status that matches `ntcamera.ErrPermissionDenied` |
| iOS and iPadOS | The user grants camera access to the containing app. Device management or Screen Time can restrict it. | `PermissionDenied` or `PermissionRestricted` from `CameraPermission`, and a `Failed` status whose `StatusError` matches `ntcamera.ErrPermissionDenied`. |

On Linux, inspect a refusal with `ls -l /dev/video0` and `getfacl /dev/video0`. Many desktops give the active login session access through an ACL.

A browser may remember a grant and skip the prompt next time. Revoking it is done in the browser's site settings.

## Asking before the camera is needed

A program can settle permission while it loads and turn the camera on later, so the prompt does not appear in the middle of what it shows. In the browser, call `browser.Request`. In a native iOS, iPadOS or macOS program, call `ntcamera.RequestPermission`:

```go
p, err := ntcamera.RequestPermission(ctx)
switch {
case errors.Is(err, ntcamera.ErrUnsupported):
	// No permission step apart from capture on this platform.
case err != nil:
	// ctx ended before the user answered: p is the permission as it
	// stands, PermissionNotAsked while the prompt is up.
case p == ntcamera.PermissionGranted:
	// StartSession later turns the camera on without a prompt.
default:
	// PermissionDenied or PermissionRestricted: explain, and leave the camera off.
}
```

| Call | Prompts | Starts capture | Returns |
| --- | --- | --- | --- |
| `CameraPermission()` | Never | Never | `PermissionNotAsked`, `PermissionGranted`, `PermissionDenied` or `PermissionRestricted` |
| `RequestPermission(ctx)` | Only when not asked yet | Never | The user's answer, or at once when there already is one. When `ctx` is done, before or while waiting, the permission as it stands with `ctx`'s error: `PermissionNotAsked` while the prompt is up. |

- iOS asks once per app install. After a refusal, `RequestPermission` returns `PermissionDenied` at once and shows nothing. Only the user can change it, in Settings.
- `PermissionRestricted` means the user cannot grant the camera. Capture reports it as `ErrPermissionDenied`, with a message that says the camera is restricted.
- A refused session starts nothing and delivers no frame. It reads `Failed`, and `session.Failure()` matches `ErrPermissionDenied` with the text `ntcamera: camera permission denied`.
- Without `NSCameraUsageDescription` in the app's Info.plist, iOS ends the app when it asks.
- Listing cameras neither asks nor changes the permission. Whether iOS lists the cameras before the user has answered is not yet checked on a device, so ask first and list afterwards, or list again after asking when the list was empty. See [Cameras before permission](../ios/#cameras-before-permission).
- On macOS both calls run the signed worker beside the host executable, as `ListDevices` does, and macOS attributes the prompt to its app bundle. When `ctx` ends, the worker is ended and the prompt stays up. This path is built but not yet run on a Mac.
- Linux returns `ErrUnsupported` for both calls. The device node's file permissions decide when `StartSession` opens it.

## The camera is on only when you turn it on

- Listing cameras and modes does not start capture.
- A paused or stopped camera stays off through a mode change.
- A browser grant that arrives after the caller gave up is stopped at once.
- Closing a session or a browser camera releases the device.

To show the user whether the camera is on, read `Session.State` natively or `Camera.State` in the browser. See [Sessions, state and failures](../sessions/#state) and [Opening a browser camera](../browser-camera/#state).

## What the worker can do

iOS capture runs within the app sandbox. On Linux and macOS the native worker runs under [ntconfine](https://github.com/NimbleTerminal/ntconfine). ntcamera gives it the least it needs:

| | Linux | macOS |
| --- | --- | --- |
| May run | Only the worker executable | Only the worker executable |
| May read | Nothing | System libraries |
| May write | Nothing | Nothing |
| Network | None | None |
| Camera | One open device, handed over by the host | The camera service, subject to the user's grant |

On Linux the host opens the device and passes that one descriptor to the worker. The worker cannot open a camera, or any other file, by itself. It can issue device controls on the camera it was given, so choosing a camera means trusting its driver.

A stand-in worker under these policies was refused each of the following on macOS and on Linux: reading a file outside the policy, listing a directory, writing a file, connecting to a local TCP port, running another program, listing processes, and reading the host's environment.

ntcamera itself opens no listening socket and makes no network call. The development server for the camera page is the one program in the repository that listens, and only when you run it.

## The picture goes where the terminal goes

The picker and Camera Lab draw the camera picture to the terminal. Over SSH, or in a shared terminal session, the picture is sent wherever that terminal is displayed.

## Licenses

ntcamera's own source is MIT-licensed. `ntcamera/browser` imports only the Go standard library, so a browser program takes on nothing else.

Native capture uses ntmediabox and ntconfine. Both are offered under AGPL-3.0-only with the NimbleTerminal Open-Source Linking Exception, or under a Neomantra commercial license. The exception covers qualifying local command-line and desktop use on the end user's own device. Hosted services and closed-source commercial products that use the native stack must comply with the AGPL terms or obtain a commercial license. Read the licenses themselves before relying on this summary: [ntmediabox](https://github.com/NimbleTerminal/ntmediabox/blob/v0.2.0/LICENSE), [ntconfine](https://github.com/NimbleTerminal/ntconfine/blob/v0.3.0/LICENSE).
