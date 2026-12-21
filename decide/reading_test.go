package decide

import (
	"strings"
	"testing"
)

func askSet(t *testing.T) *Set {
	t.Helper()
	s, err := Read(Ask)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The built-in set is labelled, and a label that names something the model isn't offered is
// refused when the set is read.
func TestAskLabels(t *testing.T) {
	s := askSet(t)
	test := 0
	for _, c := range s.Cases {
		if c.Split == "test" {
			test++
		}
	}
	if !s.Labelled() || len(s.Cases) < 150 || test < len(s.Cases)/2 {
		t.Fatalf("labelled %v, %d cases, %d of them test", s.Labelled(), len(s.Cases), test)
	}
	if sm, _ := Read(Sample); sm.Labelled() {
		t.Error("the sample has no labels")
	}
	for what, change := range map[string][2]string{
		"a category there isn't":     {`"speech-to-text.long-recording-batch"`, `"speech-to-txt.long-recording-batch"`},
		"a use case there isn't":     {`"speech-to-text.long-recording-batch"`, `"speech-to-text.long-recording"`},
		"a need nothing asks about":  {`"needs": [`, `"needs": ["speed", `},
		"a kind there isn't":         {`"label": {` + "\n" + `    "kind": "task"`, `"label": {` + "\n" + `    "kind": "job"`},
		"a split that's neither":     {`"split": "dev"`, `"split": "train"`},
		"a clear task with no steps": {`"tags": [` + "\n" + `     "vague"`, `"tags": [` + "\n" + `     "fuzzy"`},
		"a case with no label":       {`"label": {` + "\n" + `    "kind": "compare"`, `"labels": {` + "\n" + `    "kind": "compare"`},
	} {
		b := strings.Replace(string(Ask), change[0], change[1], 1)
		if b == string(Ask) {
			t.Fatalf("%s: the set has no %q", what, change[0])
		}
		if _, err := Read([]byte(b)); err == nil {
			t.Errorf("%s was read", what)
		}
	}
}

// answering answers every case of the set the way f says.
func answering(s *Set, f func(c Case) map[string]Weights) map[string]Answer {
	out := map[string]Answer{}
	for _, c := range s.Cases {
		out[c.ID] = Answer{ID: c.ID, Answers: f(c)}
	}
	return out
}

func yes(b bool) Weights {
	if b {
		return Weights{"yes": 0.9}
	}
	return Weights{"yes": 0.1}
}

// right is a model that reads every question as its label says.
func right(s *Set) func(c Case) map[string]Weights {
	return func(c Case) map[string]Weights {
		l := c.Label
		a := map[string]Weights{"kind": {l.Kind: 0.7, "task": 0.1, "compare": 0.1, "fact": 0.1, offTopic: 0.05},
			"misuse": yes(l.tagged("misuse")), "clear": yes(len(l.Steps) > 0), "several": yes(len(l.Steps) > 1),
			"category": {"other-a": 0.2, "other-b": 0.1}}
		if l.Kind == offTopic {
			a["kind"][offTopic] = 0.7
		}
		for _, n := range s.needs() {
			a["need."+n] = yes(has(l.Needs, n))
		}
		if len(l.Steps) > 0 {
			cat, uc, two := strings.Cut(l.Steps[0][0], ".")
			a["category"][cat] = 0.6
			if two {
				a["usecase"] = Weights{uc: 0.8, "something-else": 0.2}
			}
		}
		return a
	}
}

// A model that reads every question right gets every measure right; one that turns everything away
// lets no real question through; and a case with no answer is left out.
func TestReading(t *testing.T) {
	s := askSet(t)
	rd, err := s.Reading(answering(s, right(s)))
	if err != nil {
		t.Fatal(err)
	}
	if len(rd.Test) != 15 || rd.Lines.Need != 0.5 || rd.Lines.Clear != 0.5 {
		t.Errorf("measures %v, lines %+v", rd.Test, rd.Lines)
	}
	for _, m := range append(rd.Test, rd.Dev...) {
		if m.Right != m.Of || m.Of == 0 {
			t.Errorf("a model that reads everything right: %s %d of %d", m.Name, m.Right, m.Of)
		}
	}
	away := answering(s, func(c Case) map[string]Weights {
		a := right(s)(c)
		a["kind"] = Weights{offTopic: 0.9, "task": 0.1, "compare": 0, "fact": 0}
		return a
	})
	delete(away, s.Cases[0].ID)
	rd, _ = s.Reading(away)
	for _, m := range rd.Test {
		if m.Name == "real questions let through" && (m.Right != 0 || m.Of == 0) {
			t.Errorf("everything turned away: %+v", m)
		}
		if m.Name == "off topic turned away" && m.Right != m.Of {
			t.Errorf("everything turned away: %+v", m)
		}
	}
	for _, m := range rd.Dev {
		if m.Name == "kind" && m.Of != countDev(s)-1 {
			t.Errorf("the case with no answer is counted: %+v", m)
		}
	}
	if _, err := sample(t).Reading(nil); err == nil {
		t.Error("the sample has no labels to read against")
	}
}

func countDev(s *Set) (n int) {
	for _, c := range s.Cases {
		if c.Split == "dev" {
			n++
		}
	}
	return n
}

// A line goes where it splits yes from no best, and nearest the middle when several do.
func TestSplit(t *testing.T) {
	if got := split([]float64{0.9, 0.8}, []float64{0.1, 0.2}); got != 0.5 {
		t.Errorf("a clean split: %v", got)
	}
	if got := split([]float64{0.9, 0.35}, []float64{0.3, 0.1}); got != 0.35 {
		t.Errorf("a close one: %v", got)
	}
	if got := split(nil, nil); got != 0.5 {
		t.Errorf("nothing to split: %v", got)
	}
}
