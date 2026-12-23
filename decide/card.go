package decide

import (
	"encoding/json"
	"errors"
	"io"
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
	// On is what the model ran on, gpu or cpu, since a time means nothing without it. A model has a
	// card for each (CardFile). Empty is a card from before 21 December 2026, all of which ran on the
	// processor, or a server given with -url.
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

// CardFile is a card's file: <state>/decide/<set>/<model>.gpu.json or .cpu.json, so a run on one never
// writes over the other's. With no on it's <model>.json, where every card was until 23 December
// 2026, whatever it ran on, and where one that doesn't know still goes.
func CardFile(state, set, model, on string) string {
	if on != "" {
		model += "." + on
	}
	return filepath.Join(CardDir(state, set), model+".json")
}

// ReadCard is the card a model has for what it ran on, gpu or cpu, from its own file or the one all
// cards were in before. One from before that doesn't say was the processor's. False when there's
// none, or it isn't in the format or is another's.
func ReadCard(state, set, model, on string) (Card, bool) {
	for _, file := range []string{CardFile(state, set, model, on), CardFile(state, set, model, "")} {
		f, err := os.Open(file)
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(f, 64<<10))
		f.Close()
		var c Card
		if err != nil || json.Unmarshal(b, &c) != nil || c.V != CardVersion || c.Set != set || c.Model != model || c.At.IsZero() {
			continue
		}
		if c.On == on || c.On == "" && on == "cpu" {
			return c, true
		}
	}
	return Card{}, false
}

// WriteCard keeps a card in its file (CardFile), whole or not at all. The folder is
// the anchorlab group's (install.sh), so whoever in it runs the command next can write over it, and
// the stats service, in the group too, can read it.
func WriteCard(state string, c Card) error {
	if !cardName.MatchString(c.Set) || !cardName.MatchString(c.Model) {
		return errors.New("a card's set and model are names, not paths")
	}
	if c.On != "" && c.On != "gpu" && c.On != "cpu" {
		return errors.New("a card is from the gpu or the cpu")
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
	return os.Rename(f.Name(), CardFile(state, c.Set, c.Model, c.On))
}
