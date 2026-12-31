package same

import (
	"context"
	"maps"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/Anchor-Terminal/anchorlab/gateway"
)

func sorted(in Input) []string { return slices.Sorted(maps.Keys(in)) }

// Asked is a tool a round goes to: its recipe, and how to open its server.
type Asked struct {
	Recipe  Recipe
	Company string
	// Open connects to the server and gives the recipe's tool as it's listed now. done ends the
	// connection. When the server can't be opened, or doesn't list the tool any more, was says so in a word
	// from the fixed list and there's nothing to call.
	Open func(ctx context.Context) (c Caller, tool gateway.Tool, done func(), was string)
}

const (
	oneAnswer = 2 * time.Minute // for one tool: its server opened, and the call
	oneLookup = 15 * time.Second
)

// Ask puts one question to every tool it has, atOnce at a time, and judges what they say. Every tool gets the
// same input at the same moment, so a price that moves is the same price for all of them.
func Ask(ctx context.Context, q Question, tools []Asked, r *rand.Rand, now func() time.Time, atOnce int) Round {
	in := q.Draw(r, now())
	round := Round{V: RoundVersion, Q: q.ID, In: in, By: Open}
	var truth *Value
	if q.Look != nil {
		look, cancel := context.WithTimeout(ctx, oneLookup)
		if v, err := q.Look(look, in); err == nil {
			truth, round.By = &v, Looked
		}
		cancel()
	} else if q.Truth != nil {
		v := q.Truth(in, now())
		truth, round.By = &v, Worked
	}
	round.Answers = make([]Answer, len(tools))
	var wg sync.WaitGroup
	slots := make(chan struct{}, max(atOnce, 1))
	for i, t := range tools {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			one, cancel := context.WithTimeout(ctx, oneAnswer)
			defer cancel()
			a := Answer{Slug: t.Recipe.Slug, Company: t.Company, Tool: t.Recipe.Tool}
			c, tool, done, was := t.Open(one)
			if a.Was = was; was == "" {
				hear(one, c, q, t.Recipe, tool, in, truth, &a)
				done()
			}
			round.Answers[i] = a
		}()
	}
	wg.Wait()
	round.Ended = now().UTC()
	if q.Truth != nil && q.Kind == Clock {
		v := q.Truth(in, now()) // the time now, and not when the first of them was asked
		truth = &v
	}
	if q.Kind != Holds {
		round.By, truth = Judge(q, truth, round.By, round.Answers)
		if truth != nil {
			round.Is = &truth.Num
		}
	}
	return round
}

// hear makes a recipe's call and reads what comes back. The answer is judged later, with the others
// (Judge), except for a Holds question's, whose right answer is known before anybody's asked.
func hear(ctx context.Context, c Caller, q Question, rec Recipe, tool gateway.Tool, in Input, truth *Value, a *Answer) {
	a.Was = Failed
	args, err := Fill(rec.Args, in, tool.InputSchema)
	if err != nil {
		return
	}
	r := c.CallTool(ctx, rec.Tool, args)
	a.Ms = r.Ms
	if !r.OK {
		if refused(c) {
			a.Was = Refused
		}
		return
	}
	if q.Kind == Holds {
		switch {
		case truth == nil:
			a.Was = Said
		case Has(text(r), truth.Words):
			a.Was = Right
		default:
			a.Was = Off
		}
		return
	}
	v, err := rec.Read.Get(q.Kind, r)
	if err != nil {
		a.Was = Unread
		return
	}
	a.value, a.Num = &v, &v.Num
}
