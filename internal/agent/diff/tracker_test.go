package diff

import (
	"image"
	"reflect"
	"testing"
)

func newImage(w, h int) *image.RGBA { return image.NewRGBA(image.Rect(0, 0, w, h)) }

// withPixels copies img and changes the given pixels, like a new capture.
func withPixels(img *image.RGBA, points ...image.Point) *image.RGBA {
	next := newImage(img.Rect.Dx(), img.Rect.Dy())
	copy(next.Pix, img.Pix)
	for _, p := range points {
		next.Pix[next.PixOffset(p.X, p.Y)]++
	}
	return next
}

func wantFull(t *testing.T, got Result) {
	t.Helper()
	if !got.Full || len(got.Blocks) != 0 {
		t.Fatalf("want full frame, got %+v", got)
	}
}

func wantBlocks(t *testing.T, got Result, want ...image.Rectangle) {
	t.Helper()
	if got.Full || len(got.Blocks) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got.Blocks, want)) {
		t.Fatalf("want blocks %v, got %+v", want, got)
	}
}

func started(t *testing.T, img *image.RGBA) *Tracker {
	t.Helper()
	tr := NewTracker(75)
	wantFull(t, tr.Next(img, 75))
	return tr
}

func TestTracker_FirstFrameIsFull(t *testing.T) { started(t, newImage(512, 512)) }

func TestTracker_UnchangedSendsNothing(t *testing.T) {
	img := newImage(512, 512)
	wantBlocks(t, started(t, img).Next(withPixels(img), 75))
}

func TestTracker_OnePixelChangesOneBlock(t *testing.T) {
	img := newImage(512, 512)
	tr := started(t, img)
	next := withPixels(img, image.Pt(130, 5))
	wantBlocks(t, tr.Next(next, 75), image.Rect(128, 0, 256, 128))
	wantBlocks(t, tr.Next(next, 75))
}

func TestTracker_HalfIsBlocksMoreThanHalfIsFull(t *testing.T) {
	img := newImage(512, 512)
	var points []image.Point
	for i := 0; i < 9; i++ {
		points = append(points, image.Pt(i%4*128, i/4*128))
	}
	if got := started(t, img).Next(withPixels(img, points[:8]...), 75); got.Full || len(got.Blocks) != 8 {
		t.Fatalf("8 of 16 changed: got %+v", got)
	}
	wantFull(t, started(t, img).Next(withPixels(img, points...), 75))
}

func TestTracker_ResizeIsFull(t *testing.T) {
	wantFull(t, started(t, newImage(512, 512)).Next(newImage(512, 384), 75))
}

func TestTracker_EdgeBlocksAreClipped(t *testing.T) {
	img := newImage(300, 200)
	got := started(t, img).Next(withPixels(img, image.Pt(299, 199)), 75)
	wantBlocks(t, got, image.Rect(256, 128, 300, 200))
}

func TestTracker_MissingBlocksReturnOnStillScreen(t *testing.T) {
	img := newImage(512, 512)
	tr := started(t, img)
	missing := image.Rect(256, 128, 384, 256)
	tr.MarkMissing([]image.Rectangle{missing})
	wantBlocks(t, tr.Next(img, 75), missing)
	wantBlocks(t, tr.Next(img, 75))
}

func TestTracker_ForceFullOnStillScreen(t *testing.T) {
	img := newImage(512, 512)
	tr := started(t, img)
	tr.ForceFull()
	wantFull(t, tr.Next(img, 75))
	wantBlocks(t, tr.Next(img, 75))
}

func TestTracker_SharpensAfterQualityRecovers(t *testing.T) {
	img := newImage(512, 512)
	tr := started(t, img)
	next := withPixels(img, image.Pt(0, 0))
	wantBlocks(t, tr.Next(next, 45), image.Rect(0, 0, 128, 128))
	wantBlocks(t, tr.Next(next, 60))
	wantFull(t, tr.Next(next, 75))
	wantBlocks(t, tr.Next(next, 75))
}

func TestTracker_SharpensWhileOneBlockKeepsChanging(t *testing.T) {
	first := newImage(512, 512)
	tr := started(t, first)
	second := withPixels(first, image.Pt(0, 0), image.Pt(300, 300))
	tr.Next(second, 45)
	third := withPixels(second, image.Pt(0, 0))
	wantFull(t, tr.Next(third, 75))
	wantBlocks(t, tr.Next(withPixels(third, image.Pt(0, 0)), 75), image.Rect(0, 0, 128, 128))
}
