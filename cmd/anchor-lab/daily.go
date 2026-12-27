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

// The daily round: every MCP server and plain API on the list is opened once a day, with no model, and
// the calls that worked in its last explore are made again (DESIGN.md, "Every server, every day"). It runs
// beside the model's work and through a pause, which is for the heat of the GPU and this doesn't use
// it. The checks are spread over the day, one at a time, so there's always one a minute or two away.
const (
	dailyShare = 0.9              // of the day a round is spread over, so it's done before the next is due
	dailyLeast = 2 * time.Second  // between two checks, however long the list
	dailyDown  = 8                // servers in a row that couldn't be reached, which says it's our line
	dailyHold  = 10 * time.Minute // and how long to wait then
	dailyList  = 20 * time.Hour   // how old the list of servers gets before the round makes a new one
	dailyRetry = time.Hour        // between two tries at that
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
	every time.Duration // how often each server is checked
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
}

func newDaily(state string, every time.Duration, h *hosts, o agent.Options) *daily {
	o.Brain, o.Model, o.Hold = nil, "", nil
	return &daily{state: state, every: every, hosts: h, now: time.Now, wait: sleep, last: journal.Checks(state),
		event: func(ev string, fields map[string]any) { o.Journal.Event("", ev, fields) },
		check: func(ctx context.Context, t targets.Target) (journal.Check, bool) { return agent.Check(ctx, o, t) }}
}

// latest is a server's latest check, the zero one for none.
func (d *daily) latest(slug string) journal.Check {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.last[slug]
}

// next is the server that has waited longest, passing over hosts in use, and when it's due. n is how
// many servers the round has.
func (d *daily) next(list []targets.Target) (t targets.Target, due time.Time, n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.hosts.mu.Lock()
	defer d.hosts.mu.Unlock()
	have := false
	for _, x := range list {
		n++
		at := d.last[x.Slug].At
		if !d.hosts.in[hostOf(x)] && (!have || at.Before(due)) {
			t, due, have = x, at, true
		}
	}
	if !have {
		return t, d.now().Add(d.every), n // nothing to check, or every host is in use
	}
	if !due.IsZero() {
		due = due.Add(d.spread())
	}
	return t, due, n
}

func (d *daily) spread() time.Duration { return time.Duration(float64(d.every) * dailyShare) }

// step makes the next check when it's due, and says how long to wait before the one after.
func (d *daily) step(ctx context.Context, list []targets.Target) time.Duration {
	start := d.now()
	t, due, n := d.next(list)
	if wait := due.Sub(start); wait > 0 {
		return min(wait, time.Minute)
	}
	host := hostOf(t)
	if !d.hosts.take(host) {
		return dailyLeast
	}
	c, ok := d.check(ctx, t)
	d.hosts.give(host)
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
	if c.Status == "unreachable" {
		d.down++
	} else {
		d.down = 0
	}
	down := d.down >= dailyDown
	d.mu.Unlock()
	if down {
		return dailyHold
	}
	return max(d.spread()/time.Duration(n)-d.now().Sub(start), dailyLeast)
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

// run goes round until the harness stops.
func (d *daily) run(ctx context.Context, list string) {
	for ctx.Err() == nil {
		f, _, err := targets.Load(list)
		if err == nil {
			d.refresh(ctx, f)
		}
		if err != nil {
			d.wait(ctx, time.Minute) // the main loop writes down why
			continue
		}
		d.wait(ctx, d.step(ctx, f.Targets))
	}
}
