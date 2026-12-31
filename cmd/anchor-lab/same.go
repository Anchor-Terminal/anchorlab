package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"path/filepath"
	"sort"
	"time"

	"github.com/Anchor-Terminal/anchorlab/agent"
	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/same"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// The same question to every tool (package same; DESIGN.md, "The same question to every tool that does
// a job"). It has two halves. asking runs beside everything else, as the daily round does: calls and
// arithmetic, no model. recipes takes a little of the model's time between two tests, until every tool that
// may answer a question has been tried on it.
const (
	sameEvery   = 6 * time.Hour       // between two rounds of one question, which are a call each to other people's servers
	sameAtOnce  = 16                  // servers asked at the same time
	sameServers = 40                  // for one question at most, the reviewed listings first
	sameAgain   = 30 * 24 * time.Hour // before a server that couldn't be asked is looked at again
	sameTrouble = 3                   // rounds in a row a recipe reads nothing, or reads something wrong, before it's made again
	sameMakes   = 3                   // recipes made between two tests
	sameWait    = 90 * time.Second    // for a server another part of the lab is using
)

// sames is the lane.
type sames struct {
	store same.Store
	hosts *hosts
	o     agent.Options // to open a server as a check does
	now   func() time.Time
	wait  func(context.Context, time.Duration)
	// the inputs drawn for rounds, and for recipes: two goroutines, and a source is for one
	rounds, makes *rand.Rand
	later         map[string]time.Time // servers that didn't open when a recipe was wanted, and when to try again
	event         func(ev string, fields map[string]any)
	// open connects to a server
	open func(ctx context.Context, t targets.Target) (*gateway.Session, []gateway.Tool, error)
}

func newSames(state string, h *hosts, o agent.Options) *sames {
	o.Brain, o.Model, o.Hold = nil, "", nil
	return &sames{store: same.In(state), hosts: h, o: o, now: time.Now, wait: sleep,
		rounds: rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64())), makes: rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64())), later: map[string]time.Time{},
		event: func(ev string, fields map[string]any) { o.Journal.Event("", ev, fields) },
		open: func(ctx context.Context, t targets.Target) (*gateway.Session, []gateway.Tool, error) {
			sess, tools, err := agent.Open(ctx, o, t)
			if err == nil {
				sess.ReadAnswers, sess.Limits = true, same.Limits(sess.Limits)
			}
			return sess, tools, err
		}}
}

// need is a server that may answer a question and has no recipe for it yet, or one that's stopped working.
type need struct {
	q     same.Question
	t     targets.Target
	fits  []gateway.Tool
	list  string
	again int // the recipes it had before this one
}

// needs is what's to be made, the questions with the fewest recipes first, so that each soon has the few
// tools it takes to compare.
func (s *sames) needs(list []targets.Target) []need {
	rounds := s.store.Rounds(s.now().Add(-same.Window))
	type count struct {
		made  int
		needs []need
	}
	var all []count
	for _, q := range same.Questions {
		var c count
		n := 0
		for _, t := range list {
			l, ok := s.store.LoadList(t.Slug)
			if !ok {
				continue
			}
			fits := q.Fits(l.Tools, same.FitsMost)
			if len(fits) == 0 {
				continue
			}
			if n++; n > sameServers {
				break
			}
			rec, had := s.store.LoadRecipe(q.ID, t.Slug)
			switch {
			case !had, rec.List != l.List:
				c.needs = append(c.needs, need{q, t, fits, l.List, 0})
			case rec.None && s.now().Sub(rec.Made) > sameAgain:
				c.needs = append(c.needs, need{q, t, fits, l.List, 0})
			case !rec.None && trouble(rounds, rec):
				c.needs = append(c.needs, need{q, t, fits, l.List, rec.Again + 1})
			case !rec.None:
				c.made++
			}
		}
		all = append(all, c)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].made < all[j].made })
	var out []need
	for _, c := range all {
		out = append(out, c.needs...)
	}
	return out
}

// trouble says a recipe should be made again: in every one of its last few rounds it read nothing, or, for
// one that's only been made once, read something wrong. A tool that's wrong by two recipes, made in two
// conversations, is wrong.
func trouble(rounds []same.Round, rec same.Recipe) bool {
	unread, off, seen := 0, 0, 0
	for i := len(rounds) - 1; i >= 0 && seen < sameTrouble; i-- {
		r := rounds[i]
		if r.Q != rec.Question || r.Ended.Before(rec.Made) {
			continue
		}
		for _, a := range r.Answers {
			if a.Slug != rec.Slug {
				continue
			}
			seen++
			switch a.Was {
			case same.Unread:
				unread++
			case same.Off:
				off++
			}
		}
	}
	return seen == sameTrouble && (unread == seen || off+unread == seen && rec.Again == 0)
}

