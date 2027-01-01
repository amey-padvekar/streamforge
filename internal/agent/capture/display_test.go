package capture

import (
	"image"
	"testing"
)

func TestPick_FallsBackToPrimary(t *testing.T) {
	displays := []Display{{ID: "1"}, {ID: "2", Primary: true, Bounds: image.Rect(0, 0, 1, 1)}, {ID: "3"}}
	for id, want := range map[string]string{"3": "3", "": "2", "unplugged": "2"} {
		if got, err := pick(displays, id); err != nil || got.ID != want {
			t.Errorf("pick(%q) = %q, %v, want %q", id, got.ID, err, want)
		}
	}
	if _, err := pick(nil, "1"); err == nil {
		t.Error("no displays: want an error")
	}
}
