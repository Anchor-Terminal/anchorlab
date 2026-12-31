package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/journal"
)

// Tests with the model go on side by side, in lanes, when that gets more out of the machine (DESIGN.md,
// "Several tests at once, as many as the box says"). How many is measured where the lab runs.
const (
	paceAgain  = 7 * 24 * time.Hour // how long a measurement stands
	paceGain   = 1.15               // how much more than one lane several have to write to be worth it
	paceNear   = 0.95               // and of the counts within this of the best, the smallest is used
	paceTokens = 512                // the most one reply of the measurement writes
	paceMost   = 8                  // lanes, whatever the server offers
	laneLeast  = 48 << 10           // tokens of context a lane works in at least
)

// measure is the total tokens a second the model's server writes with n conversations at once, for
// each n up to most. say runs one of them and returns the tokens it wrote.
func measure(ctx context.Context, most int, say func(ctx context.Context, lane, round int) (int, error)) (map[int]float64, error) {
	if _, err := say(ctx, 0, 0); err != nil { // the first reply after a load pays for the load
		return nil, err
	}
	rates := map[int]float64{}
	for n := 1; n <= most; n++ {
		r, err := together1(ctx, n, n, say)
		if err != nil {
			return nil, err
		}
		rates[n] = r
	}
	return rates, nil
}

// together1 is the tokens a second n conversations write together, one reply each.
func together1(ctx context.Context, n, round int, say func(ctx context.Context, lane, round int) (int, error)) (float64, error) {
	var wg sync.WaitGroup
	tokens, errs := make([]int, n), make([]error, n)
	began := time.Now()
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tokens[i], errs[i] = say(ctx, i, round)
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return 0, err
	}
	sum := 0
	for _, t := range tokens {
		sum += t
	}
	if sum == 0 {
		return 0, errors.New("the model's server doesn't count tokens")
	}
	return math.Round(100*float64(sum)/max(time.Since(began).Seconds(), 1e-3)) / 100, nil
}

// lanesFor is how many lanes a measurement says to use: the smallest count close to the best one, or one
// when nothing beats it by enough.
func lanesFor(rates map[int]float64) int {
	best := 0.0
	for _, r := range rates {
		best = max(best, r)
	}
	if best < paceGain*rates[1] {
		return 1
	}
	for n := 1; n <= len(rates); n++ {
		if rates[n] >= paceNear*best {
			return n
		}
	}
	return 1
}

// lanes knows how many tests to run at once with a model, and has a client of the model for each.
type lanes struct {
	state  string
	fixed  int // -lanes: this many and nothing measured, 0 to measure
	client func(model string) (*brain.Client, error)
	event  func(ev string, fields map[string]any)
	now    func() time.Time

	settle time.Duration // given to the spare cores to get going before a rate beside them is taken

	failed      time.Time // the last measurement that didn't work
	spareFailed time.Time // and of the spare cores
	model       string
	have        []*brain.Client
}

// brains is a client for each lane. It asks the model's server what it offers, and measures when nothing
// is known for this model on this build. Anything that goes wrong is one lane, as it always was.
func (l *lanes) brains(ctx context.Context, model string, one *brain.Client) []*brain.Client {
	have := l.sides(ctx, model, one)
	if ctx.Err() == nil {
		l.spare(ctx, model, len(have), func() (string, error) {
			p, err := one.Props(ctx)
			return p.Build, err
		})
	}
	return have
}

func (l *lanes) sides(ctx context.Context, model string, one *brain.Client) []*brain.Client {
	if l.fixed == 1 {
		return []*brain.Client{one}
	}
	props, err := one.Props(ctx)
	if err != nil || props.Slots < 2 {
		return []*brain.Client{one}
	}
	most := min(props.Slots, paceMost, max(props.Context/laneLeast, 1))
	n := min(l.fixed, most)
	if l.fixed == 0 {
		n = min(l.measured(ctx, model, props, most, one), most)
	}
	if n < 2 {
		l.have = nil
		return []*brain.Client{one}
	}
	if l.model == model && len(l.have) == n {
		return l.have
	}
	have := make([]*brain.Client, n)
	for i := range have {
		c, err := l.client(model)
		if err != nil {
			return []*brain.Client{one}
		}
		c.Share = n
		have[i] = c
	}
	l.model, l.have = model, have
	return have
}

