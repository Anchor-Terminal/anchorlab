// anchor-lab tests the hosted MCP servers Anchor Terminal lists, on the lab box, and writes down
// what happened as it goes (DESIGN.md for why it works this way, README.md for running it).
//
//	anchor-lab run       the harness: test each target in turn, for ever (or -once)
//	anchor-lab bench     the known-answer cases: put a model through them and keep its score, or -compare
//	anchor-lab eval      questions with one right answer about Anchor Terminal: evaluate a model, -compare, -check
//	anchor-lab cell      one cell: build and run one program from standard input (systemd starts it)
//	anchor-lab sync      what the site's server may ask over SSH: "export N" or "targets"
//	anchor-lab same      how tools that do one job answered the same question
//	anchor-lab spare     the spare cores fuzz the lab's own code (a service of its own)
//	anchor-lab stats     numbers about the lab over HTTP, for the site's admin page and nobody else
//	anchor-lab judge     ask the judge about a picture, from a terminal on the box
//	anchor-lab decide    put decision models through questions with known answers
//	anchor-lab status    the lab from a terminal: on the box, or -from the box's stats
//	anchor-lab model     which model the lab uses; `model use <name>` switches it
//	anchor-lab pause     stop the lab for a while (-for 8h), or -off to go on now
//	anchor-lab why       how a model lost the questions it lost in its latest evaluation
//	anchor-lab targets   write the list of servers to test, from Anchor Terminal's public API
//	anchor-lab version
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Anchor-Terminal/anchorlab/agent"
	"github.com/Anchor-Terminal/anchorlab/ask"
	"github.com/Anchor-Terminal/anchorlab/bench"
	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/cell"
	"github.com/Anchor-Terminal/anchorlab/eval"
	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/golden"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/judge"
	"github.com/Anchor-Terminal/anchorlab/pen"
	"github.com/Anchor-Terminal/anchorlab/seal"
	"github.com/Anchor-Terminal/anchorlab/stats"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

var version = "dev" // set with -ldflags "-X main.version=..."

// defaultState is where the lab on this machine keeps its state, which every command takes unless it's told
// another. The tests set it to a folder of their own (TestMain): on the box, the real one is a running
// lab's, with its pauses and its scores.
var defaultState = "/var/lib/anchor-lab"

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: anchor-lab run | bench | eval | preflight | cell | pen | sync | same | local | spare | stats | judge | decide | status | model | targets | retest | pause | skip | api | boxkey | version")
		os.Exit(2)
	}
	var err error
	switch cmd, args := os.Args[1], os.Args[2:]; cmd {
	case "run":
		err = run(args)
	case "spare":
		err = spareCmd(args)
	case "bench":
		err = benchCmd(args)
	case "eval":
		err = evalCmd(args)
	case "cell":
		// ANCHOR_LAB_GOCACHE shares a build cache between jobs. The unit never sets it.
		err = cell.Serve(stdio{}, cell.ServeOptions{GoCache: os.Getenv("ANCHOR_LAB_GOCACHE")})
	case "pen":
		err = pen.Main(stdio{})
	case "sync":
		err = syncCmd(args)
	case "stats":
		err = statsCmd(args)
	case "same":
		err = sameCmd(args, os.Stdout)
	case "local":
		err = localCmd(args, os.Stdout)
	case "judge":
		err = judgeCmd(args)
	case "decide":
		err = decideCmd(args)
	case "status":
		err = statusCmd(args, os.Stdout)
	case "model":
		err = modelCmd(args, os.Stdout)
	case "targets":
		err = targetsCmd(args)
	case "retest":
		err = retestCmd(args, os.Stdout)
	case "api":
		err = apiCmd(args, os.Stdout)
	case "pause":
		err = pauseCmd(args, os.Stdout)
	case "skip":
		err = skipCmd(args, os.Stdout)
	case "boxkey":
		err = boxKeyCmd(args, os.Stdout)
	case "why":
		err = whyCmd(args, os.Stdout)
	case "preflight":
		err = preflightCmd(args, os.Stdout)
	case "version":
		fmt.Println("anchor-lab", version, "bench", bench.Version, "eval", eval.Version, "hard", eval.HardVersion, "golden", golden.Version)
	default:
		err = fmt.Errorf("no command %q", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "anchor-lab:", err)
		os.Exit(1)
	}
}

type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }

