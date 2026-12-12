//go:build !js

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"nimbleterminal.dev/ntcamera"
	"nimbleterminal.dev/ntcamera/internal/pausecheck"
	"nimbleterminal.dev/ntmediabox"
)

// checkPause is -check-pause. It starts the camera through the confined
// worker in its own process, as -check-camera does, and pauses and plays
// it twice. The first time it waits until the worker says Paused, leaves
// the camera paused for two seconds and plays it again: a real stop and
// start, which gives the timings. The second time it holds a frame in the
// frame callback, so the worker is left sending the next one, taken
// before the Pause, and calls Pause and Play back to back; that frame
// reaches the session only after Play has returned. Each time it fails
// unless Play started a new generation, a frame of it came within 10 s
// and was the first, and the frame callback got no frame of another
// generation after Play; and, unless the camera repeated frames before
// the Pause, no frame after Play whose picture is byte-identical to one
// from the second before the Pause. Pictures are compared by hashes kept
// in memory; no frame or hash is kept or printed. It prints the timings
// and counts, then a line that starts PASS.
func checkPause(device string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	mode, box, err := nativeMode(ctx, device)
	cancel()
	if err != nil {
		return err
	}
	fmt.Printf("Capturing %d×%d %s through the camera worker. Keep the lens uncovered and the room lit.\n", mode.Width, mode.Height, mode.Format)
	return pauseCheck{
		start: func(onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntcamera.Session, error) {
			return ntcamera.StartSession(ntcamera.WorkerConfig{}, mode, box, onStatus, onFrame)
		},
		first: 90 * time.Second, warm: 2 * time.Second, keep: time.Second, paused: 2 * time.Second, settle: 150 * time.Millisecond,
		limit: 10 * time.Second, after: time.Second,
		out: os.Stdout,
	}.run()
}

// pauseCheck is -check-pause's run, apart from the camera it starts.
type pauseCheck struct {
	// start starts a session with the check's callbacks.
	start func(onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntcamera.Session, error)
	// first bounds the wait for the first frame, which can include the
	// permission prompt. warm is how long the stream runs before the first
	// cycle, so frames a camera gives at the start of a stream are not
	// kept as from before the Pause. keep is how long pictures are kept
	// before each
	// Pause. paused is how long the camera stays paused the first time.
	// settle is how long a frame is held before Pause the second time, for
	// the worker to take the next one. limit bounds the wait for Paused
	// after Pause, and for Playing and a frame after Play. after is how
	// long frames are watched once the first one after Play has come.
	first, warm, keep, paused, settle, limit, after time.Duration
	out                                             io.Writer
}

func (c pauseCheck) run() error {
	w := pausecheck.New()
	failed := make(chan error, 1)
	s, err := c.start(func(st ntmediabox.Status) {
		if err := ntcamera.StatusError(st); err != nil {
			select {
			case failed <- err:
			default:
			}
		}
	}, func(f ntmediabox.Frame) { w.Frame(f) })
	if err != nil {
		return err
	}
	defer s.Close()
	// wait waits up to limit for ch to close and says whether it did; a
	// nil ch waits the whole limit. A failure, or the end of the worker,
	// ends the wait with an error.
	wait := func(ch <-chan struct{}, limit time.Duration) (bool, error) {
		timer := time.NewTimer(limit)
		defer timer.Stop()
		select {
		case <-ch:
			return true, nil
		case err := <-failed:
			return false, err
		case <-s.Dead():
			if err := s.Err(); err != nil {
				return false, fmt.Errorf("the camera worker ended: %w", err)
			}
			return false, errors.New("the camera worker ended")
		case <-timer.C:
			return false, nil
		}
	}
	// afterPlay waits for the frames after Play, until deadline for the
	// first, and returns what the cycle saw.
	afterPlay := func(cycle *pausecheck.Cycle, deadline time.Time) (pausecheck.Result, error) {
		fresh, err := wait(cycle.AfterPlay(), time.Until(deadline))
		if fresh && err == nil {
			_, err = wait(nil, c.after)
		}
		return cycle.Result(), err
	}
	if started, err := wait(w.Started(), c.first); err != nil {
		return err
	} else if !started {
		return fmt.Errorf("no frame in the %v after the session started", c.first)
	}
	first, _ := w.FirstFrame()
	fmt.Fprintf(c.out, "First frame %v after the session started.\n", first.Round(time.Millisecond))

	// A real stop and start, once the stream has warmed up.
	if _, err := wait(nil, c.warm); err != nil {
		return err
	}
	cycle := w.Cycle()
	if _, err := wait(nil, c.keep); err != nil {
		return err
	}
	before := s.Gen()
	cycle.Pausing()
	if err := s.Pause(); err != nil {
		return fmt.Errorf("Pause: %w", err)
	}
	paused := pausecheck.WaitState(s.State, ntmediabox.Paused, c.limit)
	if paused.State != ntmediabox.Paused {
		return notReached("Pause", ntmediabox.Paused, paused, s.Failure())
	}
	fmt.Fprintf(c.out, "State read Paused %v after Pause returned; staying paused for %v.\n", paused.Took.Round(time.Millisecond), c.paused)
	if _, err := wait(nil, c.paused); err != nil {
		return err
	}
	if err := s.Play(); err != nil {
		return fmt.Errorf("Play: %w", err)
	}
	cycle.Played(before, s.Gen)
	deadline := time.Now().Add(c.limit)
	playing := pausecheck.WaitState(s.State, ntmediabox.Playing, c.limit)
	fmt.Fprintf(c.out, "%s.\n", capital(playing.Describe("Play")))
	r, err := afterPlay(cycle, deadline)
	fmt.Fprintf(c.out, "%s.\nPictures: %s.\n", r, r.Pictures())
	if err != nil {
		return err
	}
	if err := r.Err(); err != nil {
		return err
	}

	// A frame held across Pause and Play, so the one the worker took
	// before the Pause reaches the session after Play has returned.
	fmt.Fprintf(c.out, "Holding a frame across Pause and Play.\n")
	held := w.Cycle()
	if _, err := wait(nil, c.keep); err != nil {
		return err
	}
	if err := held.HoldAcrossPausePlay(s, c.settle, c.limit); err != nil {
		return err
	}
	h, err := afterPlay(held, time.Now().Add(c.limit))
	fmt.Fprintf(c.out, "Held: %s.\nHeld: %s.\nHeld pictures: %s.\n", h.Race(), h, h.Pictures())
	if err != nil {
		return err
	}
	if err := h.Err(); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "PASS: each Play after Pause started a new generation (%d, then %d), and no frame of another generation reached the frame callback after it; pictures: %s in the first cycle, %s in the held one.\n",
		r.After, h.After, pictureVerdict(r), pictureVerdict(h))
	return nil
}

// pictureVerdict says in a few words what the picture check found in a
// cycle that passed, or why it said nothing.
func pictureVerdict(r pausecheck.Result) string {
	switch {
	case r.Compared():
		return "none from before the Pause"
	case r.BeforePictures == 0:
		return "not compared, as no picture was kept from before the Pause"
	}
	return "not compared, as the camera repeated frames before the Pause"
}

// notReached says, in one line, that State did not read want after call,
// and the session's failure if it has one.
func notReached(call string, want ntmediabox.State, got pausecheck.Waited, failure error) error {
	err := fmt.Errorf("State read %s, not %s, %v after %s returned", pausecheck.StateName(got.State), pausecheck.StateName(want), got.Took.Round(time.Millisecond), call)
	if failure != nil {
		err = fmt.Errorf("%w: %v", err, failure)
	}
	return err
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
