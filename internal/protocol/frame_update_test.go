package protocol

import (
	"bytes"
	"encoding/binary"
	"reflect"
	"testing"
)

func sampleUpdate() FrameUpdate {
	return FrameUpdate{
		Width: 300, Height: 200, Quality: 75,
		Blocks: []Block{
			{X: 0, Y: 0, Width: 128, Height: 128, JPEG: []byte{1, 2, 3}},
			{X: 256, Y: 128, Width: 44, Height: 72, JPEG: []byte{4}},
		},
	}
}

func TestFrameUpdate_RoundTrip(t *testing.T) {
	packets, err := BuildFrameUpdatePackets(42, sampleUpdate())
	if err != nil || len(packets) != 1 {
		t.Fatalf("got %d packets, err %v", len(packets), err)
	}
	h, payload, err := ParsePacket(packets[0])
	if err != nil {
		t.Fatal(err)
	}
	if h.PacketType != 0x09 || h.SequenceID != 42 {
		t.Fatalf("unexpected header %+v", h)
	}
	got, err := DecodeFrameUpdate(payload)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, sampleUpdate()) {
		t.Fatalf("got %+v", got)
	}
}

func TestFrameUpdate_RejectsInvalid(t *testing.T) {
	packets, err := BuildFrameUpdatePackets(1, sampleUpdate())
	if err != nil {
		t.Fatal(err)
	}
	valid := packets[0][HeaderSize:]
	const firstBlock = 7
	put := func(offset int, v uint16) func([]byte) []byte {
		return func(p []byte) []byte { binary.BigEndian.PutUint16(p[offset:], v); return p }
	}

	cases := map[string]func([]byte) []byte{
		"truncated header":  func(p []byte) []byte { return p[:6] },
		"truncated block":   func(p []byte) []byte { return p[:firstBlock+5] },
		"truncated JPEG":    func(p []byte) []byte { return p[:len(p)-1] },
		"trailing bytes":    func(p []byte) []byte { return append(p, 0) },
		"zero blocks":       func(p []byte) []byte { return put(5, 0)(p[:firstBlock]) },
		"zero width":        put(firstBlock+4, 0),
		"off grid":          put(firstBlock, 5),
		"wrong block width": put(firstBlock+4, 100),
		"past right edge":   put(firstBlock, 384),
		"zero screen width": put(0, 0),
		"empty JPEG": func(p []byte) []byte {
			p = p[:firstBlock+12]
			put(5, 1)(p)
			binary.BigEndian.PutUint32(p[firstBlock+8:], 0)
			return p
		},
		"huge JPEG length": func(p []byte) []byte {
			binary.BigEndian.PutUint32(p[firstBlock+8:], 0xFFFFFFFF)
			return p
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeFrameUpdate(mutate(bytes.Clone(valid))); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestFrameUpdate_BuilderRejectsInvalid(t *testing.T) {
	u := sampleUpdate()
	u.Blocks[0].X = 5
	if _, err := BuildFrameUpdatePackets(1, u); err == nil {
		t.Fatal("expected an error for an off-grid block")
	}
	if _, err := BuildFrameUpdatePackets(1, FrameUpdate{Width: 1, Height: 1}); err == nil {
		t.Fatal("expected an error for no blocks")
	}
}

func TestFrameUpdate_SplitsLargeUpdates(t *testing.T) {
	u := FrameUpdate{Width: 384, Height: 128, Quality: 100}
	for i := 0; i < 3; i++ {
		u.Blocks = append(u.Blocks, Block{X: uint16(i * 128), Width: 128, Height: 128, JPEG: bytes.Repeat([]byte{byte(i + 1)}, 3<<20)})
	}
	packets, err := BuildFrameUpdatePackets(7, u)
	if err != nil {
		t.Fatal(err)
	}
	if len(packets) != 2 {
		t.Fatalf("got %d packets, want 2", len(packets))
	}
	var got []Block
	for _, p := range packets {
		_, payload, err := ParsePacket(p)
		if err != nil {
			t.Fatal(err)
		}
		part, err := DecodeFrameUpdate(payload)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, part.Blocks...)
	}
	if !reflect.DeepEqual(got, u.Blocks) {
		t.Fatal("blocks changed or reordered")
	}
}
