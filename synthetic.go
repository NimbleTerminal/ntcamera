package ntcamera

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"nimbleterminal.dev/ntcamera/internal/avfoundation"
	"nimbleterminal.dev/ntmediabox"
)

// SyntheticDevice is the Mode.Device of the synthetic camera: a moving test
// pattern that ntcamera draws itself, for testing a program's capture path
// where there is no camera, as in the iOS Simulator or on a build machine.
// Only StartSyntheticSession opens it. ListDevices never lists it, and
// StartSession treats the name as it would any camera that is not there,
// so the synthetic camera is never chosen for a program, nor put in a real
// camera's place.
const SyntheticDevice = "ntcamera-synthetic"

// StartSyntheticSession starts a session on the synthetic camera, in this
// process, on every platform. It needs no permission and no worker. mode
// must name SyntheticDevice with Format "BGRA"; any width and height from 1
// to ntmediabox.MaxFrameSide works, and Reconfigure accepts any such size.
//
// Its frames cannot pass for a camera picture: color bars over the word
// SYNTHETIC, a square that moves a step each frame, and a strip of 16
// cells at the bottom that counts the frames delivered in binary, white
// for one. The session's statuses, controls and callbacks behave as a
// camera session's: Playing once started, Paused after Pause, Idle after
// Stop, frames at most 30 a second tagged with the generation. Output,
// Mirror and MaxFrameRate apply as for a camera; Upright leaves the pattern
// as drawn, as for an external camera. It is never interrupted and never
// fails by itself; the session's Synthetic camera does either on request.
func StartSyntheticSession(mode Mode, opts SessionOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*Session, error) {
	if mode.Device != SyntheticDevice || mode.Format != "BGRA" {
		return nil, errors.New("ntcamera: the synthetic camera's mode is SyntheticDevice in BGRA")
	}
	cam := new(syntheticCamera)
	start := func(_ WorkerConfig, mode Mode, opts captureOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
		return startInProcess(mode.Device, cam, opts, onStatus, onFrame), nil
	}
	s, err := startSession(start, WorkerConfig{}, mode, opts, onStatus, onFrame)
	if err != nil {
		return nil, err
	}
	s.synthetic = &SyntheticCamera{cam: cam}
	return s, nil
}

// SyntheticCamera is the camera behind a session that StartSyntheticSession
// started. Its calls make that session report what a camera's session
// reports when the system interrupts the camera, when the interruption
// ends, and when capture fails, through the same calls and statuses, so a
// program can test how it handles each where there is no camera. HoldFrame
// makes a frame late, as a program that reads frames slowly makes them.
// Nothing else interrupts, fails or holds it. Its calls are safe from any
// goroutine. As for a camera, the session reads an interruption, or its
// end, within a tick of the backend, a thirtieth of a second, and a
// failure within two: the backend notices it on one tick and reports it on
// the next. On a nil SyntheticCamera, which Synthetic returns for a
// session on a camera, its calls do nothing.
type SyntheticCamera struct {
	cam *syntheticCamera
}

// Synthetic returns the synthetic camera behind a session that
// StartSyntheticSession started, and nil for any other session.
func (s *Session) Synthetic() *SyntheticCamera { return s.synthetic }

// Interrupt interrupts the camera for the given reason, as iOS interrupts
// a camera, until EndInterruption. While the session plays it reads
// Playing, delivers no frames, and Interruption returns the reason, which
// reads InterruptedOther if it is not one of the named reasons; whenever
// it is not playing, Interruption reads NotInterrupted, as for a camera.
// The interruption lasts through Pause, Play, Stop and Reconfigure, as
// the system's does while its cause lasts, and a start while interrupted
// plays interrupted. iOS may instead refuse such a start: by reading the
// capture code, a session started while iOS would interrupt it fails to
// start. To test that, Fail the camera while it is off, with the error a
// failed start gives ("AVFoundation could not start the capture
// session"). Interrupt(NotInterrupted) is EndInterruption.
func (c *SyntheticCamera) Interrupt(why Interruption) {
	if c == nil {
		return
	}
	if why < NotInterrupted || why > InterruptedOther {
		why = InterruptedOther
	}
	c.cam.interrupted.Store(int32(why))
}

// EndInterruption ends an interruption: frames return by themselves,
// without Play, and Interruption reads NotInterrupted.
func (c *SyntheticCamera) EndInterruption() {
	if c != nil {
		c.cam.interrupted.Store(int32(NotInterrupted))
	}
}

