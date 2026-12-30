// Package decide puts a decision model through a set of questions with known answers: a model that
// picks from options it's given, or says yes or no, and writes nothing. llama.cpp's server answers
// for one at POST /v1/systemone, with the weight the model put on every option.
//
// A set is a file in the format SetVersion. Two are built in: a small sample that shows the format
// (sample.json), and the set for asking Anchor Terminal about tools in your own words (ask.json),
// whose cases carry labels that Reading scores. Any other set is a file read when it runs.
package decide

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Anchor-Terminal/anchorlab/plain"
)

const (
	SetVersion    = "anchor-lab-decide-set/1"
	ResultVersion = "anchor-lab-decide/1"
)

//go:embed sample.json
var Sample []byte

// Set is the questions and what they're asked about.
type Set struct {
	V    string `json:"v"`
	Name string `json:"name"`
	// About says what the set is for, in a sentence or two.
	About string `json:"about,omitempty"`
	// Questions are asked of every case in one request. They go to the server as they're written
	// here, in this order: a model can answer differently when its options come in another one.
	Questions json.RawMessage `json:"questions"`
	// Then is what to ask next, by a question and the option that came first in it: which kind of
	// fault, once the answer was "fault".
	Then  map[string]map[string]json.RawMessage `json:"then,omitempty"`
	Cases []Case                                `json:"cases"`

	asked map[string]Question            // Questions, read
	then  map[string]map[string]struct{} // the names of every question in Then, by what leads to it
}

// Question is one question as llama.cpp's server takes it.
type Question struct {
	Type         string            `json:"type"` // choice, or noul for yes or no
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria,omitempty"` // a choice's options, and what each means
}

// Case is one thing to decide about. Want has the right answers to some of the questions, any of
// which will do; a question it leaves out isn't scored.
type Case struct {
	ID    string              `json:"id"`
	State string              `json:"state"`
	Want  map[string][]string `json:"want,omitempty"`
	// Split is dev or test, in a labelled set: the lines a reading needs are set on the dev cases,
	// and only the test cases are reported.
	Split string `json:"split,omitempty"`
	// Label is how the case should be read, in a set of questions put to a directory of tools.
	Label *Label `json:"label,omitempty"`
}

// Read reads a set and checks it, so a mistake in it is found before a model is loaded.
func Read(b []byte) (*Set, error) {
	s := &Set{then: map[string]map[string]struct{}{}}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("the set isn't JSON this reads: %w", err)
	}
	if s.V != SetVersion {
		return nil, fmt.Errorf("the set's v is %q, and this reads %s", s.V, SetVersion)
	}
	if s.Name == "" || strings.Trim(s.Name, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
		return nil, errors.New("the set's name is lower-case letters, digits and hyphens: it names a folder")
	}
	var err error
	if s.asked, err = questions(s.Questions); err != nil {
		return nil, err
	}
	for q, by := range s.Then {
		if s.asked[q].Type != "choice" {
			return nil, fmt.Errorf("then: %q isn't a choice among the questions", q)
		}
		for option, raw := range by {
			if _, ok := s.asked[q].Criteria[option]; !ok {
				return nil, fmt.Errorf("then: %s has no option %q", q, option)
			}
			next, err := questions(raw)
			if err != nil {
				return nil, fmt.Errorf("then, %s %s: %w", q, option, err)
			}
			for n := range next {
				if _, ok := s.asked[n]; ok {
					return nil, fmt.Errorf("then, %s %s: %q is asked already", q, option, n)
				}
			}
		}
	}
	seen := map[string]bool{}
	for _, c := range s.Cases {
		if c.ID == "" || c.State == "" || seen[c.ID] {
			return nil, fmt.Errorf("case %q: each has a state and an id of its own", c.ID)
		}
		seen[c.ID] = true
		for q, want := range c.Want {
			qn, ok := s.asked[q]
			if !ok {
				return nil, fmt.Errorf("case %s wants %q, which isn't a question", c.ID, q)
			}
			for _, w := range want {
				if _, ok := qn.Criteria[w]; !ok && (qn.Type == "choice" || w != "yes" && w != "no") {
					return nil, fmt.Errorf("case %s: %q isn't an answer to %s", c.ID, w, q)
				}
			}
		}
	}
	if len(s.Cases) == 0 {
		return nil, errors.New("the set has no cases")
	}
	if err := s.checkLabels(); err != nil {
		return nil, err
	}
	return s, nil
}

func questions(raw json.RawMessage) (map[string]Question, error) {
	var qs map[string]Question
	if err := json.Unmarshal(raw, &qs); err != nil || len(qs) == 0 {
		return nil, errors.New("no questions, or not an object of them")
	}
	for name, q := range qs {
		switch {
		case q.Instructions == "":
			return nil, fmt.Errorf("question %s asks nothing", name)
		case q.Type == "choice" && (len(q.Criteria) < 2 || len(q.Criteria) > 255):
			return nil, fmt.Errorf("question %s: a choice has 2 to 255 options, not %d", name, len(q.Criteria))
		case q.Type != "choice" && q.Type != "noul":
			return nil, fmt.Errorf("question %s: the type is choice or noul, not %q", name, q.Type)
		}
	}
	return qs, nil
}

