//go:build linux && !android && (amd64 || arm64)

package v4l2

import (
	"encoding/binary"
	"errors"
	"image"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

func TestPartialMappingAndReopen(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "buffers"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(int64(2 * os.Getpagesize())); err != nil {
		t.Fatal(err)
	}
	d := New(int(f.Fd()))
	failQueue := true
	allocations, streams := 0, 0
	d.control = func(_ int, request uintptr, p unsafe.Pointer) error {
		switch request & 255 {
		case 0:
			(*capability)(p).Caps = 0x04000001
		case 5:
			(*format)(p).Stride = 4
		case 8:
			r := (*requestBuffers)(p)
			if r.Count == 0 {
				allocations--
			} else {
				allocations++
				r.Count = 2
			}
		case 9:
			b := (*buffer)(p)
			b.Length = 4
			b.Offset = uint64(b.Index) * uint64(os.Getpagesize())
		case 15:
			if failQueue && (*buffer)(p).Index == 1 {
				return unix.EIO
			}
		case 18:
			streams++
		case 19:
			streams--
		case 17:
			return unix.ENODEV
		default:
			t.Fatalf("unexpected ioctl %x", request)
		}
		return nil
	}
	if err := d.Start("YUYV", 2, 1); !errors.Is(err, unix.EIO) {
		t.Fatal(err)
	}
	if allocations != 0 || streams != 0 || len(d.maps) != 0 {
		t.Fatal("partial setup leaked resources")
	}
	failQueue = false
	for range 2 {
		if err := d.Start("YUYV", 2, 1); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := d.Frame(2, 1); !errors.Is(err, unix.ENODEV) {
			t.Fatal(err)
		}
		if err := d.Release(); err != nil {
			t.Fatal(err)
		}
		if allocations != 0 || streams != 0 || len(d.maps) != 0 {
			t.Fatal("release leaked resources")
		}
	}
}

func TestEnumerateModes(t *testing.T) {
	d := New(-1)
	d.control = func(_ int, request uintptr, p unsafe.Pointer) error {
		switch request & 255 {
		case 0:
			(*capability)(p).Caps = 0x04000001
		case 2:
			f := (*formatDescription)(p)
			formats := []string{"MJPG", "UYVY", "YUYV"}
			if int(f.Index) >= len(formats) {
				return unix.EINVAL
			}
			f.FourCC = binary.LittleEndian.Uint32([]byte(formats[f.Index]))
		case 74:
			s := (*frameSize)(p)
			if s.Index > 0 {
				return unix.EINVAL
			}
			if s.FourCC == binary.LittleEndian.Uint32([]byte("UYVY")) {
				s.Kind = 3
				s.Dimensions = [6]uint32{5, 6000, 3, 1, 480, 2}
			} else {
				s.Kind = 1
				s.Dimensions = [6]uint32{640, 480}
			}
		default:
			t.Fatalf("probe tried ioctl %d", request&255)
		}
		return nil
	}
	modes, err := d.Modes()
	if err != nil || len(modes) != 2 {
		t.Fatal(modes, err)
	}
	if r := modes[0]; r.Format != "UYVY" || r.Min != image.Pt(8, 1) || r.Max != image.Pt(4094, 479) || r.Step != image.Pt(6, 2) {
		t.Fatal(r)
	}
	if r := modes[1]; r.Min != image.Pt(640, 480) || r.Max != r.Min {
		t.Fatal(r)
	}
}

func TestReleaseRetriesAfterDriverFailure(t *testing.T) {
	d := New(-1)
	d.streaming, d.allocated = true, true
	refuse := true
	d.control = func(_ int, request uintptr, arg unsafe.Pointer) error {
		if request&255 != 19 && request&255 != 8 {
			t.Fatal(request)
		}
		if refuse {
			return unix.EIO
		}
		return nil
	}
	if err := d.Release(); !errors.Is(err, unix.EIO) || !d.streaming || !d.allocated {
		t.Fatal("lost pending cleanup", err)
	}
	refuse = false
	if err := d.Release(); err != nil || d.streaming || d.allocated {
		t.Fatal("retry failed", err)
	}
}

func TestModesWithOptionalFrameSizes(t *testing.T) {
	d := New(-1)
	d.control = func(_ int, request uintptr, p unsafe.Pointer) error {
		switch request & 255 {
		case 0:
			(*capability)(p).Caps = 0x04000001
		case 2:
			f := (*formatDescription)(p)
			if f.Index > 0 {
				return unix.EINVAL
			}
			f.FourCC = binary.LittleEndian.Uint32([]byte("UYVY"))
		case 74:
			return unix.ENOTTY
		case 64:
			f := (*format)(p)
			f.Width, f.Height = 800, 600
		default:
			t.Fatal(request)
		}
		return nil
	}
	r, err := d.Modes()
	if err != nil || len(r) != 1 || r[0].Min != image.Pt(800, 600) || r[0].Max != r[0].Min {
		t.Fatal(r, err)
	}
}