// Fail makes capture fail with err, as a camera fails that stops by itself:
// the camera turns off, the session reports Failed with err's text in its
// status and Failure, and StatusError and Failure match
// ErrPermissionDenied, ErrPermissionTimeout and ErrDeviceUnavailable as
// for a worker's error, by the text err begins with. The text is made what
// the media protocol carries: valid UTF-8, each run of invalid bytes
// replaced by U+FFFD; each control character, and each Unicode line, paragraph or
// direction control, replaced by a space; and cut to
// ntmediabox.MaxErrBytes bytes at a character boundary. Failure's text is
// that text. A nil err, or one whose text is empty, fails as an iOS camera
// that stops by itself does, matching ErrDeviceUnavailable.
// Reconfigure starts the camera again.
//
// The failure is taken the next time the camera runs. While it plays,
// interrupted or not, the next tick takes it. While it is off, its next
// start does, before the session reads Playing, as a camera that cannot
// start fails. The camera starts on Play after Pause; on Play after Stop
// and a Reconfigure; and on Reconfigure of a session the program has not
// paused or stopped, as after a failure. Reconfigure of a paused or
// stopped session loads the mode paused without starting the camera, so
// the failure waits for the Play after it. A second Fail before the
// failure is taken replaces the first.
func (c *SyntheticCamera) Fail(err error) {
	if c == nil {
		return
	}
	var text string
	if err != nil {
		text = protocolText(err.Error())
	}
	if strings.TrimSpace(text) == "" {
		text = fmt.Sprintf("%v: the capture session stopped", ErrDeviceUnavailable)
	}
	failure := errors.New(text)
	c.cam.fault.Store(&failure)
}

// HoldFrame holds the camera's next frame on its way to the session, so a
// program can test what it does with a frame that comes late: the camera
// takes the frame, which carries the generation in force and the next
// count on its strip, and the backend keeps it, sending nothing and
// handling no command, until release is called. A frame held across Pause
// and Play is one the camera took before the Pause that reaches the
// session after the Play, as when a frame callback is slow.
//
// Commands sent meanwhile return as usual while the backend reads them
// ahead, and it handles them, in order, once the frame has gone. It reads
// about 17 ahead (ntmediabox's queue of 16, and one waiting to join it).
// The next command waits, as for a backend that has stopped reading,
// until release, until Close, or until ntmediabox's write timeout of five
// seconds ends the connection: the session then dies with that error, and
// the end of the connection lets the frame go.
//
// HoldFrame returns once the camera has taken that frame, which a playing
// camera that is not interrupted does at its next tick, or under
// MaxFrameRate at the next tick the cap lets a frame through, up to one
// interval of the cap later. If ctx ends first, as it will while the
// camera is off, it returns ctx's error and holds nothing. One frame is
// held at a time: while one is held or awaited it returns an error. The
// first call of release lets the frame go and later ones do nothing. Close
// lets a held frame go and returns without waiting for release, and after
// Close, or any other end of the connection, HoldFrame returns io.EOF. On
// a nil SyntheticCamera it holds nothing, returns an error, and its
// release does nothing.
func (c *SyntheticCamera) HoldFrame(ctx context.Context) (release func(), err error) {
	if c == nil {
		return func() {}, errors.New("ntcamera: not a synthetic session, so no frame to hold")
	}
	return c.cam.holdNext(ctx)
}

// protocolText is s as a status's error can carry it whole: valid UTF-8,
// with control characters and the Unicode line, paragraph and direction
// controls that ntmediabox strips each replaced by a space, and no longer
// than ntmediabox.MaxErrBytes. Invalid UTF-8 would end the connection, and
// the rest would be stripped or cut on the way.
func protocolText(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f,
			r == 0x061c, r == 0x200e, r == 0x200f, r == 0x2028, r == 0x2029,
			r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD"))
	if len(s) <= ntmediabox.MaxErrBytes {
		return s
	}
	cut := ntmediabox.MaxErrBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// startInProcess serves cam in the host's process over an in-memory
// connection, as a worker serves a camera over a socket. When the
// connection ends, by Close or because a write timed out or failed, a
// camera that can hold a frame (the synthetic camera's HoldFrame) lets it
// go, and then the end waits until the backend has finished.
func startInProcess(device string, cam capture, opts captureOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) *ntmediabox.Client {
	host, backend := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer backend.Close()
		_ = serveWith(backend, device, cam, opts)
	}()
	return ntmediabox.NewClientWithOptions(host, opts.clientOptions(onStatus, onFrame, func() {
		if h, ok := cam.(holder); ok {
			h.end()
		}
		<-done
	}))
}

// holder is a camera that can hold a frame on its way, which it lets go,
// holding none after, when its connection ends.
type holder interface {
	end()
}

