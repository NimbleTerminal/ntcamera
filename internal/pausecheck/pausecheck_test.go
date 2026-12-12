package pausecheck

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestWatchPassesANewGeneration(t *testing.T) {
	w := New()
	if closed(w.Started()) {
		t.Fatal("Started is closed before any frame")
	}
	time.Sleep(time.Millisecond)
	w.Frame(1)
	w.Frame(1)
	if !closed(w.Started()) {
		t.Fatal("Started is open after the first frame")
	}
	w.Played(1, func() uint64 { return 2 })
	if closed(w.AfterPlay()) {
		t.Fatal("AfterPlay is closed before a frame after Play")
	}
	time.Sleep(time.Millisecond)
	w.Frame(2)
	w.Frame(2)
	if !closed(w.AfterPlay()) {
		t.Fatal("AfterPlay is open after a frame after Play")
	}
	r := w.Result()
	if r.Before != 1 || r.After != 2 || r.Frames != 2 || r.Stale != 0 || r.FirstGen != 2 {
		t.Fatalf("got %+v", r)
	}
	if !r.Started || r.FirstFrame < time.Millisecond || r.FirstAfterPlay < time.Millisecond || r.Since < r.FirstAfterPlay {
		t.Fatalf("timings %+v", r)
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	s := r.String()
	for _, want := range []string{"Gen 1 before Pause, 2 after Play", "first frame after Play", "of generation 2", "2 frames after Play, 0 of another generation"} {
		if !strings.Contains(s, want) {
			t.Errorf("%q does not say %q", s, want)
		}
	}
}

func TestWatchFailsAnUnchangedGeneration(t *testing.T) {
	w := New()
	w.Frame(3)
	w.Played(3, func() uint64 { return 3 })
	w.Frame(3)
	err := w.Result().Err()
	if err == nil || !strings.Contains(err.Error(), "Gen 3") {
		t.Fatalf("got %v, want a failure naming the unchanged Gen", err)
	}
}

// A frame of the generation before Play, after Play has returned, is
// counted however many frames of the new generation follow it.
func TestWatchFailsAFrameOfTheOldGenerationAfterPlay(t *testing.T) {
	w := New()
	w.Frame(1)
	w.Played(1, func() uint64 { return 2 })
	w.Frame(1)
	for range 5 {
		w.Frame(2)
	}
	r := w.Result()
	if r.Frames != 6 || r.Stale != 1 || r.StaleGen != 1 || r.FirstGen != 1 {
		t.Fatalf("got %+v", r)
	}
	err := r.Err()
	if err == nil || !strings.Contains(err.Error(), "1 frame") || !strings.Contains(err.Error(), "generation 1") {
		t.Fatalf("got %v, want a failure counting one frame of generation 1", err)
	}
	if strings.Contains(err.Error(), "\n") {
		t.Fatalf("%q is more than one line", err)
	}
}

func TestWatchFailsNoFrameAfterPlay(t *testing.T) {
	w := New()
	w.Frame(1)
	w.Played(1, func() uint64 { return 2 })
	if closed(w.AfterPlay()) {
		t.Fatal("AfterPlay is closed with no frame after Play")
	}
	r := w.Result()
	if r.Frames != 0 {
		t.Fatalf("got %+v", r)
	}
	err := r.Err()
	if err == nil || !strings.Contains(err.Error(), "no frame") {
		t.Fatalf("got %v, want a failure for no frame", err)
	}
	if !strings.Contains(r.String(), "no frame") {
		t.Errorf("%q does not say there was no frame", r.String())
	}
}

// Frames before Play are not judged, whatever their generation: they
// only start the clock.
func TestWatchIgnoresFramesBeforePlay(t *testing.T) {
	w := New()
	w.Frame(1)
	w.Frame(7)
	w.Played(1, func() uint64 { return 2 })
	w.Frame(2)
	r := w.Result()
	if r.Frames != 1 || r.Stale != 0 {
		t.Fatalf("got %+v", r)
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
}

// Each frame is compared with the session's Gen when it arrives, not with
// the one Play left: a frame of Play's generation after another request
// is of another generation by then.
func TestWatchComparesWithTheGenerationWhenTheFrameArrives(t *testing.T) {
	var gen atomic.Uint64
	gen.Store(2)
	w := New()
	w.Frame(1)
	w.Played(1, gen.Load)
	w.Frame(2)
	gen.Store(3)
	w.Frame(2)
	r := w.Result()
	if r.After != 2 || r.Stale != 1 || r.StaleGen != 2 {
		t.Fatalf("got %+v", r)
	}
	if r.Err() == nil {
		t.Fatal("a frame of a generation the session had left passed")
	}
}

// The first frame after Play must be of Play's generation, even when it
// is the session's own by the time it arrives.
func TestWatchFailsAFirstFrameOfAnotherGeneration(t *testing.T) {
	var gen atomic.Uint64
	gen.Store(2)
	w := New()
	w.Frame(1)
	w.Played(1, gen.Load)
	gen.Store(3)
	w.Frame(3)
	r := w.Result()
	if r.Stale != 0 || r.FirstGen != 3 {
		t.Fatalf("got %+v", r)
	}
	err := r.Err()
	if err == nil || !strings.Contains(err.Error(), "generation 3") {
		t.Fatalf("got %v, want a failure naming generation 3", err)
	}
}

// Frame runs on the session's reader goroutine while the test's goroutine
// calls Played and Result. Run with -race.
func TestWatchFromTheFrameGoroutine(t *testing.T) {
	w := New()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for !closed(stop) {
			w.Frame(2)
		}
	}()
	<-w.Started()
	w.Played(1, func() uint64 { return 2 })
	<-w.AfterPlay()
	for w.Result().Frames < 100 {
		_ = w.Result().String()
	}
	close(stop)
	<-done
	if r := w.Result(); r.Stale != 0 || r.Err() != nil {
		t.Fatalf("got %+v: %v", r, r.Err())
	}
}

// states plays back a list of states, one a call, and then the last one.
func states(list ...ntmediabox.State) func() ntmediabox.State {
	var i atomic.Int64
	return func() ntmediabox.State {
		n := int(i.Add(1)) - 1
		return list[min(n, len(list)-1)]
	}
}

func TestWaitStateSeesLoading(t *testing.T) {
	got := WaitState(states(ntmediabox.Loading, ntmediabox.Loading, ntmediabox.Playing), ntmediabox.Playing, time.Second)
	if !got.Loading || got.State != ntmediabox.Playing {
		t.Fatalf("got %+v", got)
	}
}

func TestWaitStateWithoutLoading(t *testing.T) {
	got := WaitState(states(ntmediabox.Playing), ntmediabox.Playing, time.Second)
	if got.Loading || got.State != ntmediabox.Playing {
		t.Fatalf("got %+v", got)
	}
}

func TestWaitStateStopsAtAFailure(t *testing.T) {
	got := WaitState(states(ntmediabox.Loading, ntmediabox.Failed, ntmediabox.Playing), ntmediabox.Playing, time.Second)
	if !got.Loading || got.State != ntmediabox.Failed {
		t.Fatalf("got %+v", got)
	}
}

func TestStateName(t *testing.T) {
	for state, want := range map[ntmediabox.State]string{
		ntmediabox.Idle: "Idle", ntmediabox.Loading: "Loading", ntmediabox.Buffering: "Buffering", ntmediabox.Playing: "Playing",
		ntmediabox.Paused: "Paused", ntmediabox.Ended: "Ended", ntmediabox.Failed: "Failed", 99: "state 99",
	} {
		if got := StateName(state); got != want {
			t.Errorf("StateName(%d) = %q, want %q", int(state), got, want)
		}
	}
}

func TestWaitStateGivesUp(t *testing.T) {
	got := WaitState(states(ntmediabox.Playing), ntmediabox.Paused, 30*time.Millisecond)
	if got.State != ntmediabox.Playing || got.Took < 30*time.Millisecond {
		t.Fatalf("got %+v", got)
	}
}

func TestWaitedDescribe(t *testing.T) {
	for _, c := range []struct {
		w    Waited
		want string
	}{
		{Waited{Loading: true, State: ntmediabox.Playing, Took: 120 * time.Millisecond}, "after Play returned, State read Loading, then Playing after 120ms"},
		{Waited{State: ntmediabox.Playing, Took: time.Millisecond}, "after Play returned, State read Playing after 1ms, with no Loading seen"},
		{Waited{Loading: true, State: ntmediabox.Loading, Took: 10 * time.Second}, "after Play returned, State still read Loading after 10s"},
	} {
		if got := c.w.Describe("Play"); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}
