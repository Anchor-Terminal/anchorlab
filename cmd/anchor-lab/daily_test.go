package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/agent"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// The round: every server once, an API like the rest, one after another, never on a host the model is
// testing. When the list is done it starts again, but no server is checked twice within -daily. A restart
// carries on, and each round's time is kept.
func TestDailyRound(t *testing.T) {
	state := t.TempDir()
	j, err := journal.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	now := start
	servers := func(n int) (list []targets.Target) {
		for i := range n - 1 {
			list = append(list, targets.Target{Slug: fmt.Sprintf("s%d", i), URL: fmt.Sprintf("https://h%d.example/mcp", i)})
		}
		return append(list, targets.Target{Slug: "api", URL: "https://api.example", OpenAPI: "https://api.example/openapi.json"})
	}
	list := servers(700)
	h := newHosts()
	h.take("h3.example") // the model is on it
	seen := map[string]int{}
	at := map[string]time.Time{}
	fresh := func() *daily {
		d := newDaily(state, dailyEvery, h, agent.Options{Journal: j})
		d.now = func() time.Time { return now }
		d.check = func(_ context.Context, t2 targets.Target) (journal.Check, bool) {
			if last := at[t2.Slug]; !last.IsZero() && now.Sub(last) < dailyEvery {
				t.Errorf("%s was checked again after %v", t2.Slug, now.Sub(last))
			}
			seen[t2.Slug]++
			now = now.Add(12 * time.Second)
			at[t2.Slug] = now
			return journal.Check{At: now, Status: "ok", Ms: 12000}, true
		}
		return d
	}
	d := fresh()
	until := func(end time.Time) {
		for now.Before(end) {
			now = now.Add(d.step(context.Background(), list))
		}
	}
	// 700 servers at 14 seconds each is 2 hours 43 minutes, and the next round waits for 6 hours
	until(start.Add(90 * time.Minute))
	d = fresh() // the harness started again
	h.give("h3.example")
	until(start.Add(5 * time.Hour))
	if len(seen) != 700 || seen["api"] != 1 || seen["s0"] != 1 {
		t.Errorf("%d of 700 servers in the round, the API %d times, the first %d", len(seen), seen["api"], seen["s0"])
	}
	r := journal.Rounds(state)
	if len(r) != 1 || r[0].Servers != 700 || r[0].CheckMs != 700*12000 || !r[0].Started.Equal(start) {
		t.Fatalf("the rounds kept: %+v", r)
	}
	if took := r[0].Ended.Sub(r[0].Started); took < 160*time.Minute || took > 170*time.Minute {
		t.Errorf("the round took %v", took)
	}
	until(start.Add(24 * time.Hour))
	if n := seen["s0"]; n != 4 {
		t.Errorf("a server was checked %d times in the day, not 4", n)
	}
	if got := journal.Checks(state); len(got) != 700 {
		t.Errorf("%d checks kept", len(got))
	}

	// a list that takes longer than -daily: the next round starts as soon as this one is done
	list = servers(1600) // 6 hours 13 minutes
	from := now
	idle := time.Duration(0)
	for now.Before(from.Add(20 * time.Hour)) {
		w := d.step(context.Background(), list)
		if now.Sub(from) > 7*time.Hour { // once the longer list has been round
			idle = max(idle, w)
		}
		now = now.Add(w)
	}
	if idle > dailyLeast {
		t.Errorf("with a round longer than -daily it still waited %v", idle)
	}
}

// Eight servers in a row that can't be reached is our own line, so the round waits, and a check the
// harness's stop cut short isn't kept.
func TestDailyRoundHolds(t *testing.T) {
	d := newDaily(t.TempDir(), 24*time.Hour, newHosts(), agent.Options{})
	var list []targets.Target
	for i := range 2 * dailyDown {
		list = append(list, targets.Target{Slug: fmt.Sprintf("s%d", i), URL: fmt.Sprintf("https://h%d.example/mcp", i)})
	}
	d.check = func(context.Context, targets.Target) (journal.Check, bool) { return journal.Check{}, false }
	d.step(context.Background(), list)
	if len(d.last) != 0 {
		t.Error("a check cut short was kept")
	}
	d.check = func(context.Context, targets.Target) (journal.Check, bool) {
		return journal.Check{At: time.Now(), Status: "unreachable"}, true
	}
	var w time.Duration
	for range dailyDown {
		w = d.step(context.Background(), list)
	}
	if w != dailyHold {
		t.Errorf("after %d in a row it waits %v", dailyDown, w)
	}
}

