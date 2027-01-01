package rtc

import (
	"log/slog"
	"net"

	"github.com/pion/stun/v4"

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
		h.introduce(s, viewerID)
	}
}

// PassOffer hands a private session's offer to its viewer. It must stay unchanged, because its proofs cover every byte.
func (h *Hub) PassOffer(s *session.Session, offer protocol.ControlMessage) {
	toViewer(s, offer.ViewerID, protocol.ControlMessage{Type: protocol.ControlRTCOffer, SDP: offer.SDP, Proofs: offer.Proofs, STUNPort: h.stunPort})
}

func (h *Hub) introduce(s *session.Session, viewerID string) {
	toAgent(s, protocol.ControlMessage{Type: protocol.ControlViewerJoined, ViewerID: viewerID, STUNPort: h.stunPort})
}

// ServeSTUN tells every client which address its packets come from, until conn is closed.
// Two computers behind routers need that to connect to each other.
func ServeSTUN(conn net.PacketConn) {
	buffer := make([]byte, 1500)
	for {
		n, from, err := conn.ReadFrom(buffer)
		if err != nil {
			slog.Info("STUN stopped", "reason", err)
			return
		}
		request := &stun.Message{Raw: buffer[:n]}
		address, ok := from.(*net.UDPAddr)
		if !ok || request.Decode() != nil || request.Type != stun.BindingRequest {
			continue
		}
		reply, err := stun.Build(stun.NewTransactionIDSetter(request.TransactionID), stun.BindingSuccess,
			&stun.XORMappedAddress{IP: address.IP, Port: address.Port}, stun.Fingerprint)
		if err == nil {
			_, _ = conn.WriteTo(reply.Raw, from)
		}
	}
}
