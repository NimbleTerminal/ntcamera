package ntcamera

import (
	"errors"
	"image"
	"net"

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
// as drawn, as for an external camera.
func StartSyntheticSession(mode Mode, opts SessionOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*Session, error) {
	if mode.Device != SyntheticDevice || mode.Format != "BGRA" {
		return nil, errors.New("ntcamera: the synthetic camera's mode is SyntheticDevice in BGRA")
	}
	return startSession(startSynthetic, WorkerConfig{}, mode, opts, onStatus, onFrame)
}

func startSynthetic(_ WorkerConfig, mode Mode, opts captureOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntmediabox.Client, error) {
	return startInProcess(mode.Device, new(syntheticCamera), opts, onStatus, onFrame), nil
}

// startInProcess serves cam in the host's process over an in-memory
// connection, as a worker serves a camera over a socket. Closing the client
// returns once the backend has finished.
func startInProcess(device string, cam capture, opts captureOptions, onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) *ntmediabox.Client {
	host, backend := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer backend.Close()
		_ = serveWith(backend, device, cam, opts)
	}()
	return ntmediabox.NewClientWithKill(host, onStatus, onFrame, func() { <-done })
}

// syntheticCamera draws the synthetic camera's frames. Serve calls it from
// one goroutine.
type syntheticCamera struct {
	width, height int
	// still is the pattern's unmoving part at capture size, in BGRA as a
	// camera gives it, so frames are sampled as AVFoundation's are.
	still   []byte
	sampler avfoundation.Sampler
	frames  uint64 // frames delivered, which the counter shows
	// delivered says a frame has come since the camera started.
	delivered bool
}

func (c *syntheticCamera) Start(format string, width, height int) error {
	if format != "BGRA" || width < 1 || height < 1 || width > ntmediabox.MaxFrameSide || height > ntmediabox.MaxFrameSide {
		return errors.New("ntcamera: invalid synthetic camera mode")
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
	pix, w, h, err := c.sampler.Turned(c.still, c.width, c.height, 4*c.width, boxW, boxH, 0)
	if err != nil {
		return nil, 0, 0, err
	}
	c.frames++
	c.delivered = true
	drawMoving(pix, w, h, c.frames)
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
