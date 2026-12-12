// Package pausecheck follows a camera session through a Pause and the Play
// after it, for the device checks: Camera Check on iOS and iPadOS, and
// Camera Lab's -check-pause with a worker in its own process. A Play after
// a Pause starts a new generation, and no frame from before the Pause may
// be delivered after it. The package judges frames by their generation
// and by their pictures, which it hashes in memory and compares; it keeps
// no picture, and what it reports are generations, sequence numbers,
// counts and times, never a hash or a pixel.
package pausecheck

import (
	"encoding/binary"
	"fmt"
	"hash/maphash"
	"image"
	"sync"
	"sync/atomic"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

// Watch follows the frames a session delivers, from the frame callback.
// It times the first frame, and hands each frame to the current Cycle,
// one Pause and the Play after it. Frame is called from the frame
// callback, the rest from the goroutine that drives the session.
type Watch struct {
	start   time.Time
	seed    maphash.Seed
	started chan struct{}
	first   atomic.Int64 // from start to the first frame, stored before seen
	seen    atomic.Bool
	cycle   atomic.Pointer[Cycle]
}

// New starts the clock for the first frame. Call it just before the
// session starts.
func New() *Watch {
	return &Watch{start: time.Now(), seed: maphash.MakeSeed(), started: make(chan struct{})}
}

// Frame records a frame. Call it from the frame callback for each frame
// the session hands it, from one goroutine at a time, as a session calls
// its callback. It takes no lock. While the current cycle is told to hold
// a frame, it holds this one, and returns only once the cycle lets it go.
func (w *Watch) Frame(f ntmediabox.Frame) {
	if !w.seen.Load() {
		w.first.Store(int64(time.Since(w.start)))
		w.seen.Store(true)
		close(w.started)
	}
	if c := w.cycle.Load(); c != nil {
		c.frame(f)
	}
}

// Started is closed at the first frame.
func (w *Watch) Started() <-chan struct{} { return w.started }

// FirstFrame returns how long after New the first frame came, and false
// before one has.
func (w *Watch) FirstFrame() (time.Duration, bool) {
	if !w.seen.Load() {
		return 0, false
	}
	return time.Duration(w.first.Load()), true
}

// Cycle starts a cycle and makes it the one Frame feeds. From now until
// Pausing it keeps the hash of each frame's picture, so call it about a
// second before the Pause.
func (w *Watch) Cycle() *Cycle {
	c := &Cycle{w: w, held: make(chan uint64, 1), release: make(chan struct{}), afterPlay: make(chan struct{})}
	c.keeping.Store(true)
	w.cycle.Store(c)
	return c
}

// hash hashes img's pixels within its bounds, row by row, with its size,
// so a picture and a packed copy of it hash alike.
func (w *Watch) hash(img *image.RGBA) uint64 {
	var h maphash.Hash
	h.SetSeed(w.seed)
	b := img.Rect
	var size [8]byte
	binary.BigEndian.PutUint32(size[:4], uint32(b.Dx()))
	binary.BigEndian.PutUint32(size[4:], uint32(b.Dy()))
	h.Write(size[:])
	for y := b.Min.Y; y < b.Max.Y; y++ {
		i := img.PixOffset(b.Min.X, y)
		h.Write(img.Pix[i : i+4*b.Dx()])
	}
	return h.Sum64()
}

// pictures is a set of picture hashes that one goroutine adds to and any
// reads, without a lock. Past its room it keeps no more and says so.
type pictures struct {
	h    [1024]atomic.Uint64
	n    atomic.Int64
	full atomic.Bool
}

func (p *pictures) add(h uint64) {
	n := p.n.Load()
	if n == int64(len(p.h)) {
		p.full.Store(true)
		return
	}
	p.h[n].Store(h)
	p.n.Store(n + 1)
}

func (p *pictures) has(h uint64) bool {
	n := p.n.Load()
	for i := range n {
		if p.h[i].Load() == h {
			return true
		}
	}
	return false
}

// Commands are the session's calls HoldAcrossPausePlay makes.
// *ntcamera.Session has them.
type Commands interface {
	Pause() error
	Play() error
	Gen() uint64
}

// Cycle follows one Pause and the Play after it. It keeps the hashes of
// the pictures from its start until Pausing, and after Played judges each
// frame by its generation and its picture, and each picture FrameInto
// gave. It can hold a frame inside the frame callback, so that the backend
// is left with the next frame on its way across the Pause and the Play.
type Cycle struct {
	w *Watch

	keeping atomic.Bool // pictures are kept as before the Pause
	before  pictures
	repeats atomic.Int64 // pictures before the Pause the same as one before them

	hold     atomic.Bool
	held     chan uint64
	release  chan struct{}
	released atomic.Bool
	heldSeq  uint64 // set by Hold, on the driving goroutine
	isHeld   bool

	// Played sets these before played, and frame and Result read them
	// only after they see played.
	playedAt    time.Time
	beforeGen   uint64
	afterGen    uint64
	gen         func() uint64
	played      atomic.Bool
	afterPlay   chan struct{}
	frames      atomic.Int64 // frames after Play
	stale       atomic.Int64 // of those, frames not of the session's generation
	staleGen    atomic.Uint64
	firstGen    atomic.Uint64 // the first frame after Play's, stored before frames counts it
	firstSeq    atomic.Uint64
	firstAfter  atomic.Int64
	after       pictures
	oldPictures atomic.Int64 // frames after Play whose picture is one from before the Pause
	flat        atomic.Int64 // frames left out of both sets as flat

	givenMu   sync.Mutex
	given     []uint64
	givenFlat int64
}

func (c *Cycle) frame(f ntmediabox.Frame) {
	if !c.played.Load() {
		if c.keeping.Load() && f.Image != nil {
			if flat(f.Image) {
				c.flat.Add(1)
			} else {
				h := c.w.hash(f.Image)
				if c.before.has(h) {
					c.repeats.Add(1)
				}
				c.before.add(h)
			}
		}
	} else {
		if gen := c.gen(); f.Gen != gen {
			if c.stale.Load() == 0 {
				c.staleGen.Store(f.Gen)
			}
			c.stale.Add(1)
		}
		if f.Image != nil {
			if flat(f.Image) {
				c.flat.Add(1)
			} else {
				h := c.w.hash(f.Image)
				if c.before.has(h) {
					c.oldPictures.Add(1)
				}
				c.after.add(h)
			}
		}
		if c.frames.Load() == 0 {
			c.firstGen.Store(f.Gen)
			c.firstSeq.Store(f.Seq)
			c.firstAfter.Store(int64(time.Since(c.playedAt)))
			c.frames.Add(1)
			close(c.afterPlay)
		} else {
			c.frames.Add(1)
		}
	}
	if c.hold.CompareAndSwap(true, false) {
		c.held <- f.Seq
		<-c.release
	}
}

// Pausing stops keeping pictures as from before the Pause. Call it just
// before Pause.
func (c *Cycle) Pausing() { c.keeping.Store(false) }

// Played records that Play has returned. Call it once, at once. before is
// the session's Gen from before the Pause, and gen reads the session's
// Gen: Session.Gen, which is an atomic read and safe to call from the
// frame callback. From now each frame is compared with gen as it arrives.
func (c *Cycle) Played(before uint64, gen func() uint64) {
	c.keeping.Store(false)
	c.playedAt, c.beforeGen, c.gen = time.Now(), before, gen
	c.afterGen = gen()
	c.played.Store(true)
}

// AfterPlay is closed at the first frame after Played.
func (c *Cycle) AfterPlay() <-chan struct{} { return c.afterPlay }

// Hold holds the next frame inside the frame callback and returns its
// sequence number once it is held, or false if none came within limit.
// The frame callback, and with it the session's reading, waits until
// Release.
func (c *Cycle) Hold(limit time.Duration) (uint64, bool) {
	c.hold.Store(true)
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case seq := <-c.held:
		c.heldSeq, c.isHeld = seq, true
	case <-timer.C:
		if c.hold.CompareAndSwap(true, false) {
			return 0, false
		}
		// The frame callback took the hold as the time ran out.
		c.heldSeq, c.isHeld = <-c.held, true
	}
	return c.heldSeq, true
}