// syntheticCamera draws the synthetic camera's frames. Serve calls it from
// one goroutine; SyntheticCamera sets interrupted and fault from any.
type syntheticCamera struct {
	width, height int
	// still is the pattern's unmoving part at capture size, in BGRA as a
	// camera gives it, so frames are sampled as AVFoundation's are.
	still   []byte
	sampler avfoundation.Sampler
	frames  uint64 // frames delivered, which the counter shows
	// delivered says a frame has come since the camera started.
	delivered bool

	// interrupted is the Interruption the program set, or NotInterrupted.
	interrupted atomic.Int32
	// fault is a failure the program set, which the next frame or
	// liveness check takes while the camera plays.
	fault atomic.Pointer[error]

	// holdMu guards hold and ended. hold is the frame the program asked
	// to hold (SyntheticCamera.HoldFrame), awaited or held, and ended says
	// the session has closed, after which nothing is held.
	holdMu sync.Mutex
	hold   *frameHold
	ended  bool
}

// frameHold is a frame the program asked the synthetic camera to hold.
type frameHold struct {
	held    bool          // the frame is taken and held; guarded by holdMu
	taken   chan struct{} // closed once it is held, or the hold ends unheld
	release chan struct{} // closed to let it go
	once    sync.Once
}

// let lets the held frame go. Only its first call does anything.
func (h *frameHold) let() { h.once.Do(func() { close(h.release) }) }

// holdNext asks for the next frame to be held and waits for it to be
// taken, as HoldFrame describes.
func (c *syntheticCamera) holdNext(ctx context.Context) (func(), error) {
	c.holdMu.Lock()
	switch {
	case c.ended:
		c.holdMu.Unlock()
		return func() {}, io.EOF
	case c.hold != nil:
		c.holdMu.Unlock()
		return func() {}, errors.New("ntcamera: the synthetic camera already holds a frame")
	}
	h := &frameHold{taken: make(chan struct{}), release: make(chan struct{})}
	c.hold = h
	c.holdMu.Unlock()
	select {
	case <-h.taken:
	case <-ctx.Done():
	}
	c.holdMu.Lock()
	defer c.holdMu.Unlock()
	// A frame taken as ctx ended is held all the same, so it is returned.
	if h.held {
		return h.let, nil
	}
	if c.hold == h {
		c.hold = nil
	}
	if c.ended {
		return func() {}, io.EOF
	}
	return func() {}, ctx.Err()
}

// holdFrame keeps the frame just taken, if the program asked to hold one,
// until the program or the session's end lets it go. Serve calls it from
// Frame, so the backend sends nothing and handles no command meanwhile.
func (c *syntheticCamera) holdFrame() {
	c.holdMu.Lock()
	h := c.hold
	if h == nil || h.held || c.ended {
		c.holdMu.Unlock()
		return
	}
	h.held = true
	close(h.taken)
	c.holdMu.Unlock()
	<-h.release
	c.holdMu.Lock()
	if c.hold == h {
		c.hold = nil
	}
	c.holdMu.Unlock()
}

// end lets go of a held frame, wakes a HoldFrame still waiting for one,
// and holds nothing after, as the session closes.
func (c *syntheticCamera) end() {
	c.holdMu.Lock()
	defer c.holdMu.Unlock()
	c.ended = true
	h := c.hold
	if h == nil {
		return
	}
	h.let()
	if !h.held {
		c.hold = nil
		close(h.taken)
	}
}

// interruption reports what the program set. Serve asks it only while the
// camera plays.
func (c *syntheticCamera) interruption() Interruption {
	return Interruption(c.interrupted.Load())
}

// alive takes a failure the program set. The decoder asks on ticks that
// the rate cap skips, so a failure comes within a tick whatever the cap.
func (c *syntheticCamera) alive() error {
	if p := c.fault.Swap(nil); p != nil {
		return *p
	}
	return nil
}

func (c *syntheticCamera) Start(format string, width, height int) error {
	if format != "BGRA" || width < 1 || height < 1 || width > ntmediabox.MaxFrameSide || height > ntmediabox.MaxFrameSide {
		return errors.New("ntcamera: invalid synthetic camera mode")
	}
	// A failure set while the camera was off fails its start.
	if err := c.alive(); err != nil {
		return err
	}
	c.width, c.height = width, height
	c.still = drawStill(width, height)
	c.delivered = false
	return nil
}

// Release lets go of the pattern, as a camera lets go of its buffers.
func (c *syntheticCamera) Release() error {
	c.still = nil
	c.sampler = avfoundation.Sampler{}
	c.delivered = false
	return nil
}

