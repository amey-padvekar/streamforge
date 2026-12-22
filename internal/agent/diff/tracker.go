// Package diff finds which screen blocks changed between captures.
package diff

import (
	"bytes"
	"image"

	"streamforge/internal/protocol"
)

// Result says what to send for one capture.
type Result struct {
	Full   bool
	Blocks []image.Rectangle // Empty when Full, or when nothing should be sent.
}

// Tracker compares each capture with the previous one.
// It assumes every result is sent unless told otherwise through MarkMissing or
// ForceFull. It is not safe for concurrent use.
type Tracker struct {
	targetQuality int
	previous      *image.RGBA
	forceFull     bool
	missing       map[image.Rectangle]struct{}
	lowestQuality int // Lowest quality sent since the last full frame.
}

// NewTracker returns a tracker that sharpens a still screen once quality is back at targetQuality.
func NewTracker(targetQuality int) *Tracker {
	return &Tracker{targetQuality: targetQuality, missing: make(map[image.Rectangle]struct{})}
}

// ForceFull makes the next result a full frame.
func (t *Tracker) ForceFull() { t.forceFull = true }

// MarkMissing makes the next result include blocks that never reached the server.
func (t *Tracker) MarkMissing(blocks []image.Rectangle) {
	for _, block := range blocks {
		t.missing[block] = struct{}{}
	}
}

// Next compares img with the previous capture. It keeps a reference to img.
func (t *Tracker) Next(img *image.RGBA, quality int) Result {
	previous := t.previous
	t.previous = img
	if t.forceFull || previous == nil || previous.Rect != img.Rect {
		return t.full(quality)
	}

	var changed []image.Rectangle
	total := 0
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y += protocol.BlockSize {
		for x := img.Rect.Min.X; x < img.Rect.Max.X; x += protocol.BlockSize {
			total++
			block := image.Rect(x, y, x+protocol.BlockSize, y+protocol.BlockSize).Intersect(img.Rect)
			if _, missing := t.missing[block]; missing || !sameBlock(previous, img, block) {
				changed = append(changed, block)
			}
		}
	}

	switch {
	case len(changed)*2 > total:
		return t.full(quality)
	case len(changed) == 0 && quality >= t.targetQuality && t.lowestQuality < t.targetQuality:
		return t.full(quality)
	case len(changed) > 0:
		clear(t.missing)
		t.lowestQuality = min(t.lowestQuality, quality)
	}
	return Result{Blocks: changed}
}

func (t *Tracker) full(quality int) Result {
	t.forceFull = false
	clear(t.missing)
	t.lowestQuality = quality
	return Result{Full: true}
}

func sameBlock(a, b *image.RGBA, block image.Rectangle) bool {
	rowBytes := block.Dx() * 4
	for y := block.Min.Y; y < block.Max.Y; y++ {
		i, j := a.PixOffset(block.Min.X, y), b.PixOffset(block.Min.X, y)
		if !bytes.Equal(a.Pix[i:i+rowBytes], b.Pix[j:j+rowBytes]) {
			return false
		}
	}
	return true
}
