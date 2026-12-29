package agent

import (
	"context"
	"encoding/json"

	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// How many tools a locked server is asked about, at most and at least (DESIGN.md, "A server that wants
// a key costs the model one program, and then none").
const (
	lockedMost  = 6
	lockedLeast = 2
)

// stillLocked asks a server that has wanted a key in every test so far whether it still does, with no
// model: one call to each of a few tools that take no arguments. true is every one of them turned down
// for want of a key, and those calls are the run's. Any other answer, from any of them, and the model
// has the server as if nobody had asked.
func stillLocked(ctx context.Context, o Options, sess *gateway.Session, tools []gateway.Tool, keyed bool, t targets.Target) bool {
	if keyed || o.Locked == nil || !o.Locked(t) {
		return false
	}
	ask := bareTools(tools)
	return ask != nil && sess.AskAll(ctx, ask) && ctx.Err() == nil
}

// bareTools is up to lockedMost tools that change nothing and take no arguments they insist on, spread
// over the server's list, since neighbours are often one part of a product. nil when there are too few
// to say anything.
func bareTools(tools []gateway.Tool) []string {
	reads := readOnly(tools)
	var bare []string
	for _, t := range tools {
		var s struct {
			Required []string `json:"required"`
		}
		if !reads[t.Name] || (len(t.InputSchema) > 0 && json.Unmarshal(t.InputSchema, &s) != nil) || len(s.Required) > 0 {
			continue
		}
		bare = append(bare, t.Name)
	}
	if len(bare) < lockedLeast {
		return nil
	}
	n := min(len(bare), lockedMost)
	out := make([]string, n)
	for i := range out {
		out[i] = bare[i*len(bare)/n]
	}
	return out
}
