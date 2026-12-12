package stats

// The box's count of the pictures it has judged for the site (DESIGN.md, "The box counts what it
// judged"): how many it passed, how many it refused and by which rules, and how many it was asked
// about and gave no verdict on. Counts and the rules' fixed names, and nothing about any one
// picture: no name, no score, no time of its own.
//
// The counts are kept in one small file in the directory systemd gives this service
// (StateDirectory= in its unit), so they outlive a restart, which every deploy is. Without that
// directory, as when the service is run by hand, they're kept in memory and start again with it.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/Anchor-Terminal/anchorlab/judge"
)

const (
	// JudgedDays is how many days the stats carry, the latest with any picture in them.
	JudgedDays    = 30
	judgedKept    = 400 // days kept one by one; older ones are added up
	judgedFile    = "judged.json"
	judgedVersion = "anchor-lab-judged/1"
)

// Judged is the count as the stats carry it, in `judged`.
type Judged struct {
	Since  time.Time      `json:"since"`           // when the counting began
	Last   time.Time      `json:"last"`            // the latest picture asked about, zero when there's been none
	OK     int            `json:"ok"`              // pictures passed
	No     int            `json:"no"`              // pictures refused
	Failed int            `json:"failed"`          // asked about with no verdict: the model down, or not answering yes or no
	Ms     int64          `json:"ms"`              // what the verdicts took, added up: over ok and no for the average
	Flags  map[string]int `json:"flags,omitempty"` // refusals by rule, by the rules' fixed names; a picture counts for each rule it broke
	Days   []JudgedDay    `json:"days"`            // the latest JudgedDays days with any, oldest first
}

// JudgedDay is one day's count, by the day in UTC.
type JudgedDay struct {
	Day    string `json:"day"` // 2026-12-12
	OK     int    `json:"ok"`
	No     int    `json:"no"`
	Failed int    `json:"failed"`
}

// judgedCount is what's added up, for a day or for all the days too old to keep one by one.
type judgedCount struct {
	OK     int            `json:"ok,omitempty"`
	No     int            `json:"no,omitempty"`
	Failed int            `json:"failed,omitempty"`
	Ms     int64          `json:"ms,omitempty"`
	Flags  map[string]int `json:"flags,omitempty"`
}

func (c *judgedCount) add(o *judgedCount) {
	c.OK, c.No, c.Failed, c.Ms = c.OK+o.OK, c.No+o.No, c.Failed+o.Failed, c.Ms+o.Ms
	for f, n := range o.Flags {
		if c.Flags == nil {
			c.Flags = map[string]int{}
		}
		c.Flags[f] += n
	}
}

// judgedDoc is the file.
type judgedDoc struct {
	V      string                  `json:"v"`
	Since  time.Time               `json:"since"`
	Last   time.Time               `json:"last"`
	Before judgedCount             `json:"before"`
	Days   map[string]*judgedCount `json:"days"`
}

// JudgedLedger keeps the count.
type JudgedLedger struct {
	mu   sync.Mutex
	path string // "" keeps it in memory only
	d    judgedDoc
}

// OpenJudged is the count kept in dir, read from its file when there is one. With no dir, or a
// file that isn't the count, it starts at nothing, now.
func OpenJudged(dir string, now time.Time) *JudgedLedger {
	l := &JudgedLedger{d: judgedDoc{V: judgedVersion, Since: now.UTC(), Days: map[string]*judgedCount{}}}
	if dir == "" {
		return l
	}
	l.path = filepath.Join(dir, judgedFile)
	if b, err := os.ReadFile(l.path); err == nil {
		var d judgedDoc
		if json.Unmarshal(b, &d) == nil && d.V == judgedVersion && !d.Since.IsZero() {
			if d.Days == nil {
				d.Days = map[string]*judgedCount{}
			}
			for day, c := range d.Days { // a day that isn't a day, or has nothing, isn't kept
				if _, err := time.Parse(time.DateOnly, day); err != nil || c == nil {
					delete(d.Days, day)
				}
			}
			l.d = d
		}
	}
	return l
}

// Note counts one picture the site asked about: v is the verdict, nil when there was none. The
// rules a refusal names are counted only when they're rules of a policy this box has.
func (l *JudgedLedger) Note(v *judge.Verdict, now time.Time) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	day := now.UTC().Format(time.DateOnly)
	c := l.d.Days[day]
	if c == nil {
		c = &judgedCount{}
		l.d.Days[day] = c
	}
	switch {
	case v == nil:
		c.Failed++
	case v.OK:
		c.OK++
		c.Ms += v.Millis
	default:
		c.No++
		c.Ms += v.Millis
		for _, f := range v.Flags {
			if judgedRule(f) {
				if c.Flags == nil {
					c.Flags = map[string]int{}
				}
				c.Flags[f]++
			}
		}
	}
	l.d.Last = now.UTC()
	// days too old to keep one by one are added up
	if len(l.d.Days) > judgedKept {
		days := make([]string, 0, len(l.d.Days))
		for d := range l.d.Days {
			days = append(days, d)
		}
		sort.Strings(days)
		for _, d := range days[:len(days)-judgedKept] {
			l.d.Before.add(l.d.Days[d])
			delete(l.d.Days, d)
		}
	}
	l.save()
}

// judgedRule is whether a word is a rule of one of the box's policies.
func judgedRule(flag string) bool {
	for _, p := range judge.Policies {
		for _, r := range p.Rules {
			if r.Flag == flag {
				return true
			}
		}
	}
	return false
}

// save writes the file whole, beside itself first. A count that can't be written is still counted
// in memory: the stats are worth less than the verdict.
func (l *JudgedLedger) save() {
	if l.path == "" {
		return
	}
	b, err := json.Marshal(l.d)
	if err != nil {
		return
	}
	tmp := l.path + ".new"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, l.path)
	}
}

// View is the count as the stats carry it.
func (l *JudgedLedger) View() *Judged {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	all := judgedCount{}
	all.add(&l.d.Before)
	days := make([]string, 0, len(l.d.Days))
	for d, c := range l.d.Days {
		all.add(c)
		days = append(days, d)
	}
	sort.Strings(days)
	if len(days) > JudgedDays {
		days = days[len(days)-JudgedDays:]
	}
	out := &Judged{Since: l.d.Since, Last: l.d.Last, OK: all.OK, No: all.No, Failed: all.Failed, Ms: all.Ms, Flags: all.Flags, Days: make([]JudgedDay, 0, len(days))}
	for _, d := range days {
		c := l.d.Days[d]
		out.Days = append(out.Days, JudgedDay{Day: d, OK: c.OK, No: c.No, Failed: c.Failed})
	}
	return out
}
