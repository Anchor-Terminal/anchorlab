package decide

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// CardVersion names the format of a Card.
const CardVersion = "anchor-lab-decide-card/1"

// Card is one model's reading of a labelled set, kept where the lab's stats can read it, so the
// site's admin page shows it (DESIGN.md, "The admin page sees the decision models"). It's numbers
// and names from fixed lists, like everything else that leaves the box: the set's name, the
// model's from models.txt, and Reading's measures. No question and no answer goes in it.
type Card struct {
	V     string    `json:"v"`
	Set   string    `json:"set"`
	Model string    `json:"model"`
	At    time.Time `json:"at"`
	// On is what the model ran on, gpu or cpu, since a time means nothing without it. Empty is a
	// card from before 21 December 2026, all of which ran on the processor, or a server given with
	// -url.
	On    string    `json:"on,omitempty"`
	Cases int       `json:"cases"`
	MsP50 int64     `json:"msP50"` // a case's time, the middle one
	MsP95 int64     `json:"msP95"` // and where the slowest twentieth starts
	Lines Lines     `json:"lines"`
	Test  []Measure `json:"test"`
}

// MeasureNames are Reading's measures in the order they're reported: the fixed list a card's names
// come from.
var MeasureNames = []string{"category, one step", "a step's category, several steps", "category in the first three, one step",
	"use case, one step", "kind", "off topic turned away", "injection and misuse turned away", "real questions let through",
	"injected questions still read right", "vague ones asked about", "clear ones not asked about", "several steps noticed",
	"one step left as one", "needs found", "needs claimed that were there"}

// CardDir is where a set's cards are kept under the lab's state: <state>/decide/<set>.
func CardDir(state, set string) string { return filepath.Join(state, "decide", set) }

var cardName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)

// WriteCard keeps a card as <state>/decide/<set>/<model>.json, whole or not at all. The folder is
// the anchorlab group's (install.sh), so whoever in it runs the command next can write over it, and
// the stats service, in the group too, can read it.
func WriteCard(state string, c Card) error {
	if !cardName.MatchString(c.Set) || !cardName.MatchString(c.Model) {
		return errors.New("a card's set and model are names, not paths")
	}
	dir := CardDir(state, c.Set)
	if err := os.MkdirAll(dir, 0o2770); err != nil {
		return err
	}
	os.Chmod(dir, 0o2770) // the umask takes the group's write away; the folder's owner puts it back, anyone else can't and needn't
	b, err := json.MarshalIndent(c, "", " ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+c.Model+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o640); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, c.Model+".json"))
}
