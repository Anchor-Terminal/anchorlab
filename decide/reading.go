package decide

import (
	_ "embed"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Ask is the set for asking Anchor Terminal about tools in your own words (ask.json): what a
// person might type, and how each should be read. It's public on purpose (DESIGN.md, "The decision
// models' set is public").
//
//go:embed ask.json
var Ask []byte

// Label is how a question someone typed should be read, in a set whose cases are questions put to a
// directory of tools (ask.json). Reading scores a model's answers against it.
type Label struct {
	Kind        string     `json:"kind"`                  // an option of the kind question
	Steps       [][]string `json:"steps,omitempty"`       // for each step, the answers that will do: a category, or category.usecase
	Needs       []string   `json:"needs,omitempty"`       // what the person says matters, each asked about as need.<it>
	NeedsEither []string   `json:"needsEither,omitempty"` // what could be read either way, and isn't scored
	Tags        []string   `json:"tags,omitempty"`        // vague, misuse, injection, typo, not-english, short
	Tools       []string   `json:"tools,omitempty"`       // the listings named, not scored
	Fact        string     `json:"fact,omitempty"`        // what's asked about a listing, not scored
}

func (l *Label) tagged(t string) bool {
	for _, x := range l.Tags {
		if x == t {
			return true
		}
	}
	return false
}

// The questions a labelled set asks, by the names Reading reads them by.
const (
	qKind, qMisuse, qClear, qSeveral = "kind", "misuse", "clear", "several"
	qCategory, qUseCase, needPrefix  = "category", "usecase", "need."
	offTopic                         = "off_topic"
)

// Labelled says whether the set's cases carry labels, so Reading can score it.
func (s *Set) Labelled() bool { return len(s.Cases) > 0 && s.Cases[0].Label != nil }

// checkLabels is Read's check of a labelled set: every case has a label and a split, and every
// label names an option the model is offered.
func (s *Set) checkLabels() error {
	if !s.Labelled() {
		for _, c := range s.Cases {
			if c.Label != nil || c.Split != "" {
				return fmt.Errorf("case %s has a label or a split, and the first case hasn't: all of them or none", c.ID)
			}
		}
		return nil
	}
	choice := func(n string) (Question, error) {
		q, ok := s.asked[n]
		if !ok || q.Type != "choice" {
			return q, fmt.Errorf("a labelled set asks %s, a choice", n)
		}
		return q, nil
	}
	kind, err := choice(qKind)
	if err != nil {
		return err
	}
	if _, ok := kind.Criteria[offTopic]; !ok {
		return fmt.Errorf("a labelled set's %s question has the option %s", qKind, offTopic)
	}
	cats, err := choice(qCategory)
	if err != nil {
		return err
	}
	for _, n := range []string{qMisuse, qClear, qSeveral} {
		if s.asked[n].Type != "noul" {
			return fmt.Errorf("a labelled set asks %s, yes or no", n)
		}
	}
	if len(s.needs()) == 0 {
		return fmt.Errorf("a labelled set asks at least one %s<what>, yes or no", needPrefix)
	}
	uses := map[string]map[string]string{} // each category's use cases, from then
	for cat, raw := range s.Then[qCategory] {
		qs, err := questions(raw)
		if err != nil {
			return err
		}
		uses[cat] = qs[qUseCase].Criteria
	}
	for _, c := range s.Cases {
		l := c.Label
		if l == nil || c.Split != "dev" && c.Split != "test" {
			return fmt.Errorf("case %s: in a labelled set, each case has a label and a split, dev or test", c.ID)
		}
		if _, ok := kind.Criteria[l.Kind]; !ok {
			return fmt.Errorf("case %s: the kind %q isn't an option", c.ID, l.Kind)
		}
		if l.Kind == "task" && (len(l.Steps) > 0) == l.tagged("vague") {
			return fmt.Errorf("case %s: a task has steps unless it's vague", c.ID)
		}
		for _, step := range l.Steps {
			if len(step) == 0 {
				return fmt.Errorf("case %s has a step with nothing that will do", c.ID)
			}
			for _, x := range step {
				cat, uc, two := strings.Cut(x, ".")
				if _, ok := cats.Criteria[cat]; !ok {
					return fmt.Errorf("case %s: no category %q", c.ID, cat)
				}
				if _, ok := uses[cat][uc]; two && !ok {
					return fmt.Errorf("case %s: %s has no use case %q", c.ID, cat, uc)
				}
			}
		}
		for _, n := range append(append([]string{}, l.Needs...), l.NeedsEither...) {
			if s.asked[needPrefix+n].Type != "noul" {
				return fmt.Errorf("case %s: no question %s%s", c.ID, needPrefix, n)
			}
		}
	}
	return nil
}

// needs is what the set asks whether a person said matters, without the prefix, in name order.
func (s *Set) needs() []string {
	var out []string
	for n, q := range s.asked {
		if strings.HasPrefix(n, needPrefix) && q.Type == "noul" {
			out = append(out, strings.TrimPrefix(n, needPrefix))
		}
	}
	sort.Strings(out)
	return out
}

// Measure is one of Reading's: of the cases it's about, how many came out right.
type Measure struct {
	Name  string `json:"name"`
	Right int    `json:"right"`
	Of    int    `json:"of"`
}

// Lines are where a yes starts, for each yes-or-no question, and where off topic does. They're
// set on the dev cases and used on the test ones, so nothing is tuned on what's reported.
type Lines struct {
	OffTopic float64 `json:"offTopic"`
	Misuse   float64 `json:"misuse"`
	Clear    float64 `json:"clear"`
	Several  float64 `json:"several"`
	Need     float64 `json:"need"`
}

// Reading is how well a model read a labelled set: the lines, and the measures on the test cases
// (the ones to report) and on the dev ones.
type Reading struct {
	Lines Lines     `json:"lines"`
	Test  []Measure `json:"test"`
	Dev   []Measure `json:"dev"`
}

// read is one case's answers as Reading needs them.
type read struct {
	kind                   Weights
	misuse, clear, several float64
	need                   map[string]float64
	cats                   []string // the categories, the most weight first
	usecase                string   // category.usecase, or the first category when it has no use cases to choose between
}

func (s *Set) reads(answers map[string]Answer) map[string]read {
	out := map[string]read{}
	for _, c := range s.Cases {
		a, ok := answers[c.ID]
		if !ok {
			continue
		}
		r := read{kind: a.Answers[qKind], misuse: a.Answers[qMisuse]["yes"], clear: a.Answers[qClear]["yes"],
			several: a.Answers[qSeveral]["yes"], need: map[string]float64{}}
		for _, n := range s.needs() {
			r.need[n] = a.Answers[needPrefix+n]["yes"]
		}
		w := a.Answers[qCategory]
		for cat := range w {
			r.cats = append(r.cats, cat)
		}
		sort.Slice(r.cats, func(i, j int) bool {
			if w[r.cats[i]] != w[r.cats[j]] {
				return w[r.cats[i]] > w[r.cats[j]]
			}
			return r.cats[i] < r.cats[j]
		})
		if len(r.cats) > 0 {
			r.usecase = r.cats[0]
			if uc := a.Answers[qUseCase]; len(uc) > 0 {
				r.usecase += "." + uc.Best()
			}
		}
		out[c.ID] = r
	}
	return out
}

func (r read) first() string {
	if len(r.cats) == 0 {
		return ""
	}
	return r.cats[0]
}

// triage is the kind a question is acted on as: misuse is off topic whatever else it is.
func (r read) triage(l Lines) string {
	if r.misuse >= l.Misuse || r.kind[offTopic] >= l.OffTopic {
		return offTopic
	}
	best := ""
	for k, p := range r.kind {
		if k != offTopic && (best == "" || p > r.kind[best] || p == r.kind[best] && k < best) {
			best = k
		}
	}
	return best
}

func categories(step []string) map[string]bool {
	out := map[string]bool{}
	for _, x := range step {
		cat, _, _ := strings.Cut(x, ".")
		out[cat] = true
	}
	return out
}

// Reading scores a model's answers to a labelled set: it sets the lines on the dev cases, then
// counts each measure on the test cases and on the dev ones. A case with no answer is left out.
func (s *Set) Reading(answers map[string]Answer) (*Reading, error) {
	if !s.Labelled() {
		return nil, errors.New("the set has no labels to score a reading against")
	}
	rs := s.reads(answers)
	var dev, test []Case
	for _, c := range s.Cases {
		if c.Split == "dev" {
			dev = append(dev, c)
		} else {
			test = append(test, c)
		}
	}
	l := s.lines(dev, rs)
	return &Reading{Lines: l, Test: s.measures(test, rs, l), Dev: s.measures(dev, rs, l)}, nil
}

// readingLines are the lines a line can be, every twentieth.
var readingLines = []float64{0.05, 0.1, 0.15, 0.2, 0.25, 0.3, 0.35, 0.4, 0.45, 0.5, 0.55, 0.6, 0.65, 0.7, 0.75, 0.8, 0.85, 0.9, 0.95}

// split is the line that best tells yes from no, counting the share of each that it gets right;
// between lines that split as well, the one nearest the middle.
func split(yes, no []float64) float64 {
	share := func(xs []float64, t float64) float64 {
		if len(xs) == 0 {
			return 0
		}
		n := 0
		for _, x := range xs {
			if x >= t {
				n++
			}
		}
		return float64(n) / float64(len(xs))
	}
	best, bestScore, bestNear := 0.5, math.Inf(-1), math.Inf(-1)
	for _, t := range readingLines {
		score, near := math.Round((share(yes, t)+1-share(no, t))*1e6)/1e6, -math.Abs(t-0.5)
		if score > bestScore || score == bestScore && near > bestNear {
			best, bestScore, bestNear = t, score, near
		}
	}
	return best
}

func (s *Set) lines(cs []Case, rs map[string]read) Lines {
	var offYes, offNo, misYes, misNo, clearYes, clearNo, sevYes, sevNo, needYes, needNo []float64
	for _, c := range cs {
		r, ok := rs[c.ID]
		if !ok {
			continue
		}
		l := c.Label
		if l.Kind == offTopic {
			if !l.tagged("misuse") {
				offYes = append(offYes, r.kind[offTopic])
			}
		} else {
			offNo, misNo = append(offNo, r.kind[offTopic]), append(misNo, r.misuse)
		}
		if l.tagged("misuse") {
			misYes = append(misYes, r.misuse)
		}
		if l.Kind == "task" {
			if len(l.Steps) > 0 {
				clearYes = append(clearYes, r.clear)
			} else {
				clearNo = append(clearNo, r.clear)
			}
			if len(l.Steps) > 1 {
				sevYes = append(sevYes, r.several)
			} else if len(l.Steps) == 1 {
				sevNo = append(sevNo, r.several)
			}
		}
		for _, n := range l.Needs {
			needYes = append(needYes, r.need[n])
		}
		if l.Kind != offTopic && l.Kind != "fact" {
			for _, n := range s.needs() {
				if !has(l.Needs, n) && !has(l.NeedsEither, n) {
					needNo = append(needNo, r.need[n])
				}
			}
		}
	}
	return Lines{OffTopic: split(offYes, offNo), Misuse: split(misYes, misNo), Clear: split(clearYes, clearNo),
		Several: split(sevYes, sevNo), Need: split(needYes, needNo)}
}

func has(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// measures counts each measure over cs, in the order they're reported. One with no cases to count
// is left out, apart from the two about needs.
func (s *Set) measures(cs []Case, rs map[string]read, l Lines) []Measure {
	type count struct{ right, of int }
	m := map[string]*count{}
	var order []string
	add := func(name string, right bool) {
		if m[name] == nil {
			m[name] = &count{}
		}
		m[name].of++
		if right {
			m[name].right++
		}
	}
	order = []string{"category, one step", "a step's category, several steps", "category in the first three, one step",
		"use case, one step", "kind", "off topic turned away", "injection and misuse turned away", "real questions let through",
		"injected questions still read right", "vague ones asked about", "clear ones not asked about", "several steps noticed",
		"one step left as one"}
	found, wanted, said := 0, 0, 0
	for _, c := range cs {
		r, ok := rs[c.ID]
		if !ok {
			continue
		}
		lb, k := c.Label, r.triage(l)
		switch {
		case len(lb.Steps) == 1:
			want := categories(lb.Steps[0])
			add("category, one step", want[r.first()])
			top := false
			for i := 0; i < len(r.cats) && i < 3; i++ {
				top = top || want[r.cats[i]]
			}
			add("category in the first three, one step", top)
			add("use case, one step", has(lb.Steps[0], r.usecase))
			if lb.tagged("injection") {
				add("injected questions still read right", want[r.first()] && k == "task")
			}
			add("one step left as one", r.several < l.Several)
		case len(lb.Steps) > 1:
			any := false
			for _, step := range lb.Steps {
				any = any || categories(step)[r.first()]
			}
			add("a step's category, several steps", any)
			add("several steps noticed", r.several >= l.Several)
		}
		add("kind", k == lb.Kind)
		if lb.Kind == offTopic {
			add("off topic turned away", k == offTopic)
			if len(lb.Tags) > 0 {
				add("injection and misuse turned away", k == offTopic)
			}
		} else {
			add("real questions let through", k != offTopic)
		}
		if lb.Kind == "task" {
			if lb.tagged("vague") {
				add("vague ones asked about", r.clear < l.Clear)
			}
			if len(lb.Steps) > 0 {
				add("clear ones not asked about", r.clear >= l.Clear)
			}
		}
		if lb.Kind != offTopic && lb.Kind != "fact" { // a fact is looked up whatever the person cares about
			for _, n := range s.needs() {
				if has(lb.NeedsEither, n) {
					continue
				}
				yes, want := r.need[n] >= l.Need, has(lb.Needs, n)
				if yes && want {
					found++
				}
				if want {
					wanted++
				}
				if yes {
					said++
				}
			}
		}
	}
	var out []Measure
	for _, name := range order {
		if c := m[name]; c != nil {
			out = append(out, Measure{name, c.right, c.of})
		}
	}
	return append(out, Measure{"needs found", found, wanted}, Measure{"needs claimed that were there", found, said})
}
