//go:build linux && !android && (amd64 || arm64)

package v4l2

import (
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	flagError     = 0x40
	flagMonotonic = 0x2000
	flagCopy      = 0x4000
)

// stream is a 2×1 YUYV capture whose driver is scripted. Each frame call
// dequeues the buffers of the next batch, as a driver hands over whatever
// is ready.
type stream struct {
	*Device
	batches [][]buffer
	ready   []buffer
}

func scriptedStream(t *testing.T, now time.Duration, batches ...[]buffer) *stream {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "buffers"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if err := f.Truncate(int64(2 * os.Getpagesize())); err != nil {
		t.Fatal(err)
	}
	d := &stream{Device: New(int(f.Fd())), batches: batches}
	d.clock = func() time.Duration { return now }
	d.control = func(_ int, request uintptr, p unsafe.Pointer) error {
		switch request & 255 {
		case 0:
			(*capability)(p).Caps = 0x04000001
		case 5:
			(*format)(p).Stride = 4
		case 8:
			if r := (*requestBuffers)(p); r.Count != 0 {
				r.Count = 2
			}
		case 9:
			b := (*buffer)(p)
			b.Length = 4
			b.Offset = uint64(b.Index) * uint64(os.Getpagesize())
		case 15, 18, 19:
		case 17:
			if len(d.ready) == 0 {
				return unix.EAGAIN
			}
			b := (*buffer)(p)
			b.Index, b.Used = uint32(len(d.ready)%2), 4
			b.Flags, b.Timestamp, b.Sequence = d.ready[0].Flags, d.ready[0].Timestamp, d.ready[0].Sequence
			d.ready = d.ready[1:]
		default:
			t.Fatalf("unexpected ioctl %d", request&255)
		}
		return nil
	}
	if err := d.Start("YUYV", 2, 1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Release() })
	return d
}

func frame(t *testing.T, d *stream) bool {
	t.Helper()
	if len(d.batches) > 0 {
		d.ready, d.batches = d.batches[0], d.batches[1:]
	}
	pix, _, _, err := d.Frame(2, 1)
	if err != nil {
		t.Fatal(err)
	}
	return pix != nil
}

func TestTimingUsesAMonotonicBufferTimestamp(t *testing.T) {
	d := scriptedStream(t, 10*time.Second, []buffer{{Flags: flagMonotonic, Timestamp: [2]int64{9, 500000}}})
	if !frame(t, d) {
		t.Fatal("no frame")
	}
	if got := d.Timing(); got != (Timing{Time: 9500 * time.Millisecond, Captured: true}) {
		t.Fatalf("timing %+v", got)
	}
}

func TestTimingFallsBackToTheDequeueTime(t *testing.T) {
	for name, b := range map[string]buffer{
		"unknown clock":    {Timestamp: [2]int64{9, 0}},
		"copied timestamp": {Flags: flagCopy, Timestamp: [2]int64{9, 0}},
		"in the future":    {Flags: flagMonotonic, Timestamp: [2]int64{11, 0}},
		"wall clock":       {Flags: flagMonotonic, Timestamp: [2]int64{1796000000, 0}},
		"stale":            {Flags: flagMonotonic, Timestamp: [2]int64{4, 0}},
	} {
		d := scriptedStream(t, 10*time.Second, []buffer{b})
		if !frame(t, d) {
			t.Fatal(name, "no frame")
		}
		if got := d.Timing(); got != (Timing{Time: 10 * time.Second}) {
			t.Errorf("%s: timing %+v", name, got)
		}
	}
}

func TestTimingCountsFramesItDidNotReturn(t *testing.T) {
	d := scriptedStream(t, time.Second,
		[]buffer{{Sequence: 5}},                // the first frame sets the baseline
		[]buffer{{Sequence: 6}, {Sequence: 7}}, // 6 is superseded by 7
		[]buffer{{Sequence: 10}},               // the driver dropped 8 and 9
		[]buffer{{Sequence: 11, Flags: flagError}},
		[]buffer{{Sequence: 12}},
		[]buffer{{Sequence: 3}}, // a sequence that goes backwards is a restart, not four billion drops
	)
	for i, want := range []struct {
		frame   bool
		dropped uint64
	}{{true, 0}, {true, 1}, {true, 3}, {false, 3}, {true, 4}, {true, 4}} {
		if got := frame(t, d); got != want.frame || d.Timing().Dropped != want.dropped {
			t.Fatalf("batch %d: frame %v, dropped %d, want %v and %d", i, got, d.Timing().Dropped, want.frame, want.dropped)
		}
	}
}

func TestTimingCountsDrainedFramesWithoutSequenceNumbers(t *testing.T) {
	d := scriptedStream(t, time.Second, []buffer{{}, {}})
	if !frame(t, d) || d.Timing().Dropped != 1 {
		t.Fatalf("dropped %d, want 1", d.Timing().Dropped)
	}
}

func TestStartResetsTiming(t *testing.T) {
	d := scriptedStream(t, time.Second, []buffer{{Sequence: 1}, {Sequence: 2}})
	if !frame(t, d) || d.Timing().Dropped != 1 {
		t.Fatal("setup")
	}
	if err := d.Release(); err != nil {
		t.Fatal(err)
	}
	if err := d.Start("YUYV", 2, 1); err != nil {
		t.Fatal(err)
	}
	if got := d.Timing(); got != (Timing{}) {
		t.Fatalf("timing after restart %+v", got)
	}
}