// Weights is a model's answer to one question: the weight on each option, or on "yes".
type Weights map[string]float64

// Best is the option with the most weight, the first by name of two that tie; yes or no for a
// question of that kind.
func (w Weights) Best() string {
	if yes, ok := w["yes"]; ok && len(w) == 1 {
		if yes >= 0.5 {
			return "yes"
		}
		return "no"
	}
	best := ""
	for o, p := range w {
		if best == "" || p > w[best] || p == w[best] && o < best {
			best = o
		}
	}
	return best
}

// Answer is one case's answers, a line of the results.
type Answer struct {
	ID      string             `json:"id"`
	Ms      int64              `json:"ms"`
	Answers map[string]Weights `json:"answers"`
}

// Asker puts questions to a model about a state.
type Asker func(ctx context.Context, state string, questions json.RawMessage) (map[string]Weights, error)

// Run asks about each case that isn't done, and hands over each answer as it comes, so a run that
// stops part way has kept what it had.
func (s *Set) Run(ctx context.Context, ask Asker, done map[string]Answer, keep func(Answer) error) error {
	for _, c := range s.Cases {
		if _, ok := done[c.ID]; ok {
			continue
		}
		start := time.Now()
		got, err := ask(ctx, c.State, s.Questions)
		if err != nil {
			return fmt.Errorf("case %s: %w", c.ID, err)
		}
		for q := range s.asked {
			if len(got[q]) == 0 {
				return fmt.Errorf("case %s: the model's server left out %s", c.ID, q)
			}
		}
		for q, by := range s.Then {
			raw, ok := by[got[q].Best()]
			if !ok {
				continue
			}
			next, err := ask(ctx, c.State, raw)
			if err != nil {
				return fmt.Errorf("case %s, after %s: %w", c.ID, q, err)
			}
			for n, w := range next {
				got[n] = w
			}
		}
		a := Answer{ID: c.ID, Ms: time.Since(start).Milliseconds(), Answers: got}
		if err := keep(a); err != nil {
			return err
		}
		done[c.ID] = a
	}
	return nil
}

// Score is how many cases that want an answer to a question got one that will do.
type Score struct {
	Question  string
	Right, Of int
}

// Score counts the answers the set has right ones for, by question, in the questions' names' order.
func (s *Set) Score(answers map[string]Answer) []Score {
	by := map[string]*Score{}
	for _, c := range s.Cases {
		a, ok := answers[c.ID]
		if !ok {
			continue
		}
		for q, want := range c.Want {
			if by[q] == nil {
				by[q] = &Score{Question: q}
			}
			by[q].Of++
			for _, w := range want {
				if a.Answers[q].Best() == w {
					by[q].Right++
					break
				}
			}
		}
	}
	out := make([]Score, 0, len(by))
	for _, sc := range by {
		out = append(out, *sc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Question < out[j].Question })
	return out
}

// Server is a llama.cpp server on this machine: one with a decision model in it, or, with Model
// set, the lab's router, which loads the model a request names.
type Server struct {
	Base   string
	Model  string
	Client *http.Client
}

// ErrOld is a server that doesn't know the question.
var ErrOld = errors.New("the model's server has no /v1/systemone: its llama.cpp is from before decision models (./deploy.sh -llama brings it up to date)")

// ErrServer is a server that didn't answer, stopped part way, or answered with an error or with
// something else.
var ErrServer = errors.New("the model's server failed")

// serverErr is one of those: it reads as what happened, and is ErrServer.
type serverErr struct{ error }

func (e serverErr) Unwrap() []error { return []error{ErrServer, e.error} }

// Ask is an Asker.
func (sv Server) Ask(ctx context.Context, state string, questions json.RawMessage) (map[string]Weights, error) {
	ask := map[string]any{"state": plain.Text(state), "questions": questions} // as the site's questions are sent (package ask)
	if sv.Model != "" {
		ask["model"] = sv.Model
	}
	body, err := json.Marshal(ask)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(sv.Base, "/")+"/v1/systemone", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := sv.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, serverErr{fmt.Errorf("the model's server didn't answer: %w", err)}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, serverErr{fmt.Errorf("the model's server stopped part way: %w", err)}
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrOld
	}
	if resp.StatusCode != http.StatusOK {
		return nil, serverErr{fmt.Errorf("the model's server said HTTP %d: %.300s", resp.StatusCode, b)}
	}
	var got struct {
		Answers map[string]struct {
			Noul          *float64 `json:"noul"`
			Probabilities Weights  `json:"probabilities"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		return nil, serverErr{fmt.Errorf("the model's server answered with something else: %w", err)}
	}
	round := func(p float64) float64 { return math.Round(p*1e4) / 1e4 }
	out := map[string]Weights{}
	for q, a := range got.Answers {
		w := Weights{}
		if a.Noul != nil {
			w["yes"] = round(*a.Noul)
		}
		for o, p := range a.Probabilities {
			w[o] = round(p)
		}
		out[q] = w
	}
	return out, nil
}
