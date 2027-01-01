package display

import (
	"errors"
	"image"
	"testing"

	"streamforge/internal/agent/capture"
	"streamforge/internal/protocol"
)

func TestReporter_SendsOnlyNews(t *testing.T) {
	displays := []capture.Display{
		{ID: "1", Name: "Display 1", Bounds: image.Rect(0, 0, 1920, 1080), Primary: true},
		{ID: "2", Name: "Display 2", Bounds: image.Rect(1920, 0, 3200, 800)},
	}
	selected, connection := "1", uint64(0)
	var sendError error
	var sent []protocol.ControlMessage
	r := &Reporter{
		List:       func() ([]capture.Display, string, error) { return displays, selected, nil },
		Connection: func() uint64 { return connection },
		Send: func(packet []byte) error {
			if sendError != nil {
				return sendError
			}
			_, payload, err := protocol.ParsePacket(packet)
			if err != nil {
				t.Fatal(err)
			}
			message, err := protocol.DecodeControl(payload)
			if err != nil {
				t.Fatal(err)
			}
			sent = append(sent, message)
			return nil
		},
	}
	report := func(want int, why string) {
		t.Helper()
		r.Report()
		if len(sent) != want {
			t.Fatalf("%s: sent %d lists, want %d", why, len(sent), want)
		}
	}

	report(1, "first")
	if got := sent[0].Displays; len(got) != 2 || got[1].Width != 1280 || got[1].Height != 800 || !got[0].Selected || got[1].Selected {
		t.Fatalf("sent %+v", got)
	}
	report(1, "unchanged")
	selected = "2"
	sendError = errors.New("offline")
	report(1, "failed send")
	sendError = nil
	report(2, "retry after failed send")
	connection++
	report(3, "new connection")
	displays = displays[:1]
	report(4, "display unplugged")
}
