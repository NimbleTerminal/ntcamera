---
title: "Phones"
weight: 50
---

# Phones

A phone's browser behaves differently from a desktop's in ways that matter to a camera program. This page collects what was measured, and how to try your own phone.

## Try a phone

The [camera page](https://nimbleterminal.github.io/ntcamera/page/) is a plain web page that drives `ntcamera/browser`: request, start, pause, resume and close, with a preview and a log of what the browser does to the stream. Open it on the phone. To serve it yourself, see [Programs](../programs/#the-camera-page).

A phone needs HTTPS with a certificate it trusts. `localhost` counts as secure only on the machine itself.

## What to expect

| Behavior | What to do about it |
| --- | --- |
| An upright phone delivers a portrait picture, whatever size was asked. | Give bounds for the longer and shorter side, not for width and height. Read `Settings` for the real size. |
| Rotating the phone changes the picture's size while the camera runs. | Read `Settings`, or `Sample.Width` and `Height`, when the size matters. |
| Sending the page to the background interrupts capture. | Watch `State` for `StateMuted`. The camera returns to live by itself. |
| The front camera is the one that should look like a mirror. | Leave `Mirror` at its default. |
| A partial GPU copy of the video can kill the page. | Upload the whole picture and crop when sampling. See [Crop, mirror and GPU upload](../browser-picture/#uploading-to-a-gpu-texture). |

## Measured on an iPhone

These come from one iPhone running Safari 27.2, in a Safari tab and as a home-screen app. Treat them as what one device did, not as a specification.

| Question | Answer |
| --- | --- |
| Does a video element that is not on the page deliver frames? | Yes. |
| Does `Open` prompt again after `Request` in the same page load? | No. It took 0.3 to 0.4 seconds. |
| Does a new page load prompt again? | Yes, in a tab and as a home-screen app. |
| How long does `Resume` take? | 0.3 to 0.4 seconds. |
| What size arrives for a 1280×720 request, held upright? | 720×1280. For 640×360, 360×640. |
| How soon does rotation change the size? | Within about 0.4 seconds. |
| What does copying a whole 720×1280 frame into Go cost? | 5 to 7 ms a frame, with occasional frames near 20 ms. |
| What does uploading the whole picture to a WebGPU texture cost? | About 3.5 ms a call, at 30 frames a second. |
| Is uploading from a `VideoFrame` faster than from the video element? | No. |
| Does copying only the crop rectangle to a texture work? | No. It killed the page. |

## Not yet checked

- What the phone's camera indicator shows after `Pause`.
- Android browsers.
- Whether the partial copy fails because of its origin or its smaller size.
- What `navigator.userActivation` reads on a phone when `Request` and `Open` start from a tap, and whether any phone browser refuses the camera without it. The camera page now logs the activation at each request and start.
- `FrameInto`'s cost against `Frame`'s on a phone, and that `Pause` empties the package's canvas in a real browser. Both are checked only with the mock browser. The camera page's **FrameInto** path measures the first.
