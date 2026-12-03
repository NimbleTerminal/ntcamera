//go:build darwin && !ios && ntcamera_macos

package ntcamera

import (
	"context"
	"image"
	"os"
	"testing"
	"time"

	"nimbleterminal.dev/ntmediabox"
)

// Exercise the signed worker under the real policy without asking for a camera.
func TestMacWorkerPaused(t *testing.T) {
	worker := os.Getenv("NTCAMERA_TEST_WORKER")
	if worker == "" {
		t.Skip("set NTCAMERA_TEST_WORKER to a signed macOS worker")
	}
	mode := Mode{"default", "BGRA", 640, 480}
	statuses := make(chan ntmediabox.Status, 4)
	c, err := startHelper(WorkerConfig{WorkerPath: worker}, mode, captureOptions{}, func(s ntmediabox.Status) { statuses <- s }, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Handshake(cameraKind); err != nil {
		t.Fatal(err)
	}
	req, err := mode.OpenRequest(false)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.OpenMedia(req); err != nil {
		t.Fatal(err)
	}
	timeout := time.After(10 * time.Second)
	for {
		select {
		case s := <-statuses:
			if s.State == ntmediabox.Failed {
				t.Fatal(s.Err)
			}
			if s.State == ntmediabox.Paused && s.Gen == c.Gen() {
				return
			}
		case <-c.Dead():
			t.Fatalf("worker exited: %v", c.Err())
		case <-timeout:
			t.Fatal("worker did not acknowledge paused capture mode")
		}
	}
}

// Device and format discovery exercise the signed worker without starting video.
func TestMacWorkerDiscovery(t *testing.T) {
	path := os.Getenv("NTCAMERA_TEST_WORKER")
	if path == "" {
		t.Skip("set NTCAMERA_TEST_WORKER to a signed macOS worker")
	}
	cfg := WorkerConfig{WorkerPath: path}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, err := probeAVFoundation(ctx, cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Devices) == 0 {
		return
	}
	d := reply.Devices[0]
	modes, err := ListModes(ctx, cfg, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(modes) > 0 {
		mode, ok := ChooseMode(d.ID, modes, image.Pt(640, 480))
		if !ok || mode.Format != "BGRA" {
			t.Fatalf("invalid AVFoundation choice: %+v", mode)
		}
	}
}

// Reading the permission through the signed worker never prompts.
func TestMacWorkerPermission(t *testing.T) {
	path := os.Getenv("NTCAMERA_TEST_WORKER")
	if path == "" {
		t.Skip("set NTCAMERA_TEST_WORKER to a signed macOS worker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p, err := probePermission(ctx, WorkerConfig{WorkerPath: path}, "query")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("camera permission: %v", p)
}
