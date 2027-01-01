package main

import (
	"context"
	"sync"
	"time"

	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/prose"
)

// writeMost is the paragraphs written between two tests: some minutes of the model's time at most, so a
// server that's due isn't kept waiting for prose.
const writeMost = 6

// writeAsked has the model write up to n of the paragraphs the site asked for, in the order it gave them, and
// says how many it got through. It's called between two tests with one client of the model, as the recipes
// are, and with one for each lane when there's nothing to test: several at once get more out of the same power.
func writeAsked(ctx context.Context, bs []prose.Brain, model, state string, n int, event func(ev string, fields map[string]any)) int {
	if len(bs) == 0 || n <= 0 {
		return 0
	}
	wait := prose.Waiting(state)
	wait = wait[:min(n, len(wait))]
	var mu sync.Mutex // for what's written so far, which is one file, and for the three below
	got, next, broke := 0, 0, false
	together(ctx, min(len(bs), max(len(wait), 1)), func() (it prose.Item, ok, again bool) {
		mu.Lock()
		defer mu.Unlock()
		if broke || next == len(wait) {
			return it, false, false
		}
		next++
		return wait[next-1], true, false
	}, func(lane int, it prose.Item) {
		d, use, err := prose.Write(ctx, bs[lane], model, it, time.Now)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			// the model's server, or the work stopping: it's asked again next time
			if ctx.Err() == nil {
				event("write.failed", map[string]any{"id": it.ID, "down": brain.IsDown(err)})
			}
			broke = true
			return
		}
		if err := prose.Save(state, d); err != nil {
			event("write.failed", map[string]any{"id": it.ID, "disk": true})
			broke = true
			return
		}
		got++
		event("write.done", map[string]any{"id": d.ID, "failed": d.Failed, "tries": d.Tries, "ms": d.Ms, "promptTokens": use.PromptTokens, "outputTokens": use.OutputTokens})
	})
	return got
}
