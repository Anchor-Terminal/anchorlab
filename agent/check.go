package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"time"

	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/same"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

const (
	checkTools = 40              // calls one check repeats at most
	triedTools = 200             // tools with no answer whose last call is kept
	checkArgs  = 8 << 10         // bytes of arguments kept for one tool
	checkLimit = 3 * time.Minute // one check, everything included
	checkAgain = 2 * time.Second // before a call that failed is tried once more
)

// works is what an explore got to answer: for each tool that changes nothing, the arguments of its
// first call that worked. A change tool's dry run is kept apart, and so is the last call of a tool that
// never answered: the daily round makes neither, and the next test does (known.go).
func works(url string, tools []gateway.Tool, calls []gateway.Call, at time.Time) journal.Works {
	w := journal.Works{URL: url, Made: at, Tools: map[string]json.RawMessage{}, List: fingerprint(tools), Each: looks(tools),
		Dry: map[string]json.RawMessage{}, Tried: map[string]json.RawMessage{}}
	reads, dry := readOnly(tools), map[string]bool{}
	for _, t := range tools {
		if ok, _ := gateway.Callable(t); ok {
			dry[t.Name] = !reads[t.Name]
		}
	}
	for _, c := range calls {
		_, may := dry[c.Tool]
		if !may || len(c.Args) > checkArgs {
			continue
		}
		args := c.Args
		if len(args) == 0 {
			args = json.RawMessage(`{}`)
		}
		to := w.Tools
		if dry[c.Tool] {
			to = w.Dry
		}
		switch {
		case c.Status == "ok" && to[c.Tool] == nil && len(to) < checkTools:
			to[c.Tool] = args
		case c.Status != "ok" && gateway.Sent(c.Status) && (w.Tried[c.Tool] != nil || len(w.Tried) < triedTools):
			w.Tried[c.Tool] = args // the last one stays
		}
	}
	for name := range w.Tried {
		if w.Tools[name] != nil || w.Dry[name] != nil {
			delete(w.Tried, name)
		}
	}
	return w
}

// Open connects to one server as a check does, with the key we were given for it when there's one.
func Open(ctx context.Context, o Options, t targets.Target) (*gateway.Session, []gateway.Tool, error) {
	sess, tools, _, err := o.open(ctx, "", t)
	return sess, tools, err
}

// keepList keeps the tools a server lists that the lab may call for real, for finding the ones that can
// be asked the same question (package same).
func keepList(o Options, slug, url string, tools []gateway.Tool) {
	reads := readOnly(tools)
	l := same.Listed{URL: url, List: fingerprint(tools), Tools: []gateway.Tool{}}
	for _, t := range tools {
		if reads[t.Name] {
			t.Description, t.InputSchema = gateway.Short(t.Description, 1000), gateway.Slim(t.InputSchema)
			l.Tools = append(l.Tools, t)
		}
	}
	if err := same.In(o.Journal.Dir()).SaveList(slug, l); err != nil {
		o.Journal.Event("", "list.failed", map[string]any{"slug": slug})
	}
}

// readOnly is the tools the lab may call for real.
func readOnly(tools []gateway.Tool) map[string]bool {
	reads := map[string]bool{}
	for _, t := range tools {
		if ok, _ := gateway.Callable(t); ok && !gateway.DryRun(t) {
			reads[t.Name] = true
		}
	}
	return reads
}

// fingerprint is a tool list's names and input schemas, whatever order the server gives them in. A
// description that's reworded doesn't change it: nothing about calling the tool did.
func fingerprint(tools []gateway.Tool) string {
	var all []string
	for _, t := range tools {
		b, _ := json.Marshal([]string{t.Name, string(t.InputSchema)})
		all = append(all, string(b))
	}
	sort.Strings(all)
	b, _ := json.Marshal(all)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// look is a tool as it's listed now. How it's called is its schema without the text in it: an API that writes the
// time into a parameter's description was another list every time it was read, and was tested from nothing
// every six hours. What's said about it is all of its text with the digits taken out, for the same reason.
func look(t gateway.Tool) journal.ToolLook {
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:6])
	}
	call := string(t.InputSchema)
	var v any
	if json.Unmarshal(t.InputSchema, &v) == nil {
		b, _ := json.Marshal(textless(v, false))
		call = string(b)
	}
	return journal.ToolLook{Call: hash(call), Said: hash(digits.ReplaceAllString(t.Description+"\n"+string(t.InputSchema), "0"))}
}

