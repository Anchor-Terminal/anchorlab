// Package ask puts a few questions about one text to a decision model, for the site.
//
// The site sends the text and the questions, each a choice between options it names or a yes or
// no, and gets back how much weight the model put on each option. Which questions, and what's done
// with the weights, is the site's business: this package only knows the shape. A decision model
// writes nothing, so nothing a model wrote can leave the box, and an answer has only the site's
// own names in it, the model's name, and numbers.
//
// The text is something a person typed. It's in memory for the length of the request. No error
// here carries it, because the model server's own sentences, which may quote it, are dropped.
//
// DESIGN.md, "The lab answers questions about a text for the site", has why.
package ask

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Anchor-Terminal/anchorlab/judge"
	"github.com/Anchor-Terminal/anchorlab/plain"
)

// RequestVersion and AnswerVersion name the two formats, and the first is the first thing signed
// in a request. They are contracts with the site: a change to what a field means is a new version.
const (
	RequestVersion = "anchor-lab-ask/1"
	AnswerVersion  = "anchor-lab-answer/1"
)

// Limits on what is taken.
const (
	MaxText      = 4000      // bytes of the text asked about
	MaxQuestions = 24        // in one request
	MaxOptions   = 255       // to one choice: what llama.cpp takes
	MaxBody      = 128 << 10 // the request
)

// Request is a text and what to ask about it.
type Request struct {
	V    string `json:"v"`
	ID   string `json:"id"` // the site's own name for the request, sent back as it came
	Text string `json:"text"`
	// Questions is an object of them by name, in llama.cpp's form (Question). It goes to the model
	// server byte for byte: a model can answer differently when options come in another order.
	Questions json.RawMessage `json:"questions"`
}

// Question is one of Request's questions.
type Question struct {
	Type         string            `json:"type"` // choice, or noul for yes or no
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria,omitempty"` // a choice's options, and what each means
}

// Weights is the weight on each option of a choice, or on "yes" alone.
type Weights map[string]float64

// Answer is what goes back: the site's own names, the model's name, and numbers.
type Answer struct {
	V       string             `json:"v"`
	ID      string             `json:"id"`
	Model   string             `json:"model"` // the one that answered: where a yes starts differs by model
	Millis  int64              `json:"ms"`
	Answers map[string]Weights `json:"answers"`
}

// Errors a request can earn, each a fixed sentence.
var (
	ErrRequest   = errors.New("not a request this lab reads")
	ErrText      = errors.New("the text: up to 4,000 bytes, and not empty")
	ErrQuestions = errors.New("the questions: 1 to 24, each a choice of 2 to 255 options or a yes or no, with instructions")
)

var (
	idOK    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	nameOK  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	modelOK = regexp.MustCompile(`^[a-z0-9][a-z0-9.+-]{0,63}$`)
)

// Check reads a request without asking the model anything, and answers its questions, read.
func Check(r Request) (map[string]Question, error) {
	if r.V != RequestVersion || !idOK.MatchString(r.ID) {
		return nil, ErrRequest
	}
	if strings.TrimSpace(r.Text) == "" || len(r.Text) > MaxText || !utf8.ValidString(r.Text) {
		return nil, ErrText
	}
	var qs map[string]Question
	d := json.NewDecoder(bytes.NewReader(r.Questions))
	d.DisallowUnknownFields() // what this doesn't know isn't passed to the model server
	if d.Decode(&qs) != nil || len(qs) == 0 || len(qs) > MaxQuestions {
		return nil, ErrQuestions
	}
	for name, q := range qs {
		if !nameOK.MatchString(name) || strings.TrimSpace(q.Instructions) == "" {
			return nil, ErrQuestions
		}
		switch q.Type {
		case "noul":
			if len(q.Criteria) != 0 {
				return nil, ErrQuestions
			}
		case "choice":
			if len(q.Criteria) < 2 || len(q.Criteria) > MaxOptions {
				return nil, ErrQuestions
			}
			for o := range q.Criteria {
				if !nameOK.MatchString(o) {
					return nil, ErrQuestions
				}
			}
		default:
			return nil, ErrQuestions
		}
	}
	return qs, nil
}

