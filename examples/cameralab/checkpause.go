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
// worker in its own process, as -check-camera does, pauses it, waits until
// the worker says Paused, leaves it paused for two seconds and plays it
// again. It fails unless Play started a new generation, a frame of that
// generation came within 10 s, and no frame of another generation reached
// the frame callback after Play returned. It prints the timings, then a
// line that starts PASS. Frames are counted by generation and let go;
// none is kept.
func checkPause(device string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	mode, box, err := nativeMode(ctx, device)
	cancel()
	if err != nil {
		return err
	}
	fmt.Printf("Capturing %d×%d %s through the camera worker.\n", mode.Width, mode.Height, mode.Format)
	return pauseCheck{
		start: func(onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntcamera.Session, error) {
			return ntcamera.StartSession(ntcamera.WorkerConfig{}, mode, box, onStatus, onFrame)
		},
		first: 90 * time.Second, paused: 2 * time.Second, limit: 10 * time.Second, after: time.Second,
		out: os.Stdout,
	}.run()
}

// pauseCheck is -check-pause's run, apart from the camera it starts.
type pauseCheck struct {
	// start starts a session with the check's callbacks.
	start func(onStatus func(ntmediabox.Status), onFrame func(ntmediabox.Frame)) (*ntcamera.Session, error)
	// first bounds the wait for the first frame, which can include the
	// permission prompt. paused is how long the camera stays paused.
	// limit bounds the wait for Paused after Pause, and for Playing and a
	// frame after Play. after is how long frames are watched once the
	// first one after Play has come.
	first, paused, limit, after time.Duration
	out                         io.Writer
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
	if started, err := wait(w.Started(), c.first); err != nil {
		return err
	} else if !started {
		return fmt.Errorf("no frame in the %v after the session started", c.first)
	}
	first, _ := w.FirstFrame()
	fmt.Fprintf(c.out, "First frame %v after the session started.\n", first.Round(time.Millisecond))
	cycle := w.Cycle()
	before := s.Gen()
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
	fresh, err := wait(cycle.AfterPlay(), time.Until(deadline))
	if fresh && err == nil {
		_, err = wait(nil, c.after)
	}
	r := cycle.Result()
	fmt.Fprintf(c.out, "%s.\n", r)
	if err != nil {
		return err
	}
	if err := r.Err(); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "PASS: Play after Pause started generation %d, after %d, and the frame callback got no frame of another generation after Play.\n", r.After, r.Before)
	return nil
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
