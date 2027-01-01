package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"text/tabwriter"
	"time"

	"github.com/Anchor-Terminal/anchorlab/agent"
	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/local"
	"github.com/Anchor-Terminal/anchorlab/pen"
	"github.com/Anchor-Terminal/anchorlab/pkgs"
	"github.com/Anchor-Terminal/anchorlab/plain"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// The servers that run on their user's own machine (package local; DESIGN.md, "Servers that run on the caller's
// own machine"). Like the same questions, it has two halves: testing runs beside everything else on the
// processor and asks no model, and recipes takes a little of the model's time between two tests.
const (
	localAtOnce = 2                  // servers tested at the same time
	localMakes  = 1                  // recipes made between two tests: each is a few minutes of the model's
	localWeek   = 7 * 24 * time.Hour // a server whose package hasn't changed is tested this often
	localLook   = 24 * time.Hour     // and its package looked at this often for a new version
	localAgain  = time.Hour          // after the lab itself was in the way
	localNone   = 30 * 24 * time.Hour
	localWalls  = 24 * time.Hour // between two times the pens' walls are tried
	localKeep   = 72 * time.Hour // for the files of packages
	localFloor  = 12 << 30       // bytes of memory free on the machine, or no pen is opened
	localSpeed  = time.Minute
)

// locals is the lane.
type locals struct {
	store local.Store
	state string
	lab   *local.Lab
	now   func() time.Time
	wait  func(context.Context, time.Duration)
	event func(ev string, fields map[string]any)
	free  func() int64 // memory
	stand atomic.Bool  // the pens' walls, as this run of the harness tried them: a new build may bring new pens
	tried time.Time    // and when

	mu     sync.Mutex
	busy   map[string]bool      // in a pen now
	later  map[string]time.Time // not before this: the lab was in the way
	looked map[string]looked
}

type looked struct {
	at      time.Time
	version string
}

func newLocals(state, sock string, o agent.Options) *locals {
	store := local.In(state)
	store.SaveWalls(local.Walls{}) // for the status; what counts is this run's own (stand)
	reg := &pkgs.Registry{Client: gateway.NewClient(5 * time.Minute), UA: o.UserAgent, Dir: store.Files()}
	return &locals{store: store, state: state, now: time.Now, wait: sleep, free: memoryFree,
		event: func(ev string, fields map[string]any) { o.Journal.Event("", ev, fields) },
		busy:  map[string]bool{}, later: map[string]time.Time{}, looked: map[string]looked{},
		lab: &local.Lab{Reg: reg, UA: o.UserAgent, Harness: o.Version, Now: time.Now, Wait: time.Minute, Call: 45 * time.Second,
			Pen: func(ctx context.Context) (io.ReadWriteCloser, error) {
				return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", sock)
			}}}
}

// memoryFree is what the kernel says can be had without swapping.
func memoryFree() int64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "MemAvailable:" {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			return n << 10
		}
	}
	return 0
}

// walls has the lab's own program look for a way out of a pen, once a day and each time the harness starts.
// Nobody's package is run until it has found none.
func (l *locals) walls(ctx context.Context) bool {
	if l.stand.Load() && l.now().Sub(l.tried) < localWalls {
		return true
	}
	w := local.Walls{At: l.now().UTC()}
	conn, err := l.lab.Pen(ctx)
	if err == nil {
		p := pen.Open(conn)
		w.Wrong, err = pen.Walls(ctx, p)
		p.Close()
	}
	if ctx.Err() != nil {
		return false
	}
	if err != nil {
		w.Error = gateway.Short(plain.Line(err.Error()), 300)
	}
	l.tried = l.now()
	l.stand.Store(w.Stand())
	l.store.SaveWalls(w)
	l.event("pen.walls", map[string]any{"stand": w.Stand(), "wrong": len(w.Wrong), "tried": err == nil})
	return w.Stand()
}

// take has a server for one of the lane's halves, so the other leaves it.
func (l *locals) take(slug string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.busy[slug] || l.now().Before(l.later[slug]) {
		return false
	}
	l.busy[slug] = true
	return true
}

func (l *locals) give(slug string, again bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.busy, slug)
	if again {
		l.later[slug] = l.now().Add(localAgain)
	} else {
		delete(l.later, slug)
	}
}

