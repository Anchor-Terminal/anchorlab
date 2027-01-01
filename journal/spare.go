package journal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Spare is what the harness lets the spare cores do (cmd/anchor-lab/spare.go): how many of them can work
// before the model feels it, as the box measured. The harness writes it and the spare service reads it.
type Spare struct {
	Cores int  `json:"cores"`
	Held  bool `json:"held,omitempty"`  // something is being timed: nothing works until it's done
	Trial bool `json:"trial,omitempty"` // the harness is measuring: work, rested or not
	// What was measured, and with what: the tokens a second of Lanes conversations together with the spare
	// cores idle, and with Cores of them working
	Model string    `json:"model,omitempty"`
	Build string    `json:"build,omitempty"`
	Lanes int       `json:"lanes,omitempty"`
	Alone float64   `json:"alone,omitempty"`
	With  float64   `json:"with,omitempty"`
	At    time.Time `json:"at"`
}

func spareFile(state string) string { return filepath.Join(state, "spare.json") }

// SaveSpare says what the spare cores may do from now on.
func SaveSpare(state string, s Spare) error { return writeWhole(spareFile(state), s) }

// LoadSpare is what they may do, false when the harness hasn't said.
func LoadSpare(state string) (s Spare, ok bool) {
	b, err := os.ReadFile(spareFile(state))
	return s, err == nil && json.Unmarshal(b, &s) == nil
}

// HoldSpare stops the spare cores' work while something is timed, or lets it go on.
func HoldSpare(state string, held bool) error {
	s, ok := LoadSpare(state)
	if !ok || s.Held == held {
		return nil
	}
	s.Held = held
	return SaveSpare(state, s)
}

// SpareWork is what the spare service has done, written every few seconds while it runs.
type SpareWork struct {
	At    time.Time     `json:"at"`
	Most  int           `json:"most"`  // cores it would use if it may
	Cores int           `json:"cores"` // cores at work now
	On    string        `json:"on,omitempty"`
	Tasks []SpareTarget `json:"tasks"`
}

// SpareTarget is one fuzz target: a rule the lab's own code has to keep whatever it's given.
type SpareTarget struct {
	Name  string    `json:"name"`  // package and function: "gateway FuzzFindResponse"
	Build string    `json:"build"` // the test binary these numbers are about
	Runs  int64     `json:"runs"`  // inputs tried
	Secs  int       `json:"secs"`
	Found int       `json:"found"` // inputs that broke the rule, kept in spare/found
	Last  time.Time `json:"last"`
	Rest  time.Time `json:"rest,omitzero"` // not again before this
	// What it has had, in seconds of one core, and how much of that it may have before its next rest
	CoreSecs int `json:"coreSecs"`
	Due      int `json:"due"`
}

func spareWorkFile(state string) string { return filepath.Join(state, "spare", "work.json") }

// SaveSpareWork writes the service's own account.
func SaveSpareWork(state string, w SpareWork) error { return writeWhole(spareWorkFile(state), w) }

// LoadSpareWork reads it, false when the service has never run.
func LoadSpareWork(state string) (w SpareWork, ok bool) {
	b, err := os.ReadFile(spareWorkFile(state))
	return w, err == nil && json.Unmarshal(b, &w) == nil
}
