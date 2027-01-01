package protocol

import "strconv"

// AckPayload carries server acknowledgment and selected protocol version.
type AckPayload struct {
	SelectedVersion uint8 // protocol version chosen by server

	// Set only when acknowledging a viewer's AUTH.
	CanControl bool
	ViewerID   string // The ID this viewer must put in its INPUT packets.
}

// EncodeAck encodes an AckPayload: the version byte, then for viewers a
// permission byte (1 when input is allowed) and the viewer ID.
func EncodeAck(a AckPayload) ([]byte, error) {
	payload := []byte{a.SelectedVersion}
	if a.ViewerID == "" {
		return payload, nil
	}
	var canControl byte
	if a.CanControl {
		canControl = 1
	}
	return append(append(payload, canControl), a.ViewerID...), nil
}

// DecodeAck parses a binary ACK payload.
func DecodeAck(payload []byte) (AckPayload, error) {
	if len(payload) < 1 {
		return AckPayload{}, NewParseError(ErrHeaderTooShort, ParseValidation{
			Field:       "ACK payload",
			Expected:    ">= 1 byte",
			Actual:      strconv.Itoa(len(payload)),
			PacketType:  PacketTypeAck,
			HeaderBytes: len(payload),
		})
	}
	ack := AckPayload{SelectedVersion: payload[0]}
	if len(payload) > 2 {
		ack.CanControl, ack.ViewerID = payload[1] == 1, string(payload[2:])
	}
	return ack, nil
}
