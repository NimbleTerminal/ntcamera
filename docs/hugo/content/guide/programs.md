---
title: "Programs"
weight: 100
---

# Programs

The repository has three programs. Each is also a worked example of the library. The commands below run from a checkout and use [Task](https://taskfile.dev).

## The terminal camera picker

`ntcamera` lists the machine's cameras, previews one in the terminal, and steps through its capture modes. It draws with Kitty graphics where the terminal supports them and with glyphs elsewhere. It needs no GPU. It runs on macOS and on Linux amd64 and arm64.

```sh
task picker
task picker -- --list
task picker -- --list-modes DEVICE_ID
```

| Key | Action |
| --- | --- |
| **↑ / ↓** | Highlight a camera |
| **Enter** | Preview it, or retry |
| **← / →** | Cycle its modes |
| **m** | Open the mode list |
| **Esc** | Return to the cameras and release the camera |
| **r** | Rescan |
| **q** | Quit |

The preview shows the capture size, the delivered size, and the measured frame rate. `--list` and `--list-modes` print text and never turn a camera on.

Source: [`cmd/ntcamera`](https://github.com/NimbleTerminal/ntcamera/tree/main/cmd/ntcamera)

## Camera Lab

Camera Lab applies GPU effects to a test signal or a camera: exposure, contrast, saturation, mirroring, blur, and a swirl with a movable center. It is one Go program that runs in a terminal and, compiled to WebAssembly, in a browser.

[**Open Camera Lab →**](https://nimbleterminal.github.io/ntcamera/)

```sh
task demo         # in this terminal
task demo-serve   # in a browser, at http://localhost:8090
```

Try the color bars first. **C** switches between the test signal and the camera, and **R** resets every adjustment. In the browser you can also drag the swirl's center on the preview. The effects need a WebGPU adapter that can run shaders.

In a terminal that reports its cell size and recognizes pixel mouse reports (mode 1016), the sliders follow the pointer within a cell. Camera Lab asks the terminal for both at startup and turns the mode off when it exits. Elsewhere a slider moves a cell at a time.

In a terminal on Linux, **C** previews `video0` in its mode nearest 640×480; choose another camera with `task demo -- -device video1`. On macOS it asks for the default camera; pass a unique ID with `task demo -- -device 'DEVICE_ID'`.

Source: [`examples/cameralab`](https://github.com/NimbleTerminal/ntcamera/tree/main/examples/cameralab)

## The camera page

The camera page is a plain web page for trying `ntcamera/browser` on a phone or tablet. It has no terminal.

[**Open the camera page →**](https://nimbleterminal.github.io/ntcamera/page/)

**Request** asks for permission and leaves the camera off. **Start** opens the camera, **Pause** turns it off, **Resume** turns it on again, and **Close** releases it. The page shows a preview cropped and mirrored as the package says, the camera's state, and the size, rate and facing the browser gave.

Choose how frames are taken, and the page reports what each costs:

- **Next** and **Frame** copy every picture into a new Go picture. **FrameInto** copies into one picture it keeps.
- **Latest**, with the whole video picture or a whole `VideoFrame`, runs a render loop and uploads to a WebGPU texture. No pixels pass through Go.
- **Latest: crop as a partial copy** uploads only the crop rectangle. It is there to check a browser: it kills the page in Safari 27.2 on an iPhone.

The log records what the browser does to the stream: a track muting or ending, size changes, rotation, and the page being hidden. It also records the page's user activation as each **Request** and **Start** begins. The page cannot see the permission prompt or the camera indicator, so it has buttons to record what you saw.

### Serve it yourself

```sh
task page-serve                              # http://localhost:8091 on this machine
task page-serve CERT=cert.pem KEY=key.pem    # https on port 8443 for other devices
```

A browser offers the camera only to a secure origin. `localhost` is one, so the first command needs no certificate and listens only on this machine. A phone needs HTTPS with a certificate it trusts for the name it opens. Two ways to get one:

- A private certificate authority such as [mkcert](https://github.com/FiloSottile/mkcert). Issue a certificate for the machine's network name, and install and trust the authority's root certificate on the phone.
- A public certificate for a name that reaches the machine.

Then open `https://NAME:8443/` on the phone. When you serve the page yourself, **Send report** posts the log to that server, which appends it to `bin/page-reports.jsonl`. The hosted page has no server to receive it; use **Copy log** there.

Source: [`examples/camerapage`](https://github.com/NimbleTerminal/ntcamera/tree/main/examples/camerapage)

## The Linux archive

`task package-linux` bundles the picker, the worker and the confinement stage with their license notices into `bin/ntcamera-linux-ARCH.tar.gz`. Set `GOARCH` to `amd64` or `arm64`.
