// Package stats is what the lab tells the site's admin page about itself: what it's testing now,
// how today has gone, its latest results and how the machine is doing. `anchor-lab stats` serves
// it over HTTP to the site's server and nobody else (DESIGN.md, "The admin page sees the
// lab").
//
// Only numbers and words from fixed lists go out, the same rule as results.ndjson: a slug, a task,
// a status, the model's name from our own config, counts and times. No tool's name or description,
// no error message, no sentence a model wrote.
package stats

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Anchor-Terminal/anchorlab/decide"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/models"
	"github.com/Anchor-Terminal/anchorlab/seal"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// Version names the format. A change to what a field means is a new version, and the site refuses
// one it doesn't know.
const Version = "anchor-lab-stats/1"

// Recent is how many of the latest results go out.
const Recent = 20

// stale is how long a run may go without an event before it isn't called current. A model's reply
// may take nearly an hour with nothing written meanwhile: the harness gives a reply time for its
// whole token budget at the box's slowest speed (replyTimeout in cmd/anchor-lab).
const stale = 60 * time.Minute

// Stats is the whole answer.
type Stats struct {
	V         string    `json:"v"`
	At        time.Time `json:"at"`
	Harness   string    `json:"harness"`
	Model     string    `json:"model"`             // ANCHOR_LAB_MODEL, "" when only connect runs
	ModelUp   *bool     `json:"modelUp,omitempty"` // the model's server answered /health; nil when there's no model
	LastEvent time.Time `json:"lastEvent,omitempty"`
	Started   time.Time `json:"harnessStarted,omitempty"` // the harness's last start today
	Targets   int       `json:"targets"`
	Current   *Current  `json:"current,omitempty"`
	// Beside are the other tests going on at once with Current, the newest first, on a box that runs several
	Beside []Current `json:"beside,omitempty"`
	// Pace is how many tests go on at once with a model and what was measured to say so, nil on a box
	// that hasn't measured
	Pace       *Pace  `json:"pace,omitempty"`
	Spare      *Spare `json:"spare,omitempty"`      // what the spare cores do, nil when their service hasn't run
	Benching   string `json:"benching,omitempty"`   // the model the harness is benching now, asked for through the inbox
	Evaluating string `json:"evaluating,omitempty"` // the model the harness is evaluating now (package eval)
	Deciding   string `json:"deciding,omitempty"`   // the decision model going through the ask set now
	// PausedUntil is when a pause asked for in the inbox ends (journal.Pause), zero when there's none
	PausedUntil time.Time `json:"pausedUntil,omitempty"`
	// Progress is how far the evaluation in progress has got, nil when there's none
	Progress *Progress `json:"progress,omitempty"`
	// DecideProgress is how far Deciding has got, nil when there's none
	DecideProgress *DecideProgress `json:"decideProgress,omitempty"`
	// Lately is how the latest evaluations and benches ended, newest first, today's and
	// yesterday's: done, failed, or stopped by the harness starting again
	Lately []Finished `json:"lately"`
	// Slow are the models the lab found too slow to evaluate (over 10 minutes a question on
	// average), newest first: evaluated again only when it's forced
	Slow []Slow `json:"slow,omitempty"`
	// Queue is what's waiting in the inbox, in the order the harness takes it: retests, then
	// benches, then decision runs, then evaluations
	Queue []Queued `json:"queue"`
	Today Today    `json:"today"`
	// Daily is how far the daily round has got, nil on a box that hasn't made a check
	Daily *Daily `json:"daily,omitempty"`
	// Same is how the tools that do one job answered the same question, by question (package same), empty
	// on a box that hasn't asked one
	Same []SameQuestion `json:"same,omitempty"`
	// Local is how the servers that run on their user's own machine have done, each in a pen (package local),
	// nil on a box that has none to run
	Local   *Local `json:"local,omitempty"`
	Results int    `json:"results"` // lines in results.ndjson
	// Box is the box's public key, which the admin's browser seals a server's key to (package seal)
	Box *Box `json:"box,omitempty"`
	// Keys are the sealed keys waiting in the inbox: which listing, which box key, since when.
	// Never the key: this service can't open them.
	Keys []KeyHeld `json:"keys"`
	// Models are what the model server offers, for the site's model picker
	Models []string `json:"models,omitempty"`
	// Loaded are the models its server has in memory now, a decision model it's measuring included, so
	// the site can say what's running whichever model a test was asked for with. One at most today.
	Loaded []string `json:"loaded,omitempty"`
	// ModelSizes is the size in bytes of each of Models that models.txt lists (package models)
	ModelSizes map[string]int64 `json:"modelSizes,omitempty"`
	Recent     []Result         `json:"recent"`
	System     System           `json:"system"`
	// Judged is the count of the pictures the box has judged for the site (judged.go), nil on a
	// box that judges none
	Judged *Judged `json:"judged,omitempty"`
	// Decide is how each decision model read Anchor Terminal's questions on the test cases, as
	// anchor-lab decide -set ask last left it (decide.go), one for the GPU and one for the processor,
	// whichever it has been through them on: absent until one has
	Decide []decide.Card `json:"decide,omitempty"`
}

// Pace is the box's measurement of its model with several conversations at once.
type Pace struct {
	Model string    `json:"model,omitempty"`
	Lanes int       `json:"lanes"`
	At    time.Time `json:"at"`
	// Rates are the tokens a second all of them write together: with one, with two, and so on
	Rates []float64 `json:"rates"`
}

// Spare is what the spare cores do: they fuzz the lab's own code (cmd/anchor-lab/spare.go).
type Spare struct {
	Cores   int       `json:"cores"`           // at work now
	May     int       `json:"may"`             // how many the box measured they can be before the model feels it
	Most    int       `json:"most"`            // and how many they'd be at most
	At      time.Time `json:"at"`              // when the service last said so
	Alone   float64   `json:"alone,omitempty"` // the model's tokens a second with them idle
	With    float64   `json:"with,omitempty"`  // and with May of them at work
	Targets int       `json:"targets"`         // rules the code has to keep
	Resting int       `json:"resting"`         // of those, the ones that found nothing new for a while
	Broken  int       `json:"broken"`          // and the ones an input broke, for a person to look at
	Runs    int64     `json:"runs"`            // inputs tried on this build
	// BrokenIn is which those are, by our own names for them: "gateway FuzzFindResponse". The input stays on the box
	BrokenIn []string `json:"brokenIn,omitempty"`
}

