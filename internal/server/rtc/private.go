package rtc

import (
	"streamforge/internal/protocol"
	"streamforge/internal/server/session"
)

// AgentJoined tells the agent of a private session about the viewers that came before it.
func (h *Hub) AgentJoined(s *session.Session) {
	if !s.Private {
		return
	}
	// A viewer joining right now may be announced twice. Agents ignore the second time.
	for _, viewerID := range s.ViewerIDs() {
		if h.relay != nil && h.relayAccess(viewerID) == nil {
			continue // It is joining or leaving right now, and ViewerJoined announces it if it stays.
		}
		h.introduce(s, viewerID)
	}
}

// PassOffer hands a private session's offer to its viewer. It must stay unchanged, because its proofs cover every byte.
func (h *Hub) PassOffer(s *session.Session, offer protocol.ControlMessage) {
	toViewer(s, offer.ViewerID, protocol.ControlMessage{Type: protocol.ControlRTCOffer, SDP: offer.SDP, Proofs: offer.Proofs, Relay: h.relayAccess(offer.ViewerID)})
}

func (h *Hub) introduce(s *session.Session, viewerID string) {
	toAgent(s, protocol.ControlMessage{Type: protocol.ControlViewerJoined, ViewerID: viewerID, Relay: h.relayAccess(viewerID)})
}

func (h *Hub) relayAccess(viewerID string) *protocol.RelayAccess {
	if h.relay == nil {
		return nil
	}
	return h.relay.access(viewerID)
}