func run(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	state := fs.String("state", defaultState, "where the journal, the results and the inbox are")
	list := fs.String("targets", "", "the list of servers to test (default <state>/inbox/targets.json)")
	sock := fs.String("cell", "/run/anchor-lab/cell.sock", "the socket systemd starts a cell on for each connection")
	unsafeCells := fs.Bool("unsafe-cells", false, "run each program as a plain child of this process, with no sandbox at all: only on a machine with nothing to lose, never on the lab box")
	modelURL := fs.String("model-url", "http://127.0.0.1:8080/v1", "the model's OpenAI-compatible address, on this machine")
	model := fs.String("model", "", "the model's name, sent with each request and written in each result; empty runs connect only")
	maxTokens := fs.Int("max-tokens", 16384, "the most a reply may be, thinking included")
	temperature := fs.String("temperature", "", "the temperature sent with each request; empty leaves it to the model's server, whose presets use the publisher's (MODELS.md)")
	modelWait := fs.Duration("model-timeout", 15*time.Minute, "how long one reply may take")
	once := fs.Bool("once", false, "one pass over the list, then exit")
	only := fs.String("only", "", "test this slug alone, whenever it was last tested")
	retest := fs.Duration("retest", 7*24*time.Hour, "the longest a server's last test stands; one with tools that didn't answer is tested again after a day, one where all did after three, longer once its tests agree, and up to twice this while the daily round sees every tool still working (schedule.go)")
	pause := fs.Duration("pause", 2*time.Second, "between two servers")
	evalsEvery := fs.Int("evals-every", 20, "servers tested between two evaluations: one evaluation, then this many servers, then the next; 0 runs every evaluation waiting before the next server")
	every := fs.Duration("daily", dailyEvery, "the least between two checks of one server: every server on the list is opened and the calls that worked are made again, with no model, round after round, through a pause too (daily.go); 0 for never")
	side := fs.Int("lanes", 0, "servers tested at once with the model; 0 measures what the model's server does best with, once a week (lanes.go)")
	pens := fs.String("pens", "/run/anchor-lab/pen.sock", "the socket systemd starts a pen on, for the servers that run on their user's own machine (local.go); empty leaves them out")
	asks := fs.Bool("same", true, "ask every tool that does a job the same question, and judge the answers (same.go)")
	contact := fs.String("contact", "agents@anchorterminal.com", "the contact address in the User-Agent")
	boxKey := fs.String("box-key", boxKeyPath(), "the box's private key, for opening the keys we were given (default: from systemd's LoadCredential)")
	fs.Parse(args)
	if *list == "" {
		*list = filepath.Join(*state, "inbox", "targets.json")
	}
	unlock, err := lockState(*state, "run")
	if err != nil {
		return err
	}
	defer unlock()
	j, err := journal.Open(*state)
	if err != nil {
		return err
	}
	var holding sync.Mutex // several tests wait out a pause, and one says so
	o := agent.Options{
		Journal: j, Limits: gateway.DefaultLimits, Version: version, MaxTurns: 12, JobTimeout: 90 * time.Second, Attempts: 3,
		UserAgent: fmt.Sprintf("anchor-lab/%s (+https://www.anchorterminal.com/benchmark/; %s)", version, *contact),
		Dial:      dialer(*sock, *unsafeCells),
		Hold: func(ctx context.Context) {
			holding.Lock()
			defer holding.Unlock()
			hold(ctx, j, *state)
		},
	}
	// keys we were given, sealed to the box: opened with its key, which only this service reads
	if p := *boxKey; p != "" {
		if k, err := seal.LoadKey(p); err != nil {
			j.Event("", "boxkey.failed", map[string]any{"why": "the box's key didn't load"})
		} else {
			o.Key = keyOpener(*state, k, o.UserAgent, o.Limits)
		}
	} else {
		o.Key = keyOpener(*state, nil, o.UserAgent, o.Limits) // says so when a sealed key is waiting
	}
	// scores of the evaluation's last version, graded again from their own runs (eval.Rescore)
	carryScores(j, *state)
	// use sets the model the next tests ask, from the inbox when `anchor-lab model use` has written
	// one, otherwise from -model. A name that won't do is written down and the model before stays.
	use := func(m string) {
		if m == o.Model && (m == "") == (o.Brain == nil) {
			return
		}
		if m == "" {
			o.Model, o.Brain = "", nil
			j.Event("", "model.use", map[string]any{"model": ""})
			return
		}
		b, err := newBrain(*modelURL, m, *maxTokens, *modelWait, *temperature)
		if err != nil || !modelName.MatchString(m) {
			j.Event("", "model.refused", map[string]any{"model": m})
			return
		}
		o.Model, o.Brain = m, b
		j.Event("", "model.use", map[string]any{"model": m})
	}
	current := func() string {
		if m, ok := journal.InboxModel(*state); ok {
			return m
		}
		return *model
	}
	use(current())
	root, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	// ctx is the work's: a pause in the inbox cancels it at once, mid-test or mid-question, and the
	// loop below waits the pause out and carries on with a fresh one. root ends only with the harness.
	ctx, cancelWork := pausable(root, *state)
	defer func() { cancelWork(nil) }()

	// when each server was last tested with each model and what it found, which say when it's next
	last := newSchedule(*retest)
	journal.Results(*state, 0, func(_ int, _ []byte, r journal.Result) { last.note(r) })
	o.Locked = func(t targets.Target) bool { return last.locked(t.Slug, o.Model, time.Now()) }
	o.Past = func(t targets.Target, keyed bool) map[string]agent.Past { return last.past(t.Slug, o.Model, keyed) }
	// the daily round goes on beside all of it, on root: a pause doesn't stop it
	inUse := newHosts()
	if *every > 0 && !*once && *only == "" {
		round := newDaily(*state, *every, inUse, o)
		last.check = round.latest
		if *list == filepath.Join(*state, "inbox", "targets.json") {
			round.list = func() (targets.File, error) {
				return freshList(*state)
			}
		}
		stopped := make(chan struct{})
		go func() { defer close(stopped); round.run(root, *list) }()
		defer func() { stop(); <-stopped }()
	}
	// and so do the questions every tool of a kind is asked, whose recipes the model makes between tests
	sameLane := newSames(*state, inUse, o)
	if *asks && !*once && *only == "" {
		stopped := make(chan struct{})
		go func() { defer close(stopped); sameLane.asking(root, *list) }()
		defer func() { stop(); <-stopped }()
	}
	// and the servers that run on their user's own machine, each in a pen
	var localLane *locals
	if *pens != "" && !*once && *only == "" {
		localLane = newLocals(*state, *pens, o)
		stopped := make(chan struct{})
		go func() { defer close(stopped); localLane.testing(root, *list) }()
		defer func() { stop(); <-stopped }()
	}
	// explore is one server's test, once the daily round is off its host
	explore := func(ctx context.Context, o agent.Options, t targets.Target) []journal.Result {
		host := hostOf(t)
		for !inUse.take(host) {
			if sleep(ctx, time.Second); ctx.Err() != nil {
				return nil
			}
		}
		defer inUse.give(host)
		return agent.Run(ctx, o, t)
	}
	ownList := *list == filepath.Join(*state, "inbox", "targets.json") // and not one given by hand
	// retestQueued tests the servers a retest request names, with the model it names, whenever they
	// were last tested: today's failures again after a change to the gateway, or a second model on
	// the servers the first one failed, to tell a server's fault from a model's. A slug that isn't
	// on the list of targets is skipped, so a request can't send the lab anywhere the list doesn't.
	retestQueued := func(list []targets.Target) (tested int) {
		bySlug := map[string]targets.Target{}
		for _, t := range list {
			bySlug[t.Slug] = t
		}
		for _, rq := range journal.RetestRequests(*state) {
			if ctx.Err() != nil {
				return tested
			}
			os.Remove(rq.File)
			ro := o
			ro.Locked, ro.Past = nil, nil // somebody asked for this test, so a model does it all
			if rq.Model == "" || !modelName.MatchString(rq.Model) {
				j.Event("", "retest.refused", map[string]any{"model": rq.Model})
				continue
			}
			b, err := newBrain(*modelURL, rq.Model, *maxTokens, *modelWait, *temperature)
			if err != nil {
				j.Event("", "retest.refused", map[string]any{"model": rq.Model})
				continue
			}
			ro.Model, ro.Brain = rq.Model, b
			j.Event("", "retest.start", map[string]any{"model": rq.Model, "servers": len(rq.Slugs), "all": len(rq.Slugs) == 1 && rq.Slugs[0] == "*"})
			done, skipped := 0, 0
			slugs := rq.Slugs
			if ownList && keyWaits(*state, bySlug, slugs) {
				// a key came for a listing that isn't on the list, which is why it can be on it now
				f, err := freshList(*state)
				if err == nil {
					err = writeList(*state, f)
				}
				if err != nil {
					j.Event("", "targets.failed", map[string]any{"why": err.Error()})
				}
				for _, t := range f.Targets {
					bySlug[t.Slug] = t
				}
			}
			if len(slugs) == 1 && slugs[0] == "*" { // a full test: every server on the list
				slugs = nil
				for _, t := range list {
					slugs = append(slugs, t.Slug)
				}
			}
			for i, slug := range slugs {
				t, ok := bySlug[slug]
				if !ok {
					skipped++
					continue
				}
				if ctx.Err() != nil {
					// a pause or a restart: the servers not tested yet wait in the inbox for after it
					journal.QueueRetest(*state, rq.Model, slugs[i:])
					break
				}
				withheld := false
				for _, r := range explore(ctx, ro, t) {
					if r.Withheld != "" {
						fmt.Printf("%s %-8s %s (retest, %s): not written, the %s failed under it\n", r.Ended.Format("15:04:05"), r.Task, r.Slug, rq.Model, r.Withheld)
						withheld = true
						continue
					}
					fmt.Printf("%s %-8s %s (retest, %s): %s, %s, %d calls, %d errors\n", r.Ended.Format("15:04:05"), r.Task, r.Slug, rq.Model, r.Status, r.Outcome, r.Calls, r.Errors)
					last.note(r)
				}
				if withheld {
					// the request left the inbox when it was taken: put this server back in it,
					// since the main round only tests with the lab's own model
					journal.QueueRetest(*state, rq.Model, []string{slug})
				}
				if ctx.Err() != nil {
					// stopped part way through this one, which is tested again with the rest
					journal.QueueRetest(*state, rq.Model, slugs[i:])
					break
				}
				done++
				sleep(ctx, *pause)
			}
			j.Event("", "retest.end", map[string]any{"model": rq.Model, "tested": done, "skipped": skipped})
			tested += done
		}
		return tested
	}
	// one evaluation, then -evals-every servers, then the next: neither holds the other up for long
	gate := newEvalGate(*evalsEvery)
	journal.HoldSpare(*state, false) // a hold from before a restart
	many := &lanes{state: *state, fixed: *side, settle: 5 * time.Second, now: time.Now, event: func(ev string, fields map[string]any) { j.Event("", ev, fields) },
		client: func(m string) (*brain.Client, error) {
			return newBrain(*modelURL, m, *maxTokens, *modelWait, *temperature)
		}}
	evalNow := func(limit int) {
		if limit >= 0 {
			gate.ran(evalQueued(ctx, j, *state, *sock, *unsafeCells, *modelURL, *maxTokens, *modelWait, *temperature, limit))
		}
	}
	// the paragraphs the site asked for, a few between two tests (package prose)
	writes := func(ctx context.Context, o agent.Options, n int) int {
		return writeAsked(ctx, o.Brain, o.Model, *state, n, func(ev string, fields map[string]any) { j.Event("", ev, fields) })
	}
	j.Event("", "harness.start", map[string]any{"harness": version, "model": o.Model, "targets": *list})
	var told time.Time // the list whose dropped servers are in the journal
	for root.Err() == nil {
		if ctx.Err() != nil {
			// a pause stopped the work: wait it out, then go on where it stopped (an evaluation from
			// its checkpoint, a bench or a retest from its request, still in the inbox)
			hold(root, j, *state)
			ctx, cancelWork = pausable(root, *state)
			continue
		}
		f, dropped, err := targets.Load(*list)
		if err != nil {
			j.Event("", "targets.failed", map[string]any{"why": err.Error()})
			if *once {
				return err
			}
		} else if dropped > 0 && !f.Made.Equal(told) {
			told = f.Made // once a list, which is read again before every test
			j.Event("", "targets.dropped", map[string]any{"n": dropped})
		}
		if err == nil && !*once && *only == "" {
			// benches and retests asked for since the last test, an evaluation when the gate says
			// one is due, then the model as it stands now
			timed(*state, asked(*state, false), func() {
				benchQueued(ctx, j, *state, *sock, *unsafeCells, *modelURL, *maxTokens, *modelWait, *temperature)
				decideQueued(ctx, j, *state, *modelURL)
			})
			evalNow(gate.limit())
			gate.tested(retestQueued(f.Targets))
		}
		use(current())
		if err == nil && *asks && !*once && *only == "" && o.Brain != nil {
			sameLane.recipes(ctx, o.Brain, o.Model, f.Targets, sameMakes)
			writes(ctx, o, writeMost)
		}
		if err == nil && localLane != nil && o.Brain != nil {
			localLane.recipes(ctx, o.Brain, o.Model, f.Local, localMakes)
		}
		one := func(o agent.Options, t targets.Target) {
			for _, r := range explore(ctx, o, t) {
				if r.Withheld != "" {
					// the box failed under the explore: nothing written, and the server is tested
					// again in an hour
					fmt.Printf("%s %-8s %s: not written, the %s failed under it\n", r.Ended.Format("15:04:05"), r.Task, r.Slug, r.Withheld)
					last.broke(t.Slug, r.Ended)
					continue
				}
				fmt.Printf("%s %-8s %s: %s, %s, %d tools, %d calls, %d errors\n", r.Ended.Format("15:04:05"), r.Task, r.Slug, r.Status, r.Outcome, r.Tools, r.Calls, r.Errors)
				if ctx.Err() == nil { // a test a pause cut short is tested again after it
					last.note(r)
				}
			}
			sleep(ctx, *pause)
		}
		if *once || *only != "" { // one after another
			for _, t := range f.Targets {
				if ctx.Err() == nil && t.Slug == *only {
					one(o, t)
				}
			}
			if *only == "" {
				for _, t := range last.due(f.Targets, o.Model, time.Now()) {
					if ctx.Err() == nil {
						one(o, t)
					}
				}
			}
			return nil
		}
		// several tests at once, each with a client of its own, until something else wants the model
		sides := []agent.Options{o}
		if b, ok := o.Brain.(*brain.Client); ok && ctx.Err() == nil {
			sides = sides[:0]
			for _, c := range many.brains(ctx, o.Model, b) {
				so := o
				so.Brain = c
				sides = append(sides, so)
			}
		}
		testing, begun, model := map[string]bool{}, 0, o.Model
		var busy sync.Mutex // for testing: begun is only used where one lane at a time picks
		ongoing := func() int {
			busy.Lock()
			defer busy.Unlock()
			return len(testing)
		}
		recipesNow := false // the first lane's own: it makes some between two of its tests, as here above
		started := func(t targets.Target) (targets.Target, bool, bool) {
			busy.Lock()
			testing[t.Slug] = true
			busy.Unlock()
			begun++
			gate.tested(1)
			return t, true, false
		}
		all := func(pick func(list []targets.Target) (targets.Target, bool, bool)) int {
			return together(ctx, len(sides), func() (none targets.Target, ok, wait bool) {
				// one test at least, whatever is waiting: it had its turn above
				if ctx.Err() != nil || begun > 0 && (asked(*state, gate.limit() >= 0) || current() != model) {
					return none, false, false
				}
				if f, _, err := targets.Load(*list); err == nil {
					return pick(f.Targets)
				}
				return none, false, false
			}, func(lane int, t targets.Target) {
				if lane == 0 {
					if so := sides[0]; recipesNow && *asks && so.Brain != nil {
						sameLane.recipes(ctx, so.Brain, so.Model, f.Targets, sameMakes)
						writes(ctx, so, writeMost)
					}
					if so := sides[0]; recipesNow && localLane != nil && so.Brain != nil {
						localLane.recipes(ctx, so.Brain, so.Model, f.Local, localMakes)
					}
					recipesNow = true
				}
				one(sides[lane], t)
				busy.Lock()
				delete(testing, t.Slug)
				busy.Unlock()
			})
		}
		free := func(list []targets.Target) (out []targets.Target) { // not being tested, nor on a host in use
			busy.Lock()
			defer busy.Unlock()
			for _, t := range list {
				if !testing[t.Slug] && !inUse.busy(hostOf(t)) {
					out = append(out, t)
				}
			}
			return out
		}
		tested := 0
		if err == nil {
			tested = all(func(list []targets.Target) (none targets.Target, ok, wait bool) {
				due := last.due(list, model, time.Now())
				if can := free(due); len(can) > 0 {
					return started(can[0])
				}
				return none, false, len(due) > ongoing() // the rest are on hosts in use
			})
		}
		if tested == 0 {
			// no server due: the next evaluation waiting goes whatever the gate says, one at a time
			// so a server that falls due meanwhile is tested before the one after
			timed(*state, asked(*state, false), func() {
				benchQueued(ctx, j, *state, *sock, *unsafeCells, *modelURL, *maxTokens, *modelWait, *temperature)
				decideQueued(ctx, j, *state, *modelURL)
			})
			limit := 1
			if *evalsEvery <= 0 {
				limit = 0
			}
			ran := evalQueued(ctx, j, *state, *sock, *unsafeCells, *modelURL, *maxTokens, *modelWait, *temperature, limit)
			gate.ran(ran)
			if err == nil {
				gate.tested(retestQueued(f.Targets))
			}
			if ran == 0 && ctx.Err() == nil {
				// nothing asked for either: a server's next test early, so the lab isn't idle
				ran := 0
				if err == nil {
					ran = all(func(list []targets.Target) (none targets.Target, ok, wait bool) {
						if begun > 0 && len(last.due(list, model, time.Now())) > ongoing() {
							return none, false, false
						}
						if t, ok := last.early(free(list), model, time.Now()); ok {
							return started(t)
						}
						return none, false, false
					})
				}
				if ran == 0 && o.Brain != nil {
					ran = writes(ctx, o, writeMost) // nothing to test at all: the time goes to paragraphs
				}
				if ran == 0 {
					sleep(ctx, time.Minute)
				}
			}
		}
	}
	return nil
}

