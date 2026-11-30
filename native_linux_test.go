//go:build linux && !android && (amd64 || arm64)

package ntcamera

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"nimbleterminal.dev/ntmediabox"
)

func TestOpenFailuresAreTyped(t *testing.T) {
	for _, tc := range []struct {
		errno  unix.Errno
		reason error
		also   error
	}{
		{unix.EACCES, ErrPermissionDenied, os.ErrPermission},
		{unix.EPERM, ErrPermissionDenied, os.ErrPermission},
		{unix.ENOENT, ErrDeviceUnavailable, os.ErrNotExist},
		{unix.ENODEV, ErrDeviceUnavailable, unix.ENODEV},
		{unix.ENXIO, ErrDeviceUnavailable, unix.ENXIO},
	} {
		err := openError("/dev/video0", tc.errno)
		var path *os.PathError
		if !errors.Is(err, tc.reason) || !errors.Is(err, tc.also) || !errors.As(err, &path) || path.Path != "/dev/video0" {
			t.Errorf("%v: got %v", tc.errno, err)
		}
	}
	if err := openError("/dev/video0", unix.EBUSY); errors.Is(err, ErrPermissionDenied) || errors.Is(err, ErrDeviceUnavailable) || !errors.Is(err, unix.EBUSY) {
		t.Errorf("EBUSY: got %v", err)
	}
}

func TestMissingDeviceIsUnavailable(t *testing.T) {
	worker, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := cameraHelperConfig(WorkerConfig{WorkerPath: worker}, "video4294967295"); !errors.Is(err, ErrDeviceUnavailable) {
		t.Fatalf("opening a missing device: %v", err)
	}
}

func TestUnpluggedCameraIsUnavailable(t *testing.T) {
	gone := &os.SyscallError{Syscall: "ioctl", Err: unix.ENODEV}
	if err := captureError(gone); !errors.Is(err, ErrDeviceUnavailable) || !errors.Is(err, unix.ENODEV) {
		t.Fatalf("got %v", err)
	}
	other := errors.New("v4l2: invalid dequeued index")
	if err := captureError(other); err != other || captureError(nil) != nil {
		t.Fatalf("other errors must pass through, got %v", err)
	}
}

func TestServeWorkerRejectsMissingDescriptors(t *testing.T) {
	if err := ServeWorker("video0"); err == nil {
		t.Fatal("accepted non-helper descriptors")
	}
}

// Set the environment explicitly to opt in to opening a physical or virtual camera.
func TestConfinedCamera(t *testing.T) {
	name := os.Getenv("NTCAMERA_TEST_MODE")
	if name == "" {
		t.Skip("set NTCAMERA_TEST_MODE to a supported device mode")
	}
	dev, _, _ := strings.Cut(name, ".")
	mode, err := parseMode(ntmediabox.OpenRequest{Name: name}, dev)
	if err != nil {
		t.Fatal(err)
	}
	cfg := WorkerConfig{WorkerPath: os.Getenv("NTCAMERA_TEST_WORKER"), StagePath: os.Getenv("NTCAMERA_TEST_STAGE")}
	frames := make(chan ntmediabox.Frame, 1)
	failed := make(chan string, 1)
	client, err := Start(cfg, mode, func(s ntmediabox.Status) {
		if s.State == ntmediabox.Failed {
			select {
			case failed <- s.Err:
			default:
			}
		}
	}, func(f ntmediabox.Frame) {
		select {
		case frames <- f:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	timeout := time.After(10 * time.Second)
	var seq uint64
	for range 2 {
		select {
		case <-timeout:
			t.Fatal("camera frame timed out")
		case <-client.Dead():
			t.Fatal(client.Err())
		case reason := <-failed:
			t.Fatal(reason)
		case f := <-frames:
			if f.Gen != client.Gen() || f.Seq <= seq || f.Image.Rect.Dx() != mode.Width || f.Image.Rect.Dy() != mode.Height {
				t.Fatalf("unexpected frame %d at %v", f.Seq, f.Image.Rect)
			}
			seq = f.Seq
		}
	}
}
