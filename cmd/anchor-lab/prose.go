package main

import (
	"context"
	"time"

	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/prose"
)

// writeMost is the paragraphs written between two tests: some minutes of the model's time at most, so a
// server that's due isn't kept waiting for prose.
const writeMost = 6

// writeAsked has the model write up to n of the paragraphs the site asked for, in the order it gave them, and
// says how many it got through. It's called between two tests, as the recipes are.
func writeAsked(ctx context.Context, b prose.Brain, model, state string, n int, event func(ev string, fields map[string]any)) int {
	if b == nil || n <= 0 {
		return 0
	}
	got := 0
	voice, items := prose.Waiting(state)
	for _, it := range items {
		if got >= n || ctx.Err() != nil {
			break
		}
		d, use, err := prose.Write(ctx, b, model, voice, it, time.Now)
		if err != nil {
			// the model's server, or the work stopping: it's asked again next time
			if ctx.Err() == nil {
				event("write.failed", map[string]any{"id": it.ID, "down": brain.IsDown(err)})
			}
			break
		}
		if err := prose.Save(state, d); err != nil {
			event("write.failed", map[string]any{"id": it.ID, "disk": true})
			break
		}
		got++
		event("write.done", map[string]any{"id": d.ID, "failed": d.Failed, "tries": d.Tries, "ms": d.Ms, "promptTokens": use.PromptTokens, "outputTokens": use.OutputTokens})
	}
	return got
}