// Release lets a held frame go. Later calls do nothing.
func (c *Cycle) Release() {
	if c.released.CompareAndSwap(false, true) {
		close(c.release)
	}
}

// HoldAcrossPausePlay holds a frame in the frame callback, waits settle so
// the backend takes the next frame and is left sending it, calls Pause and
// Play back to back, tells the cycle Play has returned, and only then lets
// the held frame go. The frame the backend took before it handled the
// Pause then reaches the session after Play has returned, where the cycle
// judges it. It fails if no frame came within limit to hold, or Pause or
// Play fails.
func (c *Cycle) HoldAcrossPausePlay(s Commands, settle, limit time.Duration) error {
	defer c.Release()
	if _, ok := c.Hold(limit); !ok {
		return fmt.Errorf("no frame to hold in %v", limit)
	}
	time.Sleep(settle)
	before := s.Gen()
	c.Pausing()
	if err := s.Pause(); err != nil {
		return fmt.Errorf("Pause: %w", err)
	}
	if err := s.Play(); err != nil {
		return fmt.Errorf("Play: %w", err)
	}
	c.Played(before, s.Gen)
	return nil
}

// Given records a picture FrameInto gave after Play, to be judged by
// Result. Call it from one goroutine at a time, with the picture as
// FrameInto left it. A flat picture is only counted, as the cycle keeps
// none.
func (c *Cycle) Given(img *image.RGBA) {
	if flat(img) {
		c.givenMu.Lock()
		c.givenFlat++
		c.givenMu.Unlock()
		return
	}
	h := c.w.hash(img)
	c.givenMu.Lock()
	c.given = append(c.given, h)
	c.givenMu.Unlock()
}

