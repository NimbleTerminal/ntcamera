package ntcamera

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestPermissionString(t *testing.T) {
	for p, want := range map[Permission]string{
		PermissionUnknown:    "unknown",
		PermissionNotAsked:   "not asked",
		PermissionGranted:    "granted",
		PermissionDenied:     "denied",
		PermissionRestricted: "restricted",
		Permission(42):       "unknown",
	} {
		if got := p.String(); got != want {
			t.Errorf("Permission(%d).String() = %q, want %q", int(p), got, want)
		}
	}
}

// AVAuthorizationStatus raw values: notDetermined 0, restricted 1, denied 2,
// authorized 3.
func TestAVFoundationPermission(t *testing.T) {
	for raw, want := range map[int]Permission{
		0:  PermissionNotAsked,
		1:  PermissionRestricted,
		2:  PermissionDenied,
		3:  PermissionGranted,
		4:  PermissionUnknown,
		-1: PermissionUnknown,
	} {
		if got := avPermission(raw); got != want {
			t.Errorf("avPermission(%d) = %v, want %v", raw, got, want)
		}
	}
}

// fakeAuthorizer stands in for the system: answer is what the user says
// once asked, after the given number of status checks.
type fakeAuthorizer struct {
	mu       sync.Mutex
	current  Permission
	answer   Permission
	after    int
	requests int
}

func (a *fakeAuthorizer) status() Permission {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.requests > 0 && a.current == PermissionNotAsked {
		if a.after == 0 {
			a.current = a.answer
		} else {
			a.after--
		}
	}
	return a.current
}

func (a *fakeAuthorizer) request() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.requests++
}

func TestRequestPermissionAsksOnlyWhenNotAsked(t *testing.T) {
	for _, settled := range []Permission{PermissionGranted, PermissionDenied, PermissionRestricted} {
		a := &fakeAuthorizer{current: settled}
		got, err := requestPermission(context.Background(), a, time.Millisecond)
		if err != nil || got != settled || a.requests != 0 {
			t.Errorf("%v: got %v, %v after %d requests", settled, got, err, a.requests)
		}
	}
}

func TestRequestPermissionWaitsForTheAnswer(t *testing.T) {
	for _, answer := range []Permission{PermissionGranted, PermissionDenied} {
		a := &fakeAuthorizer{current: PermissionNotAsked, answer: answer, after: 3}
		got, err := requestPermission(context.Background(), a, time.Millisecond)
		if err != nil || got != answer || a.requests != 1 {
			t.Errorf("answer %v: got %v, %v after %d requests", answer, got, err, a.requests)
		}
	}
}

func TestRequestPermissionGivesUpWithTheContext(t *testing.T) {
	a := &fakeAuthorizer{current: PermissionNotAsked, answer: PermissionGranted, after: 1 << 30}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	got, err := requestPermission(ctx, a, time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) || got != PermissionNotAsked || a.requests != 1 {
		t.Fatalf("got %v, %v after %d requests", got, err, a.requests)
	}
	// A context that is already done asks nothing and reports the
	// permission as it stands, with the context's error.
	cancelled, stop := context.WithCancel(context.Background())
	stop()
	for _, current := range []Permission{PermissionNotAsked, PermissionGranted, PermissionDenied, PermissionRestricted} {
		a = &fakeAuthorizer{current: current, answer: PermissionGranted}
		if got, err := requestPermission(cancelled, a, time.Millisecond); !errors.Is(err, context.Canceled) || got != current || a.requests != 0 {
			t.Fatalf("cancelled context, %v: got %v, %v after %d requests", current, got, err, a.requests)
		}
	}
}

// The Swift bridge's start codes, as the session reports them.
func TestAVFoundationStartErrors(t *testing.T) {
	for code, want := range map[int]error{
		2: ErrPermissionDenied,
		3: ErrDeviceUnavailable,
		6: ErrPermissionDenied,
	} {
		if err := avStartError(code); !errors.Is(err, want) {
			t.Errorf("code %d: %v does not match %v", code, err, want)
		}
	}
	if err := avStartError(6); err.Error() == ErrPermissionDenied.Error() {
		t.Error("a restricted camera reads the same as a refusal")
	}
	for _, code := range []int{4, 5, 99} {
		if err := avStartError(code); err == nil || errors.Is(err, ErrPermissionDenied) || errors.Is(err, ErrDeviceUnavailable) {
			t.Errorf("code %d: %v", code, err)
		}
	}
}

// What the macOS worker writes for a permission probe.
func TestPermissionReply(t *testing.T) {
	for data, want := range map[string]Permission{
		`{"Status":0}`: PermissionNotAsked,
		`{"Status":2}`: PermissionDenied,
		`{"Status":3}`: PermissionGranted,
	} {
		var reply permissionReply
		if err := json.Unmarshal([]byte(data), &reply); err != nil {
			t.Fatal(err)
		}
		if got, err := reply.permission(); err != nil || got != want {
			t.Errorf("%s: %v, %v; want %v", data, got, err, want)
		}
	}
	for _, data := range []string{`{"Status":9}`, `{}`} {
		var reply permissionReply
		if err := json.Unmarshal([]byte(data), &reply); err != nil {
			t.Fatal(err)
		}
		if got, err := reply.permission(); err == nil {
			t.Errorf("%s: accepted as %v", data, got)
		}
	}
	granted := 3
	reply := permissionReply{Status: &granted, Error: "worker failed"}
	if _, err := reply.permission(); err == nil || err.Error() != "worker failed" {
		t.Errorf("worker error: %v", err)
	}
}
