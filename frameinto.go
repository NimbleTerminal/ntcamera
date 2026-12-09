package ntcamera

import (
	"errors"
	"image"
	"io"
	"sync"
	"sync/atomic"

	"nimbleterminal.dev/ntmediabox"
)

// FrameInto copies the session's newest frame into dst and reports whether
// there was one, as the browser package's Camera.FrameInto does. It returns
// true for a frame newer than the last one FrameInto returned. It returns
// false and leaves dst alone when there is no newer frame, as while the
// camera is interrupted; from Pause or Stop until Play; and whenever State
// is not Playing, as after Reconfigure until the backend answers. The frame
// is the one the frame callback receives: fitted into the output box,
// turned with Upright and mirrored with Mirror. After Close it returns
// io.EOF, and once the session has failed its Failure. A nil dst is an
// error.
//
// After a Pause it never returns a frame taken before the Pause: a frame
// unread when Pause returns is let go, one that arrives while paused is
// not kept, and one the backend took before it handled the Pause that
// reaches the session only after the Play that follows carries the
// generation before that Play, which starts a new one, and is not kept
// either (see Play). Such a frame can be late by as long as the session's
// reading lags, since the backend sends one frame at a time and handles a
// command only once the frame it is sending has been read: a frame
// callback that takes 150 ms holds one back that long. Frames carry no
// capture time, and an interruption is not a command, so the frame taken
// just before an interruption began can still be returned after
// Interruption reports the interruption.
//
// It reuses dst's pixel memory only when dst looks as image.NewRGBA makes
// a picture: bounds that start at the origin, and packed rows that cover
// exactly those bounds (Stride is four bytes times the width and len(Pix)
// is Stride times the height); and only when the frame is no larger than
// dst. It never writes past len(dst.Pix). Otherwise, as for a SubImage
// cut from inside or at the bottom of its parent, whose memory belongs to
// the parent, it gives dst new memory and leaves the old memory untouched.
// Go cannot tell whether a slice's memory is shared, so a picture that
// passes the check and still shares it is written through: a full-width
// bottom band whose bounds start at the origin, cut from a picture whose
// bounds start above it, or a picture built by hand over shared memory.
// Either way it sets dst's bounds to the frame's size, from the origin,
// its stride to four bytes a pixel and its length to the frame's, and
// writes every pixel inside those bounds, so dst follows the frame's size,
// which can change from one frame to the next (with Upright when the
// interface turns, after Resize, or as a camera's buffers change) with no
// row of an earlier shape left inside it: a frame the same size as the
// last reuses the memory, and a larger one after a smaller one takes new
// memory. The bytes between a smaller frame's length and dst's old length
// keep what they held, so read dst through its bounds, not through a slice
// kept from before the call. FrameInto then allocates nothing for a frame
// that fits.
//
// The session keeps frames for FrameInto from its first call on, so the
// first call returns false, and a session that never calls it keeps
// nothing. FrameInto and the frame callback may be used together. Without
// a callback (onFrame nil) the session keeps each frame as it arrives, and
// FrameInto's copy is the only one. With one, each frame still goes to the
// callback, which owns its picture as before, and the session first copies
// the frame into memory of its own, reused from frame to frame, for
// FrameInto: one more copy of each frame while both are used. Pause, Stop,
// Reconfigure and Close let go of what the session kept: with a callback
// they zero the session's copy and let it go; without one they let go of
// the delivered picture it kept, which no one else holds, without zeroing
// it. Either way no earlier frame stays reachable from the session. A
// frame of an older generation that arrives after Reconfigure, Stop or a
// Play that turns the camera on again is not kept, nor is any frame after
// Close. Each frame is still a new
// picture as it arrives from the backend, which ntmediabox allocates;
// FrameInto saves the program's own copies, not those. MaxFrameRate
// applies to the frames FrameInto sees as to the callback's.
//
// It is safe to call from any goroutine, and like State it never waits for
// a command under way.
func (s *Session) FrameInto(dst *image.RGBA) (bool, error) {
	if dst == nil {
		return false, errors.New("ntcamera: FrameInto needs a picture to copy into")
	}
	if !s.frames.wanted.Load() {
		s.frames.wanted.Store(true)
	}
	select {
	case <-s.client.Dead():
		if err := s.client.Err(); err != nil {
			return false, err
		}
		return false, io.EOF
	default:
	}
	status, ok := s.latest()
	switch {
	case ok && status.State == ntmediabox.Failed:
		return false, StatusError(status)
	case !ok || status.State != ntmediabox.Playing || s.stopped.Load():
		return false, nil
	}
	return s.frames.into(dst, s.client.Gen()), nil
}

