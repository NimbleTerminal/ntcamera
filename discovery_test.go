package ntcamera

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestPositionString(t *testing.T) {
	for p, want := range map[Position]string{
		PositionUnknown:  "unknown",
		PositionFront:    "front",
		PositionBack:     "back",
		PositionExternal: "external",
		Position(99):     "unknown",
	} {
		if got := p.String(); got != want {
			t.Errorf("Position(%d).String() = %q, want %q", int(p), got, want)
		}
	}
}

func TestFindDevice(t *testing.T) {
	devices := []Device{
		{ID: "back-wide", Name: "Back Camera", Position: PositionBack},
		{ID: "front-wide", Name: "Front Camera", Position: PositionFront},
		{ID: "front-depth", Name: "Front TrueDepth Camera", Position: PositionFront},
		{ID: "usb", Name: "USB Camera", Position: PositionExternal},
		{ID: "video0", Name: "Somewhere", Position: PositionUnknown},
	}
	for position, want := range map[Position]string{
		PositionFront:    "front-wide",
		PositionBack:     "back-wide",
		PositionExternal: "usb",
	} {
		got, ok := FindDevice(devices, position)
		if !ok || got.ID != want {
			t.Errorf("FindDevice(%v) = %+v, %v; want %s", position, got, ok, want)
		}
	}
	if got, ok := FindDevice(devices, PositionUnknown); ok {
		t.Errorf("found %+v for an unknown position", got)
	}
	if got, ok := FindDevice(nil, PositionFront); ok {
		t.Errorf("found %+v in an empty list", got)
	}
}

// A stand-in for what the Swift bridge reports, so no camera is touched.
func TestAVFoundationDeviceListing(t *testing.T) {
	const listing = `{"Devices":[
		{"ID":"com.apple.avfoundation.avcapturedevice.built-in_video:0","Name":"Back Camera","Position":"back"},
		{"ID":"com.apple.avfoundation.avcapturedevice.built-in_video:1","Name":"Front\u0007Camera","Position":"front"},
		{"ID":"usb-1","Name":"USB Camera","Position":"external"},
		{"ID":"odd","Name":"Odd","Position":"sideways"},
		{"ID":"older","Name":"Older worker"}]}`
	var reply avDiscovery
	if err := json.Unmarshal([]byte(listing), &reply); err != nil {
		t.Fatal(err)
	}
	devices, err := avDevices(reply)
	if err != nil {
		t.Fatal(err)
	}
	want := []Device{
		{"com.apple.avfoundation.avcapturedevice.built-in_video:0", "Back Camera", PositionBack},
		{"com.apple.avfoundation.avcapturedevice.built-in_video:1", "Front Camera", PositionFront},
		{"usb-1", "USB Camera", PositionExternal},
		{"odd", "Odd", PositionUnknown},
		{"older", "Older worker", PositionUnknown},
	}
	if len(devices) != len(want) {
		t.Fatalf("got %d devices, want %d", len(devices), len(want))
	}
	for i := range want {
		if devices[i] != want[i] {
			t.Errorf("device %d = %+v, want %+v", i, devices[i], want[i])
		}
	}
	for _, bad := range []string{`{"Devices":[{"ID":"","Name":"x"}]}`, `{"Devices":[{"ID":"a\nb","Name":"x"}]}`} {
		var reply avDiscovery
		if err := json.Unmarshal([]byte(bad), &reply); err != nil {
			t.Fatal(err)
		}
		if _, err := avDevices(reply); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

// The bridge's reply for a camera that is not there, as on a Simulator.
func TestAVFoundationMissingCamera(t *testing.T) {
	const text = "The selected camera is unavailable. Reconnect it and rescan."
	var reply avDiscovery
	if err := json.Unmarshal([]byte(`{"Error":"`+text+`"}`), &reply); err != nil {
		t.Fatal(err)
	}
	err := reply.err()
	if !errors.Is(err, ErrDeviceUnavailable) || err.Error() != text {
		t.Fatalf("got %v", err)
	}
	if err := (avDiscovery{Sizes: nil}).err(); err != nil {
		t.Fatalf("a reply without an error gave %v", err)
	}
}
