package protocol

import (
	"encoding/json"
	"fmt"
)

// ControlType says what a CONTROL packet is for.
type ControlType string

const (
	// ControlDisplays lists the agent's displays. Sent by the agent, forwarded to viewers.
	ControlDisplays ControlType = "displays"
	// ControlReleaseInput tells the agent to release every held key and button.
	ControlReleaseInput ControlType = "release-input"
	// ControlRTCOffer and ControlRTCAnswer set up a WebRTC connection. The agent
	// offers to the server, and the server offers to each viewer.
	ControlRTCOffer  ControlType = "rtc-offer"
	ControlRTCAnswer ControlType = "rtc-answer"
	// ControlKeyframe asks the agent for a picture that does not depend on earlier ones.
	ControlKeyframe ControlType = "keyframe"
	// ControlBitrate tells the agent how much video the slowest viewer can receive.
	ControlBitrate ControlType = "bitrate"
	// ControlViewerJoined and ControlViewerLeft tell the agent of a private session whom to
	// connect to. There the offers and answers go between agent and viewer, and the server only passes them on.
	ControlViewerJoined ControlType = "viewer-joined"
	ControlViewerLeft   ControlType = "viewer-left"
)

// ControlMessage is the JSON payload of a CONTROL packet.
type ControlMessage struct {
	Type          ControlType   `json:"type"`
	Displays      []DisplayInfo `json:"displays,omitempty"`
	SDP           string        `json:"sdp,omitempty"`
	BitsPerSecond uint64        `json:"bitsPerSecond,omitempty"`

	// Only in private sessions:
	ViewerID string       `json:"viewerId,omitempty"`
	Proofs   []string     `json:"proofs,omitempty"` // Show that the sender of an offer or answer knows the session's key.
	Relay    *RelayAccess `json:"relay,omitempty"`
}

// RelayAccess lets the two sides of a private session use this server's STUN and TURN port.
type RelayAccess struct {
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// DisplayInfo describes one display a viewer can switch to.
type DisplayInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Selected bool   `json:"selected"`
}

// EncodeControl encodes a CONTROL payload.
func EncodeControl(m ControlMessage) ([]byte, error) { return json.Marshal(m) }

// DecodeControl parses and validates a CONTROL payload.
func DecodeControl(payload []byte) (ControlMessage, error) {
	var m ControlMessage
	if err := json.Unmarshal(payload, &m); err != nil {
		return ControlMessage{}, fmt.Errorf("invalid CONTROL payload: %w", err)
	}
	switch m.Type {
	case ControlDisplays, ControlReleaseInput, ControlRTCOffer, ControlRTCAnswer, ControlKeyframe, ControlBitrate, ControlViewerJoined, ControlViewerLeft:
	default:
		return ControlMessage{}, fmt.Errorf("unknown CONTROL type %q", m.Type)
	}
	for _, display := range m.Displays {
		if display.ID == "" {
			return ControlMessage{}, fmt.Errorf("CONTROL display has no ID")
		}
	}
	return m, nil
}

// BuildControlPacket encodes a complete CONTROL packet.
func BuildControlPacket(m ControlMessage) ([]byte, error) {
	payload, err := EncodeControl(m)
	if err != nil {
		return nil, err
	}
	return BuildPacket(Header{Version: ProtocolVersion, PacketType: PacketTypeControl, PayloadLen: uint32(len(payload))}, payload)
}