// measured is the lanes the saved measurement says, made again when it's for another model, build or
// number of slots, or a week old.
func (l *lanes) measured(ctx context.Context, model string, props brain.Props, most int, one *brain.Client) int {
	if p, ok := journal.LoadPace(l.state); ok && p.Model == model && p.Build == props.Build && p.Slots == props.Slots && len(p.Rates) >= most && l.now().Sub(p.At) < paceAgain {
		return p.Lanes
	}
	if l.now().Sub(l.failed) < time.Hour {
		return 1
	}
	began := l.now()
	var rates map[int]float64
	var err error
	timed(l.state, true, func() {
		sleep(ctx, l.settle) // for the spare cores to stop
		rates, err = measure(ctx, most, l.say(model))
	})
	if err != nil {
		if ctx.Err() == nil {
			l.failed = l.now()
			l.event("pace.failed", map[string]any{"model": model})
		}
		return 1
	}
	p := journal.Pace{Model: model, Build: props.Build, Slots: props.Slots, Lanes: lanesFor(rates), Rates: rates, At: l.now().UTC()}
	if err := journal.SavePace(l.state, p); err != nil {
		l.failed = l.now()
	}
	l.event("pace.measured", map[string]any{"model": model, "lanes": p.Lanes, "rates": rates, "ms": l.now().Sub(began).Milliseconds()})
	return p.Lanes
}

// say is one reply of a measurement: it has the model write, and counts the tokens.
func (l *lanes) say(model string) func(ctx context.Context, lane, round int) (int, error) {
	return func(ctx context.Context, lane, round int) (int, error) {
		c, err := l.client(model)
		if err != nil {
			return 0, err
		}
		c.MaxTokens = paceTokens
		_, use, err := c.Chat(ctx, paceTalk(lane, round))
		return use.OutputTokens, err
	}
}

// paceTalk is a conversation like a test's: a few tools, and a program to write. The first line
// differs, so no reply is helped by the prompt another one left behind.
func paceTalk(lane, round int) []brain.Message {
	var b strings.Builder
	fmt.Fprintf(&b, "Server %d-%d lists 24 tools.\n", round, lane)
	for i := range 24 {
		fmt.Fprintf(&b, "\n## shelf_%02d [callable]\nLists what is on shelf %d of a warehouse, newest first, with the count and the weight of each item.\ninput schema: {\"type\":\"object\",\"properties\":{\"aisle\":{\"type\":\"string\"},\"limit\":{\"type\":\"integer\"}},\"required\":[\"aisle\"]}\n", i, i)
	}
	b.WriteString("\nWrite one complete Go program that calls each of the 24 tools in turn with tool.Call(name, args), a separate block of code for every tool, and prints one line for each.")
	return []brain.Message{{Role: "system", Content: "You test servers by writing small Go programs. Reply with one program."}, {Role: "user", Content: b.String()}}
}

// together runs do in n lanes until next has nothing more to give. next is asked by one lane at a time:
// ok is false when there's nothing, and wait asks the lane to come back in a moment. It says how many it ran.
func together[T any](ctx context.Context, n int, next func() (x T, ok, wait bool), do func(lane int, x T)) int {
	var mu sync.Mutex
	var wg sync.WaitGroup
	ran := 0
	for lane := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				mu.Lock()
				x, ok, wait := next()
				if ok {
					ran++
				}
				mu.Unlock()
				switch {
				case ok:
					do(lane, x)
				case wait:
					sleep(ctx, time.Second)
				default:
					return
				}
			}
		}()
	}
	wg.Wait()
	return ran
}

// asked says whether something in the inbox wants the model to itself: a bench, a decision run or a
// retest, or an evaluation when one is due.
func asked(state string, evalDue bool) bool {
	if reqs, _ := journal.BenchRequests(state); len(reqs) > 0 {
		return true
	}
	if reqs, _ := journal.DecideRequests(state); len(reqs) > 0 {
		return true
	}
	if len(journal.RetestRequests(state)) > 0 {
		return true
	}
	if !evalDue {
		return false
	}
	reqs, _ := journal.EvalRequests(state)
	return len(reqs) > 0
}
