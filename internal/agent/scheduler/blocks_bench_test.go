package scheduler

import (
	"image"
	"math/rand"
	"testing"
)

// textImage looks like a page of text: light background, dark glyph-sized marks.
func textImage(width, height, scroll int, seed int64) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := range img.Pix {
		img.Pix[i] = 250
	}
	rng := rand.New(rand.NewSource(seed))
	for line := 0; line < height/20+20; line++ {
		for column := 0; column < width/10; column++ {
			drawGlyph(img, column*10, line*20-scroll, rng.Uint64())
		}
	}
	return img
}

// drawGlyph draws an 8x16 mark whose shape comes from bits.
func drawGlyph(img *image.RGBA, x, y int, bits uint64) {
	for dy := 0; dy < 16; dy++ {
		for dx := 0; dx < 8; dx++ {
			if y+dy < 0 || y+dy >= img.Rect.Dy() || x+dx >= img.Rect.Dx() {
				continue
			}
			value := uint8(250)
			if bits>>(uint(dy/2*8+dx))&1 == 1 {
				value = 30
			}
			i := img.PixOffset(x+dx, y+dy)
			img.Pix[i], img.Pix[i+1], img.Pix[i+2] = value, value, value
		}
	}
}

func BenchmarkFrameModes(b *testing.B) {
	const width, height, count = 1920, 1080, 8
	page := textImage(width, height, 0, 1)

	typing := []*image.RGBA{}
	scroll := []*image.RGBA{}
	motion := []*image.RGBA{}
	still := []*image.RGBA{}
	for i := 0; i < count; i++ {
		typed := image.NewRGBA(page.Rect)
		copy(typed.Pix, page.Pix)
		drawGlyph(typed, 600+i*10, 500, rand.New(rand.NewSource(int64(i))).Uint64())
		typing = append(typing, typed)
		scroll = append(scroll, textImage(width, height, i*20, 1))
		motion = append(motion, textImage(width, height, 0, int64(i+2)))
		still = append(still, page)
	}

	transport := newFakeServer(b).connect(b)
	for _, scenario := range []struct {
		name   string
		images []*image.RGBA
	}{{"still", still}, {"typing", typing}, {"scroll", scroll}, {"motion", motion}} {
		for _, mode := range []FrameMode{FrameModeFull, FrameModeBlocks} {
			b.Run(scenario.name+"/"+string(mode), func(b *testing.B) {
				s := NewScheduler(20, 75, mode, transport)
				// The first frame is always full, so leave it out.
				if _, err := s.encodeCapture(&captureFrame{img: scenario.images[count-1]}, 75); err != nil {
					b.Fatal(err)
				}
				bytes := 0
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					frame, err := s.encodeCapture(&captureFrame{img: scenario.images[i%count]}, 75)
					if err != nil {
						b.Fatal(err)
					}
					if frame != nil {
						for _, packet := range frame.packets {
							bytes += len(packet)
						}
					}
				}
				b.ReportMetric(float64(bytes)/float64(b.N), "wire-B/frame")
			})
		}
	}
}