// Asker puts a checked request's questions to the model, and answers the model's name with them.
type Asker func(ctx context.Context, text string, questions json.RawMessage) (string, map[string]Weights, error)

// Ask checks a request, asks, and checks the answer against what was asked: every question, every
// option, and nothing else.
func Ask(ctx context.Context, ask Asker, r Request) (Answer, error) {
	qs, err := Check(r)
	if err != nil {
		return Answer{}, err
	}
	began := time.Now()
	model, got, err := ask(ctx, r.Text, r.Questions)
	if err != nil {
		return Answer{}, err
	}
	if !modelOK.MatchString(model) || len(got) != len(qs) {
		return Answer{}, judge.ErrAnswer
	}
	for name, q := range qs {
		w, want := got[name], q.Criteria
		if q.Type == "noul" {
			want = map[string]string{"yes": ""}
		}
		if len(w) != len(want) {
			return Answer{}, judge.ErrAnswer
		}
		for o, p := range w {
			if _, ok := want[o]; !ok || math.IsNaN(p) || p < 0 || p > 1 {
				return Answer{}, judge.ErrAnswer
			}
		}
	}
	return Answer{V: AnswerVersion, ID: r.ID, Model: model, Millis: time.Since(began).Milliseconds(), Answers: got}, nil
}

// Why is judge.Why with sentences of its own: the fixed word for why there's no answer, the model
// server's HTTP status when it gave one, and a sentence to go with them. "" for an error that isn't
// about the model.
func Why(err error) (why string, status int, sentence string) {
	why, status = judge.Why(err)
	return why, status, sentences[why]
}

var sentences = map[string]string{
	judge.WhyDown:    "the decision model's server isn't running",
	judge.WhyLoading: "the decision model is still loading",
	judge.WhyDropped: "the decision model's server stopped part way through",
	judge.WhySlow:    "the decision model took too long",
	judge.WhyRefused: "the decision model's server turned the questions down",
	judge.WhyAnswer:  "the decision model didn't answer what was asked",
	judge.WhyBusy:    "busy with other questions",
}

// Busy is the sentence for a request that waited too long for the ones before it.
var Busy = sentences[judge.WhyBusy]

// Server is the decision model's own server: llama.cpp's, on this machine
// (systemd/llama-ask.service).
type Server struct {
	Base   string // http://127.0.0.1:8083
	Client *http.Client
}

// State is how the model server is now: up, loading or down.
func (s Server) State(ctx context.Context) string {
	return judge.Server{Base: s.Base, Client: s.Client}.State(ctx)
}

// Ask is an Asker.
func (s Server) Ask(ctx context.Context, text string, questions json.RawMessage) (string, map[string]Weights, error) {
	// not MarshalIndent or a map of read questions: their bytes stay in the order they came
	body, err := json.Marshal(struct {
		State     string          `json:"state"`
		Questions json.RawMessage `json:"questions"`
	}{plain.Text(text), questions}) // a person's text, or a stranger's: none of it a delimiter of the model's (package plain)
	if err != nil {
		return "", nil, ErrQuestions
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(s.Base, "/")+"/v1/systemone", bytes.NewReader(body))
	if err != nil {
		return "", nil, judge.ErrModel
	}
	req.Header.Set("Content-Type", "application/json")
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: time.Minute}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, judge.Unanswered(ctx, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		if e := judge.Unanswered(ctx, err); errors.Is(e, judge.ErrSlow) {
			return "", nil, e
		}
		return "", nil, judge.ErrDropped
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusServiceUnavailable:
		return "", nil, judge.ErrLoading
	default:
		return "", nil, &judge.Refused{HTTP: resp.StatusCode} // its sentence may quote the text, so it stops here
	}
	var got struct {
		Model   string `json:"model"`
		Answers map[string]struct {
			Noul          *float64 `json:"noul"`
			Probabilities Weights  `json:"probabilities"`
		} `json:"answers"`
	}
	if json.Unmarshal(b, &got) != nil {
		return "", nil, judge.ErrAnswer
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
	return got.Model, out, nil
}

// String is an answer in a line for the box's log: which request, how long, and nothing of what
// was asked or answered.
func (a Answer) String() string { return fmt.Sprintf("%s (%s, %d ms)", a.ID, a.Model, a.Millis) }