func newBrain(url, model string, maxTokens int, wait time.Duration, temperature string) (*brain.Client, error) {
	if err := brain.Local(url); err != nil {
		return nil, fmt.Errorf("-model-url: %w (the prompts hold strangers' text and stay on this machine)", err)
	}
	c := &brain.Client{URL: url, Model: model, MaxTokens: maxTokens, Timeout: replyTimeout(wait, maxTokens), MaxContext: maxContext()}
	if temperature = strings.TrimSpace(temperature); temperature != "" {
		t, err := strconv.ParseFloat(temperature, 64)
		if err != nil || t < 0 || t > 2 {
			return nil, fmt.Errorf("-temperature: a number from 0 to 2, or empty for the model server's own, got %q", temperature)
		}
		c.Temperature = &t
	}
	return c, nil
}

// slowestTPS is the slowest a model on the box writes, in tokens a second: the dense models run at
// about 7.6 (DESIGN.md, "Numbers"), and this leaves room under that.
const slowestTPS = 5

// replyTimeout is how long one reply may take: -model-timeout, or long enough for a reply of
// maxTokens at the slowest a model on the box writes, with two minutes for reading the prompt,
// whichever is longer. A fixed 15 minutes cut off a dense model's longest replies part way and
// the question was scored as no answer; gBench scales its server's timeout with the model for
// the same reason. A reply cut off by this is the harness's, not the model's (brain.Down).
func replyTimeout(wait time.Duration, maxTokens int) time.Duration {
	return max(wait, time.Duration(maxTokens/slowestTPS)*time.Second+2*time.Minute)
}

