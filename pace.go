package ntcamera

import (
	"errors"
	"math"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

// frameGate lets frames through at no more than one per interval on
// average. It schedules each slot from the last one, not from when the
// frame came, so a tick that runs a little early or late neither lowers
// the rate nor lets it creep up; and it banks nothing over a gap. A zero
// interval lets every frame through. It is not safe for concurrent use.
type frameGate struct {
	interval time.Duration
	next     time.Time // the next slot; zero before the first frame
}

// due reports whether a frame taken at now may be delivered. Frames come on
// a tick that jitters by a few milliseconds, so one that is a little early
// for its slot counts: up to a quarter interval, and at most a 120th of a
// second, a quarter of the worker's tick.
func (g *frameGate) due(now time.Time) bool {
	slack := min(g.interval/4, time.Second/120)
	return g.interval <= 0 || g.next.IsZero() || !now.Before(g.next.Add(-slack))
}

// pass records a frame delivered at now.
func (g *frameGate) pass(now time.Time) {
	if g.interval <= 0 {
		return
	}
	if g.next.IsZero() || now.Sub(g.next) >= g.interval {
		g.next = now
	}
	g.next = g.next.Add(g.interval)
}

// reset makes the next frame due at once, as after the camera starts.
func (g *frameGate) reset() { g.next = time.Time{} }

// minFrameRate is the lowest cap MaxFrameRate accepts: one frame an hour.
// A lower cap is a mistake, not a live camera.
const minFrameRate = 1.0 / 3600

// frameInterval is the shortest average time between frames under
// MaxFrameRate, or zero for no cap.
func (o SessionOptions) frameInterval() (time.Duration, error) {
	rate := o.MaxFrameRate
	if rate == 0 {
		return 0, nil
	}
	if !(rate > 0) || math.IsInf(rate, 1) {
		return 0, errors.New("ntcamera: invalid frame rate")
	}
	if rate < minFrameRate {
		return 0, errors.New("ntcamera: frame rate below one frame an hour")
	}
	return max(time.Duration(float64(time.Second)/rate), time.Nanosecond), nil
}

// paced wraps onFrame so it receives at most the frames a gate with this
// interval lets through, timed by now. It is for a worker in another
// process, which cannot be told the cap: the frames over it have already
// been converted and sent, and are dropped on arrival. Frames arrive on one
// goroutine, so the gate needs no lock.
func paced(interval time.Duration, now func() time.Time, signals *backendSignals, onFrame func(ntmediabox.Frame)) func(ntmediabox.Frame) {
	if interval <= 0 || onFrame == nil {
		return onFrame
	}
	gate := frameGate{interval: interval}
	var gen, restarts uint64
	return func(f ntmediabox.Frame) {
		// A new mode, or Play after Pause, starts the camera again, and
		// its first frame comes at once, as in a backend's own gate.
		r := restarts
		if signals != nil {
			r = signals.restarts.Load()
		}
		if f.Gen != gen || r != restarts {
			gen, restarts = f.Gen, r
			gate.reset()
		}
		if t := now(); gate.due(t) {
			gate.pass(t)
			onFrame(f)
		}
	}
}

// hostPaced is paced for the session's cap, timed by the clock.
func (o captureOptions) hostPaced(onFrame func(ntmediabox.Frame)) func(ntmediabox.Frame) {
	return paced(o.frameInterval, time.Now, o.signals, onFrame)
}