func spareNow(state string, now time.Time) *Spare {
	w, ok := journal.LoadSpareWork(state)
	if !ok {
		return nil
	}
	out := &Spare{Cores: max(0, w.Cores), Most: max(0, w.Most), At: w.At.UTC(), Targets: len(w.Tasks)}
	if now.Sub(w.At) > time.Minute {
		out.Cores = 0 // it isn't running
	}
	if s, ok := journal.LoadSpare(state); ok && !s.Trial {
		out.May, out.Alone, out.With = max(0, s.Cores), s.Alone, s.With
	}
	for _, t := range w.Tasks {
		out.Runs += t.Runs
		switch {
		case t.Found > 0:
			out.Broken++
			out.BrokenIn = append(out.BrokenIn, t.Name)
		case t.Rest.After(now):
			out.Resting++
		}
	}
	return out
}

func paceNow(state string) *Pace {
	p, ok := journal.LoadPace(state)
	if !ok {
		return nil
	}
	out := &Pace{Lanes: max(0, min(p.Lanes, 64)), At: p.At.UTC()}
	if modelOK.MatchString(p.Model) {
		out.Model = p.Model
	}
	for n := 1; n <= 64 && p.Rates[n] > 0; n++ {
		out.Rates = append(out.Rates, p.Rates[n])
	}
	return out
}

// Current is a run in progress.
type Current struct {
	Run       string    `json:"run"`
	Slug      string    `json:"slug"`
	Started   time.Time `json:"started"`
	Stage     string    `json:"stage"` // connecting | exploring
	Turn      int       `json:"turn"`
	Calls     int       `json:"calls"`
	Errors    int       `json:"errors"`
	LastEvent time.Time `json:"lastEvent"`
}

// Progress is the evaluation in progress, from the eval journal's events: which question of how
// many, and how they came out so far.
type Progress struct {
	Model       string    `json:"model"`
	Started     time.Time `json:"started"`
	Pass        int       `json:"pass"`     // 1 to Passes
	Passes      int       `json:"passes"`   // usually 3
	Question    int       `json:"question"` // 1 to Of, in this pass
	Of          int       `json:"of"`       // questions in a pass
	Done        int       `json:"done"`     // questions finished, over every pass
	Right       int       `json:"right"`
	Wrong       int       `json:"wrong"`
	Skipped     int       `json:"skipped"`
	Unreachable int       `json:"unreachable"`
	LastEvent   time.Time `json:"lastEvent"`
}

// DecideProgress is the decision run in progress: how many of the set's questions are answered. How
// they came out is the card's to say, once all of them are. Of is 0 while the model loads.
type DecideProgress struct {
	Model string `json:"model"`
	// Started is when the model was loaded and the first question of this run was asked. From is
	// how many an earlier run had answered by then, so the pace is Done-From since Started.
	Started   time.Time `json:"started"`
	From      int       `json:"from"`
	Done      int       `json:"done"`
	Of        int       `json:"of"`
	LastEvent time.Time `json:"lastEvent"`
}

// DecideWhys are the words for why a decision run failed: old, the model's server doesn't know the
// question or the model; timeout, no answer in ten minutes; server, it stopped or answered with an
// error; and other. The harness's log has the rest.
var DecideWhys = map[string]bool{"old": true, "timeout": true, "server": true, "other": true}

// Finished is one evaluation, bench or decision run that ended. Kind is evaluate, bench or decide; How is done, failed,
// stopped (the harness stopping), paused (it goes on after the pause), skipped (asked for from
// the Lab tab, running or still waiting) or slow (over 10 minutes a question on average, and
// written down as too slow to test).
type Finished struct {
	Kind  string    `json:"kind"`
	Model string    `json:"model"`
	At    time.Time `json:"at"`
	How   string    `json:"how"`
	Why   string    `json:"why,omitempty"` // of a decision run that failed, from DecideWhys
}

// lately is how many endings the stats carry.
const lately = 10

// Queued is one request waiting in the inbox. Kind is evaluate, bench, decide or retest; Servers is how
// many a retest names, 0 for every server.
type Queued struct {
	Kind    string `json:"kind"`
	Model   string `json:"model"`
	Servers int    `json:"servers,omitempty"`
	// Mode is code for an evaluation in code mode, which isn't the Lab score; empty is either mode
	Mode string `json:"mode,omitempty"`
}

// Today is the UTC day so far, from the events and the results.
type Today struct {
	Runs         int            `json:"runs"`
	Connected    int            `json:"connected"`
	ConnectFails int            `json:"connectFails"`
	Calls        int            `json:"calls"`
	CallErrors   int            `json:"callErrors"`
	Turns        int            `json:"turns"`
	ModelFails   int            `json:"modelFails"`
	Programs     int            `json:"programs"`
	BuildFails   int            `json:"buildFails"`
	CellFails    int            `json:"cellFails"`
	ModelMs      int64          `json:"modelMs"`
	PromptTokens int64          `json:"promptTokens"`
	OutputTokens int64          `json:"outputTokens"`
	Outcomes     map[string]int `json:"outcomes"` // explore results today: success | partial | failure | none
	Keyed        int            `json:"keyed"`    // of those, servers that answered every call with "you need a key"
	Statuses     map[string]int `json:"statuses"` // connect results today: ok | auth | unreachable | refused | error
}

// Daily is the daily round: every server on the list, opened with no model, and the calls that worked
// in its last explore made again, round after round. Servers and APIs are the list, Checked to Last
// count each server's latest check when it's from the last 24 hours, and the rest say how long it takes.
type Daily struct {
	Servers  int       `json:"servers"`  // servers on the list
	APIs     int       `json:"apis"`     // of those, plain HTTP APIs, and the rest are MCP servers
	Checked  int       `json:"checked"`  // of those, checked
	Answered int       `json:"answered"` // opened and listed their tools; for an API, its description was read
	Repeated int       `json:"repeated"` // calls made again
	Worked   int       `json:"worked"`   // of those, worked again
	Changed  int       `json:"changed"`  // servers the model tests again for it
	Last     time.Time `json:"last"`
	// MedianMs and P95Ms are over those checks' times, and Slowest are the ones that took longest
	MedianMs int64       `json:"medianMs,omitempty"`
	P95Ms    int64       `json:"p95Ms,omitempty"`
	Slowest  []CheckTime `json:"slowest,omitempty"`
	// Round is the round that's going, nil between two, and Rounds the finished ones, newest first
	Round  *Round  `json:"round,omitempty"`
	Rounds []Round `json:"rounds,omitempty"`
}

