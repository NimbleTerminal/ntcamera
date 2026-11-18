package browser

import (
	"context"
	"errors"
	"io"
	"syscall/js"
	"testing"
	"time"
)

// Exercise real JS promises and typed array copies under Go's Node WASM runner.
func TestBrowserCapture(t *testing.T) {
	mock := js.Global().Call("eval", `(() => {
		const nav = globalThis.navigator ??= {};
		const mock = {stops: 0};
		const stream = {active: true, getTracks: () => [{stop: () => mock.stops++}]};
		mock.grant = () => mock.resolve(stream);
		const video = {currentTime: 1, videoWidth: 8, videoHeight: 4, readyState: 2, play: () => ({then: resolve => resolve()})};
		mock.video = video;
		const graphics = {drawImage() {}, getImageData(x,y,w,h) { return {data: new Uint8ClampedArray(w*h*4).fill(255)} }};
		const canvas = {width: 0, height: 0, getContext: () => graphics};
		globalThis.document = {createElement: tag => tag === "video" ? video : canvas};
		nav.mediaDevices = {getUserMedia: opts => {
			if (opts.audio !== false || opts.video.deviceId.exact !== "selected") throw Error("bad constraints");
			return mock.delay ? new Promise(resolve => mock.resolve = resolve) : Promise.resolve(stream);
		}};
		return mock;
	})()`)
	opts := Options{DeviceID: "selected", Width: 4, Height: 3}
	c, err := Open(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	img, err := c.Frame()
	if err != nil || img == nil || img.Rect.Dx() != 4 || img.Rect.Dy() != 2 || img.Pix[0] != 255 {
		t.Fatalf("first sample %v, %v", img, err)
	}
	if img, err := c.Frame(); img != nil || err != nil {
		t.Fatal("duplicate sample")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil || mock.Get("stops").Int() != 1 {
		t.Fatal("track cleanup")
	}
	if _, err := c.Frame(); !errors.Is(err, io.EOF) {
		t.Fatal("expected EOF")
	}
	mock.Set("delay", true)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := Open(ctx, opts); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	mock.Call("grant")
	deadline := time.Now().Add(2 * time.Second)
	for mock.Get("stops").Int() != 2 {
		if time.Now().After(deadline) {
			t.Fatal("late camera grant leaked")
		}
		time.Sleep(time.Millisecond)
	}
}