// due says whether a server is to be tested: never tested, with a recipe its last test hadn't got, a new
// version of its package, or a week gone by.
func (l *locals) due(ctx context.Context, t targets.Local, last local.Result, had bool) bool {
	now := l.now()
	if !had || last.Registry != t.Registry || last.Package != t.Package || now.Sub(last.Ended) > localWeek {
		return true
	}
	if rec := l.store.LoadRecipe(t.Slug); rec != nil && rec.Package == t.Package && rec.Made.After(last.Ended) {
		return true
	}
	if now.Sub(last.Ended) < localLook {
		return false
	}
	l.mu.Lock()
	seen := l.looked[t.Slug]
	l.mu.Unlock()
	if now.Sub(seen.at) > localLook {
		v, err := l.lab.Latest(ctx, t)
		if err != nil {
			v = "" // gone, or the registry's trouble: the week's test says
		}
		seen = looked{now, v}
		l.mu.Lock()
		l.looked[t.Slug] = seen
		l.mu.Unlock()
	}
	return seen.version != "" && last.Version != "" && seen.version != last.Version
}

// wanting is the servers the model has something to work out for: ones that started, or had something to start,
// and have no recipe for the version that was tested.
func (l *locals) wanting(list []targets.Local) (out []targets.Local) {
	latest := l.store.Latest()
	for _, t := range list {
		r, had := latest[t.Slug]
		if !had || r.Status == local.NoPackage || r.Package != t.Package {
			continue
		}
		rec := l.store.LoadRecipe(t.Slug)
		if rec == nil || rec.Package != t.Package || rec.Version != r.Version || rec.None != "" && l.now().Sub(rec.Made) > localNone {
			out = append(out, t)
		}
	}
	return out
}

// recipes makes up to n of them, and says how many. It's called between two tests, since the model does it.
func (l *locals) recipes(ctx context.Context, b local.Brain, model string, list []targets.Local, n int) (made int) {
	if b == nil || !l.stand.Load() {
		return 0
	}
	for _, t := range l.wanting(list) {
		if made >= n || ctx.Err() != nil {
			break
		}
		if l.free() < localFloor || !l.take(t.Slug) {
			continue
		}
		began := l.now()
		rec, use, err := l.lab.Make(ctx, b, t)
		mine := err != nil && err != local.ErrGaveUp
		l.give(t.Slug, mine && ctx.Err() == nil)
		if ctx.Err() != nil {
			break
		}
		if mine {
			l.event("local.failed", map[string]any{"slug": t.Slug, "recipe": true, "down": brain.IsDown(err)})
			if brain.IsDown(err) {
				break
			}
			continue
		}
		rec.Model, rec.Made = model, l.now().UTC()
		if err := l.store.SaveRecipe(rec); err != nil {
			l.event("local.failed", map[string]any{"slug": t.Slug, "disk": true})
			break
		}
		made++
		l.event("local.recipe", map[string]any{"slug": t.Slug, "none": string(rec.None), "by": rec.By, "calls": len(rec.Calls), "gaveUp": err != nil,
			"ms": l.now().Sub(began).Milliseconds(), "promptTokens": use.PromptTokens, "outputTokens": use.OutputTokens})
	}
	return made
}

// test runs one server and writes what it found.
func (l *locals) test(ctx context.Context, t targets.Local) {
	rec := l.store.LoadRecipe(t.Slug)
	if rec != nil && (rec.Package != t.Package || rec.Registry != t.Registry) {
		rec = nil
	}
	began := l.now()
	r, err := l.lab.Test(ctx, t, rec)
	if ctx.Err() != nil {
		l.give(t.Slug, false)
		return
	}
	if err == nil {
		err = l.store.Save(r)
	}
	l.give(t.Slug, err != nil)
	if err != nil {
		l.event("local.failed", map[string]any{"slug": t.Slug, "lab": local.IsLab(err)})
		return
	}
	if r.Rolled() {
		rec.Version = r.Version // what was worked out for the last version holds for this one
		l.store.SaveRecipe(*rec)
	}
	l.event("local.test", map[string]any{"slug": t.Slug, "status": r.Status, "why": r.Why, "tools": r.Tools, "calls": r.Calls.Made, "right": r.Calls.Right, "ms": l.now().Sub(began).Milliseconds()})
}