// CheckTime is how long one server's latest check took.
type CheckTime struct {
	Slug string `json:"slug"`
	Ms   int64  `json:"ms"`
}

// Round is one time round the list: TookMs from its first check to its last, CheckMs the checks alone.
type Round struct {
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
	Servers int       `json:"servers"`
	TookMs  int64     `json:"tookMs"`
	CheckMs int64     `json:"checkMs"`
}

const (
	slowestChecks = 10 // of the round's servers, named in the stats
	roundsShown   = 8  // finished rounds in the stats, two days of them
)

// Result is one finished run, cut down to what the admin page shows.
type Result struct {
	Run        string    `json:"run"`
	Slug       string    `json:"slug"`
	Task       string    `json:"task"`
	Model      string    `json:"model,omitempty"`
	Ended      time.Time `json:"ended"`
	Status     string    `json:"status"`
	Outcome    string    `json:"outcome"`
	Tools      int       `json:"tools"`
	ToolsTried int       `json:"toolsTried"`
	ToolsOK    int       `json:"toolsOk"`
	Calls      int       `json:"calls"`
	Errors     int       `json:"errors"`
	P50Ms      int       `json:"p50Ms"`
	P95Ms      int       `json:"p95Ms"`
	WallMs     int64     `json:"wallMs"`
}

// System is the machine.
type System struct {
	UptimeS  int64      `json:"uptimeS"`
	Load     [3]float64 `json:"load"`
	CPUs     int        `json:"cpus"`
	MemTotal int64      `json:"memTotal"` // bytes
	MemAvail int64      `json:"memAvailable"`
	SwapUsed int64      `json:"swapUsed"`
	Disks    []Disk     `json:"disks"`
	GPU      *GPU       `json:"gpu,omitempty"`
	CPUTempC float64    `json:"cpuTempC,omitempty"`
}

// Disk is one filesystem, by the folder we asked about.
type Disk struct {
	Path  string `json:"path"`
	Total int64  `json:"total"`
	Free  int64  `json:"free"`
}

// GPU is the AMD GPU as amdgpu's sysfs files have it.
type GPU struct {
	BusyPct   int     `json:"busyPct"`
	VRAMUsed  int64   `json:"vramUsed"`
	VRAMTotal int64   `json:"vramTotal"`
	GTTUsed   int64   `json:"gttUsed"`
	GTTTotal  int64   `json:"gttTotal"`
	TempC     float64 `json:"tempC,omitempty"`
	PowerW    float64 `json:"powerW,omitempty"`
}

// Config is where to look.
type Config struct {
	State    string   // /var/lib/anchor-lab
	Disks    []string // folders whose filesystems are reported: /, the state, the models
	Model    string   // ANCHOR_LAB_MODEL
	ModelURL string   // ANCHOR_LAB_MODEL_URL; /health beside it is asked, on this machine only
	Harness  string   // this binary's version
	BoxPub   string   // the box's public key, /etc/anchor-lab/box.pub: root's to write; "" is <State>/box.pub
	Root     string   // "" in use; a folder standing in for / in tests (proc, sys)
	Now      func() time.Time
}

var slugOK = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,79}$`)
var runOK = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}-[a-z0-9][a-z0-9-]{0,79}$`)
var modelOK = regexp.MustCompile(`^[A-Za-z0-9._:/+-]{1,96}$`)

var tasks = set("connect", "explore")
var statuses = set("ok", "auth", "unreachable", "refused", "error")
var outcomes = set("success", "partial", "failure", "none")

func set(s ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range s {
		m[x] = true
	}
	return m
}

// word is s when it's in the list, otherwise "other": a field from a fixed list never carries
// anything else out.
func word(s string, ok map[string]bool) string {
	if ok[s] {
		return s
	}
	return "other"
}

// Collect reads the state and the machine now.
func Collect(c Config) Stats {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	t := now().UTC()
	s := Stats{V: Version, At: t, Harness: c.Harness, Today: Today{Outcomes: map[string]int{}, Statuses: map[string]int{}}, Recent: []Result{}, Lately: []Finished{}}
	model := c.Model
	if m, ok := journal.InboxModel(c.State); ok {
		model = m
	}
	if modelOK.MatchString(model) {
		s.Model = model
	}
	if f, _, err := targets.Load(filepath.Join(c.State, "inbox", "targets.json")); err == nil {
		s.Targets = len(f.Targets)
		s.Daily = dailyRound(c.State, f.Targets, t)
		s.Same = sameQuestions(c.State, t)
		s.Local, _ = localServers(c.State, f.Local)
	}
	finished := results(c.State, t, &s)
	// an evaluation can run for days: the days before today, oldest first, for what the harness
	// was busy with when today began
	for d := lookBack; d >= 1; d-- {
		busy(c.State, t.AddDate(0, 0, -d), &s)
	}
	events(c.State, t, &s, finished)
	if s.Evaluating != "" {
		if p := progress(c.State, t); p != nil && p.Model == s.Evaluating {
			s.Progress = p
		}
	}
	s.Queue = queue(c.State)
	s.Slow = slowModels(c.State)
	if until, ok := journal.PausedUntil(c.State, t); ok {
		s.PausedUntil = until
	}
	if s.Evaluating != "" {
		// an evaluation's request stays in the inbox until it's done, so a stop doesn't lose its place
		for i, q := range s.Queue {
			if q.Kind == "evaluate" && q.Model == s.Evaluating {
				s.Queue = append(s.Queue[:i], s.Queue[i+1:]...)
				break
			}
		}
	}
	if s.Deciding != "" { // and so does a decision run's
		for i, q := range s.Queue {
			if q.Kind == "decide" && q.Model == s.Deciding {
				s.Queue = append(s.Queue[:i], s.Queue[i+1:]...)
				break
			}
		}
	}
	if s.Model == "" {
		// with no model a run is connect only, so its connect result finishes it
		for run := range finished.connected {
			finished.done[run] = true
		}
	}
	on := s.Beside
	if s.Current != nil {
		on = append([]Current{*s.Current}, on...)
	}
	s.Current, s.Beside = nil, nil
	for _, c := range on {
		switch {
		case finished.done[c.Run] || t.Sub(c.LastEvent) > stale:
		case s.Current == nil:
			s.Current = &c
		default:
			s.Beside = append(s.Beside, c)
		}
	}
	s.Pace, s.Spare = paceNow(c.State), spareNow(c.State, t)
	s.System = system(c)
	if s.Model != "" {
		up := modelUp(c.ModelURL)
		s.ModelUp = &up
	}
	s.Box, s.Keys = boxKey(c), keysHeld(c.State)
	s.Decide = decideCards(c.State)
	if c.Root == "" { // not in tests, which have no model server
		s.Models, s.Loaded = modelsNow(c.ModelURL)
		s.ModelSizes = sizesOf(s.Models)
	}
	return s
}