// What the daily round finds brings a server's next test forward, and with nothing due the lab tests
// the one that has waited longest.
func TestScheduleKeepsBusy(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	run := func(slug string, ended time.Time, ok int) journal.Result {
		return journal.Result{Slug: slug, Task: "explore", Model: "m", Status: "ok", Ended: ended, Tools: 3, ToolsOK: ok, Calls: 9}
	}
	checks := map[string]journal.Check{}
	s := newSchedule(7 * 24 * time.Hour)
	s.check = func(slug string) journal.Check { return checks[slug] }
	s.note(run("full", t0, 3))
	s.note(journal.Result{Slug: "gone", Task: "connect", Status: "unreachable", Ended: t0})
	s.note(journal.Result{Slug: "gone", Task: "connect", Status: "unreachable", Ended: t0.Add(25 * time.Hour)})
	full, gone := targets.Target{Slug: "full"}, targets.Target{Slug: "gone"}

	later := t0.Add(26 * time.Hour)
	checks["full"] = journal.Check{At: later, Status: "ok", Repeated: 3, Worked: 3}
	checks["gone"] = journal.Check{At: later, Status: "unreachable"}
	if at := s.dueAt(full, "m"); !at.Equal(t0.Add(againFull)) {
		t.Errorf("a check that found nothing moved the test to %v", at)
	}
	if at := s.dueAt(gone, "m"); !at.Equal(t0.Add(25*time.Hour + 7*24*time.Hour)) {
		t.Errorf("one that's still down is due %v", at)
	}
	checks["full"] = journal.Check{At: later, Status: "ok", Repeated: 3, Worked: 2, Changed: true}
	checks["gone"] = journal.Check{At: later, Status: "ok", Tools: 4}
	for _, x := range []targets.Target{full, gone} {
		if at := s.dueAt(x, "m"); !at.Equal(later) {
			t.Errorf("%s is due %v, want when the check found it, %v", x.Slug, at, later)
		}
	}
	s.note(run("full", later.Add(time.Hour), 3))
	if at := s.dueAt(full, "m"); !at.Equal(later.Add(time.Hour + againFull)) {
		t.Errorf("tested since, and still due %v for the same check", at)
	}

	s = newSchedule(7 * 24 * time.Hour)
	now := t0.Add(48 * time.Hour)
	s.note(run("api", now.Add(-47*time.Hour), 3))
	s.note(run("older", now.Add(-40*time.Hour), 3))
	s.note(run("newer", now.Add(-30*time.Hour), 3))
	s.note(run("fresh", now.Add(-10*time.Hour), 3))
	s.note(run("never-answers", now.Add(-47*time.Hour), 0))
	list := []targets.Target{{Slug: "api", OpenAPI: "https://x.example/o.json"}, {Slug: "fresh"}, {Slug: "newer"}, {Slug: "older"}, {Slug: "never-answers"}}
	for _, want := range []string{"older", "newer", "api", ""} {
		x, ok := s.early(list, "m", now)
		if x.Slug != want || ok != (want != "") {
			t.Fatalf("early: %q, want %q", x.Slug, want)
		}
		s.note(run(want, now, 3))
	}
}

// The round makes itself a new list once a day, tries again in an hour when the site didn't answer, and
// keeps the old one when the new one is far too short.
func TestDailyList(t *testing.T) {
	state := t.TempDir()
	os.MkdirAll(filepath.Join(state, "inbox"), 0o755)
	path := filepath.Join(state, "inbox", "targets.json")
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	file := func(n int, made time.Time) targets.File {
		f := targets.File{V: targets.Version, Made: made}
		for i := range n {
			f.Targets = append(f.Targets, targets.Target{Slug: fmt.Sprintf("s%d", i), Name: "S", URL: fmt.Sprintf("https://h%d.example/mcp", i)})
		}
		return f
	}
	if err := writeList(state, file(10, now.Add(-19*time.Hour))); err != nil {
		t.Fatal(err)
	}
	asked, next, fail := 0, 12, error(nil)
	d := newDaily(state, 24*time.Hour, newHosts(), agent.Options{})
	d.now = func() time.Time { return now }
	var events []string
	d.event = func(ev string, _ map[string]any) { events = append(events, ev) }
	d.list = func() (targets.File, error) { asked++; return file(next, now), fail }
	step := func(wantAsked, wantLen int) {
		t.Helper()
		f, _, err := targets.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		d.refresh(context.Background(), f)
		if f, _, err = targets.Load(path); err != nil || asked != wantAsked || len(f.Targets) != wantLen {
			t.Errorf("asked %d times, want %d; the list has %d, want %d (%v)", asked, wantAsked, len(f.Targets), wantLen, err)
		}
	}
	step(0, 10) // 19 hours old
	now, fail = now.Add(2*time.Hour), errors.New("the site is away")
	step(1, 10)
	step(1, 10) // not again within the hour
	now, fail = now.Add(time.Hour), nil
	next = 3
	step(2, 10) // far too short
	now, next = now.Add(time.Hour), 12
	step(3, 12)
	now = now.Add(time.Hour)
	step(3, 12)
	if got := strings.Join(events, " "); got != "targets.failed targets.failed targets.made" {
		t.Errorf("events: %s", got)
	}
}

