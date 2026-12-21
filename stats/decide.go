package stats

import (
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"

	"github.com/Anchor-Terminal/anchorlab/decide"
	"github.com/Anchor-Terminal/anchorlab/models"
)

// decideSet is the one set whose readings go out: Anchor Terminal's own, built in (decide.Ask). A
// set of someone's own has a name they chose, which isn't a word from a fixed list.
const decideSet = "ask"

// decideCards are the decision models' readings of Anchor Terminal's questions, as anchor-lab
// decide left them (decide.WriteCard), in models.txt's order. Each is checked the way a result
// line is: a model that isn't a decision model in models.txt, or a card that isn't the format,
// stays here, and a measure whose name isn't one of Reading's is dropped.
func decideCards(state string) []decide.Card {
	names := map[string]bool{}
	for _, m := range decide.MeasureNames {
		names[m] = true
	}
	var out []decide.Card
	for _, model := range models.Decide() {
		f, err := os.Open(filepath.Join(decide.CardDir(state, decideSet), model+".json"))
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(f, 64<<10))
		f.Close()
		var c decide.Card
		if err != nil || json.Unmarshal(b, &c) != nil || c.V != decide.CardVersion || c.Set != decideSet || c.Model != model || c.At.IsZero() {
			continue
		}
		line := func(x float64) float64 {
			if math.IsNaN(x) || x < 0 || x > 1 {
				return 0
			}
			return x
		}
		ms := func(x int64) int64 { return max(0, min(x, 24*3600*1000)) }
		kept := decide.Card{V: c.V, Set: c.Set, Model: model, At: c.At.UTC(), Cases: max(0, min(c.Cases, 1e5)), MsP50: ms(c.MsP50), MsP95: ms(c.MsP95),
			Lines: decide.Lines{OffTopic: line(c.Lines.OffTopic), Misuse: line(c.Lines.Misuse), Clear: line(c.Lines.Clear), Several: line(c.Lines.Several), Need: line(c.Lines.Need)},
			Test:  []decide.Measure{}}
		if c.On == "gpu" || c.On == "cpu" {
			kept.On = c.On
		}
		for _, m := range c.Test {
			if names[m.Name] && m.Of >= 0 && m.Of <= 1e5 && m.Right >= 0 && m.Right <= m.Of {
				kept.Test = append(kept.Test, m)
			}
		}
		out = append(out, kept)
	}
	return out
}