var digits = regexp.MustCompile(`[0-9]+`)

// textless is a schema without what's only there to be read. names says the keys of this object are names the
// server chose, such as a parameter called title, and all of them stay.
func textless(v any, names bool) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			switch k {
			case "description", "title", "examples", "example", "default", "$comment":
				if !names {
					continue
				}
			case "enum", "const": // values, whatever they look like
				if !names {
					out[k] = x
					continue
				}
			}
			out[k] = textless(x, !names && (k == "properties" || k == "patternProperties" || k == "$defs" || k == "definitions"))
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = textless(x, false)
		}
		return out
	}
	return v
}

func looks(tools []gateway.Tool) map[string]journal.ToolLook {
	out := make(map[string]journal.ToolLook, len(tools))
	for _, t := range tools {
		out[t.Name] = look(t)
	}
	return out
}

// changed says the list isn't the one the last explore saw: a tool came, went or is called another way.
func changed(w journal.Works, tools []gateway.Tool) bool {
	if w.Each == nil {
		return w.List != fingerprint(tools)
	}
	now := looks(tools)
	if len(now) != len(w.Each) {
		return true
	}
	for name, l := range now {
		if was, ok := w.Each[name]; !ok || was.Call != l.Call {
			return true
		}
	}
	return false
}

// Check opens one server with no model (for a plain API, reads its description) and makes the calls that
// worked in its last explore again (DESIGN.md, "Every server, every day"). ok is false when the check was cut short by the
// harness stopping, and says nothing about the server.
func Check(ctx context.Context, o Options, t targets.Target) (c journal.Check, ok bool) {
	started := time.Now()
	o.Limits.MaxCalls = 2 * checkTools // each call and one more try
	run, cancel := context.WithTimeout(ctx, checkLimit)
	defer cancel()
	sess, tools, _, err := o.open(run, "", t)
	if ctx.Err() != nil {
		if err == nil {
			sess.Close()
		}
		return c, false
	}
	if err != nil {
		c = journal.Check{At: time.Now().UTC(), Status: openStatus(err)}
	} else {
		defer sess.Close()
		sess.ReadAnswers = true
		c = journal.Check{Status: "ok", Tools: len(tools)}
		keepList(o, t.Slug, sess.URL, tools)
		if w, had := o.Journal.LoadWorks(t.Slug, sess.URL); had { // for an API, the address its description gives
			c.Changed = changed(w, tools)
			repeat(run, sess, w, readOnly(tools), &c)
		}
		if ctx.Err() != nil {
			return c, false
		}
		c.At = time.Now().UTC()
	}
	c.Ms = max(time.Since(started).Milliseconds(), 1)
	o.Journal.Event("", "check.end", map[string]any{"slug": t.Slug, "status": c.Status, "tools": c.Tools, "repeated": c.Repeated, "worked": c.Worked, "changed": c.Changed, "ms": c.Ms})
	return c, true
}

// repeat makes the calls that worked again, one at a time, each tried once more when it fails: one
// bad answer isn't a tool that stopped working. A call the check's own time limit cut off, or one
// that wasn't sent, isn't counted.
func repeat(ctx context.Context, sess *gateway.Session, w journal.Works, reads map[string]bool, c *journal.Check) {
	names := make([]string, 0, len(w.Tools))
	for name := range w.Tools {
		if reads[name] { // one that's gone, or changes something now, is the list's change to tell
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		worked, sent := false, false
		for try := 0; try < 2 && !worked && ctx.Err() == nil; try++ {
			if try > 0 {
				wait(ctx, checkAgain)
			}
			r := sess.CallTool(ctx, name, w.Tools[name])
			calls := sess.Calls()
			worked = r.OK
			sent = sent || gateway.Sent(calls[len(calls)-1].Status)
		}
		if ctx.Err() != nil {
			return
		}
		if !sent {
			continue
		}
		c.Repeated++
		if worked {
			c.Worked++
		} else {
			c.Changed = true
		}
	}
}

func wait(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
