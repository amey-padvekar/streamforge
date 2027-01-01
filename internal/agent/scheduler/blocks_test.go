package scheduler

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
	"time"

	"streamforge/internal/protocol"
)

func testImage() *image.RGBA { return image.NewRGBA(image.Rect(0, 0, 512, 512)) }

func changed(img *image.RGBA, x, y int) *image.RGBA {
	next := image.NewRGBA(img.Rect)
	copy(next.Pix, img.Pix)
	next.Pix[next.PixOffset(x, y)] += 200
	return next
}

func encode(t *testing.T, s *Scheduler, img *image.RGBA) *encodeFrame {
	t.Helper()
	frame, err := s.encodeCapture(&captureFrame{img: img}, 75)
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

func wantType(t *testing.T, frame *encodeFrame, want protocol.PacketType) []byte {
	t.Helper()
	if frame == nil || len(frame.packets) != 1 {
		t.Fatalf("want one packet of type %#x, got %+v", want, frame)
	}
	h, payload, err := protocol.ParsePacket(frame.packets[0])
	if err != nil {
		t.Fatal(err)
	}
	if h.PacketType != want {
		t.Fatalf("packet type %#x, want %#x", h.PacketType, want)
	}
	return payload
}

func wantNothing(t *testing.T, frame *encodeFrame) {
	t.Helper()
	if frame != nil {
		t.Fatalf("want nothing to send, got %d packets", len(frame.packets))
	}
}

func TestEncodeCapture_BlocksMode(t *testing.T) {
	s := NewScheduler(20, 75, FrameModeBlocks, newFakeServer(t).connect(t))
	img := testImage()
	wantType(t, encode(t, s, img), protocol.PacketTypeFrame)
	wantNothing(t, encode(t, s, img))

	payload := wantType(t, encode(t, s, changed(img, 130, 5)), protocol.PacketTypeFrameUpdate)
	update, err := protocol.DecodeFrameUpdate(payload)
	if err != nil {
		t.Fatal(err)
	}
	if update.Width != 512 || update.Height != 512 || update.Quality != 75 || len(update.Blocks) != 1 {
		t.Fatalf("unexpected update %+v", update)
	}
	block := update.Blocks[0]
	if block.X != 128 || block.Y != 0 {
		t.Fatalf("block at (%d,%d), want (128,0)", block.X, block.Y)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(block.JPEG))
	if err != nil {
		t.Fatal(err)
	}
	if size := decoded.Bounds().Size(); size != image.Pt(128, 128) {
		t.Fatalf("block image is %v", size)
	}
}

func TestEncodeCapture_FullMode(t *testing.T) {
	s := NewScheduler(20, 75, FrameModeFull, newFakeServer(t).connect(t))
	img := testImage()
	wantType(t, encode(t, s, img), protocol.PacketTypeFrame)
	wantType(t, encode(t, s, img), protocol.PacketTypeFrame)
}

func TestRecordEncodedDrop_BlocksAreResent(t *testing.T) {
	s := NewScheduler(20, 75, FrameModeBlocks, newFakeServer(t).connect(t))
	img := testImage()
	encode(t, s, img)
	next := changed(img, 0, 0)
	s.recordEncodedDrop(encode(t, s, next))
	wantType(t, encode(t, s, next), protocol.PacketTypeFrameUpdate)
	wantNothing(t, encode(t, s, next))
}

func TestRecordEncodedDrop_FullIsResent(t *testing.T) {
	s := NewScheduler(20, 75, FrameModeBlocks, newFakeServer(t).connect(t))
	img := testImage()
	s.recordEncodedDrop(encode(t, s, img))
	wantType(t, encode(t, s, img), protocol.PacketTypeFrame)
	wantNothing(t, encode(t, s, img))
}

func TestEncodeCapture_RecoversFromLostConnectionOnStillScreen(t *testing.T) {
	server := newFakeServer(t)
	tr := server.connect(t)
	s := NewScheduler(20, 75, FrameModeBlocks, tr)
	img := testImage()
	encode(t, s, img)
	wantNothing(t, encode(t, s, img))

	server.dropConnections()
	for deadline := time.Now().Add(5 * time.Second); tr.Connected(); {
		if time.Now().After(deadline) {
			t.Fatal("transport did not notice the lost connection")
		}
		time.Sleep(5 * time.Millisecond)
	}
	frame := encode(t, s, img)
	wantType(t, frame, protocol.PacketTypeFrame) // Sending this is what reconnects.
	if err := tr.Send(frame.packets[0]); err != nil {
		t.Fatal(err)
	}
	if tr.ReconnectCount() != 1 {
		t.Fatalf("reconnect count %d, want 1", tr.ReconnectCount())
	}
	wantType(t, encode(t, s, img), protocol.PacketTypeFrame)
	wantNothing(t, encode(t, s, img))
}

func TestEncodeCapture_FullAfterFailedSend(t *testing.T) {
	s := NewScheduler(20, 75, FrameModeBlocks, newFakeServer(t).connect(t))
	img := testImage()
	encode(t, s, img)
	s.sendFailed.Store(true)
	wantType(t, encode(t, s, img), protocol.PacketTypeFrame)
	wantNothing(t, encode(t, s, img))
}

func TestParseFrameMode(t *testing.T) {
	cases := []struct {
		raw  string
		mode FrameMode
		ok   bool
	}{{"", FrameModeBlocks, true}, {"blocks", FrameModeBlocks, true}, {"full", FrameModeFull, true}, {"other", FrameModeBlocks, false}}
	for _, c := range cases {
		if mode, ok := ParseFrameMode(c.raw); mode != c.mode || ok != c.ok {
			t.Errorf("ParseFrameMode(%q) = %q, %v", c.raw, mode, ok)
		}
	}
}
