package main

import (
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/journal"
)

// Only a server that has wanted a key three times in a row, on two days, and never answered anyone is
// asked without the model, and never for longer than four weeks.
func TestScheduleLocked(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	const d = 24 * time.Hour
	auth := func(at time.Duration, turns int) journal.Result {
		return journal.Result{Slug: "s", Task: "explore", Model: "m", Status: "auth", Outcome: "none", Ended: t0.Add(at), Tools: 5, Calls: 2, Errors: 2, Turns: turns}
	}
	with := func(r journal.Result, f func(*journal.Result)) journal.Result { f(&r); return r }
	answered := func(r *journal.Result) { r.Status, r.Outcome, r.ToolsOK = "ok", "partial", 2 }
	for _, c := range []struct {
		what string
		runs []journal.Result
		now  time.Duration
		want bool
	}{
		{"never tested", nil, 0, false},
		{"twice", []journal.Result{auth(0, 2), auth(d, 2)}, 2 * d, false},
		{"three times in a day", []journal.Result{auth(0, 2), auth(time.Hour, 2), auth(2*time.Hour, 2)}, d, false},
		{"three times on two days", []journal.Result{auth(0, 2), auth(d, 2), auth(8*d, 2)}, 15 * d, true},
		{"it answered once, long ago", []journal.Result{with(auth(0, 2), answered), auth(d, 2), auth(2*d, 2), auth(9*d, 2)}, 16 * d, false},
		{"it answered another model", []journal.Result{auth(0, 2), auth(d, 2), auth(8*d, 2), with(auth(9*d, 2), func(r *journal.Result) { answered(r); r.Model = "other" })}, 15 * d, false},
		{"every tool failed some other way in between", []journal.Result{auth(0, 2), auth(d, 2), with(auth(2*d, 2), func(r *journal.Result) { r.Status, r.Outcome = "ok", "failure" }), auth(3*d, 2)}, 10 * d, false},
		{"a key we had was turned down", []journal.Result{auth(0, 2), auth(d, 2), with(auth(8*d, 2), func(r *journal.Result) { r.Key = true })}, 15 * d, false},
		{"asked without the model since", []journal.Result{auth(0, 2), auth(d, 2), auth(8*d, 2), auth(15*d, 0), auth(22*d, 0), auth(29*d, 0)}, 35 * d, true},
		{"the model hasn't looked for four weeks", []journal.Result{auth(0, 2), auth(d, 2), auth(8*d, 2), auth(15*d, 0), auth(22*d, 0), auth(29*d, 0)}, 36 * d, false},
	} {
		s := newSchedule(7 * d)
		for _, r := range c.runs {
			s.note(r)
		}
		if got := s.locked("s", "m", t0.Add(c.now)); got != c.want {
			t.Errorf("%s: %v, want %v", c.what, got, c.want)
		}
	}
}