// flat says whether img looks like one color: the 64 pixels sampled on an
// 8 by 8 grid across it are all the same, as in the blank frames some
// cameras give at the start of a stream, or with the lens covered. Such
// pictures are left out of the comparison, since two of them can be
// byte-identical without either being late. An empty picture is flat.
func flat(img *image.RGBA) bool {
	b := img.Rect
	if b.Empty() {
		return true
	}
	at := func(i, j int) [4]byte {
		o := img.PixOffset(b.Min.X+(2*i+1)*b.Dx()/16, b.Min.Y+(2*j+1)*b.Dy()/16)
		return [4]byte(img.Pix[o : o+4])
	}
	first := at(0, 0)
	for j := range 8 {
		for i := range 8 {
			if at(i, j) != first {
				return false
			}
		}
	}
	return true
}

// Result is what a cycle has seen.
type Result struct {
	// Before is the session's Gen before the Pause and After the one Play
	// left, both zero before Played.
	Before, After uint64
	// Frames counts the frames after Play, and Stale those of them whose
	// generation was not the session's when they arrived, the first of
	// generation StaleGen.
	Frames, Stale int64
	StaleGen      uint64
	// FirstGen and FirstSeq are the generation and sequence number of the
	// first frame after Play, which came FirstAfterPlay after Play
	// returned. Since is the time from Play's return to the Result.
	FirstGen, FirstSeq    uint64
	FirstAfterPlay, Since time.Duration
	// Held says a frame was held, the one numbered HeldSeq.
	Held    bool
	HeldSeq uint64
	// BeforePictures counts the pictures kept from before the Pause, and
	// Repeated says two of them were the same, as from a camera with its
	// lens covered, which makes the comparison of pictures say nothing.
	// OldPictures counts the frames after Play whose picture is one of
	// those. Full says more frames came after Play than the cycle keeps
	// pictures of.
	BeforePictures, OldPictures int64
	Repeated, Full              bool
	// Given counts the pictures FrameInto gave after Play, GivenOld those
	// the same as one from before the Pause, unless Repeated, and
	// GivenUnknown those the frame callback did not get after Play; flat
	// ones are neither.
	Given, GivenOld, GivenUnknown int64
	// Flat counts the frames, before the Pause and after Play, and
	// GivenFlat the pictures FrameInto gave, that were left out as flat
	// (see flat). AfterPictures counts the pictures kept after Play.
	Flat, GivenFlat, AfterPictures int64
}

// Result returns what the cycle has seen so far.
func (c *Cycle) Result() Result {
	r := Result{Held: c.isHeld, HeldSeq: c.heldSeq}
	r.BeforePictures = c.before.n.Load()
	r.Repeated = c.repeats.Load() > 0
	r.Flat = c.flat.Load()
	if !c.played.Load() {
		return r
	}
	r.Before, r.After, r.Since = c.beforeGen, c.afterGen, time.Since(c.playedAt)
	if r.Stale = c.stale.Load(); r.Stale > 0 {
		r.StaleGen = c.staleGen.Load()
	}
	if r.Frames = c.frames.Load(); r.Frames > 0 {
		r.FirstGen, r.FirstSeq = c.firstGen.Load(), c.firstSeq.Load()
		r.FirstAfterPlay = time.Duration(c.firstAfter.Load())
	}
	r.OldPictures = c.oldPictures.Load()
	r.AfterPictures = c.after.n.Load()
	r.Full = c.after.full.Load()
	c.givenMu.Lock()
	given := c.given
	r.Given, r.GivenFlat = c.givenFlat, c.givenFlat
	c.givenMu.Unlock()
	for _, h := range given {
		r.Given++
		switch {
		case !r.Repeated && c.before.has(h):
			r.GivenOld++
		case !c.after.has(h) && !r.Full:
			r.GivenUnknown++
		}
	}
	return r
}