// recipes makes up to n of what's needed, and says how many it made. It's called between two tests, since
// the model does it.
func (s *sames) recipes(ctx context.Context, b same.Brain, model string, list []targets.Target, n int) int {
	if b == nil {
		return 0
	}
	made := 0
	for _, x := range s.needs(list) {
		if made >= n || ctx.Err() != nil {
			break
		}
		host := hostOf(x.t)
		if s.now().Before(s.later[x.t.Slug]) || !s.hosts.take(host) {
			continue
		}
		started := s.now()
		rec, use, err := s.recipe(ctx, b, x)
		s.hosts.give(host)
		if errors.Is(err, errNotOpen) {
			s.later[x.t.Slug] = s.now().Add(sameEvery)
			continue
		}
		if err != nil && !errors.Is(err, same.ErrGaveUp) {
			// the model's server, or the run stopping: nothing is known about the tool, and it's tried again
			s.event("same.failed", map[string]any{"q": x.q.ID, "slug": x.t.Slug, "down": brain.IsDown(err)})
			break
		}
		rec.Slug, rec.Model, rec.List, rec.Again = x.t.Slug, model, x.list, x.again
		if err := s.store.SaveRecipe(rec); err != nil {
			s.event("same.failed", map[string]any{"q": x.q.ID, "slug": x.t.Slug, "disk": true})
			break
		}
		made++
		s.event("same.recipe", map[string]any{"q": x.q.ID, "slug": x.t.Slug, "none": rec.None, "gaveUp": err != nil, "again": rec.Again,
			"ms": s.now().Sub(started).Milliseconds(), "promptTokens": use.PromptTokens, "outputTokens": use.OutputTokens})
	}
	return made
}

var errNotOpen = errors.New("the server didn't open")

func (s *sames) recipe(ctx context.Context, b same.Brain, x need) (same.Recipe, brain.Usage, error) {
	sess, tools, err := s.open(ctx, x.t)
	if err != nil {
		return same.Recipe{}, brain.Usage{}, errNotOpen
	}
	defer sess.Close()
	rec, use, err := same.Make(ctx, b, sess, x.q, x.q.Fits(tools, same.FitsMost), s.makes, s.now)
	rec.URL = sess.URL
	return rec, use, err
}

// next is the question whose last round is longest ago, the tools there are recipes for, and when it's due.
func (s *sames) next(list []targets.Target) (q same.Question, asked []same.Asked, due time.Time) {
	last := map[string]time.Time{}
	for _, r := range s.store.Rounds(s.now().Add(-same.Window)) {
		last[r.Q] = r.Ended
	}
	have := false
	for _, x := range same.Questions {
		if at := last[x.ID]; !have || at.Before(due) {
			if tools := s.asked(x, list); len(tools) > 0 {
				q, asked, due, have = x, tools, at, true
			}
		}
	}
	if !have {
		return q, nil, s.now().Add(time.Hour)
	}
	if !due.IsZero() {
		due = due.Add(sameEvery)
	}
	return q, asked, due
}

func (s *sames) asked(q same.Question, list []targets.Target) (out []same.Asked) {
	for _, t := range list {
		rec, ok := s.store.LoadRecipe(q.ID, t.Slug)
		if !ok || rec.None {
			continue
		}
		out = append(out, same.Asked{Recipe: rec, Company: t.Company, Open: func(ctx context.Context) (same.Caller, gateway.Tool, func(), string) {
			host := hostOf(t)
			for began := s.now(); !s.hosts.take(host); {
				if s.wait(ctx, time.Second); ctx.Err() != nil || s.now().Sub(began) > sameWait {
					return nil, gateway.Tool{}, nil, same.Failed
				}
			}
			sess, tools, err := s.open(ctx, t)
			if err != nil {
				s.hosts.give(host)
				var es *gateway.ErrStatus
				if errors.As(err, &es) && (es.Status == "auth" || es.Status == "pay") {
					return nil, gateway.Tool{}, nil, same.Refused
				}
				return nil, gateway.Tool{}, nil, same.Failed
			}
			done := func() { sess.Close(); s.hosts.give(host) }
			for _, tool := range tools {
				// the address too: an answer that was right at one is nothing to go by at another
				if tool.Name == rec.Tool && sess.URL == rec.URL {
					return sess, tool, done, ""
				}
			}
			done()
			return nil, gateway.Tool{}, nil, same.Failed
		}})
	}
	return out
}

