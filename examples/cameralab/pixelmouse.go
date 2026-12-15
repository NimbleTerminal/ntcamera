package main

import (
	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// pixelMouse turns on SGR-pixel mouse reports (DECSET 1016), so the sliders
// follow the pointer within a cell, in a terminal that recognizes the mode
// and has reported its cell size. Bubble Tea reads those reports as cells, and
// ntimgui divides them by the cell size. The terminal's mode report says when
// the change took effect: reports before it are still in cells. A terminal
// that does not report the mode as recognized is never asked to change it.
type pixelMouse struct {
	supported    bool // the terminal recognizes the mode
	active       bool // the terminal last reported the mode set
	pending      bool // a change was sent and its report has not come
	cellW, cellH int  // the cell size the terminal reported
}

// pixelMouseQuery asks whether the terminal recognizes the mode.
const pixelMouseQuery = ansi.RequestModeMouseExtSgrPixel

// update reads msg and returns the escape sequences to send, if any.
func (p *pixelMouse) update(msg tea.Msg) string {
	switch v := msg.(type) {
	case tea.ModeReportMsg:
		if v.Mode != ansi.ModeMouseExtSgrPixel {
			return ""
		}
		changed := p.pending
		p.pending = false
		p.active = v.Value.IsSet() || v.Value.IsPermanentlySet()
		p.supported = !v.Value.IsNotRecognized()
		if changed && p.active != p.wanted() {
			p.supported = false // It did not follow; asking again would loop.
		}
		return p.sync()
	case uv.CellSizeEvent:
		if v.Width > 0 && v.Height > 0 {
			p.cellW, p.cellH = v.Width, v.Height
		}
		return p.sync()
	case tea.WindowSizeMsg:
		if p.supported {
			return ansi.WindowOp(16) // The font, and so the cell, may have changed.
		}
	}
	return ""
}

func (p *pixelMouse) wanted() bool { return p.cellW > 0 && p.cellH > 0 }

func (p *pixelMouse) sync() string {
	if !p.supported || p.pending || p.active == p.wanted() {
		return ""
	}
	p.pending = true
	if p.wanted() {
		return ansi.SetModeMouseExtSgrPixel + ansi.RequestModeMouseExtSgrPixel
	}
	return ansi.ResetModeMouseExtSgrPixel + ansi.RequestModeMouseExtSgrPixel
}

// cellSize is the cell size in pixels that mouse reports are divided by, or
// zero while they are in cells.
func (p *pixelMouse) cellSize() (w, h int) {
	if p.active {
		return p.cellW, p.cellH
	}
	return 0, 0
}

// exitSeq turns the mode off at exit. Bubble Tea resets only the modes it set.
func (p *pixelMouse) exitSeq() string {
	if p.active || p.pending {
		return ansi.ResetModeMouseExtSgrPixel
	}
	return ""
}
