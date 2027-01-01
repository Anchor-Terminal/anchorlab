package main

import (
	"context"
	"errors"
	"net/url"
	"sync"
	"time"

	"github.com/Anchor-Terminal/anchorlab/agent"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// The daily round: every MCP server and plain API on the list is opened, with no model, and the calls
// that worked in its last explore are made again (DESIGN.md, "Every server, every day"). It runs beside
// the model's work and through a pause, which is for the heat of the GPU and this doesn't use it. The
// checks go dailyAtOnce at a time, each of another host, and when the list is done the next round starts
// (DESIGN.md, "Round after round, and timed"), except that no server is checked again sooner than -daily says.
const (
	dailyEvery  = 6 * time.Hour    // the least between two checks of one server: they're other people's
	dailyAtOnce = 12               // checks at once: they're waiting for other people's servers, not for this machine
	dailyLeast  = 2 * time.Second  // between two checks of one of those
	dailyDown   = 20               // servers in a row that couldn't be reached, which says it's our line
	dailyHold   = 10 * time.Minute // and how long to wait then
	dailyList   = 20 * time.Hour   // how old the list of servers gets before the round makes a new one
	dailyRetry  = time.Hour        // between two tries at that
)

// hosts keeps the round and the model's tests off the same host at the same time.
type hosts struct {
	mu sync.Mutex
	in map[string]bool
}

func newHosts() *hosts { return &hosts{in: map[string]bool{}} }

func (h *hosts) take(host string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.in[host] {
		return false
	}
	h.in[host] = true
	return true
}

// busy says whether a host is in use.
func (h *hosts) busy(host string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.in[host]
}

func (h *hosts) give(host string) {
	h.mu.Lock()
	delete(h.in, host)
	h.mu.Unlock()
}

// hostOf is where a target's calls go.
func hostOf(t targets.Target) string {
	raw := t.URL
	if raw == "" {
		raw = t.OpenAPI
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.Host
}

// daily is the round's state: each server's latest check.
type daily struct {
	state string
	every time.Duration // the least between two checks of one server
	hosts *hosts
	check func(context.Context, targets.Target) (journal.Check, bool)
	now   func() time.Time
	wait  func(context.Context, time.Duration)
	// list makes a new list of servers from the site, nil for a list given by hand, which stays
	list  func() (targets.File, error)
	event func(ev string, fields map[string]any)
	tried time.Time // the last try at a new list

	mu   sync.Mutex
	last map[string]journal.Check
	down int
	held time.Time // no check before this: our line was down
	// rounds are the latest rounds, the one that's going last
	rounds []journal.Round
}

func newDaily(state string, every time.Duration, h *hosts, o agent.Options) *daily {
	o.Brain, o.Model, o.Hold = nil, "", nil
	return &daily{state: state, every: every, hosts: h, now: time.Now, wait: sleep, last: journal.Checks(state), rounds: journal.Rounds(state),
		event: func(ev string, fields map[string]any) { o.Journal.Event("", ev, fields) },
		check: func(ctx context.Context, t targets.Target) (journal.Check, bool) { return agent.Check(ctx, o, t) }}
}

// latest is a server's latest check, the zero one for none.
func (d *daily) latest(slug string) journal.Check {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.last[slug]
}

// next is the server that has waited longest, passing over hosts in use, and when it's due. One that's due
// by now has its host taken, so nobody else is given it, and whoever asked gives the host back. Now is the
// caller's: with a second look at the clock here, a server that fell due between the two was taken and then left for
// later, and its host stayed in use until the harness stopped.
func (d *daily) next(list []targets.Target, now time.Time) (t targets.Target, due time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.hosts.mu.Lock()
	defer d.hosts.mu.Unlock()
	have := false
	for _, x := range list {
		at := d.last[x.Slug].At
		if !d.hosts.in[hostOf(x)] && (!have || at.Before(due)) {
			t, due, have = x, at, true
		}
	}
	if !have {
		return t, now.Add(time.Minute) // nothing to check, or every host is in use
	}
	if !due.IsZero() {
		due = due.Add(d.every)
	}
	if d.held.After(now) {
		return t, d.held
	} else if !due.After(now) {
		d.hosts.in[hostOf(t)] = true
	}
	return t, due
}

// count puts a check in the round that's going, or starts one with it, and ends the round when every
// server on the list has been checked in it. It's called with the lock held.
func (d *daily) count(started time.Time, c journal.Check, list []targets.Target) {
	n := len(d.rounds)
	if n == 0 || !d.rounds[n-1].Ended.IsZero() {
		d.rounds = append(d.rounds, journal.Round{Started: started.UTC()})
		n++
	}
	r := &d.rounds[n-1]
	r.Servers++
	r.CheckMs += c.Ms
	done := true
	for _, x := range list {
		if d.last[x.Slug].At.Before(r.Started) {
			done = false
			break
		}
	}
	if done {
		r.Ended = c.At
		d.event("round.end", map[string]any{"servers": r.Servers, "ms": r.Ended.Sub(r.Started).Milliseconds(), "checkMs": r.CheckMs})
	}
	journal.SaveRounds(d.state, d.rounds)
}

// step makes the next check when it's due, and says how long to wait before the one after.
func (d *daily) step(ctx context.Context, list []targets.Target) time.Duration {
	start := d.now()
	t, due := d.next(list, start)
	if wait := due.Sub(start); wait > 0 {
		return min(wait, time.Minute)
	}
	defer d.hosts.give(hostOf(t)) // once the check is kept, or another lane would find the server still due
	c, ok := d.check(ctx, t)
	if !ok {
		return dailyLeast
	}
	d.mu.Lock()
	d.last[t.Slug] = c
	keep := make(map[string]journal.Check, len(list)) // a server that's off the list takes its check with it
	for _, x := range list {
		if had, ok := d.last[x.Slug]; ok {
			keep[x.Slug] = had
		}
	}
	d.last = keep
	journal.SaveChecks(d.state, keep)
	d.count(start, c, list)
	if c.Status == "unreachable" {
		d.down++
	} else {
		d.down = 0
	}
	down := d.down >= dailyDown
	if down {
		d.down, d.held = 0, d.now().Add(dailyHold) // the others wait too, and then it's found out again
	}
	d.mu.Unlock()
	if down {
		return dailyHold
	}
	return dailyLeast
}

// refresh makes a new list of servers once a day, so a listing added since the last deploy is tested
// without waiting for the next one. A list under half as long as the one it would replace is the site
// having a bad moment, and the old one stays.
func (d *daily) refresh(ctx context.Context, had targets.File) {
	if d.list == nil || d.now().Sub(had.Made) < dailyList || d.now().Sub(d.tried) < dailyRetry {
		return
	}
	d.tried = d.now()
	type made struct {
		f   targets.File
		err error
	}
	got := make(chan made, 1)
	go func() {
		f, err := d.list()
		got <- made{f, err}
	}()
	select {
	case <-ctx.Done(): // a stop doesn't wait for the site's pages
	case m := <-got:
		if m.err == nil && len(m.f.Targets) < len(had.Targets)/2 {
			m.err = errors.New("the new list is under half as long as the one before")
		}
		if m.err == nil {
			m.err = writeList(d.state, m.f)
		}
		if m.err != nil {
			d.event("targets.failed", map[string]any{"why": m.err.Error()})
			return
		}
		d.event("targets.made", map[string]any{"n": len(m.f.Targets), "before": len(had.Targets)})
	}
}

// run goes round until the harness stops, with several checks at once.
func (d *daily) run(ctx context.Context, list string) {
	var wg sync.WaitGroup
	for i := range dailyAtOnce {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.wait(ctx, time.Duration(i)*dailyLeast/dailyAtOnce)
			d.checks(ctx, list, i == 0)
		}()
	}
	wg.Wait()
}

// checks makes one check after another. One of the several keeps the list of servers fresh.
func (d *daily) checks(ctx context.Context, list string, fresh bool) {
	for ctx.Err() == nil {
		f, _, err := targets.Load(list)
		if err == nil && fresh {
			d.refresh(ctx, f)
		}
		if err != nil {
			d.wait(ctx, time.Minute) // the main loop writes down why
			continue
		}
		d.wait(ctx, d.step(ctx, f.Targets))
	}
}