// Several checks go on at once, each server is checked once, no host is asked by two of them, and when
// our own line is down they all wait.
func TestDailyRoundAtOnce(t *testing.T) {
	state := inbox(t)
	j, err := journal.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	var f targets.File
	for i := range 120 { // two to a host
		f.Targets = append(f.Targets, targets.Target{Slug: fmt.Sprintf("s%d", i), Name: "S", URL: fmt.Sprintf("https://h%d.example/%d", i/2, i)})
	}
	if err := writeList(state, targets.File{V: targets.Version, Made: time.Now(), Targets: f.Targets}); err != nil {
		t.Fatal(err)
	}
	d := newDaily(state, dailyEvery, newHosts(), agent.Options{Journal: j})
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	d.wait = func(ctx context.Context, w time.Duration) { sleep(ctx, min(w, 5*time.Millisecond)) }
	var mu sync.Mutex
	on, most, seen := map[string]int{}, 0, map[string]int{}
	status := "ok"
	d.check = func(_ context.Context, x targets.Target) (journal.Check, bool) {
		mu.Lock()
		on[hostOf(x)]++
		if on[hostOf(x)] > 1 {
			t.Errorf("two checks at once of %s", hostOf(x))
		}
		seen[x.Slug]++
		n := 0
		for _, k := range on {
			n += k
		}
		most = max(most, n)
		if len(seen) == 120 {
			stop()
		}
		s := status
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		on[hostOf(x)]--
		mu.Unlock()
		return journal.Check{At: time.Now(), Status: s, Ms: 5}, true
	}
	list := filepath.Join(state, "inbox", "targets.json")
	d.run(ctx, list)
	for slug, n := range seen {
		if n != 1 {
			t.Errorf("%s was checked %d times", slug, n)
		}
	}
	if len(seen) != 120 || most < dailyAtOnce/2 || most > dailyAtOnce {
		t.Errorf("%d of 120 servers, %d at once at most", len(seen), most)
	}

	down := newDaily(t.TempDir(), dailyEvery, newHosts(), agent.Options{Journal: j})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	seen, status = map[string]int{}, "unreachable"
	down.wait, down.check = d.wait, d.check
	down.run(ctx, list)
	if len(seen) < dailyDown || len(seen) > dailyDown+dailyAtOnce {
		t.Errorf("%d servers were asked while nothing could be reached", len(seen))
	}
}

// A server that falls due between two looks at the clock was marked as in use and then left for later, so its
// mark was never taken off: no round checked it again, and the model's tests waited for its host for good.
func TestDailyLeavesNoHostInUse(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	h := newHosts()
	d := newDaily(t.TempDir(), dailyEvery, h, agent.Options{})
	d.event = func(string, map[string]any) {}
	d.now = func() time.Time { now = now.Add(10 * time.Millisecond); return now } // as time goes by between two lines
	checked := 0
	d.check = func(context.Context, targets.Target) (journal.Check, bool) {
		checked++
		return journal.Check{At: now, Status: "ok"}, true
	}
	x := targets.Target{Slug: "x", URL: "https://x.example/mcp"}
	d.last["x"] = journal.Check{At: now.Add(15*time.Millisecond - dailyEvery)} // due between the first look and the second
	for range 3 {
		d.step(context.Background(), []targets.Target{x})
		if h.busy("x.example") {
			t.Fatal("nobody is checking it and its host is in use")
		}
	}
	if checked != 1 {
		t.Errorf("checked %d times", checked)
	}
}
