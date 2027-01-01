package scheduler

import (
	"fmt"
	"image"
	"time"

	"streamforge/internal/agent/diff"
	"streamforge/internal/agent/encoder"
	agenttransport "streamforge/internal/agent/transport"
	"streamforge/internal/protocol"
)

// FrameMode selects what the agent sends for each capture.
type FrameMode string

const (
	FrameModeBlocks FrameMode = "blocks" // Only changed blocks where possible.
	FrameModeFull   FrameMode = "full"   // The whole screen every time.
)

// ParseFrameMode reads a FRAME_MODE value. Unknown values give FrameModeBlocks and false.
func ParseFrameMode(raw string) (mode FrameMode, ok bool) {
	switch FrameMode(raw) {
	case "", FrameModeBlocks:
		return FrameModeBlocks, true
	case FrameModeFull:
		return FrameModeFull, true
	default:
		return FrameModeBlocks, false
	}
}

// encodeCapture turns a capture into packets. It returns nil, nil when there is nothing to send.
// Only the encode stage may call it.
func (s *Scheduler) encodeCapture(frame *captureFrame, quality int) (*encodeFrame, error) {
	width, height := frame.img.Rect.Dx(), frame.img.Rect.Dy()
	if width <= 0 || height <= 0 || width > 0xFFFF || height > 0xFFFF {
		return nil, fmt.Errorf("invalid frame dimensions %dx%d", width, height)
	}

	result := diff.Result{Full: true}
	if s.frameMode == FrameModeBlocks {
		// The server forgets the screen when the connection drops, and only
		// sending a frame reconnects.
		reconnects := s.transport.ReconnectCount()
		if s.sendFailed.Swap(false) || !s.transport.Connected() || reconnects != s.lastReconnects {
			s.tracker.ForceFull()
		}
		s.lastReconnects = reconnects
		result = s.tracker.Next(frame.img, quality)
	}
	if !result.Full && len(result.Blocks) == 0 {
		return nil, nil
	}

	packets, err := encodePackets(frame, quality, result)
	if err != nil {
		s.tracker.ForceFull()
		return nil, err
	}
	return &encodeFrame{
		frameID:    frame.frameID,
		packets:    packets,
		blocks:     result.Blocks,
		capturedAt: frame.capturedAt,
		encodedAt:  time.Now(),
	}, nil
}

// recordEncodedDrop makes sure the content of a dropped frame is sent again.
func (s *Scheduler) recordEncodedDrop(frame *encodeFrame) {
	if len(frame.blocks) == 0 {
		s.tracker.ForceFull()
		return
	}
	s.tracker.MarkMissing(frame.blocks)
}

func encodePackets(frame *captureFrame, quality int, result diff.Result) ([][]byte, error) {
	width, height := uint16(frame.img.Rect.Dx()), uint16(frame.img.Rect.Dy())
	if result.Full {
		jpegBytes, err := encoder.EncodeJPEG(frame.img, quality)
		if err != nil {
			return nil, err
		}
		packet := agenttransport.EncodeFrame(frame.frameID, width, height, uint8(quality), jpegBytes)
		if packet == nil {
			return nil, fmt.Errorf("frame of %d bytes is too large to send", len(jpegBytes))
		}
		return [][]byte{packet}, nil
	}

	update := protocol.FrameUpdate{Width: width, Height: height, Quality: uint8(quality)}
	origin := frame.img.Rect.Min
	for _, block := range result.Blocks {
		jpegBytes, err := encoder.EncodeJPEG(frame.img.SubImage(block).(*image.RGBA), quality)
		if err != nil {
			return nil, err
		}
		update.Blocks = append(update.Blocks, protocol.Block{
			X:      uint16(block.Min.X - origin.X),
			Y:      uint16(block.Min.Y - origin.Y),
			Width:  uint16(block.Dx()),
			Height: uint16(block.Dy()),
			JPEG:   jpegBytes,
		})
	}
	return protocol.BuildFrameUpdatePackets(frame.frameID, update)
}
