//go:build darwin && !ios && ntcamera_macos

package ntcamera

import (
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
	c, err := startHelper(WorkerConfig{WorkerPath: worker}, mode, func(s ntmediabox.Status) { statuses <- s }, nil)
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
