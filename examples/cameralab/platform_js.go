//go:build js && wasm

package main

import (
	tea "charm.land/bubbletea/v2"
	"context"
	"errors"
	"image"
	"strconv"
	"syscall/js"
	"time"

	"nimbleterminal.dev/ntcamera/browser"
)

const nativeTerminal = false

var errHidden = errors.New("camera stopped while page hidden")

func capture(parent context.Context, device string, frame func(*image.RGBA)) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	doc := js.Global().Get("document")
	var cam *browser.Camera
	hide := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if doc.Get("hidden").Bool() || args[0].Get("type").String() == "pagehide" {
			cancel()
			if cam != nil {
				cam.Close()
			}
			clearCanvas()
		}
		return nil
	})
	defer hide.Release()
	doc.Call("addEventListener", "visibilitychange", hide)
	js.Global().Call("addEventListener", "pagehide", hide)
	defer doc.Call("removeEventListener", "visibilitychange", hide)
	defer js.Global().Call("removeEventListener", "pagehide", hide)
	if doc.Get("hidden").Bool() {
		return errHidden
	}
	opened, err := browser.Open(ctx, browser.Options{DeviceID: device, Width: 480, Height: 360, Mirror: browser.MirrorOff})
	if err != nil {
		return err
	}
	cam = opened
	defer cam.Close()
	t := time.NewTicker(time.Second / 12)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return errHidden
		case <-t.C:
			img, err := cam.Frame()
			if err != nil {
				return err
			}
			if img != nil {
				frame(img)
			}
		}
	}
}

// checkPause is native only: main offers -check-pause only in a terminal.
func checkPause(string) error { return errors.New("-check-pause needs a native build") }

func cameraMessage(err error) string {
	var refused *browser.Error
	switch {
	case errors.Is(err, errHidden), errors.Is(err, context.Canceled):
		return "Camera stopped"
	case errors.Is(err, browser.ErrPermissionDenied):
		return "Access denied. Check site permissions."
	case errors.As(err, &refused) && refused.Name == "NotReadableError":
		return "Camera busy or blocked by OS"
	case errors.Is(err, browser.ErrDeviceUnavailable):
		return "No camera found"
	default:
		return err.Error()
	}
}

func previewCanvas() js.Value { return js.Global().Get("document").Call("getElementById", "preview") }
func clearCanvas() {
	c := previewCanvas()
	c.Call("getContext", "2d").Call("clearRect", 0, 0, c.Get("width"), c.Get("height"))
	js.Global().Get("document").Call("getElementById", "signal").Set("textContent", "Camera off")
}

func presentCanvas(img *image.NRGBA, status string) {
	if status == "Camera live" && js.Global().Get("document").Get("hidden").Bool() {
		return
	}
	c := previewCanvas()
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if c.Get("width").Int() != w || c.Get("height").Int() != h {
		c.Set("width", w)
		c.Set("height", h)
		c.Get("parentElement").Get("style").Call("setProperty", "--aspect", float64(w)/float64(h))
	}
	ctx := c.Call("getContext", "2d")
	data := ctx.Call("createImageData", w, h)
	js.CopyBytesToJS(data.Get("data"), img.Pix)
	ctx.Call("putImageData", data, 0, 0)
	js.Global().Get("document").Call("getElementById", "signal").Set("textContent", status)
}

func showError(err error) {
	js.Global().Get("document").Call("getElementById", "signal").Set("textContent", "WebGPU unavailable. Check browser graphics settings.")
	js.Global().Get("console").Call("error", err.Error())
}

func bindPicker(send func(tea.Msg)) func() {
	c := previewCanvas()
	fn := js.FuncOf(func(_ js.Value, args []js.Value) any {
		go send(pickCenter{x: args[0].Float(), y: args[1].Float()})
		return nil
	})
	c.Set("pickSwirlCenter", fn)
	return func() { c.Delete("pickSwirlCenter"); fn.Release() }
}

func updatePicker(active bool, x, y float64) {
	surface := previewCanvas().Get("parentElement")
	surface.Get("dataset").Set("picking", strconv.FormatBool(active))
	style := surface.Get("style")
	style.Call("setProperty", "--x", strconv.FormatFloat(x, 'f', 3, 64)+"%")
	style.Call("setProperty", "--y", strconv.FormatFloat(y, 'f', 3, 64)+"%")
}
