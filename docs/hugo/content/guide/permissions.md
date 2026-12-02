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
| macOS | The Camera privacy setting, for the signed app. | A `Failed` status that matches `ntcamera.ErrPermissionDenied` |
| iOS and iPadOS | The user grants camera access to the containing app. | A `Failed` status whose `StatusError` matches `ntcamera.ErrPermissionDenied`. |

On Linux, inspect a refusal with `ls -l /dev/video0` and `getfacl /dev/video0`. Many desktops give the active login session access through an ACL.

A browser may remember a grant and skip the prompt next time. Revoking it is done in the browser's site settings.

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
