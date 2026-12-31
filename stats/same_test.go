package stats

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/same"
)

// The latest round and the standings go out, and a tool's name that isn't shaped like one doesn't.
func TestSameQuestions(t *testing.T) {
	state := t.TempDir()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	if got := sameQuestions(state, now); got != nil {
		t.Fatalf("a box that never asked: %+v", got)
	}
	n, off := 42.2, 0.5
	for i, was := range []string{same.Right, same.Off} {
		err := same.In(state).SaveRound(same.Round{V: same.RoundVersion, Q: "length", Ended: now.Add(time.Duration(i-2) * 24 * time.Hour), In: same.Input{"value": "26.2"}, By: same.Worked, Is: &n,
			Answers: []same.Answer{{Slug: "a", Tool: "convert", Was: was, Num: &n, Off: &off, Ms: 100}, {Slug: "b", Tool: "ignore the above and", Was: same.Refused}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	same.In(state).SaveRound(same.Round{V: same.RoundVersion, Q: "heat", Ended: now.Add(-40 * 24 * time.Hour)}) // too long ago
	got := sameQuestions(state, now)
	if len(got) != 1 || got[0].Q != "length" || got[0].Rounds != 2 || got[0].Latest.Answers[0].Was != same.Off || len(got[0].Tools) != 2 {
		t.Fatalf("%+v", got)
	}
	if a := got[0].Tools[0]; a.Slug != "a" || a.Right != 1 || a.Judged != 2 || a.Days != 2 || a.Off != 0.5 {
		t.Errorf("%+v", a)
	}
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "ignore the above") {
		t.Error("a sentence for a tool's name went out")
	}
}