// step asks the next question when it's due, and says how long to wait before looking again.
func (s *sames) step(ctx context.Context, list []targets.Target) time.Duration {
	q, asked, due := s.next(list)
	if wait := due.Sub(s.now()); wait > 0 {
		return min(wait, 5*time.Minute) // recipes are being made meanwhile
	}
	started := s.now()
	round := same.Ask(ctx, q, asked, s.rounds, s.now, sameAtOnce)
	if ctx.Err() != nil {
		return 0 // cut short by the harness stopping
	}
	if err := s.store.SaveRound(round); err != nil {
		s.event("same.failed", map[string]any{"q": q.ID, "disk": true})
		return time.Hour
	}
	n := map[string]int{}
	for _, a := range round.Answers {
		n[a.Was]++
	}
	s.event("same.round", map[string]any{"q": q.ID, "by": round.By, "tools": len(round.Answers), "was": n, "ms": round.Ended.Sub(started).Milliseconds()})
	return time.Minute
}

// asking goes round the questions until the harness stops.
func (s *sames) asking(ctx context.Context, list string) {
	for ctx.Err() == nil {
		f, _, err := targets.Load(list)
		if err != nil {
			s.wait(ctx, time.Minute) // the main loop writes down why
			continue
		}
		s.wait(ctx, s.step(ctx, f.Targets))
	}
}

// sameCmd prints how the tools have done, from the rounds on the box.
func sameCmd(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("same", flag.ExitOnError)
	state := fs.String("state", defaultState, "the lab's state")
	only := fs.String("q", "", "one question, with its latest round")
	asJSON := fs.Bool("json", false, "the standings as JSON")
	fs.Parse(args)
	if _, ok := same.Find(*only); *only != "" && !ok {
		return fmt.Errorf("no question %q", *only)
	}
	rounds := same.In(*state).Rounds(time.Now().Add(-same.Window))
	st := same.Standings(rounds)
	if *asJSON {
		return json.NewEncoder(w).Encode(st)
	}
	if len(st) == 0 {
		recipes, _ := filepath.Glob(filepath.Join(*state, "same", "recipes", "*", "*.json"))
		fmt.Fprintf(w, "no rounds yet. %d recipes made so far: a question is asked once a tool has one.\n", len(recipes))
		return nil
	}
	last := map[string]same.Round{}
	for _, r := range rounds {
		last[r.Q] = r
	}
	for _, q := range same.Questions {
		r, ok := last[q.ID]
		if !ok || *only != "" && q.ID != *only {
			continue
		}
		fmt.Fprintf(w, "\n%s: %s\n", q.ID, q.Asks)
		for _, x := range st {
			if x.Q != q.ID {
				continue
			}
			line := fmt.Sprintf("  %-32.32s right %3d of %-3d", x.Slug, x.Right, x.Judged)
			if x.Right < x.Judged && x.Off != 0 {
				line += "  out by " + far(q, x.Off)
			}
			if n := x.Unread + x.Refused + x.Failed; n > 0 {
				line += fmt.Sprintf("  no answer %d (%s last)", n, x.Last)
			}
			fmt.Fprintf(w, "%s  %d ms\n", line, x.Ms)
		}
		if *only != "" {
			in, _ := json.Marshal(r.In)
			fmt.Fprintf(w, "\nthe latest, %s: %s, the right answer %s\n", r.Ended.Format("2006-01-02 15:04"), in, r.By)
			for _, a := range r.Answers {
				said := ""
				if a.Num != nil {
					said = fmt.Sprintf("%g", *a.Num)
				}
				fmt.Fprintf(w, "  %-32.32s %-8s %s\n", a.Slug, a.Was, said)
			}
		}
	}
	return nil
}

// far is how far out an answer was, as a person says it.
func far(q same.Question, off float64) string {
	switch {
	case q.Kind == same.Day:
		return fmt.Sprintf("%+g days", off)
	case q.Kind == same.Clock:
		return fmt.Sprintf("%+.0f minutes", off)
	case q.Near == 0:
		return fmt.Sprintf("%+g", off)
	}
	return fmt.Sprintf("%+.1f%%", 100*off)
}
