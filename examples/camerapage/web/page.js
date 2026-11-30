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

globalThis.pageWatch = (video, attach, mirror) => {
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
  watched = {video, mirror, undo};
  requestAnimationFrame(draw);
};

globalThis.pageUnwatch = () => {
  if (!watched) return;
  for (const fn of watched.undo) fn();
  watched = null;
  const view = byId("view");
  view.getContext("2d").clearRect(0, 0, view.width, view.height);
};

// The preview shows the middle of the picture at the canvas's tall shape,
// mirrored for a front camera.
function draw() {
  if (!watched) return;
  requestAnimationFrame(draw);
  const {video, mirror} = watched;
  const vw = video.videoWidth, vh = video.videoHeight;
  if (!byId("preview").checked || !vw || !vh) return;
  const view = byId("view"), g = view.getContext("2d");
  let sw = vw, sh = vh;
  if (vw * view.height > vh * view.width) sw = vh * view.width / view.height;
  else sh = vw * view.height / view.width;
  g.setTransform(mirror ? -1 : 1, 0, 0, 1, mirror ? view.width : 0, 0);
  g.drawImage(video, (vw - sw) / 2, (vh - sh) / 2, sw, sh, 0, 0, view.width, view.height);
}

// The upload a WebGPU renderer would make each frame. The texture is never
// drawn. The count and cost collect here until Go takes them.
let gpu = null;

globalThis.pageGPUStart = (video, useVideoFrame) => {
  pageGPUStop();
  const run = gpu = {frames: 0, costSum: 0, costMax: 0, doneSum: 0, doneCount: 0, firstAt: 0, error: "", size: "", stopped: false};
  (async () => {
    let device;
    try {
      if (!navigator.gpu) throw new Error("this browser has no WebGPU");
      const adapter = await navigator.gpu.requestAdapter();
      if (!adapter) throw new Error("no WebGPU adapter");
      device = await adapter.requestDevice();
    } catch (e) {
      run.error = String(e.message || e);
      return;
    }
    device.addEventListener("uncapturederror", e => { run.error = e.error.message; });
    let texture = null, waiting = false;
    const schedule = () => video.requestVideoFrameCallback ? video.requestVideoFrameCallback(step) : requestAnimationFrame(step);
    const step = () => {
      if (run.stopped) {
        texture?.destroy();
        device.destroy();
        return;
      }
      schedule();
      const w = video.videoWidth, h = video.videoHeight;
      if (!w || !h) return;
      try {
        if (!texture || texture.width !== w || texture.height !== h) {
          texture?.destroy();
          texture = device.createTexture({
            size: [w, h],
            format: "rgba8unorm",
            usage: GPUTextureUsage.COPY_DST | GPUTextureUsage.RENDER_ATTACHMENT | GPUTextureUsage.TEXTURE_BINDING,
          });
          run.size = `${w}x${h}`;
        }
        const start = performance.now();
        const frame = useVideoFrame ? new VideoFrame(video) : null;
        device.queue.copyExternalImageToTexture({source: frame ?? video}, {texture}, [w, h]);
        frame?.close();
        const cost = performance.now() - start;
        run.firstAt ||= start;
        run.frames++;
        run.costSum += cost;
        run.costMax = Math.max(run.costMax, cost);
        if (!waiting) {
          waiting = true;
          device.queue.onSubmittedWorkDone().then(() => {
            run.doneSum += performance.now() - start;
            run.doneCount++;
            waiting = false;
          });
        }
      } catch (e) {
        run.error = `${e.name}: ${e.message}`;
        run.stopped = true;
        texture?.destroy();
        device.destroy();
      }
    };
    schedule();
  })();
};

globalThis.pageGPUTake = () => {
  if (!gpu) return {frames: 0, costSum: 0, costMax: 0, doneSum: 0, doneCount: 0, firstAt: 0, error: "", size: ""};
  const taken = {...gpu};
  gpu.frames = gpu.costSum = gpu.costMax = gpu.doneSum = gpu.doneCount = 0;
  return taken;
};

globalThis.pageGPUStop = () => {
  if (gpu) gpu.stopped = true;
  gpu = null;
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

async function post() {
  const report = {when: new Date().toISOString(), userAgent: navigator.userAgent, homeScreenApp: standalone(), lines};
  try {
    const response = await fetch("report", {method: "POST", headers: {"Content-Type": "application/json"}, body: JSON.stringify(report)});
    note(response.ok ? "Report sent." : `The server refused the report (${response.status}). Use Copy log.`);
  } catch {
    note("The report could not be sent. Use Copy log.");
  }
}
byId("send").addEventListener("click", send);

// A home-screen app has no reload control of its own.
byId("reload").addEventListener("click", () => location.reload());

// play runs a script such as path:frame,start,3,pause,send. It sets that
// control, presses those buttons in turn, and waits the given seconds.
async function play(script) {
  for (const step of script.split(",")) {
    const [id, value] = step.split(":");
    const control = byId(id);
    if (/^\d+(\.\d+)?$/.test(step)) {
      await new Promise(done => setTimeout(done, Number(step) * 1000));
    } else if (value === undefined) {
      control?.click();
    } else if (control) {
      if (control.type === "checkbox") control.checked = value === "on";
      else control.value = value;
      control.dispatchEvent(new Event("change"));
    }
  }
}

// Every path for seven seconds at the larger size, then the two copying paths
// at the smaller one. Each path logs its cost once in that time.
const everyPath = "size:1280x720,path:next,start,7,path:frame,7,path:gpu-video,7,path:gpu-videoframe,7,close,1," +
  "size:640x360,path:next,start,7,path:frame,7,close,1,size:1280x720,path:next,send";
byId("measure").addEventListener("click", async () => {
  const button = byId("measure");
  if (button.disabled) return;
  button.disabled = true;
  pageLog("measuring every path");
  try {
    await play(everyPath);
    pageLog("measuring done");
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

render();
describe();
