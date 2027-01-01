package journal

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// The daily round (DESIGN.md, "Every server, every day"): each server opened with no model, and the
// calls that worked in its last explore made again, round after round. Three things are kept for it:
// what worked, in works/<slug>.json, which never leaves the box; each server's latest check, in
// daily.json, whose counts and times are in the stats; and how long each round took, in rounds.json.

// Works is what a server's last explore got to answer: the arguments that worked, by tool. They're a
// model's words, so they stay here and go nowhere but back to the same address.
type Works struct {
	URL   string                     `json:"url"`   // the address they worked at; another address gets none of them
	Made  time.Time                  `json:"made"`  // when the explore ended
	Tools map[string]json.RawMessage `json:"tools"` // empty when nothing answered
	List  string                     `json:"list"`  // the tool list's fingerprint then
	// Each is what every tool on the list looked like then, by name. nil in a file from before it was kept,
	// when a change to one tool was a change to them all
	Each map[string]ToolLook `json:"each,omitempty"`
	// Dry is the same for the tools called in the dry run they declare, and Tried the last call of each
	// tool that never answered. The daily round makes neither: they're for the next test
	Dry   map[string]json.RawMessage `json:"dry,omitempty"`
	Tried map[string]json.RawMessage `json:"tried,omitempty"`
}

// ToolLook is a tool as a server listed it: hashes of how it's called, and of what's said about it.
type ToolLook struct {
	Call string `json:"call"`
	Said string `json:"said"`
}

func worksFile(state, slug string) string {
	return filepath.Join(state, "works", part(slug, "unknown")+".json")
}

// SaveWorks keeps what a server's explore got to answer, in place of what the one before it did.
func SaveWorks(state, slug string, w Works) error { return writeWhole(worksFile(state, slug), w) }

// LoadWorks is what a server's last explore got to answer at this address, and false for none.
func LoadWorks(state, slug, url string) (Works, bool) {
	var w Works
	b, err := os.ReadFile(worksFile(state, slug))
	if err != nil || json.Unmarshal(b, &w) != nil || w.URL != url {
		return Works{}, false
	}
	return w, true
}

// SaveWorks keeps them in the journal's state.
func (j *Journal) SaveWorks(slug string, w Works) error { return SaveWorks(j.dir, slug, w) }

// LoadWorks reads them from the journal's state.
func (j *Journal) LoadWorks(slug, url string) (Works, bool) { return LoadWorks(j.dir, slug, url) }

// Check is a server's latest check. Counts and fixed words only.
type Check struct {
	At       time.Time `json:"at"`
	Status   string    `json:"status"`   // as a connect's: ok | auth | unreachable | refused | error
	Tools    int       `json:"tools"`    // listed
	Repeated int       `json:"repeated"` // calls that worked in the last explore, made again
	Worked   int       `json:"worked"`   // of those, the ones that worked now
	// Changed says the model should look again: a call that worked doesn't any more, or the tool
	// list isn't the one the last explore saw
	Changed bool `json:"changed,omitempty"`
	// Ms is how long the check took, from opening the server to its last answer, 0 for one from before
	// it was kept
	Ms int64 `json:"ms,omitempty"`
}

// Round is one time round the whole list.
type Round struct {
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"` // zero while it's going
	Servers int       `json:"servers"`        // checked in it
	CheckMs int64     `json:"checkMs"`        // their checks' times added up: the rest is the wait between them
}

// keepRounds is how many rounds are kept, a month of them at four a day.
const keepRounds = 120

func roundsFile(state string) string { return filepath.Join(state, "rounds.json") }

// Rounds is the latest rounds, oldest first, the one that's going last.
func Rounds(state string) []Round {
	var r []Round
	b, err := os.ReadFile(roundsFile(state))
	if err != nil || json.Unmarshal(b, &r) != nil {
		return nil
	}
	return r
}

// SaveRounds writes them.
func SaveRounds(state string, r []Round) error {
	if n := len(r) - keepRounds; n > 0 {
		r = r[n:]
	}
	return writeWhole(roundsFile(state), r)
}

func checksFile(state string) string { return filepath.Join(state, "daily.json") }

// Checks is each server's latest check, by slug, empty before the first round.
func Checks(state string) map[string]Check {
	m := map[string]Check{}
	b, err := os.ReadFile(checksFile(state))
	if err == nil {
		json.Unmarshal(b, &m)
	}
	return m
}

// SaveChecks writes them.
func SaveChecks(state string, m map[string]Check) error { return writeWhole(checksFile(state), m) }

// writeWhole writes a file beside its place and moves it in, so a reader never sees half of one.
func writeWhole(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	err = errors.Join(err, f.Chmod(0o640), f.Close())
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}