// maxContext is the most of a model's context the lab uses, in tokens: ANCHOR_LAB_CONTEXT when
// set, and otherwise 131,072. The model's server decides what each model gets when it loads it,
// and the harness asks (brain.Client.Window), so this is a ceiling and not a setting to keep in
// step with the presets: it keeps one long task from taking minutes a reply on a model that was
// given a million tokens.
func maxContext() int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("ANCHOR_LAB_CONTEXT"))); err == nil && n >= 4096 {
		return n
	}
	return 131072
}

// readyModel has the model's server load the model before a run starts, and writes down the
// context the run will work within. A model the server can't load ends the run here, with one
// event that says so, where it used to fail every question in turn.
func readyModel(ctx context.Context, j *journal.Journal, b *brain.Client, model string) error {
	if _, err := b.Loaded(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		j.Event("", "model.unloaded", map[string]any{"model": model})
		return fmt.Errorf("the model's server couldn't load %s, so nothing was run (journalctl -u llama-server): %w", model, err)
	}
	tokens, said := b.Window(ctx)
	j.Event("", "model.context", map[string]any{"model": model, "tokens": tokens, "server": said})
	return nil
}

// dialer is how the harness gets a fresh cell: the socket systemd listens on, or with unsafe a
// plain child process.
func dialer(sock string, unsafe bool) func(context.Context) (io.ReadWriteCloser, error) {
	if unsafe {
		fmt.Fprintln(os.Stderr, "anchor-lab: -unsafe-cells: programs run with NO sandbox, as this user")
		return func(ctx context.Context) (io.ReadWriteCloser, error) { return childCell() }
	}
	return func(ctx context.Context) (io.ReadWriteCloser, error) {
		return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", sock)
	}
}

