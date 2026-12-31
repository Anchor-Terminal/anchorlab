package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// What the model has already settled about a tool stands for a while, so a test asks it only about the
// rest (DESIGN.md, "The model is asked only what it hasn't settled").
const (
	keepFor   = 28 * 24 * time.Hour // a call the model got to answer is made again without it for this long
	leaveAt   = 2                   // tests in a row, on two days or more, where the model tried a tool and got no answer
	leaveFor  = 7 * 24 * time.Hour  // and how long after the last of them before it tries again
	knownArgs = 300                 // characters of a saved call's arguments the model is shown
)

// Past is what the tests so far say about one tool, with the model that's testing now.
type Past struct {
	Answered time.Time // when the model last got it to answer, zero for never
	Missed   int       // tests in a row since then where the model tried it and it didn't
	First    time.Time // when the first of those ended
	Last     time.Time // and the last
}

// Add is the past with one more test's word on the tool: ended is when the test did.
func (p Past) Add(t journal.ToolResult, ended time.Time) Past {
	switch {
	case t.Refused || t.Calls == 0 || t.Held == journal.HeldKept:
		// not tried, or the call the model had found already, which says nothing new about the model
	case t.OK > 0:
		return Past{Answered: ended}
	case t.Held == journal.HeldLeft: // the model wasn't asked
	default:
		if p.Missed == 0 {
			p.First = ended
		}
		p.Missed, p.Last, p.Answered = p.Missed+1, ended, time.Time{}
	}
	return p
}

// held is what a test does with a tool that has this past: makes the call that worked again, leaves it
// out, or "" for asking the model.
func (p Past) held(now time.Time, saved bool) string {
	switch {
	case saved && !p.Answered.IsZero() && now.Sub(p.Answered) < keepFor:
		return journal.HeldKept
	case p.Missed >= leaveAt && p.First.UTC().Format(time.DateOnly) != p.Last.UTC().Format(time.DateOnly) && now.Sub(p.Last) < leaveFor:
		return journal.HeldLeft
	}
	return ""
}

// known is what a test starts with: the tools the model isn't asked about, and the calls already made.
type known struct {
	held  map[string]string          // tool -> journal.HeldKept or journal.HeldLeft
	args  map[string]json.RawMessage // the arguments that worked, of the kept ones
	tried map[string]int             // calls made before the model's, which aren't its tries
}

// settle makes the calls the model found in earlier tests again, before it's asked anything. A tool that
// answers is settled for this test. One that worked and doesn't now, after a second try, is the model's
// again. A tool the model has given up on gets its last call made once, since a tool that's been mended
// answers it. nil when nothing is known: a first test, another model, a changed list of tools, a key
// that came or went, or a test somebody asked for.
func settle(ctx context.Context, o Options, sess *gateway.Session, tools []gateway.Tool, keyed bool, t targets.Target) *known {
	if o.Past == nil || o.Open != nil {
		return nil
	}
	past := o.Past(t, keyed)
	w, had := o.Journal.LoadWorks(t.Slug, sess.URL)
	if len(past) == 0 || !had || w.List != fingerprint(tools) {
		return nil
	}
	k := &known{held: map[string]string{}, args: map[string]json.RawMessage{}, tried: map[string]int{}}
	for _, tl := range tools {
		if ok, _ := gateway.Callable(tl); !ok || ctx.Err() != nil {
			continue
		}
		args := w.Tools[tl.Name]
		if args == nil {
			args = w.Dry[tl.Name]
		}
		switch past[tl.Name].held(o.now(), args != nil) {
		case journal.HeldKept:
			for try := 0; try < 2 && ctx.Err() == nil; try++ {
				if try > 0 {
					wait(ctx, checkAgain)
				}
				if sess.CallTool(ctx, tl.Name, args).OK {
					k.held[tl.Name], k.args[tl.Name] = journal.HeldKept, args
					break
				}
			}
		case journal.HeldLeft:
			k.held[tl.Name] = journal.HeldLeft
			if last := w.Tried[tl.Name]; last != nil {
				sess.CallTool(ctx, tl.Name, last)
			}
		}
	}
	for _, c := range sess.Calls() {
		if gateway.Sent(c.Status) {
			k.tried[c.Tool]++
		}
	}
	if len(k.held) == 0 && len(k.tried) == 0 {
		return nil
	}
	return k
}

// is says how a tool is held, "" for one the model is asked about.
func (k *known) is(tool string) string {
	if k == nil {
		return ""
	}
	return k.held[tool]
}

// shown is the tools the model is given: all but the ones left out.
func (k *known) shown(tools []gateway.Tool) []gateway.Tool {
	if k == nil {
		return tools
	}
	out := make([]gateway.Tool, 0, len(tools))
	for _, t := range tools {
		if k.held[t.Name] != journal.HeldLeft {
			out = append(out, t)
		}
	}
	return out
}

// note is what the model is told about the calls already made, "" when there were none. Another tool may
// need what a kept one returns, an id as a rule, so the model may call those again.
func (k *known) note(tools []gateway.Tool, left []string) string {
	if k == nil {
		return ""
	}
	var kept []string
	for _, t := range tools {
		if k.held[t.Name] == journal.HeldKept && len(kept) < batchTools {
			kept = append(kept, fmt.Sprintf("- %s %s", named(t.Name), clip(string(k.args[t.Name]), knownArgs)))
		}
	}
	var b strings.Builder
	if len(kept) > 0 {
		b.WriteString("\nThese have answered already in this test, with these arguments. Call one again only when another tool needs what it returns:\n" + strings.Join(kept, "\n") + "\n")
	}
	fmt.Fprintf(&b, "\nThe tools still without an answer, which are the ones to work on: %s.\n", names(lines(left)))
	return b.String()
}

// mark writes in a result how each tool was held.
func (k *known) mark(r *journal.Result) {
	if k == nil {
		return
	}
	for i := range r.PerTool {
		r.PerTool[i].Held = k.held[r.PerTool[i].Name]
	}
	for _, h := range k.held {
		if h == journal.HeldKept {
			r.Kept++
		} else {
			r.Left++
		}
	}
}
