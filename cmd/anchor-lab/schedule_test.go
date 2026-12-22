package main

import (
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
