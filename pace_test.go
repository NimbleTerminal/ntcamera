package ntcamera

import (
	"errors"
	"fmt"
	"image"
	"math"
	"testing"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

// offer runs a gate over ticks at 30 a second, each nudged by jitter, as the
// worker's sampling tick offers frames. It returns how many it let through.
func offer(g *frameGate, start time.Time, ticks int, jitter func(int) time.Duration) int {
	passed := 0
	for i := range ticks {
		now := start.Add(time.Duration(i)*time.Second/30 + jitter(i))
		if g.due(now) {
			g.pass(now)
			passed++
		}
	}
	return passed
}

func TestFrameGate(t *testing.T) {
	start := time.Unix(1000, 0)
	wobble := func(i int) time.Duration { return time.Duration(i%3-1) * time.Millisecond }
	for _, c := range []struct {
		rate     float64
		min, max int // over 3 s of 30 Hz ticks
	}{
		{0, 90, 90},  // no cap
		{60, 90, 90}, // a cap above the tick rate passes every tick
		{30, 90, 90},
		{20, 60, 61}, // not 15: the gate keeps the average, not the spacing
		{15, 45, 46},
		{10, 30, 31},
		{1, 3, 3},
	} {
		var g frameGate
		if c.rate > 0 {
			g.interval = time.Duration(float64(time.Second) / c.rate)
		}
		if got := offer(&g, start, 90, wobble); got < c.min || got > c.max {
			t.Errorf("cap %v: %d frames in 3 s, want %d to %d", c.rate, got, c.min, c.max)
		}
	}
}

func TestFrameGateNeitherBanksNorWastesASlot(t *testing.T) {
	start := time.Unix(1000, 0)
	g := frameGate{interval: 100 * time.Millisecond}
	if !g.due(start) {
		t.Fatal("the first frame is not due")
	}
	// A slot nobody filled, because the camera had no new sample, stays open.
	if !g.due(start.Add(time.Second / 30)) {
		t.Fatal("an unused slot closed")
	}
	g.pass(start)
	if g.due(start.Add(time.Second / 30)) {
		t.Fatal("a frame a thirtieth of a second after the last one is due under a 10 a second cap")
	}
	// After a second with no frames, one frame is due, not a burst of ten.
	later := start.Add(time.Second)
	if !g.due(later) {
		t.Fatal("no frame due after a gap")
	}
	g.pass(later)
	if g.due(later.Add(time.Second / 30)) {
		t.Fatal("the gate banked frames over a gap")
	}
	g.reset()
	if !g.due(later.Add(time.Second / 30)) {
		t.Fatal("no frame due right after a reset")
	}
}

func TestSessionOptionsFrameRate(t *testing.T) {
	for _, c := range []struct {
		rate float64
		want time.Duration
	}{
		{0, 0},
		{15, time.Second / 15},
		{0.5, 2 * time.Second},
		{1e300, time.Nanosecond},
	} {
		got, err := (SessionOptions{MaxFrameRate: c.rate}).frameInterval()
		if err != nil || got != c.want {
			t.Errorf("rate %v: interval %v, %v; want %v", c.rate, got, err, c.want)
		}
	}
	// The floor is one frame an hour.
	if got, err := (SessionOptions{MaxFrameRate: 1.0 / 3600}).frameInterval(); err != nil || got < time.Hour-time.Millisecond || got > time.Hour+time.Millisecond {
		t.Errorf("one frame an hour: %v, %v", got, err)
	}
	for _, rate := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1), 1e-12, 0.99 / 3600} {
		if _, err := (SessionOptions{MaxFrameRate: rate}).frameInterval(); err == nil {
			t.Errorf("rate %v accepted", rate)
		}
		_, err := StartSessionWithOptions(WorkerConfig{}, Mode{"video0", "YUYV", 640, 480}, SessionOptions{MaxFrameRate: rate}, nil, nil)
		if err == nil || err == ErrUnsupported {
			t.Errorf("rate %v: StartSessionWithOptions gave %v, want a frame rate error", rate, err)
		}
	}
}

// lostCapture is a camera that can be lost between frames, and says so
// when asked whether it is still alive.
type lostCapture struct {
	testCapture
	lost error
}

func (c *lostCapture) alive() error { return c.lost }

