// Package pausecheck follows a camera session through a Pause and the Play
// after it, for the device checks: Camera Check on iOS and iPadOS, and
// Camera Lab's -check-pause with a worker in its own process. A Play after
// a Pause starts a new generation, and no frame from before the Pause may
// be delivered after it. The package sees generations, counts and times,
// never a frame's pixels.
package pausecheck

import (
	"fmt"
	"sync/atomic"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

// Watch counts the frames a session delivers, by generation, before and
// after Play. Frame is called from the frame callback, the rest from the
// goroutine that drives the session.
type Watch struct {
	start   time.Time
	started chan struct{}
	seen    atomic.Bool  // a frame has come
	first   atomic.Int64 // from start to the first frame, set before seen

	// Played sets these before played, and Frame and Result read them
	// only after they see played.
	playedAt      time.Time
	before, after uint64
	gen           func() uint64
	played        atomic.Bool

	afterPlay  chan struct{}
	frames     atomic.Int64 // frames after Play
	stale      atomic.Int64 // of those, frames not of the session's generation
	staleGen   atomic.Uint64
	firstGen   atomic.Uint64 // set before frames counts the first
	firstAfter atomic.Int64
}

// New starts the clock for the first frame. Call it just before the
// session starts.
func New() *Watch {
	return &Watch{start: time.Now(), started: make(chan struct{}), afterPlay: make(chan struct{})}
}

// Frame records a frame of generation gen. Call it from the frame callback
// for each frame the session hands it, from one goroutine at a time, as a
// session calls its callback. It takes no lock, and after Played it calls
// the gen function Played was given, so that each frame is compared with
// the session's generation as the frame arrives.
func (w *Watch) Frame(gen uint64) {
	if w.seen.CompareAndSwap(false, true) {
		w.first.Store(int64(time.Since(w.start)))
		close(w.started)
	}
	if !w.played.Load() {
		return
	}
	if current := w.gen(); gen != current {
		if w.stale.Load() == 0 {
			w.staleGen.Store(gen)
		}
		w.stale.Add(1)
	}
	if w.frames.Load() == 0 {
		w.firstGen.Store(gen)
		w.firstAfter.Store(int64(time.Since(w.playedAt)))
		w.frames.Add(1)
		close(w.afterPlay)
		return
	}
	w.frames.Add(1)
}

// Started is closed at the first frame.
func (w *Watch) Started() <-chan struct{} { return w.started }

// Played records that Play has returned. Call it once, at once. before is
// the session's Gen from before the Pause, and gen reads the session's
// Gen: Session.Gen, which is safe to call from the frame callback.
func (w *Watch) Played(before uint64, gen func() uint64) {
	w.playedAt, w.before, w.gen = time.Now(), before, gen
	w.after = gen()
	w.played.Store(true)
}

// AfterPlay is closed at the first frame after Played.
func (w *Watch) AfterPlay() <-chan struct{} { return w.afterPlay }

// Result is what a Watch has seen.
type Result struct {
	// Started says a frame came, FirstFrame how long after New.
	Started    bool
	FirstFrame time.Duration
	// Before is the session's Gen before the Pause and After the one Play
	// left, both zero before Played.
	Before, After uint64
	// Frames counts the frames after Play, and Stale those of them whose
	// generation was not the session's when they arrived, the first of
	// generation StaleGen.
	Frames, Stale int64
	StaleGen      uint64
	// FirstGen is the generation of the first frame after Play, which came
	// FirstAfterPlay after Play returned. Since is the time from Play's
	// return to the Result.
	FirstGen              uint64
	FirstAfterPlay, Since time.Duration
}

// Result returns what the watch has seen so far.
func (w *Watch) Result() Result {
	var r Result
	if r.Started = w.seen.Load(); r.Started {
		r.FirstFrame = time.Duration(w.first.Load())
	}
	if !w.played.Load() {
		return r
	}
	r.Before, r.After, r.Since = w.before, w.after, time.Since(w.playedAt)
	if r.Stale = w.stale.Load(); r.Stale > 0 {
		r.StaleGen = w.staleGen.Load()
	}
	if r.Frames = w.frames.Load(); r.Frames > 0 {
		r.FirstGen = w.firstGen.Load()
		r.FirstAfterPlay = time.Duration(w.firstAfter.Load())
	}
	return r
}

// Err returns, in one line, why the Play failed the check, or nil: it
// left Gen as it was before the Pause, a frame of another generation than
// the session's came after it, no frame came after it, or the first frame
// after it was not of its generation.
func (r Result) Err() error {
	switch {
	case r.After == r.Before:
		return fmt.Errorf("Play left Gen %d as it was before Pause: it started no new generation", r.After)
	case r.Stale > 0:
		return fmt.Errorf("after Play returned the frame callback got %d %s of another generation than the session's, the first of generation %d (Gen %d before Pause, %d after Play)",
			r.Stale, plural(r.Stale, "frame", "frames"), r.StaleGen, r.Before, r.After)
	case r.Frames == 0:
		return fmt.Errorf("no frame in the %v after Play returned", round(r.Since))
	case r.FirstGen != r.After:
		return fmt.Errorf("the first frame after Play was of generation %d, not Play's %d", r.FirstGen, r.After)
	}
	return nil
}

// String gives what came after Play, with its timings and counts, in one
// line. The time to the first frame is FirstFrame's alone.
func (r Result) String() string {
	s := fmt.Sprintf("Gen %d before Pause, %d after Play", r.Before, r.After)
	if r.Frames == 0 {
		return s + fmt.Sprintf("; no frame in the %v after Play returned", round(r.Since))
	}
	return s + fmt.Sprintf("; first frame after Play %v after Play returned, of generation %d; %d %s after Play, %d of another generation",
		round(r.FirstAfterPlay), r.FirstGen, r.Frames, plural(r.Frames, "frame", "frames"), r.Stale)
}

// Waited is what WaitState saw.
type Waited struct {
	// Loading says the state read Loading at least once.
	Loading bool
	// State is the state read last, Took after WaitState began.
	State ntmediabox.State
	Took  time.Duration
}

// WaitState reads state every millisecond until it reads want or Failed,
// or limit has passed, and says whether it read Loading on the way. Pass
// Session.State, which never waits for a command under way. A Loading that
// lasts less than a millisecond can pass unseen.
func WaitState(state func() ntmediabox.State, want ntmediabox.State, limit time.Duration) Waited {
	start := time.Now()
	var w Waited
	for {
		w.State = state()
		w.Took = time.Since(start)
		if w.State == ntmediabox.Loading {
			w.Loading = true
		}
		if w.State == want || w.State == ntmediabox.Failed || w.Took >= limit {
			return w
		}
		time.Sleep(time.Millisecond)
	}
}

// Describe says in one line what State did after call returned, for a
// WaitState begun then: what it read last and when, and whether it read
// Loading before that.
func (w Waited) Describe(call string) string {
	switch {
	case w.Loading && w.State != ntmediabox.Loading:
		return fmt.Sprintf("after %s returned, State read Loading, then %s after %v", call, StateName(w.State), round(w.Took))
	case w.Loading:
		return fmt.Sprintf("after %s returned, State still read Loading after %v", call, round(w.Took))
	}
	return fmt.Sprintf("after %s returned, State read %s after %v, with no Loading seen", call, StateName(w.State), round(w.Took))
}

// StateName names a state, which ntmediabox gives only as a number.
func StateName(s ntmediabox.State) string {
	names := [...]string{
		ntmediabox.Idle: "Idle", ntmediabox.Loading: "Loading", ntmediabox.Buffering: "Buffering", ntmediabox.Playing: "Playing",
		ntmediabox.Paused: "Paused", ntmediabox.Ended: "Ended", ntmediabox.Failed: "Failed",
	}
	if s >= 0 && int(s) < len(names) {
		return names[s]
	}
	return fmt.Sprintf("state %d", int(s))
}

func round(d time.Duration) time.Duration { return d.Round(time.Millisecond) }

func plural(n int64, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
