package protocol

import (
	"reflect"
	"testing"
)

func TestControl_RoundTrip(t *testing.T) {
	want := ControlMessage{Type: ControlDisplays, Displays: []DisplayInfo{{ID: "7", Name: "Display 1", Width: 10, Height: 20, Selected: true}}}
	payload, err := EncodeControl(want)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeControl(payload); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestDecodeControl_RejectsBadMessages(t *testing.T) {
	for _, payload := range []string{``, `{`, `{"type":"other"}`, `{"type":"displays","displays":[{"id":""}]}`} {
		if got, err := DecodeControl([]byte(payload)); err == nil {
			t.Errorf("%q accepted as %+v", payload, got)
		}
	}
}

func TestAck_RoundTrip(t *testing.T) {
	for _, want := range []AckPayload{{SelectedVersion: 1}, {SelectedVersion: 1, ViewerID: "viewer-1"}, {SelectedVersion: 1, CanControl: true, ViewerID: "viewer-2"}} {
		payload, err := EncodeAck(want)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeAck(payload); err != nil || got != want {
			t.Errorf("got %+v, %v, want %+v", got, err, want)
		}
	}
}
