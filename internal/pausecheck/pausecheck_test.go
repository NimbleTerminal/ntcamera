package pausecheck

import (
	"encoding/binary"
	"image"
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

// frame is a frame of generation gen and sequence number seq whose
// picture is v, so frames with the same v are byte-identical.
func frame(gen, seq, v uint64) ntmediabox.Frame {
	img := image.NewRGBA(image.Rect(0, 0, 4, 2))
	binary.BigEndian.PutUint64(img.Pix, v)
	return ntmediabox.Frame{Gen: gen, Seq: seq, Image: img}
}

func oneLine(t *testing.T, err error) {
	t.Helper()
	if err != nil && strings.Contains(err.Error(), "\n") {
		t.Errorf("%q is more than one line", err)
	}
}

func TestWatchTimesTheFirstFrame(t *testing.T) {
	w := New()
	if closed(w.Started()) {
		t.Fatal("Started is closed before any frame")
	}
	if _, ok := w.FirstFrame(); ok {
		t.Fatal("a first frame before any frame")
	}
	time.Sleep(time.Millisecond)
	w.Frame(frame(1, 1, 1))
	if !closed(w.Started()) {
		t.Fatal("Started is open after the first frame")
	}
	if d, ok := w.FirstFrame(); !ok || d < time.Millisecond {
		t.Fatalf("first frame after %v, %v", d, ok)
	}
}

func TestCyclePassesANewGeneration(t *testing.T) {
	w := New()
	w.Frame(frame(1, 1, 1))
	c := w.Cycle()
	w.Frame(frame(1, 2, 2))
	w.Frame(frame(1, 3, 3))
	c.Pausing()
	c.Played(1, func() uint64 { return 2 })
	if closed(c.AfterPlay()) {
		t.Fatal("AfterPlay is closed before a frame after Play")
	}
	time.Sleep(time.Millisecond)
	w.Frame(frame(2, 5, 5))
	w.Frame(frame(2, 6, 6))
	if !closed(c.AfterPlay()) {
		t.Fatal("AfterPlay is open after a frame after Play")
	}
	r := c.Result()
	if r.Before != 1 || r.After != 2 || r.Frames != 2 || r.Stale != 0 || r.FirstGen != 2 || r.FirstSeq != 5 {
		t.Fatalf("got %+v", r)
	}
	if r.BeforePictures != 2 || r.Repeated || r.OldPictures != 0 || r.Held {
		t.Fatalf("pictures %+v", r)
	}
	if r.FirstAfterPlay < time.Millisecond || r.Since < r.FirstAfterPlay {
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
	if p := r.Pictures(); !strings.Contains(p, "0 of the 2 pictures after Play") || !strings.Contains(p, "2 from before the Pause") {
		t.Errorf("%q does not count the pictures", p)
	}
}

func TestCycleFailsAnUnchangedGeneration(t *testing.T) {
	w := New()
	c := w.Cycle()
	w.Frame(frame(3, 1, 1))
	c.Played(3, func() uint64 { return 3 })
	w.Frame(frame(3, 2, 2))
	err := c.Result().Err()
	if err == nil || !strings.Contains(err.Error(), "Gen 3") {
		t.Fatalf("got %v, want a failure naming the unchanged Gen", err)
	}
}

// A frame of the generation before Play, after Play has returned, is
// counted however many frames of the new generation follow it.
func TestCycleFailsAFrameOfTheOldGenerationAfterPlay(t *testing.T) {
	w := New()
	c := w.Cycle()
	w.Frame(frame(1, 1, 1))
	c.Played(1, func() uint64 { return 2 })
	w.Frame(frame(1, 2, 2))
	for i := range uint64(5) {
		w.Frame(frame(2, 3+i, 3+i))
	}
	r := c.Result()
	if r.Frames != 6 || r.Stale != 1 || r.StaleGen != 1 || r.FirstGen != 1 {
		t.Fatalf("got %+v", r)
	}
	err := r.Err()
	if err == nil || !strings.Contains(err.Error(), "1 frame") || !strings.Contains(err.Error(), "generation 1") {
		t.Fatalf("got %v, want a failure counting one frame of generation 1", err)
	}
	oneLine(t, err)
}

func TestCycleFailsNoFrameAfterPlay(t *testing.T) {
	w := New()
	c := w.Cycle()
	w.Frame(frame(1, 1, 1))
	c.Played(1, func() uint64 { return 2 })
	r := c.Result()
	if r.Frames != 0 || closed(c.AfterPlay()) {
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

// Frames before Play are not judged by generation, whatever theirs.
func TestCycleIgnoresGenerationsBeforePlay(t *testing.T) {
	w := New()
	c := w.Cycle()
	w.Frame(frame(1, 1, 1))
	w.Frame(frame(7, 2, 2))
	c.Played(1, func() uint64 { return 2 })
	w.Frame(frame(2, 3, 3))
	r := c.Result()
	if r.Frames != 1 || r.Stale != 0 {
		t.Fatalf("got %+v", r)
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
}

// Each frame is compared with the session's Gen when it arrives, not with
// the one Play left.
func TestCycleComparesWithTheGenerationWhenTheFrameArrives(t *testing.T) {
	var gen atomic.Uint64
	gen.Store(2)
	w := New()
	c := w.Cycle()
	w.Frame(frame(1, 1, 1))
	c.Played(1, gen.Load)
	w.Frame(frame(2, 2, 2))
	gen.Store(3)
	w.Frame(frame(2, 3, 3))
	r := c.Result()
	if r.After != 2 || r.Stale != 1 || r.StaleGen != 2 {
		t.Fatalf("got %+v", r)
	}
	if r.Err() == nil {
		t.Fatal("a frame of a generation the session had left passed")
	}
}

// The first frame after Play must be of Play's generation, even when it
// is the session's own by the time it arrives.
func TestCycleFailsAFirstFrameOfAnotherGeneration(t *testing.T) {
	var gen atomic.Uint64
	gen.Store(2)
	w := New()
	c := w.Cycle()
	w.Frame(frame(1, 1, 1))
	c.Played(1, gen.Load)
	gen.Store(3)
	w.Frame(frame(3, 2, 2))
	r := c.Result()
	if r.Stale != 0 || r.FirstGen != 3 {
		t.Fatalf("got %+v", r)
	}
	if err := r.Err(); err == nil || !strings.Contains(err.Error(), "generation 3") {
		t.Fatalf("got %v, want a failure naming generation 3", err)
	}
}

// A frame after Play that is byte-identical to one from before the Pause
// fails, whatever its generation says.
func TestCycleFailsAnOldPictureAfterPlay(t *testing.T) {
	w := New()
	c := w.Cycle()
	w.Frame(frame(1, 1, 10))
	w.Frame(frame(1, 2, 11))
	c.Pausing()
	c.Played(1, func() uint64 { return 2 })
	w.Frame(frame(2, 3, 11))
	w.Frame(frame(2, 4, 12))
	r := c.Result()
	if r.OldPictures != 1 || r.Stale != 0 || r.Repeated {
		t.Fatalf("got %+v", r)
	}
	err := r.Err()
	if err == nil || !strings.Contains(err.Error(), "byte-identical") {
		t.Fatalf("got %v, want a failure for a picture from before the Pause", err)
	}
	oneLine(t, err)
	if p := r.Pictures(); !strings.Contains(p, "1 of the 2 pictures after Play") {
		t.Errorf("%q does not count the old picture", p)
	}
}

// A camera that repeats frames that are not flat makes the picture check
// say nothing rather than fail.
func TestCycleSaysNothingOfPicturesFromARepeatingCamera(t *testing.T) {
	w := New()
	c := w.Cycle()
	w.Frame(frame(1, 1, 9))
	w.Frame(frame(1, 2, 9))
	c.Pausing()
	c.Played(1, func() uint64 { return 2 })
	w.Frame(frame(2, 3, 9))
	c.Given(frame(2, 3, 9).Image)
	r := c.Result()
	if !r.Repeated || r.OldPictures != 1 || r.GivenOld != 0 || r.GivenUnknown != 0 {
		t.Fatalf("got %+v", r)
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	if p := r.Pictures(); !strings.Contains(p, "this camera repeated frames before the Pause, so the picture check says nothing") {
		t.Errorf("%q does not say the check says nothing", p)
	}
}

// black is an opaque black picture, as some cameras give at the start of
// a stream.
func black() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	return img
}

// busy is a picture with no two sampled pixels alike, a different one for
// each n below 256.
func busy(n uint64) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for i := range img.Pix {
		img.Pix[i] = byte(uint64(i)*31 + n*7)
	}
	return img
}

// A camera that starts each stream with two identical black frames, one
// of them inside the second kept before the Pause, passes: flat pictures
// are left out of both sets, and of FrameInto's, and only counted.
func TestCycleLeavesOutFlatPictures(t *testing.T) {
	w := New()
	var seq uint64
	send := func(gen uint64, img *image.RGBA) {
		seq++
		w.Frame(ntmediabox.Frame{Gen: gen, Seq: seq, Image: img})
	}
	send(1, black())
	c := w.Cycle()
	send(1, black())
	for range 28 {
		send(1, busy(seq))
	}
	c.Pausing()
	c.Played(1, func() uint64 { return 2 })
	send(2, black())
	send(2, black())
	for range 28 {
		send(2, busy(seq))
	}
	c.Given(black())
	c.Given(busy(seq - 1))
	r := c.Result()
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	if r.Repeated || r.Flat != 3 || r.GivenFlat != 1 || r.Given != 2 || r.BeforePictures != 28 || r.AfterPictures != 28 || r.OldPictures != 0 {
		t.Fatalf("got %+v", r)
	}
	if p := r.Pictures(); !strings.Contains(p, "0 of the 28 pictures after Play") || !strings.Contains(p, "3 flat pictures left out") {
		t.Errorf("%q does not count the pictures and the flat ones", p)
	}
	if s := r.FrameInto(); !strings.Contains(s, "1 flat picture left out") {
		t.Errorf("%q does not count FrameInto's flat picture", s)
	}
}

// A picture is flat when the pixels sampled across it are all the same.
func TestFlat(t *testing.T) {
	gray := image.NewRGBA(image.Rect(0, 0, 640, 480))
	for i := range gray.Pix {
		gray.Pix[i] = 128
	}
	spot := black()
	spot.Pix[spot.PixOffset(12, 9)] = 255 // a sampled pixel: the grid falls at x 4, 12, … and y 3, 9, …
	for _, c := range []struct {
		name string
		img  *image.RGBA
		want bool
	}{
		{"black", black(), true},
		{"gray", gray, true},
		{"empty", image.NewRGBA(image.Rectangle{}), true},
		{"busy", busy(1), false},
		{"black with one sampled pixel red", spot, false},
		{"a 4×2 picture", frame(1, 1, 1).Image, false},
	} {
		if got := flat(c.img); got != c.want {
			t.Errorf("%s: flat %v, want %v", c.name, got, c.want)
		}
	}
}

// Pictures are kept from Cycle until Pausing: a frame before the cycle,
// or between Pausing and Played, is in neither set.
func TestCycleKeepsPicturesOnlyUntilPausing(t *testing.T) {
	w := New()
	w.Frame(frame(1, 1, 8))
	c := w.Cycle()
	w.Frame(frame(1, 2, 9))
	c.Pausing()
	w.Frame(frame(1, 3, 10))
	c.Played(1, func() uint64 { return 2 })
	w.Frame(frame(2, 4, 8))
	w.Frame(frame(2, 5, 10))
	r := c.Result()
	if r.BeforePictures != 1 || r.OldPictures != 0 {
		t.Fatalf("got %+v", r)
	}
}

// What FrameInto gave after Play is judged by its picture alone: it must be
// one the frame callback got after Play and none from before the Pause.
func TestCycleJudgesWhatFrameIntoGave(t *testing.T) {
	setup := func() *Cycle {
		w := New()
		c := w.Cycle()
		w.Frame(frame(1, 1, 3))
		c.Pausing()
		c.Played(1, func() uint64 { return 2 })
		w.Frame(frame(2, 2, 5))
		w.Frame(frame(2, 3, 6))
		return c
	}
	c := setup()
	c.Given(frame(0, 0, 5).Image)
	c.Given(frame(0, 0, 6).Image)
	r := c.Result()
	if r.Given != 2 || r.GivenOld != 0 || r.GivenUnknown != 0 {
		t.Fatalf("got %+v", r)
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	if s := r.FrameInto(); !strings.Contains(s, "FrameInto gave 2 pictures after Play: 2 the frame callback got after Play, 0 byte-identical to frames from before the Pause, 0 it did not get") {
		t.Errorf("got %q", s)
	}

	c = setup()
	c.Given(frame(0, 0, 3).Image)
	r = c.Result()
	err := r.Err()
	if r.GivenOld != 1 || err == nil || !strings.Contains(err.Error(), "FrameInto") || !strings.Contains(err.Error(), "before the Pause") {
		t.Fatalf("got %+v: %v, want a failure for FrameInto giving a picture from before the Pause", r, err)
	}
	oneLine(t, err)

	c = setup()
	c.Given(frame(0, 0, 7).Image)
	r = c.Result()
	err = r.Err()
	if r.GivenUnknown != 1 || err == nil || !strings.Contains(err.Error(), "did not get after Play") {
		t.Fatalf("got %+v: %v, want a failure for a picture the callback did not get", r, err)
	}
}

// A picture is hashed within its bounds: one whose rows are not packed
// hashes as its packed copy does.
func TestCycleHashesAPictureByItsBounds(t *testing.T) {
	w := New()
	c := w.Cycle()
	c.Pausing()
	c.Played(1, func() uint64 { return 2 })
	f := frame(2, 1, 42)
	w.Frame(f)
	big := image.NewRGBA(image.Rect(0, 0, 8, 4))
	for y := range 2 {
		copy(big.Pix[y*big.Stride:], f.Image.Pix[y*f.Image.Stride:(y+1)*f.Image.Stride])
	}
	c.Given(big.SubImage(image.Rect(0, 0, 4, 2)).(*image.RGBA))
	if r := c.Result(); r.GivenUnknown != 0 || r.Given != 1 {
		t.Fatalf("a sub-picture with the same pixels hashed differently: %+v", r)
	}
}

func TestCycleHoldsAFrame(t *testing.T) {
	w := New()
	c := w.Cycle()
	var delivered atomic.Uint64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for seq := uint64(1); !closed(stop); seq++ {
			w.Frame(frame(1, seq, seq))
			delivered.Store(seq)
			time.Sleep(time.Millisecond)
		}
	}()
	seq, ok := c.Hold(time.Second)
	if !ok {
		t.Fatal("no frame held")
	}
	time.Sleep(20 * time.Millisecond)
	if got := delivered.Load(); got >= seq {
		t.Fatalf("frame %d was delivered while frame %d was held", got, seq)
	}
	c.Release()
	c.Release()
	for deadline := time.Now().Add(time.Second); delivered.Load() <= seq; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("frames did not resume after Release")
		}
	}
	close(stop)
	<-done
	if r := c.Result(); !r.Held || r.HeldSeq != seq {
		t.Fatalf("got %+v, want frame %d held", r, seq)
	}
}

func TestCycleHoldGivesUp(t *testing.T) {
	w := New()
	c := w.Cycle()
	if _, ok := c.Hold(20 * time.Millisecond); ok {
		t.Fatal("held a frame that never came")
	}
	returned := make(chan struct{})
	go func() { w.Frame(frame(1, 1, 1)); close(returned) }()
	select {
	case <-returned:
	case <-time.After(time.Second):
		c.Release()
		t.Fatal("a frame after Hold gave up was held")
	}
}

// pipeline stands in for a session as Serve and the host make one. Its
// backend takes each frame, stamped with the generation of the last
// command it handled, before it sends the one before, and handles commands
// only between frames. Its host refuses a frame of an older generation
// than its own if filter is set, as the session does, and hands the rest
// to the watch.
type pipeline struct {
	w          *Watch
	filter     bool
	gen        atomic.Uint64 // the host's Gen
	backendGen atomic.Uint64
	commands   chan func()
	stop, done chan struct{}
}

func newPipeline(w *Watch, filter bool) *pipeline {
	p := &pipeline{w: w, filter: filter, commands: make(chan func(), 8), stop: make(chan struct{}), done: make(chan struct{})}
	p.gen.Store(1)
	p.backendGen.Store(1)
	go p.run()
	return p
}

func (p *pipeline) run() {
	defer close(p.done)
	var seq uint64
	take := func() ntmediabox.Frame {
		seq++
		return frame(p.backendGen.Load(), seq, seq)
	}
	next := take()
	for !closed(p.stop) {
		f := next
		next = take()
		if !p.filter || f.Gen >= p.gen.Load() {
			p.w.Frame(f)
		}
		for handled := false; !handled; {
			select {
			case cmd := <-p.commands:
				cmd()
			default:
				handled = true
			}
		}
		time.Sleep(time.Millisecond)
	}
}

func (p *pipeline) Pause() error { p.commands <- func() {}; return nil }
func (p *pipeline) Play() error {
	g := p.gen.Add(1)
	p.commands <- func() { p.backendGen.Store(g) }
	return nil
}
func (p *pipeline) Gen() uint64 { return p.gen.Load() }
func (p *pipeline) close()      { close(p.stop); <-p.done }

// HoldAcrossPausePlay leaves a frame of the generation before Play on its
// way until Played has been called, so a host that does not refuse it
// fails the check, and one that does passes with a frame missing between
// the held one and the first after Play.
func TestHoldAcrossPausePlay(t *testing.T) {
	for _, filter := range []bool{true, false} {
		w := New()
		p := newPipeline(w, filter)
		<-w.Started()
		c := w.Cycle()
		time.Sleep(10 * time.Millisecond)
		if err := c.HoldAcrossPausePlay(p, 10*time.Millisecond, time.Second); err != nil {
			t.Fatal(err)
		}
		select {
		case <-c.AfterPlay():
		case <-time.After(time.Second):
			t.Fatal("no frame after Play")
		}
		time.Sleep(10 * time.Millisecond)
		p.close()
		r := c.Result()
		t.Logf("filter %v: %v; %s", filter, r, r.Race())
		err := r.Err()
		if filter {
			// The frame on its way was refused, so one is missing.
			if !r.Held || r.FirstSeq < r.HeldSeq+2 {
				t.Fatalf("held frame %d, first after Play %d: want a frame on its way between them", r.HeldSeq, r.FirstSeq)
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(r.Race(), "in flight across Pause and Play") {
				t.Errorf("%q does not say a frame was in flight", r.Race())
			}
			continue
		}
		// The frame on its way is the first after Play, of the generation
		// before it.
		if !r.Held || r.FirstSeq != r.HeldSeq+1 || r.FirstGen != 1 {
			t.Fatalf("held frame %d, first after Play %d of generation %d: want the next frame, of generation 1", r.HeldSeq, r.FirstSeq, r.FirstGen)
		}
		if err == nil || !strings.Contains(err.Error(), "another generation") {
			t.Fatalf("without the filter got %v, want a failure for a frame of another generation", err)
		}
		if !strings.Contains(r.Race(), "a frame from before Play reached the callback after it") {
			t.Errorf("%q does not say the frame got through", r.Race())
		}
	}
}

func TestCycleRaceNotExercised(t *testing.T) {
	w := New()
	c := w.Cycle()
	go func() { w.Frame(frame(1, 4, 4)) }()
	if _, ok := c.Hold(time.Second); !ok {
		t.Fatal("no frame held")
	}
	c.Pausing()
	c.Played(1, func() uint64 { return 2 })
	c.Release()
	w.Frame(frame(2, 5, 5))
	r := c.Result()
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	if s := r.Race(); !strings.Contains(s, "the race was not exercised in this run") {
		t.Errorf("%q does not say the race was not exercised", s)
	}
}

// Frame runs on the session's reader goroutine while the test's goroutine
// calls Played and Result. Run with -race.
func TestCycleFromTheFrameGoroutine(t *testing.T) {
	w := New()
	c := w.Cycle()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for seq := uint64(1); !closed(stop); seq++ {
			w.Frame(frame(2, seq, seq))
		}
	}()
	<-w.Started()
	c.Pausing()
	c.Played(1, func() uint64 { return 2 })
	<-c.AfterPlay()
	for c.Result().Frames < 100 {
		_ = c.Result().String()
	}
	close(stop)
	<-done
	if r := c.Result(); r.Stale != 0 || r.Err() != nil {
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
