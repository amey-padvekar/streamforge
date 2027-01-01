// Package display tells viewers which displays the agent can show.
package display

import (
	"bytes"
	"context"
	"log/slog"
	"time"

	"streamforge/internal/agent/capture"
	"streamforge/internal/protocol"
)

const checkInterval = 2 * time.Second

// Reporter sends the display list whenever it changes and after every reconnect.
type Reporter struct {
	List       func() (displays []capture.Display, selectedID string, err error)
	Connection func() uint64 // Changes with every new connection.
	Send       func(packet []byte) error

	sent           []byte
	sentConnection uint64
}

// List returns this computer's displays and the ID of the captured one.
func List() ([]capture.Display, string, error) {
	displays, err := capture.Displays()
	if err != nil {
		return nil, "", err
	}
	selected, err := capture.Selected()
	return displays, selected.ID, err
}

// Run reports until ctx ends. A value on now makes it check at once.
func (r *Reporter) Run(ctx context.Context, now <-chan struct{}) {
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()
	for {
		r.Report()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-now:
		}
	}
}

// Report sends the list if viewers do not have it yet. A failed send is retried by the next call.
func (r *Reporter) Report() {
	displays, selectedID, err := r.List()
	if err != nil {
		slog.Warn("listing displays failed", "role", "agent", "errorCategory", "internal", "error", err)
		return
	}
	message := protocol.ControlMessage{Type: protocol.ControlDisplays}
	for _, d := range displays {
		message.Displays = append(message.Displays, protocol.DisplayInfo{
			ID: d.ID, Name: d.Name, Width: d.Bounds.Dx(), Height: d.Bounds.Dy(), Selected: d.ID == selectedID,
		})
	}
	packet, err := protocol.BuildControlPacket(message)
	if err != nil {
		slog.Error("building display list failed", "role", "agent", "errorCategory", "internal", "error", err)
		return
	}
	connection := r.Connection()
	if bytes.Equal(packet, r.sent) && connection == r.sentConnection {
		return
	}
	if r.Send(packet) == nil {
		r.sent, r.sentConnection = packet, connection
	}
}
