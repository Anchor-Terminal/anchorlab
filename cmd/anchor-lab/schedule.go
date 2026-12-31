package main

import (
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Anchor-Terminal/anchorlab/agent"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// When a server is tested again goes by what its last test found (DESIGN.md, "A server is tested
// again by what its last test found"). -retest is the longest any test stands, and twice that once every
// tool answers and the daily round sees them all still working.
const (
	againShort  = 24 * time.Hour     // something didn't answer: the site scores every try of the last 30 days, and a low score needs a second day
	againFull   = 3 * 24 * time.Hour // every tool answered
	againBroken = time.Hour          // the box failed under the test, so there's no result
	againIdle   = 20 * time.Hour     // with nothing due, a server is tested early once its last test is this old
	settledAt   = 3                  // tests in a row with the same tools answering, on two days or more, and the next says the same nine times in ten
	settledAll  = 2                  // the same where every tool answered: there's no tool left for another test to find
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

// lockedAsk is the longest a server that has always wanted a key goes without a model looking at it. The
// site scores the last 30 days, so a tool that opened where the calls don't look is found inside them.
// Until it has looked on two days that's a week: one test in fifty finds something after a single one that
// wanted a key for everything.
const (
	lockedAsk  = 28 * 24 * time.Hour
	lockedSoon = 7 * 24 * time.Hour
)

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

	answered string    // the tools that answered, by name
	same     int       // tests in a row, this one included, that found the same tools answering
	since    time.Time // when the first of those ended

	keyed int       // tests in a row, this one included, where every call wanted a key we don't have
	first time.Time // when the first of those ended
	asked time.Time // when the model last wrote programs for it
	eyed  int       // the days it did, of those tests that wanted a key
	idle  bool      // no model was needed: every tool is settled for now
}

// settled says the last few tests agree, so another one soon would only say it again.
func (l lastTest) settled() bool {
	enough := settledAt
	if l.found == foundAll {
		enough = settledAll
	}
	return l.same >= enough && day(l.since) != day(l.ended)
}

// vouched says the daily round does the model's work for it: its tests agree, and the calls that worked
// in the last one have been made again since, with no model, and all still work.
func (l lastTest) vouched(c journal.Check) bool {
	return l.settled() && c.At.After(l.ended) && c.Status == "ok" && c.Repeated > 0 && !c.Changed
}

// last is a server's last test, with this model or before any model was asked, and its latest check.
func (s *schedule) last(slug, model string) (l lastTest, c journal.Check) {
	l = s.by[[2]string{slug, model}]
	if a := s.any[slug]; a.ended.After(l.ended) {
		l = a
	}
	if s.check != nil {
		c = s.check(slug)
	}
	return l, c
}

// answeredBy is the names of the tools that answered, in order.
func answeredBy(r journal.Result) string {
	var names []string
	for _, t := range r.PerTool {
		if t.OK > 0 {
			names = append(names, t.Name)
		}
	}
	sort.Strings(names)
	return strings.Join(names, "\n")
}

// schedule is when each server was last tested with each model, and what that found. Switching the
// model tests every server again, filed under the new one.
type schedule struct {
	mu     sync.Mutex    // for everything under it: several tests go on at once
	most   time.Duration // the longest a test stands
	by     map[[2]string]lastTest
	any    map[string]lastTest             // tests that ended before a model was asked, which stand for every model
	open   map[string]bool                 // servers a tool of which has ever answered, whichever model asked
	broken map[string]time.Time            // when the box last failed under a server's test
	tools  map[[2]string]toolsPast         // what each model has settled about each tool of a server
	check  func(slug string) journal.Check // its latest check in the daily round (daily.go), nil for none
}

func newSchedule(most time.Duration) *schedule {
	return &schedule{most: most, by: map[[2]string]lastTest{}, any: map[string]lastTest{}, open: map[string]bool{}, broken: map[string]time.Time{}, tools: map[[2]string]toolsPast{}}
}

// toolsPast is what a model's tests of a server say about each of its tools, as long as the server
// lists the same ones and is called the same way, with a key or without.
type toolsPast struct {
	schemas int // the size of the list, which changes when a tool or what's said about it does
	keyed   bool
	by      map[string]agent.Past
}

// remember adds a test to what's known of the server's tools.
func (s *schedule) remember(r journal.Result) {
	k := [2]string{r.Slug, r.Model}
	p := s.tools[k]
	if p.by == nil || p.schemas != r.SchemaBytes || p.keyed != r.Key {
		p = toolsPast{schemas: r.SchemaBytes, keyed: r.Key}
	}
	by := make(map[string]agent.Past, len(r.PerTool)) // a new map, since a test may be reading the old one
	for name, was := range p.by {
		by[name] = was
	}
	for _, t := range r.PerTool {
		by[t.Name] = by[t.Name].Add(t, r.Ended)
	}
	p.by = by
	s.tools[k] = p
}

// past is what's known of a server's tools for a test with this model, called with a key or without.
func (s *schedule) past(slug, model string, keyed bool) map[string]agent.Past {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.tools[[2]string{slug, model}]
	if p.keyed != keyed {
		return nil
	}
	return p.by
}

// note takes a result as it was written. A connection that went on to be explored says nothing: the
// explore after it does.
func (s *schedule) note(r journal.Result) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := lastTest{ended: r.Ended, found: whatFound(r), shut: r.Task == "connect" && r.Status != "ok",
		answered: answeredBy(r), same: 1, since: r.Ended}
	if r.Task == "explore" {
		if r.ToolsOK > 0 {
			s.open[r.Slug] = true
		}
		if r.Turns > 0 {
			t.asked = r.Ended
		}
		t.idle = r.Turns == 0 && r.Kept+r.Left > 0
		if r.Status == "auth" && !r.Key {
			t.keyed, t.first = 1, r.Ended
			if r.Turns > 0 {
				t.eyed = 1
			}
		}
		s.remember(r)
	}
	follow := func(before lastTest) lastTest {
		if t.keyed > 0 && before.keyed > 0 {
			if t.eyed == 0 || day(before.asked) == day(t.asked) {
				t.eyed = max(before.eyed, t.eyed)
			} else {
				t.eyed += before.eyed
			}
		}
		if t.asked.IsZero() {
			t.asked = before.asked
		}
		if t.keyed > 0 && before.keyed > 0 {
			t.keyed, t.first = before.keyed+1, before.first
		}
		if t.found == foundNone && before.found == foundNone && !before.ended.IsZero() {
			t.agreed = before.agreed || day(before.ended) != day(t.ended)
		}
		if t.found == before.found && t.answered == before.answered && !before.ended.IsZero() {
			t.same, t.since = before.same+1, before.since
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

// broke notes that the box failed under a server's test.
func (s *schedule) broke(slug string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.broken[slug] = at
}

// dueAt is when a server's next test with a model is due, the zero time for one never tested.
func (s *schedule) dueAt(t targets.Target, model string) time.Time {
	last, c := s.last(t.Slug, model)
	var at time.Time
	if !last.ended.IsZero() {
		same := last.vouched(c)
		stands := s.most
		switch {
		case last.found == foundAll && same: // the model has nothing to add until a call errors
		case t.Index: // not reviewed, so no score waits on it
		case last.found == foundSome && same:
		case last.found == foundSome, last.found == foundNone && !last.agreed:
			stands = againShort
		case last.found == foundAll:
			stands = againFull
		}
		at = last.ended.Add(min(stands, s.most))
		if last.found == foundAll && same {
			// twice as long, so the 30 days the site scores always hold two tests, and only while the
			// round keeps looking: one that stopped vouches for no longer than a test stands
			at = last.ended.Add(2 * s.most)
			if till := c.At.Add(s.most); till.Before(at) {
				at = till
			}
		}
		// the daily round found something the last test didn't see: it's back, or a call that
		// worked doesn't any more, or its tools changed
		if c.At.After(last.ended) && c.At.Before(at) && (c.Changed || (last.shut && c.Status == "ok")) {
			at = c.At
		}
	}
	if b, ok := s.broken[t.Slug]; ok && b.Add(againBroken).After(at) {
		at = b.Add(againBroken)
	}
	return at
}

// locked says a server's next test can ask it with no model whether it still wants a key: it did for every
// call of its last test, no tool of it has ever answered, and the model has looked at it lately, which is
// a week until it has on two days and four weeks after that.
func (s *schedule) locked(slug, model string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.by[[2]string{slug, model}]
	look := lockedSoon
	if l.eyed >= 2 {
		look = lockedAsk
	}
	return l.keyed > 0 && !s.open[slug] && now.Sub(l.asked) < look
}

// due is the servers to test now, in order: the reviewed listings before the index, and in each the
// one that has waited longest first, a server never tested before any other.
func (s *schedule) due(list []targets.Target, model string, now time.Time) []targets.Target {
	s.mu.Lock()
	defer s.mu.Unlock()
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
// waits its week, since asking again changes nothing until the daily round finds it changed, and so
// does one the round vouches for, or whose last test left the model nothing to do: it would only be the
// round's calls once more.
func (s *schedule) early(list []targets.Target, model string, now time.Time) (targets.Target, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best targets.Target
	var bestAt time.Time
	have := false
	for _, t := range list {
		last, c := s.last(t.Slug, model)
		if last.ended.IsZero() || last.found == foundNone || last.found == foundNothing || now.Sub(last.ended) < againIdle || last.idle || last.vouched(c) {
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