// dailyRound counts the round's latest checks, for the servers on the list.
func dailyRound(state string, list []targets.Target, t time.Time) *Daily {
	checks := journal.Checks(state)
	if len(checks) == 0 {
		return nil
	}
	var d Daily
	var took []CheckTime
	for _, x := range list {
		d.Servers++
		if x.OpenAPI != "" {
			d.APIs++
		}
		c, ok := checks[x.Slug]
		if !ok || c.At.After(t.Add(time.Minute)) || t.Sub(c.At) > 24*time.Hour {
			continue
		}
		d.Checked++
		if c.Status == "ok" {
			d.Answered++
		}
		d.Repeated += c.Repeated
		d.Worked += c.Worked
		if c.Changed {
			d.Changed++
		}
		if c.At.After(d.Last) {
			d.Last = c.At.UTC()
		}
		if c.Ms > 0 {
			took = append(took, CheckTime{x.Slug, c.Ms})
		}
	}
	if n := len(took); n > 0 {
		slices.SortStableFunc(took, func(a, b CheckTime) int { return cmp.Compare(b.Ms, a.Ms) })
		d.MedianMs, d.P95Ms = took[n/2].Ms, took[n/20].Ms
		d.Slowest = took[:min(n, slowestChecks)]
	}
	rounds := journal.Rounds(state)
	for i := len(rounds) - 1; i >= 0 && len(d.Rounds) < roundsShown; i-- {
		r := Round{Started: rounds[i].Started, Ended: rounds[i].Ended, Servers: rounds[i].Servers, CheckMs: rounds[i].CheckMs}
		if r.Ended.IsZero() {
			r.TookMs = max(t.Sub(r.Started).Milliseconds(), 0)
			d.Round = &r
			continue
		}
		r.TookMs = r.Ended.Sub(r.Started).Milliseconds()
		d.Rounds = append(d.Rounds, r)
	}
	return &d
}

type finishedRuns struct {
	done      map[string]bool // runs with their last result written
	connected map[string]bool // runs whose connect result is ok
}

// results reads results.ndjson: today's counts, the latest Recent and which runs are over.
func results(state string, t time.Time, s *Stats) finishedRuns {
	f := finishedRuns{done: map[string]bool{}, connected: map[string]bool{}}
	day := t.Format("2006-01-02")
	var all []journal.Result
	n, _ := journal.Results(state, 0, func(_ int, _ []byte, r journal.Result) {
		if r.Task == "explore" || r.Status != "ok" {
			f.done[r.Run] = true
		} else {
			f.connected[r.Run] = true
		}
		if r.Ended.UTC().Format("2006-01-02") == day {
			if r.Task == "explore" {
				s.Today.Outcomes[word(r.Outcome, outcomes)]++
				if r.Status == "auth" {
					s.Today.Keyed++
				}
			} else {
				s.Today.Statuses[word(r.Status, statuses)]++
			}
		}
		all = append(all, r)
		if len(all) > 4*Recent {
			all = append(all[:0], all[len(all)-Recent:]...)
		}
	})
	s.Results = n
	if len(all) > Recent {
		all = all[len(all)-Recent:]
	}
	for i := len(all) - 1; i >= 0; i-- {
		r := all[i]
		if !slugOK.MatchString(r.Slug) || !runOK.MatchString(r.Run) {
			continue
		}
		out := Result{Run: r.Run, Slug: r.Slug, Task: word(r.Task, tasks), Ended: r.Ended.UTC(), Status: word(r.Status, statuses), Outcome: word(r.Outcome, outcomes),
			Tools: r.Tools, ToolsTried: r.ToolsTried, ToolsOK: r.ToolsOK, Calls: r.Calls, Errors: r.Errors, P50Ms: r.P50Ms, P95Ms: r.P95Ms, WallMs: r.WallMs}
		if modelOK.MatchString(r.Model) {
			out.Model = r.Model
		}
		s.Recent = append(s.Recent, out)
	}
	return f
}

// event is the part of an event line that's read here. "why" and every other free-text field is
// never decoded.
type event struct {
	T            time.Time `json:"t"`
	Run          string    `json:"run"`
	Ev           string    `json:"ev"`
	Slug         string    `json:"slug"`
	Status       string    `json:"status"`
	Turn         int       `json:"turn"`
	Ms           int64     `json:"ms"`
	PromptTokens int64     `json:"promptTokens"`
	OutputTokens int64     `json:"outputTokens"`
	Built        *bool     `json:"built"`
	Model        string    `json:"model"`
	Pass         int       `json:"pass"`
	Passes       int       `json:"passes"`
	N            int       `json:"n"`
	Of           int       `json:"of"`
	// eval.resume: where an evaluation carried on from, counted before the stop
	Started     time.Time `json:"started"`
	Done        int       `json:"done"`
	Right       int       `json:"right"`
	Wrong       int       `json:"wrong"`
	Skipped     int       `json:"skipped"`
	Unreachable int       `json:"unreachable"`
	Why         string    `json:"why"` // decide.failed
	Callable    *int      `json:"callable"`
}