// testing goes round the list until the harness stops.
func (l *locals) testing(ctx context.Context, list string) {
	var wg sync.WaitGroup
	defer wg.Wait()
	lanes := make(chan struct{}, localAtOnce)
	for ctx.Err() == nil {
		f, _, err := targets.Load(list)
		if err != nil || len(f.Local) == 0 {
			l.wait(ctx, 5*time.Minute)
			continue
		}
		if !l.walls(ctx) {
			l.wait(ctx, time.Hour)
			continue
		}
		latest := l.store.Latest()
		ran := 0
		for _, i := range rand.Perm(len(f.Local)) { // so the same few aren't always last
			t := f.Local[i]
			r, had := latest[t.Slug]
			if ctx.Err() != nil || !l.due(ctx, t, r, had) {
				continue
			}
			for ctx.Err() == nil && (l.free() < localFloor || l.timing()) {
				l.wait(ctx, 10*time.Second)
			}
			lanes <- struct{}{}
			if ctx.Err() != nil || !l.take(t.Slug) {
				<-lanes
				continue
			}
			ran++
			wg.Add(1)
			go func() {
				defer func() { <-lanes; wg.Done() }()
				l.test(ctx, t)
			}()
		}
		wg.Wait()
		if ran > 0 {
			l.lab.Reg.Forget()
		}
		l.lab.Reg.Sweep(l.now().Add(-localKeep))
		l.wait(ctx, localSpeed)
	}
}

// timing says whether something on the machine is being measured, as the spare cores' work waits for too.
func (l *locals) timing() bool {
	s, ok := journal.LoadSpare(l.state)
	return ok && s.Held
}

// localCmd prints how the servers that run on their user's machine have done.
//
//	anchor-lab local                 every server's latest test, in a line
//	anchor-lab local -slug <slug>    one, with how its starts went in its own words, and its recipe
func localCmd(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("local", flag.ExitOnError)
	state := fs.String("state", defaultState, "the lab's state")
	slug := fs.String("slug", "", "one server, with what it printed and its recipe")
	asJSON := fs.Bool("json", false, "the latest results as JSON")
	fs.Parse(args)
	store := local.In(*state)
	latest := store.Latest()
	if *slug != "" {
		r, ok := latest[*slug]
		if !ok {
			return fmt.Errorf("no test of %q yet", *slug)
		}
		n, _ := store.LoadNote(*slug)
		b, _ := json.MarshalIndent(map[string]any{"result": r, "note": n, "recipe": store.LoadRecipe(*slug)}, "", "  ")
		fmt.Fprintln(w, plain.Text(string(b)))
		return nil
	}
	if *asJSON {
		return json.NewEncoder(w).Encode(latest)
	}
	f, _, _ := targets.Load(filepath.Join(*state, "inbox", "targets.json"))
	switch v := store.LoadWalls(); {
	case v.At.IsZero():
		fmt.Fprintln(w, "the pens' walls haven't been tried yet, so nothing is run")
	case !v.Stand():
		fmt.Fprintf(w, "NOTHING IS RUN: the pens' walls don't stand (%s)\n", ago(time.Now(), v.At))
		for _, x := range v.Wrong {
			fmt.Fprintf(w, "  %s\n", plain.Line(x))
		}
		if v.Error != "" {
			fmt.Fprintf(w, "  %s\n", plain.Line(v.Error))
		}
	default:
		fmt.Fprintf(w, "the pens' walls stand, tried %s\n", ago(time.Now(), v.At))
	}
	fmt.Fprintf(w, "%d of %s tested\n\n", len(latest), plural(len(f.Local), "server"))
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  listing\tversion\tfound\ttools\tstart\tmemory\tcalls\tright\toffline\tfailed\tkeys opened")
	for _, t := range f.Local {
		r, ok := latest[t.Slug]
		if !ok {
			continue
		}
		c := r.Calls
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%d\t%d ms\t%d MB\t%d\t%d\t%d\t%d\t%s\n", r.Slug, r.Version, strings.TrimSpace(r.Status+" "+r.Why), r.Tools, r.StartMs, r.RSS>>20,
			c.Made, c.Right, c.Offline, c.Failed+c.Differs+c.Silent+c.Crashed, strings.Join(r.Opened, " "))
	}
	return tw.Flush()
}