// Err returns, in one line, why the cycle failed the check, or nil: Play
// left Gen as it was before the Pause; a frame of another generation than
// the session's came after it; no frame came after it; the first frame
// after it was not of its generation; or, unless the camera repeated
// frames before the Pause, a frame after it, or a picture FrameInto gave
// after it, was byte-identical to a frame from before the Pause; or
// FrameInto gave a picture the frame callback did not get after Play.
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
	case !r.Repeated && r.OldPictures > 0:
		return fmt.Errorf("after Play returned the frame callback got %d %s byte-identical to one from before the Pause", r.OldPictures, plural(r.OldPictures, "frame", "frames"))
	case r.GivenOld > 0:
		return fmt.Errorf("after Play returned FrameInto gave %d %s byte-identical to a frame from before the Pause", r.GivenOld, plural(r.GivenOld, "picture", "pictures"))
	case r.GivenUnknown > 0:
		return fmt.Errorf("after Play returned FrameInto gave %d %s the frame callback did not get after Play", r.GivenUnknown, plural(r.GivenUnknown, "picture", "pictures"))
	}
	return nil
}

// String gives what came after Play, with its timings and counts, in one
// line.
func (r Result) String() string {
	s := fmt.Sprintf("Gen %d before Pause, %d after Play", r.Before, r.After)
	if r.Frames == 0 {
		return s + fmt.Sprintf("; no frame in the %v after Play returned", round(r.Since))
	}
	return s + fmt.Sprintf("; first frame after Play %v after Play returned, of generation %d; %d %s after Play, %d of another generation",
		round(r.FirstAfterPlay), r.FirstGen, r.Frames, plural(r.Frames, "frame", "frames"), r.Stale)
}

// Pictures says in one line how the pictures after Play compare with those
// from before the Pause, in counts only.
func (r Result) Pictures() string {
	flat := ""
	if r.Flat > 0 {
		flat = fmt.Sprintf("; %d flat %s left out", r.Flat, plural(r.Flat, "picture", "pictures"))
	}
	switch {
	case r.BeforePictures == 0:
		return "no picture was kept from before the Pause, so the picture check says nothing" + flat
	case r.Repeated:
		return "this camera repeated frames before the Pause, so the picture check says nothing" + flat
	}
	s := fmt.Sprintf("%d of the %d %s after Play byte-identical to one of the %d from before the Pause",
		r.OldPictures, r.AfterPictures, plural(r.AfterPictures, "picture", "pictures"), r.BeforePictures)
	if r.Full {
		s += "; more frames came after Play than are kept"
	}
	return s + flat
}

// Compared says whether the pictures after Play were compared with some
// from before the Pause: some were kept, and the camera did not repeat
// frames.
func (r Result) Compared() bool { return r.BeforePictures > 0 && !r.Repeated }

// Race says in one line whether a frame was on its way across the Pause
// and the Play of a cycle that held one: the backend numbers every frame
// it takes, so a gap between the held frame and the first after Play is a
// frame taken before the Pause that the session did not deliver.
func (r Result) Race() string {
	switch {
	case !r.Held:
		return "no frame was held"
	case r.Frames == 0:
		return fmt.Sprintf("held frame %d; no frame after Play", r.HeldSeq)
	case r.FirstGen != r.After:
		return fmt.Sprintf("held frame %d, first frame after Play %d, of generation %d: a frame from before Play reached the callback after it", r.HeldSeq, r.FirstSeq, r.FirstGen)
	case r.FirstSeq >= r.HeldSeq+2:
		n := r.FirstSeq - r.HeldSeq - 1
		return fmt.Sprintf("held frame %d, first frame after Play %d: %d %s taken between them did not reach the callback, so a frame was in flight across Pause and Play",
			r.HeldSeq, r.FirstSeq, n, plural(int64(n), "frame", "frames"))
	}
	return fmt.Sprintf("held frame %d, first frame after Play %d: no frame was in flight across Pause and Play, so the race was not exercised in this run", r.HeldSeq, r.FirstSeq)
}

// FrameInto says in one line what FrameInto gave after Play, in counts.
func (r Result) FrameInto() string {
	return fmt.Sprintf("FrameInto gave %d %s after Play: %d the frame callback got after Play, %d byte-identical to frames from before the Pause, %d it did not get, %d flat %s left out",
		r.Given, plural(r.Given, "picture", "pictures"), r.Given-r.GivenOld-r.GivenUnknown-r.GivenFlat, r.GivenOld, r.GivenUnknown,
		r.GivenFlat, plural(r.GivenFlat, "picture", "pictures"))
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
