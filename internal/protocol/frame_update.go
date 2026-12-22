package protocol

import (
	"encoding/binary"
	"fmt"
	"time"
)

// BlockSize is the width and height of a screen block in pixels.
// Blocks on the right and bottom screen edges may be smaller.
const BlockSize = 128

const (
	frameUpdateHeaderSize = 7  // screen width, screen height, quality, block count
	blockHeaderSize       = 12 // x, y, width, height, JPEG length
)

// Block is one changed part of the screen.
type Block struct {
	X, Y, Width, Height uint16
	JPEG                []byte
}

// FrameUpdate carries the blocks that changed since the last full frame or update.
type FrameUpdate struct {
	Width, Height uint16
	Quality       uint8
	Blocks        []Block
}

// BuildFrameUpdatePackets encodes u as FRAME_UPDATE packets.
// It splits the blocks when one packet would exceed MaxPayloadBytes.
func BuildFrameUpdatePackets(sequenceID uint32, u FrameUpdate) ([][]byte, error) {
	if len(u.Blocks) == 0 {
		return nil, fmt.Errorf("frame update has no blocks")
	}

	var packets [][]byte
	for start := 0; start < len(u.Blocks); {
		size := frameUpdateHeaderSize
		end := start
		for ; end < len(u.Blocks) && end-start < 0xFFFF; end++ {
			block := u.Blocks[end]
			if err := validateBlock(block, u.Width, u.Height); err != nil {
				return nil, err
			}
			next := size + blockHeaderSize + len(block.JPEG)
			if next > MaxPayloadBytes && end > start {
				break
			}
			size = next
		}

		payload := make([]byte, 0, size)
		payload = binary.BigEndian.AppendUint16(payload, u.Width)
		payload = binary.BigEndian.AppendUint16(payload, u.Height)
		payload = append(payload, u.Quality)
		payload = binary.BigEndian.AppendUint16(payload, uint16(end-start))
		for _, block := range u.Blocks[start:end] {
			payload = binary.BigEndian.AppendUint16(payload, block.X)
			payload = binary.BigEndian.AppendUint16(payload, block.Y)
			payload = binary.BigEndian.AppendUint16(payload, block.Width)
			payload = binary.BigEndian.AppendUint16(payload, block.Height)
			payload = binary.BigEndian.AppendUint32(payload, uint32(len(block.JPEG)))
			payload = append(payload, block.JPEG...)
		}

		// BuildPacket rejects a single block that is too large on its own.
		packet, err := BuildPacket(Header{
			Version:     ProtocolVersion,
			PacketType:  PacketTypeFrameUpdate,
			SequenceID:  sequenceID,
			TimestampNs: uint64(time.Now().UnixNano()),
			PayloadLen:  uint32(len(payload)),
		}, payload)
		if err != nil {
			return nil, err
		}
		packets = append(packets, packet)
		start = end
	}
	return packets, nil
}

// DecodeFrameUpdate parses and validates a FRAME_UPDATE payload.
// Block JPEG data shares memory with payload.
func DecodeFrameUpdate(payload []byte) (FrameUpdate, error) {
	if len(payload) < frameUpdateHeaderSize {
		return FrameUpdate{}, fmt.Errorf("frame update header too short: %d bytes", len(payload))
	}
	u := FrameUpdate{
		Width:   binary.BigEndian.Uint16(payload[0:]),
		Height:  binary.BigEndian.Uint16(payload[2:]),
		Quality: payload[4],
	}
	count := int(binary.BigEndian.Uint16(payload[5:]))
	if count == 0 {
		return FrameUpdate{}, fmt.Errorf("frame update has no blocks")
	}

	rest := payload[frameUpdateHeaderSize:]
	for i := 0; i < count; i++ {
		if len(rest) < blockHeaderSize {
			return FrameUpdate{}, fmt.Errorf("frame update block %d is truncated", i)
		}
		block := Block{
			X:      binary.BigEndian.Uint16(rest[0:]),
			Y:      binary.BigEndian.Uint16(rest[2:]),
			Width:  binary.BigEndian.Uint16(rest[4:]),
			Height: binary.BigEndian.Uint16(rest[6:]),
		}
		size := uint64(binary.BigEndian.Uint32(rest[8:]))
		rest = rest[blockHeaderSize:]
		if size > uint64(len(rest)) {
			return FrameUpdate{}, fmt.Errorf("frame update block %d JPEG is truncated", i)
		}
		block.JPEG = rest[:size:size]
		rest = rest[size:]
		if err := validateBlock(block, u.Width, u.Height); err != nil {
			return FrameUpdate{}, err
		}
		u.Blocks = append(u.Blocks, block)
	}
	if len(rest) != 0 {
		return FrameUpdate{}, fmt.Errorf("frame update has %d trailing bytes", len(rest))
	}
	return u, nil
}

// FrameSize reads the screen size from a FRAME payload.
func FrameSize(payload []byte) (width, height uint16, ok bool) {
	if len(payload) < 5 { // width, height, quality
		return 0, 0, false
	}
	return binary.BigEndian.Uint16(payload[0:]), binary.BigEndian.Uint16(payload[2:]), true
}

func validateBlock(b Block, screenWidth, screenHeight uint16) error {
	if b.X%BlockSize != 0 || b.Y%BlockSize != 0 || b.X >= screenWidth || b.Y >= screenHeight ||
		b.Width != min(BlockSize, screenWidth-b.X) || b.Height != min(BlockSize, screenHeight-b.Y) {
		return fmt.Errorf("block %dx%d at (%d,%d) does not fit the grid of a %dx%d screen", b.Width, b.Height, b.X, b.Y, screenWidth, screenHeight)
	}
	if len(b.JPEG) == 0 {
		return fmt.Errorf("block at (%d,%d) has no image", b.X, b.Y)
	}
	return nil
}
