// Package same asks every tool that does a job the same question at the same moment, and says which
// of them were right.
//
// A test of a server (package agent) finds out whether its tools can be called. It can't say whether
// what they answer is true: a converter that turns 100 euros into the wrong dollars answers every call.
// So a question here has an answer the harness can check with no model's opinion:
//
//   - worked out, by a few lines of Go: miles in kilometres, the time in Tokyo
//   - looked up, by the harness itself, in the place the tools read it from: a domain's mail servers
//   - agreed, by a clear majority of tools from separate companies: today's euro in dollars
//
// The model is asked once for each tool: how it's called for this question, and where in what it
// answers the answer is. That's a Recipe, tried on two different inputs before it's kept, and from
// then on a round is calls and arithmetic. The inputs are drawn afresh every round, so nobody can
// pass by reading the questions here (DESIGN.md, "The same question to every tool").
package same

import (
	"context"
	"math"
	"math/rand/v2"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Anchor-Terminal/anchorlab/gateway"
)

// Kind is what sort of answer a question has, and so how two are compared.
type Kind string

const (
	Number Kind = "number" // within Near of it, or By either side
	Day    Kind = "day"    // the same date
	Clock  Kind = "clock"  // a time of day, within a few minutes
	Holds  Kind = "holds"  // the answer has the words it should have in it, wherever they are
)

// Input is one round's draw: the words that go in a call's arguments, by name.
type Input map[string]string

// Value is an answer, read: Num for a number, minutes past midnight for a clock and days since 1970
// for a day.
type Value struct {
	Num float64
	// Words are what a Holds answer has to have in it: all of them, each one any of its choices.
	Words [][]string
}

// Question is one thing to ask.
type Question struct {
	ID   string // a word from this list, which is what leaves the box
	Kind Kind
	// Asks is the question as the model reads it, with the round's input in {{braces}}, and Is what
	// the answer is called when the model is asked where it is.
	Asks, Is string
	Hint     string // more words a place in an answer may have in its name, for finding it in a long one
	// Uses are the inputs a call has to send, each one or more names with a | between, any of which will do.
	Uses []string
	// Tools matches the name and the start of the description of a tool that may do this, and Param
	// the name of an argument it needs to have. They only choose what the model is shown.
	Tools, Param *regexp.Regexp

	Draw func(r *rand.Rand, now time.Time) Input
	// Truth works the answer out, and Look looks it up. A question with neither goes by what the tools agree on.
	Truth func(in Input, now time.Time) Value
	Look  func(ctx context.Context, in Input) (Value, error)

	Near float64 // how far off a number may be, as a share of the right one
	By   float64 // or in its own units; minutes for a clock
}

// How a round knew the right answer.
const (
	Worked = "worked"
	Looked = "looked"
	Agreed = "agreed"
	Open   = "open" // it didn't: too few answers, or they don't agree
)

// What a tool's answer was, a word from a fixed list.
const (
	Right   = "right"
	Off     = "off"     // an answer, and not the right one
	Unread  = "unread"  // it answered, and what was asked for isn't where it was
	Refused = "refused" // it wants a key, or to be paid
	Failed  = "failed"  // the call didn't work
	Said    = "said"    // an answer, in a round where nobody knows the right one
)

// Answer is one tool's answer in one round.
type Answer struct {
	Slug    string   `json:"slug"`
	Company string   `json:"company,omitempty"`
	Tool    string   `json:"tool"`
	Was     string   `json:"was"`
	Num     *float64 `json:"num,omitempty"` // what it said, for a number, a clock or a day
	Off     *float64 `json:"off,omitempty"` // how far from the right one: a share for a number, minutes, days
	Ms      int      `json:"ms"`

	value *Value
}

// RoundVersion names the format of a line in same.ndjson.
const RoundVersion = "anchor-lab-same/1"

// Round is one question asked once of every tool there's a recipe for. Its numbers and words are the
// harness's own, or read by it into a number, so it can leave the box as a result does.
type Round struct {
	V       string    `json:"v"`
	Q       string    `json:"q"`
	Ended   time.Time `json:"ended"`
	In      Input     `json:"in"`
	By      string    `json:"by"`
	Is      *float64  `json:"is,omitempty"` // the right answer, for a number, a clock or a day
	Answers []Answer  `json:"answers"`
}

const (
	quorum   = 3       // answers alike, from this many companies, before the tools can be said to agree
	farthest = 1000000 // the most an Off says, so one wild number stays a number
)

