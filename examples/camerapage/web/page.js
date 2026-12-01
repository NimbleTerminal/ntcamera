// The parts of the camera page that are plainer in JavaScript than in Go: the
// log, the preview, listeners that record what the browser does to the stream,
// and the WebGPU upload. The Go program calls the page* functions.
"use strict";

const logKey = "ntcamera-page-log";
const byId = id => document.getElementById(id);
let lines = [];
try { lines = JSON.parse(localStorage.getItem(logKey) || "[]"); } catch {}

function render() {
  const log = byId("log");
  log.textContent = lines.join("\n");
  log.scrollTop = log.scrollHeight;
}

// The log survives a reload, so a run that closes and reopens the page reads
// as one story. Times are seconds since this load.
globalThis.pageLog = text => {
  lines.push(`${(performance.now() / 1000).toFixed(2).padStart(7)}  ${text}`);
  if (lines.length > 3000) lines.splice(0, lines.length - 3000);
  try { localStorage.setItem(logKey, JSON.stringify(lines)); } catch {}
  render();
};
globalThis.pageStatus = text => { byId("status").textContent = text; };
const note = text => { byId("note").textContent = text; };

globalThis.pagePermission = async label => {
  try {
    const status = await navigator.permissions.query({name: "camera"});
    pageLog(`${label}: the browser reports camera permission "${status.state}"`);
  } catch (e) {
    pageLog(`${label}: the browser does not report camera permission (${e.name})`);
  }
};

const standalone = () => navigator.standalone === true || matchMedia("(display-mode: standalone)").matches;

function describe() {
  const has = (name, yes) => `${name} ${yes ? "yes" : "no"}`;
  pageLog(`--- loaded ${new Date().toISOString()} ---`);
  pageLog(navigator.userAgent);
  pageLog([
    has("home-screen app", standalone()),
    has("secure context", isSecureContext),
    has("frame callbacks", "requestVideoFrameCallback" in HTMLVideoElement.prototype),
    has("WebGPU", !!navigator.gpu),
    has("VideoFrame", typeof VideoFrame === "function"),
    `screen ${screen.width}x${screen.height} at ${devicePixelRatio}x`,
    `orientation ${screen.orientation?.type ?? "unknown"}`,
  ].join(", "));
}

// What the browser does to the page and its devices, whether or not a camera
// is open.
document.addEventListener("visibilitychange", () => pageLog(`page ${document.hidden ? "hidden" : "visible"}`));
addEventListener("pagehide", e => pageLog(`pagehide${e.persisted ? " (kept in memory)" : ""}`));
addEventListener("pageshow", e => { if (e.persisted) pageLog("pageshow (restored from memory)"); });
screen.orientation?.addEventListener("change", () => pageLog(`orientation ${screen.orientation.type}`));
navigator.mediaDevices?.addEventListener?.("devicechange", () => pageLog("devicechange"));

// One open camera is watched at a time.
let watched = null;

globalThis.pageWatch = (video, attach) => {
  pageUnwatch();
  const undo = [];
  const on = (target, type, fn) => {
    target.addEventListener(type, fn);
    undo.push(() => target.removeEventListener(type, fn));
  };
  const track = video.srcObject?.getVideoTracks?.()[0];
  if (track) for (const type of ["mute", "unmute", "ended"]) on(track, type, () => pageLog(`track ${type}`));
  on(video, "resize", () => pageLog(`video resize ${video.videoWidth}x${video.videoHeight}`));
  for (const type of ["pause", "playing", "ended"]) on(video, type, () => pageLog(`video ${type}`));
  if (attach) {
    video.style.cssText = "position:fixed;left:0;bottom:0;width:2px;height:2px;opacity:0.01;pointer-events:none";
    document.body.appendChild(video);
    undo.push(() => video.remove());
  }
  pageLog(attach ? "the video element is attached to the page" : "the video element is not attached to the page");
  watched = {video, undo};
  requestAnimationFrame(draw);
};

// Go says which part of the camera picture to show and whether to flip it,
// as the package's Sample does.
let view = null;
globalThis.pageView = (x, y, w, h, mirrored) => { view = {x, y, w, h, mirrored}; };

globalThis.pageUnwatch = () => {
  if (!watched) return;
  for (const fn of watched.undo) fn();
  watched = null;
  view = null;
  const canvas = byId("view");
  canvas.getContext("2d").clearRect(0, 0, canvas.width, canvas.height);
};