// captureInfo is what an external camera's frames would report: the
// pattern is its buffer, at the mode's size in BGRA, and it is never
// turned, so no angle or interface orientation is read.
func (c *syntheticCamera) captureInfo() (CaptureInfo, bool) {
	if !c.delivered {
		return CaptureInfo{}, false
	}
	return CaptureInfo{Buffer: image.Pt(c.width, c.height), PixelFormat: "BGRA", InterfaceAngle: -1, HorizonAngle: -1, TurnSource: TurnNone}, true
}

func (c *syntheticCamera) Frame(boxW, boxH int) ([]byte, int, int, error) {
	if c.still == nil {
		return nil, 0, 0, errors.New("ntcamera: the synthetic camera is off")
	}
	if err := c.alive(); err != nil {
		return nil, 0, 0, err
	}
	// An interrupted camera has no frame, as on iOS.
	if c.interruption() != NotInterrupted {
		return nil, 0, 0, nil
	}
	pix, w, h, err := c.sampler.Turned(c.still, c.width, c.height, 4*c.width, boxW, boxH, 0)
	if err != nil {
		return nil, 0, 0, err
	}
	c.frames++
	c.delivered = true
	drawMoving(pix, w, h, c.frames)
	c.holdFrame()
	return pix, w, h, nil
}

// The test pattern's colors, as red, green and blue.
var (
	patternBars = [7][3]byte{
		{191, 191, 191}, {191, 191, 0}, {0, 191, 191}, {0, 191, 0},
		{191, 0, 191}, {191, 0, 0}, {0, 0, 191},
	}
	patternBand = [3]byte{16, 16, 16}
	patternInk  = [3]byte{255, 255, 255}
	counterOff  = [3]byte{64, 64, 64}
)

// counterBits is how many cells the frame counter has.
const counterBits = 16

// The word on the pattern, in a five by seven font: one byte a row, the
// leftmost column in bit 4.
var patternWord = [...][7]byte{
	{0x0E, 0x11, 0x10, 0x0E, 0x01, 0x11, 0x0E}, // S
	{0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04}, // Y
	{0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11}, // N
	{0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04}, // T
	{0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11}, // H
	{0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F}, // E
	{0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04}, // T
	{0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E}, // I
	{0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E}, // C
}

// drawStill draws the unmoving part of the pattern in BGRA: seven color
// bars over the top three quarters, and below them a dark band with the
// word in white across its upper part.
func drawStill(w, h int) []byte {
	pix := make([]byte, w*h*4)
	set := func(x, y int, c [3]byte) {
		i := 4 * (y*w + x)
		pix[i], pix[i+1], pix[i+2], pix[i+3] = c[2], c[1], c[0], 255
	}
	bars := max(1, h*3/4)
	for y := range h {
		for x := range w {
			c := patternBand
			if y < bars {
				c = patternBars[x*len(patternBars)/w]
			}
			set(x, y, c)
		}
	}
	// The word fills the band's upper three fifths, centered, with one
	// empty column between letters.
	cols := len(patternWord)*6 - 1
	cell := min((h-bars)*3/5/7, w*9/10/cols)
	if cell < 1 {
		return pix
	}
	x0, y0 := (w-cols*cell)/2, bars+((h-bars)*3/5-7*cell)/2
	for i, glyph := range patternWord {
		for row, bits := range glyph {
			for col := range 5 {
				if bits&(0x10>>col) == 0 {
					continue
				}
				for dy := range cell {
					for dx := range cell {
						set(x0+(6*i+col)*cell+dx, y0+row*cell+dy, patternInk)
					}
				}
			}
		}
	}
	return pix
}

// drawMoving draws the parts that change each frame onto a sampled RGBA
// frame, at its own size: a black square that steps across the color bars,
// and the frame counter along the bottom rows.
func drawMoving(pix []byte, w, h int, frame uint64) {
	fill := func(x0, y0, x1, y1 int, c [3]byte) {
		for y := max(y0, 0); y < min(y1, h); y++ {
			for x := max(x0, 0); x < min(x1, w); x++ {
				i := 4 * (y*w + x)
				pix[i], pix[i+1], pix[i+2] = c[0], c[1], c[2]
			}
		}
	}
	side := max(1, min(w, h)/12)
	step := max(1, w/60) // across in about two seconds
	x := int(frame*uint64(step)) % max(1, w-side+1)
	y := max(0, h*3/8-side/2)
	fill(x, y, x+side, y+side, [3]byte{})
	strip := max(1, h/16)
	for i := range counterBits {
		c := counterOff
		if frame>>(counterBits-1-i)&1 == 1 {
			c = patternInk
		}
		fill(i*w/counterBits, h-strip, (i+1)*w/counterBits, h, c)
	}
}