// Under a low cap most ticks skip the camera, but a camera lost meanwhile
// is noticed at the next tick, not at the next slot.
func TestDecoderNoticesALostCameraBetweenSlots(t *testing.T) {
	cam := new(lostCapture)
	clock := time.Unix(1000, 0)
	d := &decoder{device: "default", camera: cam, gate: frameGate{interval: 10 * time.Second}, now: func() time.Time { return clock }}
	req, _ := (Mode{"default", "BGRA", 640, 480}).OpenRequest(true)
	if err := d.Load(req); err != nil {
		t.Fatal(err)
	}
	if pix, _, _, err := d.Frame(4, 3); pix == nil || err != nil {
		t.Fatalf("first frame: %v", err)
	}
	clock = clock.Add(time.Second / 30)
	if pix, _, _, err := d.Frame(4, 3); pix != nil || err != nil {
		t.Fatalf("a tick within the slot: %v, %v", pix != nil, err)
	}
	cam.lost = fmt.Errorf("%w: the capture session stopped", ErrDeviceUnavailable)
	clock = clock.Add(time.Second / 30)
	_, _, _, err := d.Frame(4, 3)
	if !errors.Is(err, ErrDeviceUnavailable) || d.state != ntmediabox.Failed || cam.running {
		t.Fatalf("a lost camera between slots: %v, state %v, still running %v", err, d.state, cam.running)
	}
}

// countingCapture counts the frames it is asked for. With empty set it has
// no new sample to give.
type countingCapture struct {
	testCapture
	asked int
	empty bool
}

func (c *countingCapture) Frame(w, h int) ([]byte, int, int, error) {
	c.asked++
	if c.empty {
		return nil, 0, 0, nil
	}
	return c.testCapture.Frame(w, h)
}

// The backend skips frames over the cap before asking the camera for them,
// so nothing is converted for a frame nobody takes.
func TestDecoderSkipsFramesOverTheCap(t *testing.T) {
	cam := new(countingCapture)
	clock := time.Unix(1000, 0)
	d := &decoder{device: "default", camera: cam, gate: frameGate{interval: 100 * time.Millisecond}, now: func() time.Time { return clock }}
	req, _ := (Mode{"default", "BGRA", 640, 480}).OpenRequest(true)
	if err := d.Load(req); err != nil || d.state != ntmediabox.Playing {
		t.Fatal("not playing", err)
	}
	tick := func(i int) []byte {
		clock = time.Unix(1000, 0).Add(time.Duration(i) * time.Second / 30)
		pix, _, _, err := d.Frame(4, 3)
		if err != nil {
			t.Fatal(err)
		}
		return pix
	}
	delivered := 0
	for i := range 30 {
		if tick(i) != nil {
			delivered++
		}
	}
	if delivered != 10 || cam.asked != 10 {
		t.Fatalf("one second at 30 ticks: %d frames delivered, camera asked %d times; want 10 and 10", delivered, cam.asked)
	}
	// A tick where the camera has nothing new leaves the slot open.
	cam.empty = true
	if tick(30) != nil {
		t.Fatal("a frame from an empty camera")
	}
	cam.empty = false
	if tick(31) == nil {
		t.Fatal("the slot an empty camera left was lost")
	}
	// Play after Pause delivers at once.
	if err := d.Pause(); err != nil {
		t.Fatal(err)
	}
	if err := d.Play(); err != nil {
		t.Fatal(err)
	}
	if tick(32) == nil {
		t.Fatal("no frame right after Play")
	}
}

// A worker in another process cannot be told the cap, so the host drops
// frames over it as they arrive.
func TestPacedDropsFramesOnArrival(t *testing.T) {
	clock := time.Unix(1000, 0)
	got := 0
	onFrame := paced(time.Second/15, func() time.Time { return clock }, nil, func(ntmediabox.Frame) { got++ })
	for i := range 90 {
		clock = time.Unix(1000, 0).Add(time.Duration(i) * time.Second / 30)
		onFrame(ntmediabox.Frame{Seq: uint64(i + 1)})
	}
	if got < 45 || got > 46 {
		t.Fatalf("%d of 90 frames at a 15 a second cap", got)
	}
	if paced(0, time.Now, nil, nil) != nil {
		t.Fatal("a nil callback was wrapped")
	}
}

// The host's gate starts afresh for a new mode and after Play, as the
// backend's does, so the first frame of either is not dropped.
func TestPacedStartsAfreshForANewModeOrPlay(t *testing.T) {
	clock := time.Unix(1000, 0)
	signals := new(backendSignals)
	var got []uint64
	onFrame := paced(time.Second, func() time.Time { return clock }, signals, func(f ntmediabox.Frame) { got = append(got, f.Seq) })
	for _, f := range []struct {
		gen  uint64
		play bool
	}{
		{1, false}, // the first frame
		{1, false}, // within the slot: dropped
		{2, false}, // a new mode's first frame
		{2, false}, // within the slot: dropped
		{2, true},  // the first frame after Play
		{2, false}, // within the slot: dropped
	} {
		if f.play {
			signals.restarts.Add(1)
		}
		clock = clock.Add(100 * time.Millisecond)
		onFrame(ntmediabox.Frame{Gen: f.gen, Seq: uint64(len(got) + 100*int(f.gen))})
	}
	if len(got) != 3 || got[0] != 100 || got[1] != 201 || got[2] != 202 {
		t.Fatalf("delivered %v, want the first frame, the new mode's first and the first after Play", got)
	}
}