// Judge fills in what each answer was. truth is nil when the right answer isn't known, and then it's
// what the tools agree on, when they do.
func Judge(q Question, truth *Value, by string, answers []Answer) (string, *Value) {
	if truth == nil {
		if truth = agreed(q, answers); truth == nil {
			for i := range answers {
				if answers[i].value != nil {
					answers[i].Was = Said
				}
			}
			return Open, nil
		}
		by = Agreed
	}
	for i := range answers {
		a := &answers[i]
		if a.value == nil {
			continue
		}
		if q.Kind == Holds {
			continue // judged as it was read (Has)
		}
		d := q.apart(a.value.Num, truth.Num)
		off := math.Round(math.Max(-farthest, math.Min(farthest, d))*1e6) / 1e6
		a.Off = &off
		a.Was = Off
		if q.alike(a.value.Num, truth.Num) {
			a.Was = Right
		}
	}
	return by, truth
}

// apart is how far a is from b, as Answer.Off says it.
func (q Question) apart(a, b float64) float64 {
	switch {
	case q.Kind == Clock:
		return around(a - b)
	case q.Kind == Day || b == 0 || q.Near == 0:
		return a - b
	}
	return a/b - 1
}

func (q Question) alike(a, b float64) bool {
	switch q.Kind {
	case Day:
		return a == b
	case Clock:
		return math.Abs(around(a-b)) <= q.By
	}
	return math.Abs(a-b) <= math.Max(q.Near*math.Abs(b), q.By)
}

// around is the shorter way round the clock, in minutes: five to midnight is ten minutes from five past.
func around(d float64) float64 {
	const day = 24 * 60
	d = math.Mod(d, day)
	if d > day/2 {
		d -= day
	}
	if d < -day/2 {
		d += day
	}
	return d
}

// agreed is what the tools agree on: the answer most others are alike with, when those come from quorum
// companies at least and are over half of all that answered. Companies and not tools, since one
// company's two servers are one opinion.
func agreed(q Question, answers []Answer) *Value {
	var said []Answer
	for _, a := range answers {
		if a.value != nil {
			said = append(said, a)
		}
	}
	firm := func(a Answer) string {
		if a.Company != "" {
			return a.Company
		}
		return a.Slug
	}
	all := map[string]bool{}
	for _, a := range said {
		all[firm(a)] = true
	}
	sort.SliceStable(said, func(i, j int) bool { return said[i].value.Num < said[j].value.Num })
	var best []float64
	most := 0
	for _, c := range said {
		with := map[string]bool{}
		var nums []float64
		for _, a := range said {
			if q.alike(a.value.Num, c.value.Num) {
				with[firm(a)] = true
				nums = append(nums, a.value.Num)
			}
		}
		if len(with) > most {
			most, best = len(with), nums
		}
	}
	if most < quorum || 2*most <= len(all) {
		return nil
	}
	// the middle of the ones that agree, which is one of them: an average is a number nobody said
	return &Value{Num: best[len(best)/2]}
}

// Has says whether text holds everything it should, however it's spaced and whatever its capitals.
func Has(text string, words [][]string) bool {
	text = squash(text)
	for _, choices := range words {
		in := false
		for _, w := range choices {
			in = in || strings.Contains(text, squash(w))
		}
		if !in {
			return false
		}
	}
	return len(words) > 0
}

var (
	escapes = regexp.MustCompile(`\\[nrt]`)       // a line's end inside a JSON string
	marks   = regexp.MustCompile("[\\s*_`\\\\]+") // spaces, and what Markdown puts between words
)

func squash(s string) string {
	return strings.TrimSpace(marks.ReplaceAllString(strings.ToLower(escapes.ReplaceAllString(s, " ")), " "))
}

// Fits is the tools of a server that may do this question, by their names, what they say and their
// arguments, at most n of them: the best described first. The model has the last word.
func (q Question) Fits(tools []gateway.Tool, n int) []gateway.Tool {
	type one struct {
		t     gateway.Tool
		score int
	}
	var fit []one
	for _, t := range tools {
		if ok, _ := gateway.Callable(t); !ok || gateway.DryRun(t) {
			continue
		}
		name, about := spaced.Replace(t.Name), gateway.Short(t.Description, 400)
		if !q.Tools.MatchString(name+". "+about) || !q.takes(t) {
			continue
		}
		s := one{t, 0}
		if q.Tools.MatchString(name) {
			s.score += 2
		}
		if q.Tools.MatchString(gateway.Short(about, 120)) {
			s.score++
		}
		fit = append(fit, s)
	}
	sort.SliceStable(fit, func(i, j int) bool { return fit[i].score > fit[j].score })
	out := make([]gateway.Tool, 0, n)
	for i := 0; i < len(fit) && i < n; i++ {
		out = append(out, fit[i].t)
	}
	return out
}

var spaced = strings.NewReplacer("_", " ", "-", " ", ".", " ", "/", " ")

func (q Question) takes(t gateway.Tool) bool {
	for name := range properties(t.InputSchema) {
		if q.Param.MatchString(name) {
			return true
		}
	}
	return false
}