// The preview draws the part of the picture the package says to show, flipped
// when it says so, letterboxed in the canvas.
function draw() {
  if (!watched) return;
  requestAnimationFrame(draw);
  const {video} = watched;
  if (!byId("preview").checked || !view || !video.videoWidth) return;
  const canvas = byId("view"), g = canvas.getContext("2d");
  const scale = Math.min(canvas.width / view.w, canvas.height / view.h);
  const w = view.w * scale, h = view.h * scale;
  g.setTransform(1, 0, 0, 1, 0, 0);
  g.clearRect(0, 0, canvas.width, canvas.height);
  g.setTransform(view.mirrored ? -1 : 1, 0, 0, 1, view.mirrored ? canvas.width : 0, 0);
  g.drawImage(video, view.x, view.y, view.w, view.h, (canvas.width - w) / 2, (canvas.height - h) / 2, w, h);
}

// The upload a WebGPU renderer makes for each new frame. Go calls
// pageGPUUpload from its render loop with the source and crop that Latest
// gave. The texture is never drawn. pageGPUStart returns the run that the
// other calls take, so a loop that is ending cannot stop its successor.
globalThis.pageGPUStart = () => {
  const run = {device: null, texture: null, waiting: false, stopped: false, uploads: 0, doneSum: 0, doneCount: 0, error: ""};
  (async () => {
    try {
      if (!navigator.gpu) throw new Error("this browser has no WebGPU");
      pageLog("GPU: asking for a device");
      const adapter = await navigator.gpu.requestAdapter();
      if (!adapter) throw new Error("no WebGPU adapter");
      const device = await adapter.requestDevice();
      device.addEventListener("uncapturederror", e => { run.error = e.error.message; });
      if (run.stopped) device.destroy();
      else run.device = device;
      pageLog("GPU: device ready");
    } catch (e) {
      run.error = String(e.message || e);
    }
  })();
  return run;
};

// pageGPUUpload copies the w by h rectangle at (x, y) of source into a texture
// of that size and returns what the call cost in milliseconds, or -1 when the
// device is not ready or the upload failed. Without withOrigin the copy names
// no origin, which only suits the whole picture.
//
// A browser can kill the page inside this call. The first upload of a run is
// logged before and after, so the stored log shows how far it got.
globalThis.pageGPUUpload = (run, source, x, y, w, h, useVideoFrame, withOrigin) => {
  if (!run.device || run.error) return -1;
  const first = run.uploads++ === 0;
  if (first) pageLog(`GPU: first upload, ${w}x${h} ${withOrigin ? `from origin ${x},${y}` : "with no origin"}${useVideoFrame ? ", VideoFrame" : ""}`);
  try {
    if (!run.texture || run.texture.width !== w || run.texture.height !== h) {
      run.texture?.destroy();
      run.texture = run.device.createTexture({
        size: [w, h],
        format: "rgba8unorm",
        usage: GPUTextureUsage.COPY_DST | GPUTextureUsage.RENDER_ATTACHMENT | GPUTextureUsage.TEXTURE_BINDING,
      });
    }
    const start = performance.now();
    const frame = useVideoFrame ? new VideoFrame(source) : null;
    const from = {source: frame ?? source};
    if (withOrigin) from.origin = [x, y];
    run.device.queue.copyExternalImageToTexture(from, {texture: run.texture}, [w, h]);
    frame?.close();
    const cost = performance.now() - start;
    if (first) pageLog("GPU: first upload call returned");
    if (!run.waiting) {
      run.waiting = true;
      run.device.queue.onSubmittedWorkDone().then(() => {
        if (first) pageLog("GPU: first upload finished");
        run.doneSum += performance.now() - start;
        run.doneCount++;
        run.waiting = false;
      });
    }
    return cost;
  } catch (e) {
    run.error = `${e.name}: ${e.message}`;
    return -1;
  }
};

// pageGPUTake returns the failure, if any, and how long the GPU took to finish
// the uploads it was timed on since the last call.
globalThis.pageGPUTake = run => {
  const taken = {error: run.error, doneSum: run.doneSum, doneCount: run.doneCount};
  run.doneSum = run.doneCount = 0;
  return taken;
};

globalThis.pageGPUStop = run => {
  run.stopped = true;
  run.texture?.destroy();
  run.device?.destroy();
  run.device = null;
};

