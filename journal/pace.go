package journal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Pace is how much a model writes with several conversations at once, as the box measured it, and how
// many tests the lab runs at once because of it.
type Pace struct {
	Model string          `json:"model"`
	Build string          `json:"build"` // the model server's
	Slots int             `json:"slots"` // the conversations it takes at once
	Lanes int             `json:"lanes"`
	Rates map[int]float64 `json:"rates"` // conversations at once -> tokens a second, all of them together
	At    time.Time       `json:"at"`
}

func paceFile(state string) string { return filepath.Join(state, "pace.json") }

// SavePace keeps the latest measurement, in place of the one before.
func SavePace(state string, p Pace) error { return writeWhole(paceFile(state), p) }

// LoadPace is the latest measurement, false for none.
func LoadPace(state string) (p Pace, ok bool) {
	b, err := os.ReadFile(paceFile(state))
	if err != nil || json.Unmarshal(b, &p) != nil {
		return Pace{}, false
	}
	return p, p.Model != "" && p.Lanes > 0
}
