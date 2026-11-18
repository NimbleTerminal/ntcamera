//go:build linux && !android && (amd64 || arm64)

package ntcamera

import (
	"os"
	"strings"
	"testing"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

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
