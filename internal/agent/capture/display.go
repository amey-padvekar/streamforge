package capture

import (
	"errors"
	"fmt"
	"image"
	"sync"
)

// Display is one screen of this computer.
type Display struct {
	ID      string
	Name    string
	Bounds  image.Rectangle // Position on the desktop that spans all displays.
	Primary bool
}

var (
	selectedMu sync.Mutex
	selectedID string // Empty means the primary display.
)

// Select makes Capture use the display with this ID.
func Select(id string) error {
	displays, err := Displays()
	if err != nil {
		return err
	}
	for _, display := range displays {
		if display.ID == id {
			selectedMu.Lock()
			selectedID = id
			selectedMu.Unlock()
			return nil
		}
	}
	return fmt.Errorf("no display with ID %q", id)
}

// Selected returns the display Capture uses. It is the primary display when none
// was selected or the selected one is unplugged.
func Selected() (Display, error) {
	displays, err := Displays()
	if err != nil {
		return Display{}, err
	}
	selectedMu.Lock()
	id := selectedID
	selectedMu.Unlock()
	return pick(displays, id)
}

func pick(displays []Display, id string) (Display, error) {
	if len(displays) == 0 {
		return Display{}, errors.New("no display found")
	}
	fallback := displays[0]
	for _, display := range displays {
		if display.ID == id {
			return display, nil
		}
		if display.Primary {
			fallback = display
		}
	}
	return fallback, nil
}
