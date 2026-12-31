package stats

import (
	"time"

	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/same"
)

// SameQuestion is one question every tool that does a job is asked, its latest round, and how each tool has
// done over the last 30 days. The words in it are this repository's (the question, its inputs, what an answer
// was) and the names are the list's and the servers' own tool names, held to the shape a result's are. A
// number a tool answered is a number.
type SameQuestion struct {
	Q      string          `json:"q"`
	Asks   string          `json:"asks"`
	Kind   same.Kind       `json:"kind"`
	Near   float64         `json:"near,omitempty"` // how far off is still right, as a share
	By     float64         `json:"by,omitempty"`   // or in the answer's own units
	Rounds int             `json:"rounds"`
	Latest same.Round      `json:"latest"`
	Tools  []same.Standing `json:"tools"`
}

func sameQuestions(state string, t time.Time) (out []SameQuestion) {
	rounds := same.In(state).Rounds(t.Add(-same.Window))
	if len(rounds) == 0 {
		return nil
	}
	st := same.Standings(rounds)
	for _, q := range same.Questions {
		x := SameQuestion{Q: q.ID, Asks: q.Asks, Kind: q.Kind, Near: q.Near, By: q.By}
		for _, r := range rounds {
			if r.Q == q.ID {
				x.Rounds++
				x.Latest = r
			}
		}
		if x.Rounds == 0 {
			continue
		}
		x.Latest.Answers = append([]same.Answer(nil), x.Latest.Answers...)
		for i := range x.Latest.Answers {
			x.Latest.Answers[i].Tool = toolName(x.Latest.Answers[i].Tool)
		}
		for _, s := range st {
			if s.Q == q.ID {
				s.Tool = toolName(s.Tool)
				x.Tools = append(x.Tools, s)
			}
		}
		out = append(out, x)
	}
	return out
}

// toolName is a server's own name for a tool when it's shaped like one, and nothing when it isn't.
func toolName(s string) string {
	if journal.ToolName.MatchString(s) {
		return s
	}
	return ""
}