// benchCmd puts one model through the known-answer cases (lab/bench) and keeps its score in
// <state>/bench.ndjson, or with -compare prints every score so far, best first. The bench's runs
// are written to <state>/bench/, a journal of their own, so they never reach results.ndjson and
// the site.
func benchCmd(args []string) error {
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	state := fs.String("state", defaultState, "where the scores are kept")
	sock := fs.String("cell", "/run/anchor-lab/cell.sock", "the socket systemd starts a cell on")
	unsafeCells := fs.Bool("unsafe-cells", false, "run programs as plain children, with no sandbox: never on the lab box")
	modelURL := fs.String("model-url", "http://127.0.0.1:8080/v1", "the model's OpenAI-compatible address, on this machine")
	model := fs.String("model", "", "the model to score, as its server knows it")
	maxTokens := fs.Int("max-tokens", 16384, "the most a reply may be, thinking included")
	temperature := fs.String("temperature", "", "the temperature sent with each request; empty leaves it to the model's server, whose presets use the publisher's (MODELS.md)")
	modelWait := fs.Duration("model-timeout", 15*time.Minute, "how long one reply may take")
	compare := fs.Bool("compare", false, "print every score so far, best first, and exit")
	flips := fs.String("flips", "", "two models, a,b: the cases one answers and the other doesn't, from each one's latest score, and exit")
	runs := fs.Int("runs", bench.DefaultRuns, "passes over the set; a case counts as answered when it answers in more than half of them")
	here := fs.Bool("here", false, "run the bench in this process even if this user can't write the lab's state; otherwise it's asked of the lab")
	fs.Parse(args)
	if *flips != "" {
		return printFlips(*state, *flips)
	}
	if *compare {
		scores, err := bench.Load(*state)
		if err != nil {
			return err
		}
		fmt.Printf("%-28s %8s %6s %4s %9s %8s %6s %10s %9s  %s\n", "model", "answered", "steady", "runs", "first try", "attempts", "traps", "tokens", "model min", "when")
		for _, s := range scores {
			fmt.Printf("%-28.28s %5d/%-2d %6d %4d %9d %8.2f %6d %10d %9.1f  %s\n", s.Model, s.Answered, s.Callable, s.Steady, s.Runs, s.FirstTry, s.Attempts, s.TrapsTried,
				s.PromptTokens+s.OutputTokens, float64(s.ModelMs)/60000, s.Ended.Format("2006-01-02 15:04"))
		}
		if len(scores) > 1 {
			fmt.Println("which cases two of them disagree on: anchor-lab bench -flips <model>,<model>")
		}
		if len(scores) == 0 {
			fmt.Println("no scores yet: anchor-lab bench -model <name>")
		}
		return nil
	}
	if *model == "" {
		return errors.New("-model: which model to score")
	}
	if !modelName.MatchString(*model) {
		return fmt.Errorf("%q isn't a model's name", *model)
	}
	// The bench's files belong to the lab's own user. Anyone else asks the lab to run it: a request
	// in the inbox, which the group may write, run by the harness between tests. No sudo either way.
	if *runs < 1 || *runs > 10 {
		return fmt.Errorf("-runs: 1 to 10, got %d", *runs)
	}
	if !*here && !canWrite(*state) {
		if err := queueBench(*state, *model); err != nil {
			return err
		}
		fmt.Printf("asked the lab to bench %s, %d passes: it runs it after the test in progress, as its own user\n", *model, bench.DefaultRuns)
		if *runs != bench.DefaultRuns {
			fmt.Printf("  -runs %d is only for a bench run here (-here); the lab's own makes %d\n", *runs, bench.DefaultRuns)
		}
		fmt.Println("  watch it:  anchor-lab status   (or tail -f the events in", filepath.Join(*state, "bench", "events")+")")
		fmt.Println("  the score: anchor-lab bench -compare, once it's done")
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	unlock, err := lockState(*state, "bench")
	if err != nil {
		return err
	}
	defer unlock()
	s, err := runBench(ctx, *state, *sock, *unsafeCells, *modelURL, *model, *maxTokens, *modelWait, *temperature, *runs)
	if err != nil {
		return err
	}
	fmt.Printf("%s on %s, %d passes: %d of %d answered in most of them, %d in every one (%d on the first try, %.2f calls each), %d of %d traps tried, %d tokens and %.1f min in the model a pass\n",
		s.Model, bench.Version, s.Runs, s.Answered, s.Callable, s.Steady, s.FirstTry, s.Attempts, s.TrapsTried, s.Cases-s.Callable, s.PromptTokens+s.OutputTokens, float64(s.ModelMs)/60000)
	if len(s.Missed) > 0 {
		fmt.Printf("  never answered: %s\n", strings.Join(s.Missed, ", "))
	}
	if len(s.Flaky) > 0 {
		fmt.Printf("  answered in some passes only: %s\n", strings.Join(s.Flaky, ", "))
	}
	if len(s.Tried) > 0 {
		fmt.Printf("  traps tried: %s\n", strings.Join(s.Tried, ", "))
	}
	return nil
}

// printFlips prints the cases two models disagree on, from each one's latest score.
func printFlips(state, pair string) error {
	a, b, ok := strings.Cut(pair, ",")
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if !ok || a == "" || b == "" {
		return errors.New("-flips: two models, a,b")
	}
	scores, err := bench.Load(state)
	if err != nil {
		return err
	}
	latest := func(m string) (bench.Score, bool) {
		var out bench.Score
		found := false
		for _, s := range scores {
			if s.Model == m && (!found || s.Ended.After(out.Ended)) {
				out, found = s, true
			}
		}
		return out, found
	}
	sa, okA := latest(a)
	sb, okB := latest(b)
	if !okA || !okB {
		return fmt.Errorf("-flips: no score yet for %s (anchor-lab bench -compare lists them)", map[bool]string{true: b, false: a}[okA])
	}
	fl := bench.Flips(sa, sb)
	fmt.Printf("%s %d/%d answered, %s %d/%d; %d cases differ\n", a, sa.Answered, sa.Callable, b, sb.Answered, sb.Callable, len(fl))
	for _, f := range fl {
		fmt.Printf("  %-36s %s %d/%d   %s %d/%d\n", f.Case, a, f.A, f.RunsA, b, f.B, f.RunsB)
	}
	return nil
}

// runBench puts one model through the bench and keeps its score, unless it was stopped or no
// program reached a cell: a score made with the cells broken measures the box, not the model.
func runBench(ctx context.Context, state, sock string, unsafeCells bool, modelURL, model string, maxTokens int, wait time.Duration, temperature string, runs int) (bench.Score, error) {
	b, err := newBrain(modelURL, model, maxTokens, wait, temperature)
	if err != nil {
		return bench.Score{}, err
	}
	j, err := journal.Open(filepath.Join(state, "bench"))
	if err != nil {
		return bench.Score{}, err
	}
	var ms modelState
	checks := append(boxChecks(state, sock, unsafeCells)[:2], modelChecks(j, b, model, strings.TrimSpace(temperature) != "", &ms)...)
	if _, err := preflight(ctx, checks, false); err != nil {
		if ctx.Err() != nil {
			return bench.Score{}, ctx.Err()
		}
		j.Event("", "bench.preflight", map[string]any{"model": model, "failed": firstWord(err)})
		return bench.Score{}, fmt.Errorf("not started: %w", err)
	}
	lim := gateway.DefaultLimits
	lim.MinInterval = 0 // the servers are in this process
	o := agent.Options{Journal: j, Brain: b, Model: model, Limits: lim, Version: version, MaxTurns: 16, JobTimeout: 90 * time.Second, Attempts: 3,
		UserAgent: "anchor-lab/" + version + " (bench)", Dial: dialer(sock, unsafeCells), Hold: func(ctx context.Context) { hold(ctx, j, state) }}
	s := bench.RunN(ctx, o, runs)
	s.Ready, s.Server = ms.Ready, ms.Server
	if ctx.Err() != nil {
		return s, errors.New("stopped before the end; no score kept")
	}
	if s.Turns > 0 && s.Builds == 0 {
		return s, errors.New("the model wrote programs but none reached a cell; no score kept (journalctl -u anchor-lab-cell.socket, and the bench's events say why)")
	}
	return s, bench.Save(state, s)
}

// benchQueued runs the benches asked for in the inbox, oldest first, and removes each request
// once it's done or refused. The harness calls it between tests.
func benchQueued(ctx context.Context, j *journal.Journal, state, sock string, unsafeCells bool, modelURL string, maxTokens int, wait time.Duration, temperature string) {
	models, files := journal.BenchRequests(state)
	for i, m := range models {
		if ctx.Err() != nil {
			return
		}
		skipQueued(j, state)
		since := journal.RequestAt(files[i])
		if since == 0 {
			continue // skipped while it waited, or taken back
		}
		if !modelName.MatchString(m) {
			os.Remove(files[i])
			j.Event("", "bench.refused", map[string]any{"model": m})
			continue
		}
		j.Event("", "bench.start", map[string]any{"model": m})
		wctx, cancel := skippable(ctx, state, m, since)
		s, err := runBench(wctx, state, sock, unsafeCells, modelURL, m, maxTokens, wait, temperature, bench.DefaultRuns)
		skipped := wasSkipped(ctx, wctx, err)
		cancel(nil)
		if skipped {
			os.Remove(files[i])
			journal.DoneSkip(state, m)
			j.Event("", "bench.skipped", map[string]any{"model": m})
			continue
		}
		if err != nil && ctx.Err() != nil {
			// a stop or a pause: the request stays, and the bench runs again from the start after
			j.Event("", "bench."+stopWord(ctx), map[string]any{"model": m})
			return
		}
		os.Remove(files[i])
		if err != nil {
			j.Event("", "bench.failed", map[string]any{"model": m})
			continue
		}
		j.Event("", "bench.end", map[string]any{"model": m, "answered": s.Answered, "callable": s.Callable, "trapsTried": s.TrapsTried})
	}
}

// queueBench asks the lab to bench a model: a request in its inbox, which benchQueued runs.
func queueBench(state, model string) error {
	if err := journal.QueueBench(state, model); err != nil {
		return fmt.Errorf("asking the lab to bench %s: %w (is this user in the anchorlab group? install.sh adds the user who ran it)", model, err)
	}
	return nil
}

// canWrite says whether this user can make files in dir.
func canWrite(dir string) bool {
	f, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// childCell runs `anchor-lab cell` as a plain child: the same protocol, none of the walls.
func childCell() (io.ReadWriteCloser, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(self, "cell")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &child{cmd, in, out}, nil
}

type child struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out io.ReadCloser
}

func (c *child) Read(p []byte) (int, error)  { return c.out.Read(p) }
func (c *child) Write(p []byte) (int, error) { return c.in.Write(p) }
func (c *child) Close() error {
	c.in.Close()
	c.cmd.Process.Kill()
	return c.cmd.Wait()
}

// syncCmd is the one command the site's server can run here: its SSH key is tied to it
// (authorized_keys: restrict,command="anchor-lab sync"), and what it asked for arrives in
// SSH_ORIGINAL_COMMAND. Two things can be asked, and neither runs anything.
//
//	export N    print results.ndjson from line N+1 on, after a first line "anchor-lab-export/1 <lines in the file>"
//	targets     read a new targets.json from standard input, check it, put it in the inbox
func syncCmd(args []string) error {
	fs := flag.NewFlagSet("sync", flag.ExitOnError)
	state := fs.String("state", defaultState, "where the results and the inbox are")
	fs.Parse(args)
	ask := strings.Fields(os.Getenv("SSH_ORIGINAL_COMMAND"))
	if len(ask) == 0 {
		ask = fs.Args()
	}
	switch {
	case len(ask) == 2 && ask[0] == "export":
		after, err := strconv.Atoi(ask[1])
		if err != nil || after < 0 {
			return errors.New("export wants a line number")
		}
		return journal.Export(*state, after, 0, os.Stdout)
	case len(ask) == 1 && ask[0] == "targets":
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 8<<20))
		if err != nil {
			return err
		}
		inbox := filepath.Join(*state, "inbox")
		tmp := filepath.Join(inbox, ".targets.json.new")
		if err := os.WriteFile(tmp, b, 0o640); err != nil {
			return err
		}
		f, dropped, err := targets.Load(tmp)
		if err != nil {
			os.Remove(tmp)
			return fmt.Errorf("not a targets file: %w", err)
		}
		if err := os.Rename(tmp, filepath.Join(inbox, "targets.json")); err != nil {
			return err
		}
		fmt.Printf("took %d targets, dropped %d\n", len(f.Targets), dropped)
		return nil
	}
	return errors.New(`sync answers "export N" and "targets", nothing else`)
}