for (const button of document.querySelectorAll("[data-seen]")) {
  button.addEventListener("click", () => pageLog(`seen: ${button.dataset.seen}`));
}
byId("add").addEventListener("click", () => {
  const remark = byId("remark");
  if (remark.value.trim()) pageLog(`note: ${remark.value.trim()}`);
  remark.value = "";
});
byId("clear").addEventListener("click", () => {
  lines = [];
  localStorage.removeItem(logKey);
  render();
  note("Log cleared.");
});
byId("copy").addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText(lines.join("\n"));
    note("Log copied.");
  } catch {
    note("Copy failed. Select the log text by hand.");
  }
});

// The report goes to the machine that served this page and nowhere else.
async function send() {
  const button = byId("send");
  if (button.disabled) return;
  button.disabled = true;
  try {
    await post();
  } finally {
    button.disabled = false;
  }
}

// post sends the log. A quiet post is progress from a measuring run and says
// nothing on the page.
async function post(quiet) {
  const report = {when: new Date().toISOString(), userAgent: navigator.userAgent, homeScreenApp: standalone(), lines};
  try {
    const response = await fetch("report", {method: "POST", headers: {"Content-Type": "application/json"}, body: JSON.stringify(report)});
    if (quiet) return;
    if (response.ok) {
      note(`Report sent at ${new Date().toLocaleTimeString()}.`);
    } else {
      note(`The server refused the report (${response.status}). Use Copy log.`);
      pageLog(`report refused by the server (${response.status})`);
    }
  } catch (e) {
    if (quiet) return;
    note("The report could not be sent. Use Copy log.");
    pageLog(`report could not be sent (${e.name}: ${e.message})`);
  }
}
byId("send").addEventListener("click", send);

// A home-screen app has no reload control of its own.
byId("reload").addEventListener("click", () => location.reload());

// play runs a script such as path:frame,start,3,pause,send. It sets that
// control, presses those buttons in turn, and waits the given seconds.
async function play(script, progress) {
  for (const step of script.split(",")) {
    const [id, value] = step.split(":");
    const control = byId(id);
    if (/^\d+(\.\d+)?$/.test(step)) {
      await new Promise(done => setTimeout(done, Number(step) * 1000));
      // If the browser kills the page mid-run, the server still has the
      // log up to the last step.
      if (progress) post(true);
    } else if (value === undefined) {
      control?.click();
    } else if (control) {
      if (control.type === "checkbox") control.checked = value === "on";
      else control.value = value;
      control.dispatchEvent(new Event("change"));
    }
  }
}

// Six seconds on each path, so each logs its cost once. The copying paths
// come first: the tall crop, the whole picture, and the smaller size. The GPU
// uploads come last and go from the plainest to the most particular, because
// a browser that dislikes one kills the page and ends the run there.
const everyPath = "aspect:0.4615,size:1280x720,path:next,start,6,path:frame,6,close,1," +
  "aspect:0,path:frame,start,6,close,1," +
  "aspect:0.4615,size:640x360,path:frame,start,6,close,1," +
  "size:1280x720,path:gpu-whole,start,6,path:gpu-origin0,6,path:gpu-even,6,path:gpu-video,6,path:gpu-videoframe,6,close,1," +
  "path:next,send";
byId("measure").addEventListener("click", async () => {
  const button = byId("measure");
  if (button.disabled) return;
  button.disabled = true;
  pageLog("measuring every path");
  try {
    await play(everyPath, true);
    pageLog("measuring done");
  } catch (e) {
    pageLog(`measuring stopped (${e.name}: ${e.message})`);
  } finally {
    button.disabled = false;
  }
});

// Go calls this when its buttons work. For an unattended check, a URL ending
// in #auto= and a script plays it.
globalThis.pageReady = async () => {
  pageStatus("camera off");
  const script = /^#auto=(.+)$/.exec(location.hash)?.[1];
  if (script) await play(script);
};

// A measuring run that the browser cut short, by reloading or killing the
// page, never reached its own send. Its log is still stored, so send it now.
function unfinishedRun() {
  const last = text => lines.findLastIndex(line => line.includes(text));
  const began = last("measuring every path");
  return began >= 0 && Math.max(last("measuring done"), last("measuring stopped"), last("did not finish")) < began;
}

const cutShort = unfinishedRun();
render();
describe();
if (cutShort) {
  pageLog("the last measuring run did not finish: the page was reloaded or closed during it. Sending its log");
  send();
}