// events reads today's events file: the counts, the harness's start and the runs in progress.
func events(state string, t time.Time, s *Stats, finished finishedRuns) {
	f, err := os.Open(filepath.Join(state, "events", t.Format("2006-01-02")+".ndjson"))
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	on := map[string]*Current{} // the tests going on, by run
	for sc.Scan() {
		var e event
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.T.IsZero() {
			continue
		}
		if e.Ev == "check.end" {
			continue // the daily round goes on beside the work, and Daily says how it stands
		}
		s.LastEvent = e.T.UTC()
		cur := on[e.Run]
		switch e.Ev {
		case "harness.paused": // what was going on stopped, and starts again after it
			clear(on)
		case "run.end", "explore.withheld":
			delete(on, e.Run)
		case "harness.start":
			s.Started = e.T.UTC()
			clear(on)
			s.track(e)
		case "eval.start", "eval.end", "eval.failed", "eval.stopped", "eval.paused", "eval.skipped", "eval.slow", "bench.start", "bench.end", "bench.failed", "bench.stopped", "bench.paused", "bench.skipped",
			"decide.start", "decide.case", "decide.end", "decide.failed", "decide.stopped", "decide.paused", "decide.skipped":
			s.track(e)
		case "run.start":
			s.Today.Runs++
			if runOK.MatchString(e.Run) && slugOK.MatchString(e.Slug) {
				cur = &Current{Run: e.Run, Slug: e.Slug, Started: e.T.UTC(), Stage: "connecting"}
				on[e.Run] = cur
			}
		case "connect.ok":
			s.Today.Connected++
			if cur != nil {
				cur.Stage = "exploring"
			}
			if e.Callable != nil && *e.Callable == 0 {
				delete(on, e.Run) // nothing to call, so that was the test
			}
		case "connect.failed":
			s.Today.ConnectFails++
		case "call":
			s.Today.Calls++
			if e.Status != "ok" {
				s.Today.CallErrors++
			}
			if cur != nil {
				cur.Calls++
				if e.Status != "ok" {
					cur.Errors++
				}
			}
		case "model.turn":
			s.Today.Turns++
			s.Today.ModelMs += max(e.Ms, 0)
			s.Today.PromptTokens += max(e.PromptTokens, 0)
			s.Today.OutputTokens += max(e.OutputTokens, 0)
			if cur != nil {
				cur.Turn = e.Turn
			}
		case "model.failed":
			s.Today.ModelFails++
		case "program":
			s.Today.Programs++
			if e.Built != nil && !*e.Built {
				s.Today.BuildFails++
			}
		case "cell.failed":
			s.Today.CellFails++
		}
		if cur != nil {
			cur.LastEvent = e.T.UTC()
		}
	}
	for _, c := range on {
		s.Beside = append(s.Beside, *c)
	}
	slices.SortFunc(s.Beside, func(a, b Current) int { return cmp.Or(b.Started.Compare(a.Started), strings.Compare(a.Run, b.Run)) })
}

// system reads the machine from /proc and /sys. A file that isn't there leaves its field empty.
func system(c Config) System {
	var y System
	root := c.Root
	if b, err := os.ReadFile(filepath.Join(root, "/proc/uptime")); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			v, _ := strconv.ParseFloat(f[0], 64)
			y.UptimeS = int64(v)
		}
	}
	if b, err := os.ReadFile(filepath.Join(root, "/proc/loadavg")); err == nil {
		f := strings.Fields(string(b))
		for i := 0; i < 3 && i < len(f); i++ {
			y.Load[i], _ = strconv.ParseFloat(f[i], 64)
		}
	}
	if b, err := os.ReadFile(filepath.Join(root, "/proc/cpuinfo")); err == nil {
		y.CPUs = strings.Count(string(b), "\nprocessor\t") + map[bool]int{true: 1}[strings.HasPrefix(string(b), "processor\t")]
	}
	if b, err := os.ReadFile(filepath.Join(root, "/proc/meminfo")); err == nil {
		m := map[string]int64{}
		for _, l := range strings.Split(string(b), "\n") {
			f := strings.Fields(l)
			if len(f) >= 2 {
				v, _ := strconv.ParseInt(f[1], 10, 64)
				m[strings.TrimSuffix(f[0], ":")] = v * 1024
			}
		}
		y.MemTotal, y.MemAvail, y.SwapUsed = m["MemTotal"], m["MemAvailable"], m["SwapTotal"]-m["SwapFree"]
	}
	seen := map[uint64]bool{}
	for _, p := range c.Disks {
		var st syscall.Statfs_t
		if p == "" || syscall.Statfs(filepath.Join(root, p), &st) != nil {
			continue
		}
		var fi syscall.Stat_t
		if syscall.Stat(filepath.Join(root, p), &fi) == nil {
			if seen[fi.Dev] {
				continue
			}
			seen[fi.Dev] = true
		}
		y.Disks = append(y.Disks, Disk{Path: p, Total: int64(st.Blocks) * st.Bsize, Free: int64(st.Bavail) * st.Bsize})
	}
	y.GPU = gpu(root)
	y.CPUTempC = hwmon(root, "k10temp", "temp1_input") / 1000
	return y
}

func readInt(p string) (int64, bool) {
	b, err := os.ReadFile(p)
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return v, err == nil
}

func gpu(root string) *GPU {
	cards, _ := filepath.Glob(filepath.Join(root, "/sys/class/drm/card[0-9]*/device/gpu_busy_percent"))
	sort.Strings(cards)
	for _, busy := range cards {
		dev := filepath.Dir(busy)
		b, ok := readInt(busy)
		if !ok {
			continue
		}
		g := &GPU{BusyPct: int(b)}
		g.VRAMUsed, _ = readInt(filepath.Join(dev, "mem_info_vram_used"))
		g.VRAMTotal, _ = readInt(filepath.Join(dev, "mem_info_vram_total"))
		g.GTTUsed, _ = readInt(filepath.Join(dev, "mem_info_gtt_used"))
		g.GTTTotal, _ = readInt(filepath.Join(dev, "mem_info_gtt_total"))
		mons, _ := filepath.Glob(filepath.Join(dev, "hwmon", "hwmon*"))
		for _, m := range mons {
			if v, ok := readInt(filepath.Join(m, "temp1_input")); ok {
				g.TempC = float64(v) / 1000
			}
			if v, ok := readInt(filepath.Join(m, "power1_average")); ok {
				g.PowerW = float64(v) / 1e6
			} else if v, ok := readInt(filepath.Join(m, "power1_input")); ok {
				g.PowerW = float64(v) / 1e6
			}
		}
		return g
	}
	return nil
}

// hwmon is one value of the hwmon device with this name, 0 when there's none.
func hwmon(root, name, file string) float64 {
	mons, _ := filepath.Glob(filepath.Join(root, "/sys/class/hwmon/hwmon*"))
	for _, m := range mons {
		b, err := os.ReadFile(filepath.Join(m, "name"))
		if err != nil || strings.TrimSpace(string(b)) != name {
			continue
		}
		if v, ok := readInt(filepath.Join(m, file)); ok {
			return float64(v)
		}
	}
	return 0
}

// Box is the box's public key and its fingerprint.
type Box struct {
	Key         string `json:"key"` // uncompressed P-256, base64url
	Fingerprint string `json:"fingerprint"`
}

// KeyHeld is one sealed key in the inbox.
type KeyHeld struct {
	Slug  string    `json:"slug"`
	Box   string    `json:"box"` // the fingerprint it was sealed to
	Added time.Time `json:"added"`
}