// deliver is what the client calls with each frame, on its reader
// goroutine: it mirrors the frame if the options say so, keeps it for
// FrameInto once FrameInto has been called, and hands it to the program's
// callback. A frame that arrives from Pause or Stop until Play, or one of
// a generation older than the one in force at the slot's last drop, is
// neither kept nor handed on: the backend took it before it handled the
// command that ended its run. Play starts a generation and drops the slot
// before it clears stopped, so a frame from before the Pause meets one
// check or the other. The checks come just before the callback, so a
// frame that passed them before a Pause returned can still reach it after.
func (s *Session) deliver(f ntmediabox.Frame) {
	keep := f.Image != nil && s.frames.wanted.Load()
	if !keep && s.onFrame == nil {
		return
	}
	if s.stopped.Load() || f.Gen < s.frames.current.Load() {
		return
	}
	if s.mirror && f.Image != nil {
		mirrorRGBA(f.Image)
	}
	if keep {
		s.frames.put(f, s.onFrame != nil, &s.stopped)
	}
	if s.onFrame != nil {
		s.onFrame(f)
	}
}

// frameSlot keeps a session's newest frame for FrameInto.
type frameSlot struct {
	// wanted says FrameInto has been called: only then are frames kept.
	wanted atomic.Bool

	// mu guards the rest. It is held to keep a frame and to copy one out,
	// never while sending a command.
	mu   sync.Mutex
	img  *image.RGBA // the newest frame kept, or nil
	gen  uint64      // its generation
	seq  uint64      // counts the frames kept
	read uint64      // the seq of the frame FrameInto last returned
	// own holds the slot's copy of the newest frame when the frame also
	// goes to the program's callback, which owns that picture. Its memory
	// is reused from frame to frame while the camera runs.
	own image.RGBA
	// closed says the session was closed: nothing is kept after.
	closed bool
	// current is the generation in force when the slot was last dropped:
	// a frame of an older one, still on its way then, is not kept, nor
	// handed to the frame callback. It changes only under mu, so put sees
	// it change with the drop; deliver reads it without the lock.
	current atomic.Uint64
}

// put keeps f as the newest frame: the picture itself, which no one else
// holds, or with copied a copy of it in the slot's own memory. It keeps
// nothing once stopped is set, nor after close, nor a frame of an older
// generation than the one in force at the last drop. Pause and Stop set
// stopped, and Reconfigure, Stop and Play after Pause start a generation,
// before they drop the unread frame under the same lock, so a frame that
// races them is either dropped or never kept; so does Close with closed.
func (k *frameSlot) put(f ntmediabox.Frame, copied bool, stopped *atomic.Bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed || stopped.Load() || f.Gen < k.current.Load() {
		return
	}
	img := f.Image
	if copied {
		if n := len(img.Pix); cap(k.own.Pix) >= n {
			k.own.Pix = k.own.Pix[:n]
		} else {
			k.own.Pix = make([]byte, n)
		}
		copy(k.own.Pix, img.Pix)
		k.own.Stride, k.own.Rect = img.Stride, img.Rect
		img = &k.own
	}
	k.img, k.gen = img, f.Gen
	k.seq++
}

// drop lets go of the frame kept, read or not, as the camera stops or
// changes mode, and zeroes and lets go of the slot's own copy, so no
// earlier frame stays reachable from the session through the slot. gen is
// the generation now in force; a frame of an older one is not kept after.
// The frame kept without a callback is the delivered picture itself, which
// is let go, not zeroed.
func (k *frameSlot) drop(gen uint64) {
	k.mu.Lock()
	k.current.Store(max(k.current.Load(), gen))
	k.release()
	k.mu.Unlock()
}

// close drops the frames as drop does and keeps none after, as the session
// closes.
func (k *frameSlot) close() {
	k.mu.Lock()
	k.closed = true
	k.release()
	k.mu.Unlock()
}

// release is drop with the lock held.
func (k *frameSlot) release() {
	k.img = nil
	clear(k.own.Pix[:cap(k.own.Pix)])
	k.own = image.RGBA{}
}

// into copies the newest frame of generation gen into dst, if it is newer
// than the last one copied.
func (k *frameSlot) into(dst *image.RGBA, gen uint64) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.img == nil || k.seq == k.read || k.gen != gen {
		return false
	}
	copyFrame(dst, k.img)
	k.read = k.seq
	return true
}

// copyFrame copies src into dst as FrameInto describes: into dst's own
// packed memory when the frame fits it, and otherwise into new memory,
// never past len(dst.Pix) nor into memory dst shares.
func copyFrame(dst, src *image.RGBA) {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	n := 4 * w * h
	var pix []byte
	if dst.Rect.Min == (image.Point{}) && dst.Stride == 4*dst.Rect.Dx() && len(dst.Pix) == dst.Stride*dst.Rect.Dy() && n <= len(dst.Pix) {
		pix = dst.Pix[:n]
	} else {
		pix = make([]byte, n)
	}
	for y := range h {
		start := src.PixOffset(src.Rect.Min.X, src.Rect.Min.Y+y)
		copy(pix[4*w*y:4*w*(y+1)], src.Pix[start:start+4*w])
	}
	dst.Pix, dst.Stride, dst.Rect = pix, 4*w, image.Rect(0, 0, w, h)
}
