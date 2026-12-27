package main

import (
	"sort"
	"time"

	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// When a server is tested again goes by what its last test found (DESIGN.md, "A server is tested
// again by what its last test found"). -retest is the longest any test stands.
const (
	againShort  = 24 * time.Hour     // something didn't answer: the site scores every try of the last 30 days, and a low score needs a second day
	againFull   = 3 * 24 * time.Hour // every tool answered
	againBroken = time.Hour          // the box failed under the test, so there's no result
	againIdle   = 20 * time.Hour     // with nothing due, a server is tested early once its last test is this old
)

// found is what a test says about a server.
type found int

const (
	foundNone    found = iota // no tool answered, or the server didn't
	foundSome                 // some tools answered
	foundAll                  // every tool the lab may call answered, often enough to be timed
	foundNothing              // no tool the lab may call
)

// timedOK is how many calls that worked the site wants before it scores a server's speed.
const timedOK = 3

func whatFound(r journal.Result) found {
	callable := r.Tools - r.ToolsRefused
	switch {
	case r.Task == "connect" && r.Status == "ok" && callable <= 0:
		return foundNothing
	case r.Task == "connect" && r.Status == "ok":
		return foundAll // a lab with no model connects and no more
	case r.ToolsOK == 0:
		return foundNone
	case r.ToolsOK >= callable && r.Calls-r.Errors >= timedOK:
		return foundAll
	}
	return foundSome
}

// lastTest is a server's last test, as the schedule needs it.
type lastTest struct {
	ended  time.Time
	found  found
	agreed bool // foundNone, and so did the test before it, on another day
	shut   bool // it didn't open at all
}

// schedule is when each server was last tested with each model, and what that found. Switching the
// model tests every server again, filed under the new one.
type schedule struct {
	most   time.Duration // the longest a test stands
	by     map[[2]string]lastTest
	any    map[string]lastTest             // tests that ended before a model was asked, which stand for every model
	broken map[string]time.Time            // when the box last failed under a server's test
	check  func(slug string) journal.Check // its latest check in the daily round (daily.go), nil for none
}

func newSchedule(most time.Duration) *schedule {
	return &schedule{most: most, by: map[[2]string]lastTest{}, any: map[string]lastTest{}, broken: map[string]time.Time{}}
}

// note takes a result as it was written. A connection that went on to be explored says nothing: the
// explore after it does.
func (s *schedule) note(r journal.Result) {
	t := lastTest{ended: r.Ended, found: whatFound(r), shut: r.Task == "connect" && r.Status != "ok"}
	follow := func(before lastTest) lastTest {
		if t.found == foundNone && before.found == foundNone && !before.ended.IsZero() {
			t.agreed = before.agreed || day(before.ended) != day(t.ended)
		}
		return t
	}
	if r.Task == "connect" && (t.found == foundNone || t.found == foundNothing) {
		if before := s.any[r.Slug]; !before.ended.After(r.Ended) {
			s.any[r.Slug] = follow(before)
		}
		return
	}
	k := [2]string{r.Slug, r.Model}
	if before := s.by[k]; !before.ended.After(r.Ended) {
		s.by[k] = follow(before)
	}
}

func day(t time.Time) string { return t.UTC().Format("2006-01-02") }

// dueAt is when a server's next test with a model is due, the zero time for one never tested.
func (s *schedule) dueAt(t targets.Target, model string) time.Time {
	last := s.by[[2]string{t.Slug, model}]
	if a := s.any[t.Slug]; a.ended.After(last.ended) {
		last = a
	}
	var at time.Time
	if !last.ended.IsZero() {
		stands := s.most
		switch {
		case t.Index: // not reviewed, so no score waits on it
		case last.found == foundSome, last.found == foundNone && !last.agreed:
			stands = againShort
		case last.found == foundAll:
			stands = againFull
		}
		at = last.ended.Add(min(stands, s.most))
		if s.check != nil {
			// the daily round found something the last test didn't see: it's back, or a call that
			// worked doesn't any more, or its tools changed
			if c := s.check(t.Slug); c.At.After(last.ended) && c.At.Before(at) && (c.Changed || (last.shut && c.Status == "ok")) {
				at = c.At
			}
		}
	}
	if b, ok := s.broken[t.Slug]; ok && b.Add(againBroken).After(at) {
		at = b.Add(againBroken)
	}
	return at
}

// due is the servers to test now, in order: the reviewed listings before the index, and in each the
// one that has waited longest first, a server never tested before any other.
func (s *schedule) due(list []targets.Target, model string, now time.Time) []targets.Target {
	type one struct {
		t  targets.Target
		at time.Time
	}
	var d []one
	for _, t := range list {
		if at := s.dueAt(t, model); !at.After(now) {
			d = append(d, one{t, at})
		}
	}
	sort.SliceStable(d, func(i, j int) bool {
		if d[i].t.Index != d[j].t.Index {
			return d[j].t.Index
		}
		return d[i].at.Before(d[j].at)
	})
	out := make([]targets.Target, len(d))
	for i := range d {
		out[i] = d[i].t
	}
	return out
}

// early is a server to test when none is due, so the lab doesn't sit idle: the one whose last test is
// oldest, an MCP server before an API, and none tested in the last 20 hours. One that never answered
// waits its week, since asking again changes nothing until the daily round finds it changed.
func (s *schedule) early(list []targets.Target, model string, now time.Time) (targets.Target, bool) {
	var best targets.Target
	var bestAt time.Time
	have := false
	for _, t := range list {
		last := s.by[[2]string{t.Slug, model}]
		if a := s.any[t.Slug]; a.ended.After(last.ended) {
			last = a
		}
		if last.ended.IsZero() || last.found == foundNone || last.found == foundNothing || now.Sub(last.ended) < againIdle {
			continue
		}
		if b, ok := s.broken[t.Slug]; ok && now.Sub(b) < againBroken {
			continue
		}
		api, bestAPI := t.OpenAPI != "", best.OpenAPI != ""
		if !have || (bestAPI && !api) || (api == bestAPI && last.ended.Before(bestAt)) {
			best, bestAt, have = t, last.ended, true
		}
	}
	return best, have
}