func boxKey(c Config) *Box {
	p := c.BoxPub
	if p == "" {
		p = filepath.Join(c.State, "box.pub")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	k, err := seal.ParsePublicKey(string(b))
	if err != nil {
		return nil
	}
	return &Box{Key: seal.PublicKey(k), Fingerprint: seal.Fingerprint(k)}
}

func keysHeld(state string) []KeyHeld {
	out := []KeyHeld{}
	paths, _ := filepath.Glob(filepath.Join(state, "inbox", "keys", "*.json"))
	for _, p := range paths {
		slug := strings.TrimSuffix(filepath.Base(p), ".json")
		fi, err := os.Stat(p)
		b, err2 := os.ReadFile(p)
		var x seal.Sealed
		if err != nil || err2 != nil || !slugOK.MatchString(slug) || json.Unmarshal(b, &x) != nil || x.Slug != slug || x.Check() != nil {
			continue
		}
		out = append(out, KeyHeld{Slug: slug, Box: x.Box, Added: fi.ModTime().UTC()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// modelList is the models the model server offers, on this machine only; nil when it can't say.
func modelList(base string) []string {
	offered, _ := modelsNow(base)
	return offered
}

// modelsNow is modelList with the ones the server has loaded, which llama.cpp's router says in the
// same answer.
func modelsNow(base string) (offered, loaded []string) {
	if base == "" {
		base = "http://127.0.0.1:8080/v1"
	}
	if !local(base) {
		return nil, nil
	}
	cl := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cl.Get(strings.TrimSuffix(base, "/") + "/models")
	if err != nil {
		return nil, nil
	}
	defer resp.Body.Close()
	var list struct {
		Data []struct {
			ID     string          `json:"id"`
			Status json.RawMessage `json:"status"` // an object from the router, and another server may put anything here
		} `json:"data"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&list) != nil {
		return nil, nil
	}
	for _, m := range list.Data {
		if modelOK.MatchString(m.ID) && !models.IsDecide(m.ID) && len(offered) < 64 { // a decision model can't test anything
			offered = append(offered, m.ID)
		}
		var st struct {
			Value string `json:"value"`
		}
		if modelOK.MatchString(m.ID) && json.Unmarshal(m.Status, &st) == nil && st.Value == "loaded" && len(loaded) < 8 {
			loaded = append(loaded, m.ID)
		}
	}
	sort.Strings(offered)
	sort.Strings(loaded)
	return offered, loaded
}

// local says whether an address is on this machine.
func local(u string) bool {
	host := u
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	if i := strings.IndexAny(host, "/"); i >= 0 {
		host = host[:i]
	}
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	ip := net.ParseIP(h)
	return h == "localhost" || (ip != nil && ip.IsLoopback())
}

// modelUp asks the model's server for /health, on this machine only.
func modelUp(base string) bool {
	if base == "" {
		base = "http://127.0.0.1:8080/v1"
	}
	u := strings.TrimSuffix(strings.TrimSuffix(base, "/"), "/v1") + "/health"
	host := u
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	if i := strings.IndexAny(host, "/"); i >= 0 {
		host = host[:i]
	}
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	if ip := net.ParseIP(h); h != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return false
	}
	cl := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cl.Get(u)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// Server answers GET /v1/stats, to the addresses in Allow only, with Collect at most every
// Fresh.
type Server struct {
	Config Config
	Allow  []net.IP
	Fresh  time.Duration
	// Secret signs the site's commands (control.go); shorter than 32 bytes, commands are off
	Secret []byte
	// Judge asks the judge's model about a picture (judge.go); nil, and /v1/judge isn't there
	Judge *Judging
	// Counts is the count of pictures judged (judged.go); nil, and it's kept in memory from the
	// first picture on
	Counts *JudgedLedger
	// Ask puts the site's questions about a text to the decision model (ask.go); nil, and /v1/ask
	// isn't there
	Ask *Asking

	held atomic.Int32 // answers of /v1/results being held

	mu      sync.Mutex
	last    []byte
	at      time.Time
	replays seen

	judgeOnce sync.Once
	judging   chan struct{}
	countOnce sync.Once
	missMu    sync.Mutex
	miss      *JudgeMiss // the latest picture that got no verdict (judge.go)
}

// boxFingerprint is the fingerprint of the box's public key, "" when install.sh hasn't made it.
func (sv *Server) boxFingerprint() string {
	if b := boxKey(sv.Config); b != nil {
		return b.Fingerprint
	}
	return ""
}

func (sv *Server) allowed(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	for _, a := range sv.Allow {
		if ip != nil && a.Equal(ip) {
			return true
		}
	}
	return false
}

func (sv *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !sv.allowed(r.RemoteAddr) {
		http.Error(w, "no", http.StatusForbidden)
		return
	}
	if r.URL.Path == "/v1/command" {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "POST", http.StatusMethodNotAllowed)
			return
		}
		sv.command(w, r)
		return
	}
	if r.URL.Path == "/v1/judge" {
		sv.judge(w, r)
		return
	}
	if r.URL.Path == "/v1/ask" {
		sv.ask(w, r)
		return
	}
	if r.URL.Path == "/v1/write" {
		sv.write(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "GET", http.StatusMethodNotAllowed)
		return
	}
	switch r.URL.Path {
	case "/v1/stats":
	case "/v1/results":
		sv.results(w, r)
		return
	case "/v1/local":
		sv.local(w)
		return
	case "/v1/run":
		sv.transcript(w, r)
		return
	case "/v1/evals":
		sv.evals(w, "normal")
		return
	case "/v1/evals/hard":
		sv.evals(w, "hard")
		return
	default:
		http.NotFound(w, r)
		return
	}
	sv.mu.Lock()
	if sv.last == nil || time.Since(sv.at) >= sv.Fresh {
		st := Collect(sv.Config)
		if sv.Judge != nil { // the box judges pictures: how many, and how they went
			st.Judged = sv.counts().View()
		}
		b, err := json.Marshal(st)
		if err != nil {
			sv.mu.Unlock()
			http.Error(w, "stats", http.StatusInternalServerError)
			return
		}
		sv.last, sv.at = b, time.Now()
	}
	b := sv.last
	sv.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	sv.signAnswer(w, "/v1/stats", b)
	w.Write(b)
}

// ResultsPage is the most result lines one answer of /v1/results carries.
const ResultsPage = 500

const (
	// ResultsWait is how many seconds an answer of /v1/results can be held for a line to come.
	ResultsWait = 50
	resultsHeld = 4 // answers held at once: the site asks for one, two while it's being replaced
)

// resultsLook is how often the results file is looked at while an answer is held.
var resultsLook = time.Second

func resultsSize(state string) int64 {
	fi, err := os.Stat(filepath.Join(state, "results.ndjson"))
	if err != nil {
		return 0
	}
	return fi.Size()
}

// nothingAfter is whether an export is its first line alone, saying the file ends at line after. A file
// with fewer lines than that was started again, which the site is told at once.
func nothingAfter(b []byte, after int) bool {
	head, rest, _ := bytes.Cut(b, []byte("\n"))
	f := bytes.Fields(head)
	return len(rest) == 0 && len(f) > 1 && string(f[1]) == strconv.Itoa(after)
}

// results answers GET /v1/results?after=N with the result lines after line N, in the export format
// (journal.Export): the lines as the harness wrote them, which are already only numbers and fixed
// words, and which the site checks one field at a time all the same. The site keeps N and asks
// for what came after it. With v=2 the first line names the file too (journal.ExportNamed), so the
// site can tell a file started again from the one it was reading.
//
// With wait=S, up to ResultsWait seconds, and nothing after line N yet, the answer is held until there
// is a line or the time is up, so the site has a result a second after it's written.
func (sv *Server) results(w http.ResponseWriter, r *http.Request) {
	after, err := strconv.Atoi(r.URL.Query().Get("after"))
	if err != nil || after < 0 {
		http.Error(w, "after: a line number", http.StatusBadRequest)
		return
	}
	var buf bytes.Buffer
	export := journal.Export
	if r.URL.Query().Get("v") == "2" {
		export = journal.ExportNamed // the site that asks for it gets the file named too
	}
	wait := 0
	if q := r.URL.Query().Get("wait"); q != "" {
		if wait, err = strconv.Atoi(q); err != nil || wait < 0 || wait > ResultsWait {
			http.Error(w, "wait: seconds, "+strconv.Itoa(ResultsWait)+" at most", http.StatusBadRequest)
			return
		}
	}
	if wait > 0 {
		defer sv.held.Add(-1)
		if sv.held.Add(1) > resultsHeld {
			wait = 0 // enough are held already: this one is answered now
		}
		// the server ends every answer 20 seconds after its request came
		http.NewResponseController(w).SetWriteDeadline(time.Now().Add(time.Duration(wait+20) * time.Second))
	}
	until := time.Now().Add(time.Duration(wait) * time.Second)
	for {
		size := resultsSize(sv.Config.State) // before it's read, so a line written meanwhile is seen as new
		buf.Reset()
		if err := export(sv.Config.State, after, ResultsPage, &buf); err != nil {
			http.Error(w, "results", http.StatusInternalServerError)
			return
		}
		if !nothingAfter(buf.Bytes(), after) {
			break
		}
		for resultsSize(sv.Config.State) == size && time.Now().Before(until) {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(resultsLook):
			}
		}
		if !time.Now().Before(until) {
			break
		}
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	sv.signAnswer(w, "/v1/results", buf.Bytes())
	w.Write(buf.Bytes())
}

// Listen checks the address it's given: a real address of this machine, never every interface,
// because the box's stats are for one server on the local network.
func Listen(addr string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsUnspecified() {
		return nil, &net.AddrError{Err: "give the box's own address on the local network, not a name or every interface", Addr: addr}
	}
	return net.Listen("tcp", addr)
}

// lookBack is how many days before today the stats read for what the harness is busy with, and
// for the evaluation's progress. One day wasn't enough: an evaluation of a slow model ran past two
// midnights and the Lab tab said idle, with a queue waiting, while it was still evaluating (Vlad,
// 28 November 2026: "why would the lab end up in idle while it has a queue of models to test and
// it was half way though tetsing a model?"). Two weeks is longer than a checkpoint is kept
// (eval.ResumeMaxAge), so no evaluation can be busy from before it.
const lookBack = 14

// busyLine is a line of the harness's events that says what it's busy with: the others (calls,
// replies, programs) are most of a day's file, and are skipped before they're parsed.
func busyLine(b []byte) bool {
	return bytes.Contains(b, []byte(`"ev":"eval.`)) || bytes.Contains(b, []byte(`"ev":"bench.`)) || bytes.Contains(b, []byte(`"ev":"decide.`)) || bytes.Contains(b, []byte(`"ev":"harness.start"`))
}

// busy reads one day's events for what the harness was busy with when the day ended: an
// evaluation or a bench that started then and may not have ended yet.
func busy(state string, day time.Time, s *Stats) {
	f, err := os.Open(filepath.Join(state, "events", day.Format("2006-01-02")+".ndjson"))
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		if !busyLine(sc.Bytes()) {
			continue
		}
		var e event
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if e.T.IsZero() {
			continue
		}
		s.track(e)
	}
}

// track follows what the harness is busy with between tests, from one event: the evaluation or
// bench it started, and how each one ended, newest first in Lately. A harness that starts again
// while one was running stopped it, whatever the events before say.
func (s *Stats) track(e event) {
	finish := func(kind, model, how string) {
		if model == "" {
			return
		}
		s.Lately = append([]Finished{{Kind: kind, Model: model, At: e.T.UTC(), How: how}}, s.Lately...)
		if len(s.Lately) > lately {
			s.Lately = s.Lately[:lately]
		}
	}
	how := map[string]string{"end": "done", "failed": "failed", "stopped": "stopped", "paused": "paused", "skipped": "skipped", "slow": "slow"}
	kind, what, _ := strings.Cut(e.Ev, ".")
	switch {
	case (what == "skipped" || what == "slow") && (kind == "eval" || kind == "bench" || kind == "decide") && modelOK.MatchString(e.Model):
		// a skip, or a model found too slow, names its model, which may be one that was only waiting
		k, cur := "evaluate", &s.Evaluating
		switch kind {
		case "bench":
			k, cur = "bench", &s.Benching
		case "decide":
			k, cur = "decide", &s.Deciding
		}
		finish(k, e.Model, what)
		if *cur == e.Model {
			if *cur = ""; kind == "decide" {
				s.DecideProgress = nil
			}
		}
	case e.Ev == "harness.start":
		finish("evaluate", s.Evaluating, "stopped")
		finish("bench", s.Benching, "stopped")
		finish("decide", s.Deciding, "stopped")
		s.Benching, s.Evaluating, s.Deciding, s.DecideProgress = "", "", "", nil
	case what == "start" && modelOK.MatchString(e.Model):
		switch kind {
		case "eval":
			s.Evaluating = e.Model
		case "bench":
			s.Benching = e.Model
		case "decide":
			s.Deciding, s.DecideProgress = e.Model, &DecideProgress{Model: e.Model, Started: e.T.UTC(), LastEvent: e.T.UTC()}
		}
	case e.Ev == "decide.case":
		if s.DecideProgress == nil || e.Model != s.Deciding || e.Of < 1 || e.Of > 10000 || e.Done < 0 || e.Done > e.Of {
			return
		}
		if s.DecideProgress.Of == 0 {
			s.DecideProgress.Started, s.DecideProgress.From = e.T.UTC(), e.Done
		}
		s.DecideProgress.Done, s.DecideProgress.Of, s.DecideProgress.LastEvent = e.Done, e.Of, e.T.UTC()
	case how[what] != "" && kind == "eval":
		finish("evaluate", s.Evaluating, how[what])
		s.Evaluating = ""
	case how[what] != "" && kind == "bench":
		finish("bench", s.Benching, how[what])
		s.Benching = ""
	case how[what] != "" && kind == "decide":
		if finish("decide", s.Deciding, how[what]); what == "failed" && s.Deciding != "" && DecideWhys[e.Why] {
			s.Lately[0].Why = e.Why
		}
		s.Deciding, s.DecideProgress = "", nil
	}
}

// progress reads the eval journal's events, from lookBack days ago to today, for the latest evaluation:
// it starts at the first question of the first pass, or where a stopped one carried on with what
// it had done (eval.resume), and each question's end counts.
func progress(state string, t time.Time) *Progress {
	var p *Progress
	for d := lookBack; d >= 0; d-- {
		day := t.AddDate(0, 0, -d)
		f, err := os.Open(filepath.Join(state, "eval", "events", day.Format("2006-01-02")+".ndjson"))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
		for sc.Scan() {
			if !bytes.Contains(sc.Bytes(), []byte(`"ev":"eval.`)) {
				continue
			}
			var e event
			if json.Unmarshal(sc.Bytes(), &e) != nil || e.T.IsZero() {
				continue
			}
			switch e.Ev {
			case "eval.resume":
				if !modelOK.MatchString(e.Model) || e.Done < 0 || e.Done > 10000 || e.Right < 0 || e.Wrong < 0 || e.Skipped < 0 || e.Unreachable < 0 ||
					e.Right+e.Wrong+e.Skipped+e.Unreachable > e.Done {
					continue
				}
				started := e.Started.UTC()
				if started.IsZero() || started.After(e.T) {
					started = e.T.UTC()
				}
				p = &Progress{Model: e.Model, Started: started, Done: e.Done, Right: e.Right, Wrong: e.Wrong, Skipped: e.Skipped, Unreachable: e.Unreachable, LastEvent: e.T.UTC()}
			case "eval.task":
				if !modelOK.MatchString(e.Model) || e.Passes < 1 || e.Passes > 10 || e.Of < 1 || e.Of > 1000 ||
					e.Pass < 1 || e.Pass > e.Passes || e.N < 1 || e.N > e.Of {
					continue
				}
				if p == nil || p.Model != e.Model || e.Pass == 1 && e.N == 1 {
					p = &Progress{Model: e.Model, Started: e.T.UTC()}
				}
				p.Pass, p.Passes, p.Question, p.Of, p.LastEvent = e.Pass, e.Passes, e.N, e.Of, e.T.UTC()
			case "eval.end":
				if p == nil || e.Run == "" || e.Status == "failed" {
					// a question the box failed under is asked again, and counted when that ends
					continue
				}
				p.Done++
				p.LastEvent = e.T.UTC()
				switch e.Status {
				case "correct":
					p.Right++
				case "wrong":
					p.Wrong++
				case "skipped":
					p.Skipped++
				case "unreachable":
					p.Unreachable++
				}
			}
		}
		f.Close()
	}
	return p
}

// queue is the requests waiting in the inbox, in the order the harness takes them.
func queue(state string) []Queued {
	q := []Queued{}
	for _, r := range journal.RetestRequests(state) {
		if !modelOK.MatchString(r.Model) {
			continue
		}
		n := len(r.Slugs)
		if n == 1 && r.Slugs[0] == "*" {
			n = 0
		}
		q = append(q, Queued{Kind: "retest", Model: r.Model, Servers: n})
	}
	benches, _ := journal.BenchRequests(state)
	for _, m := range benches {
		if modelOK.MatchString(m) {
			q = append(q, Queued{Kind: "bench", Model: m})
		}
	}
	decides, _ := journal.DecideRequests(state)
	for _, m := range decides {
		if modelOK.MatchString(m) {
			q = append(q, Queued{Kind: "decide", Model: m})
		}
	}
	evals, files := journal.EvalRequests(state)
	for i, m := range evals {
		if modelOK.MatchString(m) {
			e := Queued{Kind: "evaluate", Model: m}
			if journal.EvalMode(files[i]) == "code" {
				e.Mode = "code"
			}
			q = append(q, e)
		}
	}
	return q
}

// sizesOf is the size in bytes of each model that models.txt lists, nil when none is.
func sizesOf(ms []string) map[string]int64 {
	sizes := models.Sizes()
	var out map[string]int64
	for _, m := range ms {
		if n := sizes[m]; n > 0 {
			if out == nil {
				out = map[string]int64{}
			}
			out[m] = n
		}
	}
	return out
}

// Slow is a model the lab found too slow to evaluate (eval.SlowModel, kept in
// <state>/eval/slow/<model>.json): its average question, how many were timed, and when.
type Slow struct {
	Model     string    `json:"model"`
	AvgMs     int64     `json:"avgMs"`
	Questions int       `json:"questions"`
	At        time.Time `json:"at"`
}

// slowModels reads the models written down as too slow, newest first, at most 20, each checked
// like everything else that leaves the box.
func slowModels(state string) []Slow {
	paths, _ := filepath.Glob(filepath.Join(state, "eval", "slow", "*.json"))
	var out []Slow
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil || len(b) > 4<<10 {
			continue
		}
		var m Slow
		if json.Unmarshal(b, &m) != nil || !modelOK.MatchString(m.Model) || strings.Contains(m.Model, "..") || m.AvgMs <= 0 || m.AvgMs > int64(7*24*time.Hour/time.Millisecond) || m.Questions < 0 || m.Questions > 10000 {
			continue
		}
		m.At = m.At.UTC()
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}