// Play after Pause tells the host's gate; Play on a playing session does not.
func TestPlayAfterPauseCountsAsARestart(t *testing.T) {
	session, statuses := pipeSession(t, new(testCapture), Mode{"video0", "YUYV", 640, 480})
	waitFor(t, statuses, ntmediabox.Playing)
	if err := session.Play(); err != nil || session.signals.restarts.Load() != 0 {
		t.Fatalf("Play on a playing session: %v, %d restarts", err, session.signals.restarts.Load())
	}
	if err := session.Pause(); err != nil {
		t.Fatal(err)
	}
	if err := session.Play(); err != nil || session.signals.restarts.Load() != 1 {
		t.Fatalf("Play after Pause: %v, %d restarts", err, session.signals.restarts.Load())
	}
}

// A capped session started through the in-process path drops frames in the
// backend: the camera is asked for no more frames than are delivered.
func TestCappedSessionAsksTheCameraForFewerFrames(t *testing.T) {
	run := func(rate float64) (delivered int, asked int) {
		cam := new(countingCapture)
		frames := make(chan struct{}, 256)
		session, statuses := pipeSessionWith(t, cam, Mode{"video0", "YUYV", 640, 480}, SessionOptions{MaxFrameRate: rate}, func(ntmediabox.Frame) { frames <- struct{}{} })
		waitFor(t, statuses, ntmediabox.Playing)
		time.Sleep(time.Second)
		if err := session.Pause(); err != nil {
			t.Fatal(err)
		}
		waitFor(t, statuses, ntmediabox.Paused)
		session.Close()
		return len(frames), cam.asked
	}
	delivered, asked := run(5)
	t.Logf("capped at 5 a second: %d frames delivered, camera asked %d times", delivered, asked)
	if delivered > 8 || asked > 8 || delivered < 3 {
		t.Fatalf("at 5 a second for about a second: %d delivered, camera asked %d times", delivered, asked)
	}
	delivered, asked = run(0)
	t.Logf("uncapped: %d frames delivered, camera asked %d times", delivered, asked)
	if delivered < 12 {
		t.Fatalf("uncapped: only %d frames in about a second", delivered)
	}
}

// workerProcessHelper serves cam as a worker in another process does: no
// capture option reaches it, and the host wraps the frames with
// opts.hostPaced, as native_linux.go and native_darwin.go do. Those two
// cannot run here without a worker and a camera.
func workerProcessHelper(cam capture) helperFunc {
	return func(_ WorkerConfig, mode Mode, opts captureOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
		return startInProcess(mode.Device, cam, captureOptions{}, onStatus, opts.hostPaced(onFrame)), nil
	}
}

// With a worker in another process the worker samples every frame and the
// host drops those over the cap; Play after Pause still delivers at once.
func TestWorkerProcessSessionIsCappedOnTheHost(t *testing.T) {
	start := func(cam capture, rate float64) (*Session, chan ntmediabox.Status, chan time.Time) {
		statuses := make(chan ntmediabox.Status, 64)
		frames := make(chan time.Time, 256)
		s, err := startSession(workerProcessHelper(cam), WorkerConfig{}, Mode{"video0", "YUYV", 640, 480},
			SessionOptions{Output: image.Pt(4, 3), MaxFrameRate: rate},
			func(st ntmediabox.Status) { statuses <- st },
			func(ntmediabox.Frame) { frames <- time.Now() })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s, statuses, frames
	}
	cam := new(countingCapture)
	s, statuses, frames := start(cam, 5)
	waitFor(t, statuses, ntmediabox.Playing)
	time.Sleep(time.Second)
	s.Close() // returns once the worker has stopped, so cam.asked is settled
	t.Logf("capped at 5 a second on the host: %d frames delivered, the worker sampled %d", len(frames), cam.asked)
	if len(frames) > 8 || len(frames) < 3 || cam.asked < 20 {
		t.Fatalf("at 5 a second for about a second: %d delivered, %d sampled", len(frames), cam.asked)
	}

	s, statuses, frames = start(new(testCapture), 1)
	waitFor(t, statuses, ntmediabox.Playing)
	receive(t, frames)
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, statuses, ntmediabox.Paused)
	played := time.Now()
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	if wait := receive(t, frames).Sub(played); wait > 500*time.Millisecond {
		t.Fatalf("the first frame after Play came %v later under a cap of one a second", wait)
	}
}
