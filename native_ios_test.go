//go:build ios && cgo && ntcamera_avfoundation

package ntcamera

import (
	"context"
	"image"
	"os"
	"testing"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

// Exercise the Swift discovery bridge without requesting camera permission.
func TestIOSDiscovery(t *testing.T) {
	if _, err := ListDevices(); err != nil {
		t.Fatal(err)
	}
	if _, err := ListModes(context.Background(), WorkerConfig{}, "ntcamera-nonexistent-device"); err == nil {
		t.Fatal("expected a discovery error for an unknown camera")
	}
}

// Exercise the local socket transport and session teardown without opening a camera.
func TestIOSPausedSession(t *testing.T) {
	mode := Mode{Device: "default", Format: "BGRA", Width: 640, Height: 480}
	paused := make(chan struct{}, 1)
	client, err := startHelper(WorkerConfig{}, mode, func(status ntmediabox.Status) {
		if status.State == ntmediabox.Paused {
			select {
			case paused <- struct{}{}:
			default:
			}
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	req, err := mode.OpenRequest(false)
	if err != nil {
		t.Fatal(err)
	}
	if err := initializeClient(client, image.Pt(320, 240), req); err != nil {
		t.Fatal(err)
	}
	for width := 320; width < 384; width++ {
		if err := client.Resize(width, 240); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-paused:
	case <-client.Dead():
		t.Fatalf("connection ended: %v", client.Err())
	case <-time.After(5 * time.Second):
		t.Fatal("no paused status")
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
}

// Set NTCAMERA_TEST_CAMERA=1 in a foreground app with NSCameraUsageDescription.
func TestIOSLiveCapture(t *testing.T) {
	if os.Getenv("NTCAMERA_TEST_CAMERA") != "1" {
		t.Skip("requires a physical camera and user consent")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	checkIOSCapture(t, ctx, nil, nil)
}

func checkIOSCapture(t *testing.T, ctx context.Context, beforePause, afterPause func()) {
	t.Helper()
	ranges, err := ListModes(ctx, WorkerConfig{}, "default")
	if err != nil {
		t.Fatal(err)
	}
	mode, ok := ChooseMode("default", ranges, image.Pt(640, 480))
	if !ok {
		t.Fatal("no supported camera modes")
	}
	frames := make(chan ntmediabox.Frame, 1)
	failures := make(chan error, 1)
	paused := make(chan struct{}, 1)
	s, err := StartSession(WorkerConfig{}, mode, image.Point{}, func(status ntmediabox.Status) {
		if err := StatusError(status); err != nil {
			select {
			case failures <- err:
			default:
			}
		}
		if status.State == ntmediabox.Paused {
			select {
			case paused <- struct{}{}:
			default:
			}
		}
	}, func(frame ntmediabox.Frame) {
		select {
		case frames <- frame:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	next := func() ntmediabox.Frame {
		t.Helper()
		select {
		case frame := <-frames:
			if frame.Image == nil || frame.Image.Bounds().Size() != image.Pt(mode.Width, mode.Height) {
				t.Fatal("unexpected camera frame dimensions")
			}
			return frame
		case err := <-failures:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return ntmediabox.Frame{}
	}
	first, second := next(), next()
	if second.Seq <= first.Seq {
		t.Fatal("frame sequence did not advance")
	}
	if beforePause != nil {
		beforePause()
	}
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-paused:
	case err := <-failures:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-frames:
	default:
	}
	if afterPause != nil {
		afterPause()
		select {
		case <-frames:
			t.Fatal("received a frame before Play")
		case err := <-failures:
			t.Fatal(err)
		case <-time.After(500 * time.Millisecond):
		}
	}
	if err := s.Play(); err != nil {
		t.Fatal(err)
	}
	next()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}
