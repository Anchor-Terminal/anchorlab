package main

import (
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

func TestSchedule(t *testing.T) {
	const week = 7 * 24 * time.Hour
	t0 := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	explore := func(slug string, at time.Time, tools, refused, ok, calls, errs int) journal.Result {
		return journal.Result{Slug: slug, Task: "explore", Model: "m", Status: "ok", Ended: at, Tools: tools, ToolsRefused: refused, ToolsOK: ok, Calls: calls, Errors: errs}
	}
	connect := func(slug string, at time.Time, status string, tools, refused int) journal.Result {
		return journal.Result{Slug: slug, Task: "connect", Status: status, Ended: at, Tools: tools, ToolsRefused: refused}
	}
	day1 := t0.Add(25 * time.Hour)
	for _, c := range []struct {
		what  string
		index bool
		runs  []journal.Result
		want  time.Time
	}{
		{"never tested", false, nil, time.Time{}},
		{"every tool answered", false, []journal.Result{connect("s", t0, "ok", 4, 1), explore("s", t0, 4, 1, 3, 9, 0)}, t0.Add(3 * 24 * time.Hour)},
		{"every tool answered, too few times to be timed", false, []journal.Result{explore("s", t0, 2, 0, 2, 2, 0)}, t0.Add(24 * time.Hour)},
		{"some tools answered", false, []journal.Result{explore("s", t0, 4, 0, 3, 9, 4)}, t0.Add(24 * time.Hour)},
		{"none answered, once", false, []journal.Result{explore("s", t0, 4, 0, 0, 9, 9)}, t0.Add(24 * time.Hour)},
		{"none answered, twice in a day", false, []journal.Result{explore("s", t0, 4, 0, 0, 9, 9), explore("s", t0.Add(time.Hour), 4, 0, 0, 9, 9)}, t0.Add(25 * time.Hour)},
		{"none answered, on two days", false, []journal.Result{explore("s", t0, 4, 0, 0, 9, 9), explore("s", day1, 4, 0, 0, 9, 9)}, day1.Add(week)},
		{"answered again after two days of none", false, []journal.Result{explore("s", t0, 4, 0, 0, 9, 9), explore("s", day1, 4, 0, 0, 9, 9), explore("s", day1.Add(week), 4, 0, 1, 9, 8)}, day1.Add(week + 24*time.Hour)},
		{"didn't connect", false, []journal.Result{connect("s", t0, "unreachable", 0, 0)}, t0.Add(24 * time.Hour)},
		{"didn't connect, on two days", false, []journal.Result{connect("s", t0, "auth", 0, 0), connect("s", day1, "auth", 0, 0)}, day1.Add(week)},
		{"nothing the lab may call", false, []journal.Result{connect("s", t0, "ok", 3, 3)}, t0.Add(week)},
		{"another model's test", false, []journal.Result{func() journal.Result { r := explore("s", t0, 4, 0, 4, 9, 0); r.Model = "other"; return r }()}, time.Time{}},
		{"one of the index's, some answered", true, []journal.Result{explore("s", t0, 4, 0, 3, 9, 4)}, t0.Add(week)},
	} {
		s := newSchedule(week)
		for _, r := range c.runs {
			s.note(r)
		}
		if got := s.dueAt(targets.Target{Slug: "s", Index: c.index}, "m"); !got.Equal(c.want) {
			t.Errorf("%s: due %v, want %v", c.what, got, c.want)
		}
	}

	// -retest is the longest any test stands
	s := newSchedule(12 * time.Hour)
	s.note(explore("s", t0, 4, 0, 3, 9, 4))
	if got := s.dueAt(targets.Target{Slug: "s"}, "m"); !got.Equal(t0.Add(12 * time.Hour)) {
		t.Errorf("with -retest 12h: %v", got)
	}

	// the order: reviewed before the index, never tested first, then by how long it's been due. One
	// the box failed under waits an hour, so it doesn't come straight back
	s = newSchedule(week)
	now := t0.Add(10 * 24 * time.Hour)
	s.note(explore("full", t0, 1, 0, 1, 5, 0))
	s.note(explore("some", t0, 2, 0, 1, 5, 1))
	s.note(explore("fresh", now.Add(-time.Hour), 2, 0, 1, 5, 1))
	s.broken["broken"] = now.Add(-time.Minute)
	list := []targets.Target{{Slug: "ix-new", Index: true}, {Slug: "full"}, {Slug: "broken"}, {Slug: "fresh"}, {Slug: "some"}, {Slug: "new"}}
	got := ""
	for _, x := range s.due(list, "m", now) {
		got += x.Slug + " "
	}
	if got != "new some full ix-new " {
		t.Errorf("the order: %s", got)
	}
	if d := s.due(list, "m", now.Add(time.Hour)); d[0].Slug != "new" || len(d) != 5 {
		t.Errorf("an hour later the one the box failed under is due again: %v", d)
	}
}

// A server whose last tests found the same tools answering waits longer, as long as the daily round has
// seen those calls work since: three tests where some answered, two where all did.
func TestScheduleSettled(t *testing.T) {
	const week, days = 7 * 24 * time.Hour, 24 * time.Hour
	t0 := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	// n tests a day apart of a server with the tools a, b and c, and which of them answered in each
	tests := func(apart time.Duration, answered ...string) (out []journal.Result) {
		for i, a := range answered {
			r := journal.Result{Slug: "s", Task: "explore", Model: "m", Status: "ok", Ended: t0.Add(time.Duration(i) * apart), Tools: 3, ToolsOK: len(a), Calls: 9, Errors: 9 - 3*len(a)}
			for _, name := range []string{"c", "a", "b"} { // in whatever order they were called
				one := journal.ToolResult{Name: name, Calls: 3}
				if strings.Contains(a, name) {
					one.OK = 1 + i // how often says nothing, only that it did
				}
				r.PerTool = append(r.PerTool, one)
			}
			out = append(out, r)
		}
		return out
	}
	worked := journal.Check{Status: "ok", Tools: 3, Repeated: 2, Worked: 2}
	for _, c := range []struct {
		what  string
		runs  []journal.Result
		check journal.Check
		early bool // the check was before the last test
		index bool
		want  time.Duration
	}{
		{"some answered, the same ones three times", tests(days, "ab", "ab", "ab"), worked, false, false, week},
		{"twice", tests(days, "ab", "ab"), worked, false, false, days},
		{"as many, but not the same ones", tests(days, "ab", "ab", "bc"), worked, false, false, days},
		{"three times in one day", tests(time.Hour, "ab", "ab", "ab"), worked, false, false, days},
		{"all answered twice", tests(3*days, "abc", "abc"), worked, false, false, week + time.Hour}, // as long as its one check vouches
		{"all answered once", tests(3*days, "abc"), worked, false, false, 3 * days},
		{"all answered twice in one day", tests(time.Hour, "abc", "abc"), worked, false, false, 3 * days},
		{"all answered twice, and a call errors now", tests(3*days, "abc", "abc"), journal.Check{Status: "ok", Tools: 3, Repeated: 3, Worked: 2, Changed: true}, false, false, time.Hour},
		{"all of an index server's answered twice", tests(3*days, "abc", "abc"), worked, false, true, week + time.Hour},
		{"one more tool than before", tests(days, "ab", "ab", "ab", "abc"), worked, false, false, 3 * days},
		{"none answered", tests(days, "", "", ""), worked, false, false, week},
		{"no check at all", tests(days, "ab", "ab", "ab"), journal.Check{}, true, false, days},
		{"no check since the last test", tests(days, "ab", "ab", "ab"), worked, true, false, days},
		{"a check with no calls to make again", tests(days, "ab", "ab", "ab"), journal.Check{Status: "ok", Tools: 3}, false, false, days},
		{"a check that couldn't open it", tests(days, "ab", "ab", "ab"), journal.Check{Status: "unreachable"}, false, false, days},
		{"a check that found it changed", tests(days, "ab", "ab", "ab"), journal.Check{Status: "ok", Tools: 3, Repeated: 2, Worked: 1, Changed: true}, false, false, time.Hour},
		{"one of the index's", tests(days, "ab", "ab", "ab"), worked, false, true, week},
	} {
		last := c.runs[len(c.runs)-1].Ended
		s := newSchedule(week)
		for _, r := range c.runs {
			s.note(r)
		}
		if c.check.Status != "" {
			c.check.At = last.Add(time.Hour)
			if c.early {
				c.check.At = last.Add(-time.Hour)
			}
		}
		s.check = func(string) journal.Check { return c.check }
		if got := s.dueAt(targets.Target{Slug: "s", Index: c.index}, "m").Sub(last); got != c.want {
			t.Errorf("%s: due after %v, want %v", c.what, got, c.want)
		}
		// with no daily round, as often as ever
		s.check = nil
		if got := s.dueAt(targets.Target{Slug: "s"}, "m").Sub(last); c.want == week && strings.Contains(c.what, "same ones") && got != days {
			t.Errorf("%s, with no daily round: due after %v, want a day", c.what, got)
		}
	}
}

// While the round goes on seeing every call work, the model is back after twice -retest, and a lab with
// nothing due doesn't spend the time on a server the round vouches for.
func TestScheduleLeavesItToTheRound(t *testing.T) {
	const week, days = 7 * 24 * time.Hour, 24 * time.Hour
	t0 := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	s := newSchedule(week)
	for _, at := range []time.Time{t0.Add(-3 * days), t0} {
		s.note(journal.Result{Slug: "s", Task: "explore", Model: "m", Status: "ok", Ended: at, Tools: 1, ToolsOK: 1, Calls: 5,
			PerTool: []journal.ToolResult{{Name: "a", Calls: 5, OK: 5}}})
	}
	c := journal.Check{At: t0.Add(13 * days), Status: "ok", Tools: 1, Repeated: 1, Worked: 1}
	s.check = func(string) journal.Check { return c }
	one, now := targets.Target{Slug: "s"}, t0.Add(13*days+time.Hour)
	if at := s.dueAt(one, "m"); !at.Equal(t0.Add(2 * week)) {
		t.Errorf("due %v after its last test, want 14 days", at.Sub(t0))
	}
	if x, ok := s.early([]targets.Target{one}, "m", now); ok {
		t.Errorf("%s was tested early, and the round vouches for it", x.Slug)
	}
	if at := s.dueAt(one, "another"); !at.IsZero() {
		t.Error("another model's first test waited on this one's")
	}
	c.Changed, c.Worked = true, 0
	if at := s.dueAt(one, "m"); at.After(c.At) {
		t.Errorf("a call errors and the model is due %v, want at once", at)
	}
	if _, ok := s.early([]targets.Target{one}, "m", now); !ok {
		t.Error("a server with a call that errors can't be tested early")
	}
}

// What's known of a server's tools goes with the model, the list and the key, and a server whose last test
// left the model nothing to do isn't tested early.
func TestSchedulePast(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	r := journal.Result{Slug: "s", Task: "explore", Model: "m", Status: "ok", Outcome: "partial", Ended: t0, Tools: 2, ToolsOK: 1, Calls: 4, Errors: 3, Turns: 3, SchemaBytes: 100,
		PerTool: []journal.ToolResult{{Name: "a", Calls: 1, OK: 1}, {Name: "b", Calls: 3, Errors: 3}}}
	s := newSchedule(7 * 24 * time.Hour)
	s.note(r)
	r.Ended = t0.Add(24 * time.Hour)
	s.note(r)
	p := s.past("s", "m", false)
	if !p["a"].Answered.Equal(r.Ended) || p["b"].Missed != 2 {
		t.Errorf("known: %+v", p)
	}
	if s.past("s", "m", true) != nil || s.past("s", "other", false) != nil || s.past("x", "m", false) != nil {
		t.Error("another model, a key or another server knows none of it")
	}
	list := []targets.Target{{Slug: "s"}}
	if _, ok := s.early(list, "m", t0.Add(3*24*time.Hour)); !ok {
		t.Error("a tool without an answer is worth an early test")
	}
	r.Ended, r.Turns, r.Kept, r.Left = t0.Add(3*24*time.Hour), 0, 1, 1
	r.PerTool = []journal.ToolResult{{Name: "a", Calls: 1, OK: 1, Held: journal.HeldKept}, {Name: "b", Calls: 1, Errors: 1, Held: journal.HeldLeft}}
	s.note(r)
	if _, ok := s.early(list, "m", t0.Add(5*24*time.Hour)); ok {
		t.Error("tested early with nothing for the model to do")
	}
	if p := s.past("s", "m", false); p["b"].Missed != 2 || !p["a"].Answered.Equal(t0.Add(24*time.Hour)) {
		t.Errorf("a test with no model changed what the model knows: %+v", p)
	}
	r.SchemaBytes, r.Turns = 101, 2
	r.PerTool = []journal.ToolResult{{Name: "b", Calls: 3, Errors: 3}}
	s.note(r)
	if p := s.past("s", "m", false); len(p) != 1 || p["b"].Missed != 1 {
		t.Errorf("a changed list starts again: %+v", p)
	}
}
