//go:build ios && cgo && ntcamera_avfoundation && ntcamera_devicecheck

package ntcamera

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nimbleterminal.dev/ntcamera/internal/ioscheck"
)

func TestMain(m *testing.M) {
	go func() {
		<-ioscheck.Ready()
		docs := filepath.Join(os.Getenv("HOME"), "Documents")
		id := os.Getenv("NTCAMERA_CHECK_ID")
		if id == "" || filepath.Base(id) != id {
			ioscheck.Display("Launch Camera Check with the device runner.")
			return
		}
		prefix := filepath.Join(docs, "check-"+id)
		log, err := os.Create(prefix + ".log")
		if err != nil {
			ioscheck.Display(err.Error())
			return
		}
		os.Stdout = log
		flag.Set("test.v", "true")
		flag.Set("test.run", "^TestIOS")
		ioscheck.Display("Checking camera discovery and live capture…")
		code := m.Run()
		log.Close()
		result := "PASS"
		if code != 0 {
			result = "FAIL"
		}
		// The runner polls this file while the app remains open for visual inspection.
		err = os.WriteFile(prefix+".tmp", []byte(result+"\n"), 0600)
		if err == nil {
			err = os.Rename(prefix+".tmp", prefix+".result")
		}
		if err != nil {
			ioscheck.Display(err.Error())
			return
		}
		ioscheck.Display(result + " — you can close Camera Check.")
	}()
	ioscheck.Run()
}

func TestIOSAppSwitch(t *testing.T) {
	if os.Getenv("NTCAMERA_CHECK_SWITCH") != "1" {
		t.Skip("manual app-switch check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	wait := func(event <-chan struct{}, name string) {
		t.Helper()
		select {
		case <-event:
			t.Log(name)
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", name, ctx.Err())
		}
	}
	// Discard notifications from launching the app or an earlier consent prompt.
	select {
	case <-ioscheck.Foreground():
	default:
	}
	select {
	case <-ioscheck.Background():
	default:
	}
	checkIOSCapture(t, ctx, func() {
		ioscheck.Display("Live frames received. Swipe Home, wait three seconds, then reopen Camera Check.")
		wait(ioscheck.Background(), "entered background")
	}, func() {
		wait(ioscheck.Foreground(), "returned to foreground")
	})
}
