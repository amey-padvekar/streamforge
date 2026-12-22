package session

import (
	"cmp"
	"log/slog"
	"slices"

	"streamforge/internal/protocol"
)

// screen remembers what the agent's display looks like now, so that viewers who
// joined late or missed packets can be brought up to date. Images stay encoded.
//
// Every stored packet gets the next number. The full frame and each block keep
// the number of the packet that last set them.
type screen struct {
	lastNumber uint64
	sequenceID uint32

	fullPacket    []byte // nil until the agent sends a full frame
	fullNumber    uint64
	width, height uint16
	blocks        map[blockPosition]storedBlock
}

type blockPosition struct{ x, y uint16 }

type storedBlock struct {
	protocol.Block
	quality uint8
	number  uint64
}

// store records a packet and returns its number.
// It returns 0 for packets that are not frames, and false for an update that
// does not fit the stored full frame and so must not be shown.
func (s *screen) store(packet []byte) (number uint64, ok bool) {
	header, payload, err := protocol.ParsePacket(packet)
	if err != nil {
		return 0, true
	}

	switch header.PacketType {
	case protocol.PacketTypeFrame:
		width, height, ok := protocol.FrameSize(payload)
		if !ok {
			return 0, true
		}
		s.lastNumber++
		s.fullPacket, s.fullNumber = packet, s.lastNumber
		s.width, s.height = width, height
		s.blocks = make(map[blockPosition]storedBlock)
	case protocol.PacketTypeFrameUpdate:
		update, err := protocol.DecodeFrameUpdate(payload)
		if err != nil || s.fullPacket == nil || update.Width != s.width || update.Height != s.height {
			return 0, false
		}
		s.lastNumber++
		for _, block := range update.Blocks {
			block.JPEG = slices.Clone(block.JPEG) // Do not keep the whole packet in memory.
			s.blocks[blockPosition{block.X, block.Y}] = storedBlock{Block: block, quality: update.Quality, number: s.lastNumber}
		}
	default:
		return 0, true
	}
	s.sequenceID = header.SequenceID
	return s.lastNumber, true
}

// since returns packets that draw everything set by packet number from or later.
func (s *screen) since(from uint64) [][]byte {
	if s.fullPacket == nil {
		return nil
	}
	var packets [][]byte
	if s.fullNumber >= from {
		packets = append(packets, s.fullPacket)
	}

	update := protocol.FrameUpdate{Width: s.width, Height: s.height, Quality: 100}
	for _, block := range s.blocks {
		if block.number >= from {
			update.Blocks = append(update.Blocks, block.Block)
			update.Quality = min(update.Quality, block.quality)
		}
	}
	if len(update.Blocks) == 0 {
		return packets
	}
	slices.SortFunc(update.Blocks, func(a, b protocol.Block) int {
		return cmp.Or(cmp.Compare(a.Y, b.Y), cmp.Compare(a.X, b.X))
	})
	updates, err := protocol.BuildFrameUpdatePackets(s.sequenceID, update)
	if err != nil { // Stored blocks were already validated.
		slog.Error("building viewer catch-up failed", "errorCategory", "internal", "error", err)
		return packets
	}
	return append(packets, updates...)
}

// clear forgets the picture. Numbers keep increasing so viewers stay comparable.
func (s *screen) clear() {
	s.fullPacket = nil
	s.blocks = nil
}

// TakeCatchUp returns the packets a viewer missed, in drawing order, and marks it
// caught up. It returns nil unless the viewer is behind and its queue is empty.
func (s *Session) TakeCatchUp(viewerID string) [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()

	from, behind := s.viewerMissedFrom[viewerID]
	if !behind || len(s.viewerOutbound[viewerID]) > 0 {
		return nil
	}
	delete(s.viewerMissedFrom, viewerID)
	return s.screen.since(from)
}