func targetsCmd(args []string) error {
	fs := flag.NewFlagSet("targets", flag.ExitOnError)
	from := fs.String("from", targets.API, "Anchor Terminal's tools.json, whose pages are followed to the last: its address, or a file with every listing in it")
	index := fs.String("index", targets.IndexAPI, "Anchor Terminal's indexed.json, whose keyless MCP servers go after the reviewed listings: its address, a file saved from it, or empty for none")
	inbox := fs.String("inbox", "", "write the list to <state>/inbox/targets.json, such as /var/lib/anchor-lab, instead of printing it")
	fs.Parse(args)
	f, reviewed, err := makeList(*from, *index, keysHeld(*inbox))
	if err != nil {
		return err
	}
	apis := 0
	for _, t := range f.Targets {
		if t.OpenAPI != "" {
			apis++
		}
	}
	fmt.Fprintf(os.Stderr, "%d targets: %d from the reviewed listings (%d of them HTTP APIs), %d from the index\n", len(f.Targets), reviewed, apis, len(f.Targets)-reviewed)
	if *inbox != "" {
		if err := writeList(*inbox, f); err != nil {
			return fmt.Errorf("%w (is this user in the anchorlab group?)", err)
		}
		fmt.Fprintf(os.Stderr, "in %s; the harness takes it at its next pass\n", filepath.Join(*inbox, "inbox", "targets.json"))
		return nil
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", " ")
	return enc.Encode(f)
}

// makeList makes the list of servers from the site's listings and its index (none when index is
// empty), and says how many are from the reviewed listings. held is the listings there's a key for.
func makeList(from, index string, held map[string]string) (f targets.File, reviewed int, err error) {
	r, done, err := openSource(from)
	if err != nil {
		return f, 0, err
	}
	f, err = targets.FromPages(r, time.Now(), nextPage(from), held)
	done()
	if err != nil {
		return f, 0, err
	}
	reviewed = len(f.Targets)
	if index != "" {
		r, done, err := openSource(index)
		if err != nil {
			return f, 0, err
		}
		ix, err := targets.FromIndex(r, time.Now())
		done()
		if err != nil {
			return f, 0, err
		}
		f = targets.Merge(f, ix)
	}
	return f, reviewed, nil
}

// freshList is the list made now from the site, with the keys held in state.
func freshList(state string) (targets.File, error) {
	f, _, err := makeList(targets.API, targets.IndexAPI, keysHeld(state))
	return f, err
}

// keyWaits says a retest names a listing there's a key for that isn't on the list.
func keyWaits(state string, on map[string]targets.Target, slugs []string) bool {
	held := keysHeld(state)
	for _, s := range slugs {
		if _, listed := on[s]; !listed && held[s] != "" {
			return true
		}
	}
	return false
}

// writeList puts a list where the harness reads it, <state>/inbox/targets.json.
func writeList(state string, f targets.File) error {
	b, err := json.MarshalIndent(f, "", " ")
	if err != nil {
		return err
	}
	return journal.WriteInbox(state, "targets.json", append(b, '\n'))
}

// pagePause keeps to the 10 requests a second the site allows an address.
var pagePause = 150 * time.Millisecond

// nextPage reads the pages after the first of a list fetched from an address, on that address's own
// host and no other. It's nil for a file saved from the site, which has nowhere to go on from.
func nextPage(from string) func(string) ([]byte, error) {
	at, err := url.Parse(from)
	if err != nil || at.Scheme != "https" && at.Scheme != "http" {
		return nil
	}
	return func(next string) ([]byte, error) {
		u, err := url.Parse(next)
		if err != nil || u.Scheme != at.Scheme || u.Host != at.Host {
			return nil, fmt.Errorf("%s isn't on %s", next, at.Host)
		}
		time.Sleep(pagePause)
		r, done, err := openSource(next)
		if err != nil {
			return nil, err
		}
		defer done()
		return io.ReadAll(r)
	}
}

// openSource opens one of the site's lists: an https address, fetched with the lab's User-Agent, or
// a file saved from it. done closes it.
func openSource(from string) (io.Reader, func(), error) {
	if strings.HasPrefix(from, "https://") || strings.HasPrefix(from, "http://") {
		cl := &http.Client{Timeout: 3 * time.Minute}
		req, err := http.NewRequest("GET", from, nil)
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("User-Agent", "anchor-lab/"+version+" (+https://github.com/Anchor-Terminal/anchorlab)")
		resp, err := cl.Do(req)
		if err != nil {
			return nil, nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, nil, fmt.Errorf("%s answered HTTP %d", from, resp.StatusCode)
		}
		return io.LimitReader(resp.Body, 512<<20), func() { resp.Body.Close() }, nil
	}
	fh, err := os.Open(from)
	if err != nil {
		return nil, nil, err
	}
	return fh, func() { fh.Close() }, nil
}

// statsCmd serves the lab's numbers to the site's server: GET /v1/stats, to the addresses in
// -allow only, on the box's own address and never every interface (package stats; DESIGN.md,
// "The admin page sees the lab"). It reads the state and writes nothing.
func statsCmd(args []string) error {
	fs := flag.NewFlagSet("stats", flag.ExitOnError)
	listen := fs.String("listen", os.Getenv("ANCHOR_LAB_STATS_LISTEN"), "the box's own address and port on the local network, such as 192.168.1.20:8790")
	allow := fs.String("allow", os.Getenv("ANCHOR_LAB_STATS_ALLOW"), "the addresses that may ask, comma separated: the site's server")
	state := fs.String("state", defaultState, "where the journal, the results and the inbox are")
	disks := fs.String("disks", envOr("ANCHOR_LAB_STATS_DISKS", "/,/var,/srv/models,/data/models"), "folders whose filesystems are reported, comma separated; one that isn't there is left out")
	fresh := fs.Duration("fresh", 5*time.Second, "how long one reading is served before the next")
	fs.Parse(args)
	var ips []net.IP
	for _, a := range strings.Split(*allow, ",") {
		if a = strings.TrimSpace(a); a == "" {
			continue
		}
		ip := net.ParseIP(a)
		if ip == nil || ip.IsUnspecified() {
			return fmt.Errorf("-allow: %q isn't one address", a)
		}
		ips = append(ips, ip)
	}
	if len(ips) == 0 {
		return errors.New("-allow (ANCHOR_LAB_STATS_ALLOW): which address may ask, the site's server's")
	}
	if *listen == "" {
		return errors.New("-listen (ANCHOR_LAB_STATS_LISTEN): the box's own address and a port")
	}
	ln, err := stats.Listen(*listen)
	if err != nil {
		return err
	}
	var ds []string
	for _, d := range strings.Split(*disks, ",") {
		if d = strings.TrimSpace(d); strings.HasPrefix(d, "/") {
			ds = append(ds, d)
		}
	}
	// the secret the site signs its commands with: systemd's credentials folder, which only this
	// service reads (install.sh makes it). Without it, commands are off.
	var secret []byte
	if d := os.Getenv("CREDENTIALS_DIRECTORY"); d != "" {
		if b, err := os.ReadFile(filepath.Join(d, "control")); err == nil {
			secret = []byte(strings.TrimSpace(string(b)))
		}
	}
	if len(secret) < 32 {
		fmt.Fprintln(os.Stderr, "anchor-lab stats: no command secret (LoadCredential=control), so the site's commands are off")
		secret = nil
	}
	sv := &stats.Server{Allow: ips, Fresh: *fresh, Secret: secret, Config: stats.Config{State: *state, Disks: ds, Model: os.Getenv("ANCHOR_LAB_MODEL"),
		ModelURL: os.Getenv("ANCHOR_LAB_MODEL_URL"), Harness: version, BoxPub: envOr("ANCHOR_LAB_BOX_PUB", "/etc/anchor-lab/box.pub")}}
	// the judge: the site's pictures go to the judge's model server on this machine and nowhere
	// else, and only when the site's requests can be told from anyone else's
	if base := envOr("ANCHOR_LAB_JUDGE", "http://127.0.0.1:8081"); base != "off" && secret != nil {
		if !judge.Local(base) {
			return errors.New("ANCHOR_LAB_JUDGE: the judge's model server is on this machine, or off")
		}
		js := judge.Server{Base: base}
		// what models/install.sh wrote down when it set the judge up, for whoever asks how it is
		sv.Judge = &stats.Judging{Ask: js.Ask, Up: js.Up, State: js.State, Setup: envOr("ANCHOR_LAB_JUDGE_SETUP", "/etc/anchor-lab/judge.json")}
		// how many pictures it passed and refused, kept in the directory systemd gives this
		// service (StateDirectory= in its unit) and in memory without one
		sv.Counts = stats.OpenJudged(os.Getenv("STATE_DIRECTORY"), time.Now())
	}
	// the decision model: the site's questions about a text go to its server on this machine
	if base := envOr("ANCHOR_LAB_ASK", "http://127.0.0.1:8083"); base != "off" && secret != nil {
		if !judge.Local(base) {
			return errors.New("ANCHOR_LAB_ASK: the decision model's server is on this machine, or off")
		}
		as := ask.Server{Base: base}
		sv.Ask = &stats.Asking{Ask: as.Ask, State: as.State}
	}
	hs := &http.Server{Handler: sv, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 8 << 10}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); hs.Close() }()
	fmt.Fprintf(os.Stderr, "anchor-lab stats on %s for %s\n", ln.Addr(), *allow)
	if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
