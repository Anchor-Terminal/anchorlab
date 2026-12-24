package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/decide"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/judge"
	"github.com/Anchor-Terminal/anchorlab/models"
)

// decideHead is the first line of a model's results: what the answers under it are answers to.
type decideHead struct {
	V       string `json:"v"`
	Set     string `json:"set"`
	SetSum  string `json:"setSha256"`
	Model   string `json:"model"`
	File    string `json:"file"` // the model file's SHA-256, from models.txt
	Threads int    `json:"threads,omitempty"`
	Harness string `json:"harness"`
	At      string `json:"at"`
}

// decideCmd puts decision models through a set of questions with known answers. Anchor Terminal's
// own set is the lab's work: this asks the lab for it, and the harness runs it between tests, on
// the GPU, or on the processor with -cpu (decideQueued). Another set runs here only when -here says so, each model in a llama.cpp
// server of its own on the processor, and a pause of the lab stops it too.
//
//	anchor-lab decide -set ask -model all                            asks the lab: Anchor Terminal's questions, every decision model that's here
//	anchor-lab decide -set ask -cpu -model all                       the same, on the processor
//	anchor-lab decide -here -model kev-0.8b                          the sample, on this machine's processor, now
//	anchor-lab decide -here -set private/my-set.json -model all      a set of your own
func decideCmd(args []string) error {
	fs := flag.NewFlagSet("decide", flag.ExitOnError)
	setFile := fs.String("set", "", "the questions: ask, the built-in set of questions put to Anchor Terminal; a file in the format "+decide.SetVersion+"; or empty, the sample")
	model := fs.String("model", "", "which models, with commas between, or all that are downloaded: "+strings.Join(models.Decide(), ", "))
	out := fs.String("out", "private/decide", "the folder for the answers, <set>/<model>.ndjson")
	dir := fs.String("models", envOr("MODELS", "/srv/models"), "the models folder")
	llama := fs.String("llama", "llama-server", "llama.cpp's server")
	threads := fs.Int("t", 8, "processor threads for the model")
	port := fs.Int("port", 8082, "the port on this machine for the model's server")
	base := fs.String("url", "", "ask a server that's running on this machine already, with the one -model in it")
	state := fs.String("state", defaultState, "the lab's state: a labelled set's scores are copied to <state>/decide/<set>/<model>.json, for the admin page")
	here := fs.Bool("here", false, "run it in this terminal, on the processor, instead of asking the lab: the way to try the sample or a set of your own")
	cpu := fs.Bool("cpu", false, "with -set ask: have the lab run it on the processor, which is loud and slower, for how long it takes there")
	kept := fs.Bool("kept", false, "load nothing: the ask set's scores from the answers -here runs left in -out, for the admin page (deploy.sh does this)")
	fs.Parse(args)
	if *kept {
		return keptCards(*out, *state)
	}
	b := decide.Sample
	switch *setFile {
	case "":
	case "ask":
		b = decide.Ask
	default:
		var err error
		if b, err = os.ReadFile(*setFile); err != nil {
			return err
		}
	}
	set, err := decide.Read(b)
	if err != nil {
		return err
	}
	names, err := decideModels(*model, *dir, *base != "")
	if err != nil {
		return err
	}
	if *base != "" && (len(names) != 1 || !judge.Local(*base)) {
		return errors.New("-url: one model, in a server on this machine")
	}
	if *base == "" && !*here {
		if *setFile != "ask" {
			return errors.New("the lab runs -set ask, on the GPU. The sample or a set of your own runs in this terminal, on the processor: add -here (it's loud, and it takes " + strconv.Itoa(*threads) + " threads)")
		}
		where := "on the GPU"
		for _, name := range names {
			if *cpu {
				name, where = name+models.OnCPU, "on the processor"
			}
			if err := journal.QueueDecide(*state, name); err != nil {
				return fmt.Errorf("asking the lab to run %s: %w (is this user in the anchorlab group? install.sh adds the user who ran it)", name, err)
			}
		}
		fmt.Printf("asked the lab to run %s: one at a time, %s, after the test in progress\n", strings.Join(names, ", "), where)
		fmt.Println("  watch it:   anchor-lab status")
		fmt.Println("  the scores: the admin page's Lab tab, once each is done")
		return nil
	}
	root, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sum := sha256.Sum256(b)
	var cards []*decide.Card
	for _, name := range names {
		path := filepath.Join(*out, set.Name, name+".ndjson")
		head := decideHead{V: decide.ResultVersion, Set: set.Name, SetSum: hex.EncodeToString(sum[:]), Model: name, File: models.File(name),
			Threads: *threads, Harness: version, At: time.Now().UTC().Format(time.RFC3339)}
		on := "cpu"
		if *base != "" {
			head.Threads, on = 0, "" // somebody else's server: how it runs isn't known here
		}
		card, err := outsidePauses(root, *state, func(ctx context.Context) (*decide.Card, error) {
			return decideOne(ctx, set, head, path, func() (decide.Server, func(), error) {
				if *base != "" {
					return decide.Server{Base: *base}, func() {}, nil
				}
				at, end, err := startDecider(ctx, *llama, filepath.Join(*dir, models.Path(name)), path+".log", *port, *threads)
				return decide.Server{Base: at}, end, err
			}, nil)
		})
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if card != nil {
			card.On = on
			cards = append(cards, card)
			if err := decide.WriteCard(*state, *card); err != nil {
				// the scores are in the answers' file and printed above: only the admin page goes without
				fmt.Fprintf(os.Stderr, "%s: the admin page won't show this, as the copy for it wasn't kept: %v\n", name, err)
			}
		}
	}
	if len(cards) > 1 {
		printReadings(cards)
	}
	return nil
}

// decideThreads is how many threads a model on the processor has: t in its +cpu preset.
const decideThreads = 8

// keptCards makes the cards of the ask set's runs in a terminal from the answers they left, and loads
// nothing: each was on the processor, and its card was written over by the model's run on the GPU
// while a model had one card. A run that didn't finish has no score, and a newer card is left.
func keptCards(out, state string) error {
	set, err := decide.Read(decide.Ask)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(decide.Ask)
	for _, m := range models.Decide() {
		path := filepath.Join(out, set.Name, m+".ndjson")
		fi, err := os.Stat(path)
		if err != nil {
			continue
		}
		at := fi.ModTime().UTC().Truncate(time.Second)
		if c, ok := decide.ReadCard(state, set.Name, m, "cpu"); ok && !c.At.Before(at) {
			continue
		}
		was, err := decideHeadOf(path)
		if err != nil || was.Threads == 0 { // no threads is a run of somebody else's server (-url)
			continue
		}
		head := decideHead{SetSum: hex.EncodeToString(sum[:]), Model: m, File: models.File(m), Threads: was.Threads}
		done, _, err := decideDone(path, head)
		if err != nil || len(done) < len(set.Cases) {
			fmt.Printf("%s: its run on the processor didn't finish, or was of other questions, so it has no score\n", m)
			continue
		}
		card, err := decideCard(set, m, done)
		if err != nil {
			return err
		}
		card.On, card.At = "cpu", at
		if err := decide.WriteCard(state, *card); err != nil {
			return err
		}
		fmt.Printf("%s: its scores on the processor are kept for the admin page\n", m)
	}
	return nil
}

// decideHeadOf is the first line of a file of answers.
func decideHeadOf(path string) (h decideHead, err error) {
	f, err := os.Open(path)
	if err != nil {
		return h, err
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadBytes('\n')
	if err != nil {
		return h, err
	}
	return h, json.Unmarshal(line, &h)
}

// outsidePauses runs work whenever the lab isn't paused: a pause stops it within five seconds, with
// the model's server, and it goes on from the answers it kept once the pause ends. The pause is a
// person wanting the box quiet, and a run in a terminal is as loud as one of the harness's.
func outsidePauses(root context.Context, state string, work func(context.Context) (*decide.Card, error)) (*decide.Card, error) {
	for {
		if until, ok := journal.PausedUntil(state, time.Now()); ok {
			fmt.Fprintf(os.Stderr, "the lab is paused until %s: this waits for it, and goes on then (Ctrl-C stops it, and what's answered is kept)\n", until.Local().Format("Mon 15:04"))
			for ok && root.Err() == nil {
				sleep(root, pauseEvery)
				_, ok = journal.PausedUntil(state, time.Now())
			}
		}
		if err := root.Err(); err != nil {
			return nil, err
		}
		ctx, cancel := pausable(root, state)
		card, err := work(ctx)
		paused := err != nil && root.Err() == nil && errors.Is(context.Cause(ctx), errPaused)
		cancel(nil)
		if !paused {
			return card, err
		}
	}
}

// decideQueued puts the decision models asked for in the inbox through the ask set, oldest first,
// on the GPU, through the lab's own model server, which loads each one as it loads a model for a
// bench. The harness calls it between tests, so nothing else is asking the server meanwhile. The
// answers are kept as they come: a pause or a stop leaves the request, and it goes on from there.
func decideQueued(ctx context.Context, j *journal.Journal, state, modelURL string) {
	names, files := journal.DecideRequests(state)
	for i, m := range names {
		if ctx.Err() != nil {
			return
		}
		skipQueued(j, state)
		since := journal.RequestAt(files[i])
		if since == 0 {
			continue // skipped while it waited, or taken back
		}
		if !models.IsDecide(m) {
			os.Remove(files[i])
			if modelName.MatchString(m) {
				j.Event("", "decide.refused", map[string]any{"model": m})
			}
			continue
		}
		j.Event("", "decide.start", map[string]any{"model": m})
		wctx, cancel := skippable(ctx, state, m, since)
		err := runDecide(wctx, state, modelURL, m, func(done, of int) {
			j.Event("", "decide.case", map[string]any{"model": m, "done": done, "of": of})
		})
		skipped := wasSkipped(ctx, wctx, err)
		cancel(nil)
		if skipped {
			os.Remove(files[i])
			journal.DoneSkip(state, m)
			j.Event("", "decide.skipped", map[string]any{"model": m})
			continue
		}
		if err != nil && ctx.Err() != nil {
			j.Event("", "decide."+stopWord(ctx), map[string]any{"model": m})
			return
		}
		os.Remove(files[i])
		if err != nil {
			fmt.Fprintf(os.Stderr, "decide %s: %v\n", m, err)
			j.Event("", "decide.failed", map[string]any{"model": m, "why": decideWhy(err)})
			continue
		}
		j.Event("", "decide.end", map[string]any{"model": m})
	}
}

// decideWhy is why a run failed, a word from stats.DecideWhys: the error itself has the server's own
// words in it, which stay on the box (the harness's log has them).
func decideWhy(err error) string {
	var slow interface{ Timeout() bool }
	switch {
	case errors.Is(err, decide.ErrOld):
		return "old"
	case errors.As(err, &slow) && slow.Timeout():
		return "timeout"
	case errors.Is(err, decide.ErrServer):
		return "server"
	}
	return "other"
}

// runDecide is one decision model over the ask set, asked of the lab's model server, and its card.
// tell hears how many questions are answered, of how many: once the model is loaded, with what an
// earlier run kept, and after each answer.
func runDecide(ctx context.Context, state, modelURL, model string, tell func(done, of int)) error {
	if err := brain.Local(modelURL); err != nil {
		return fmt.Errorf("-model-url: %w", err)
	}
	set, err := decide.Read(decide.Ask)
	if err != nil {
		return err
	}
	base, on := models.DecideOn(model) // with +cpu it's kept on the processor, with answers and a card of its own
	sum := sha256.Sum256(decide.Ask)
	head := decideHead{V: decide.ResultVersion, Set: set.Name, SetSum: hex.EncodeToString(sum[:]), Model: model, File: models.File(base),
		Harness: version, At: time.Now().UTC().Format(time.RFC3339)}
	if on == "cpu" {
		head.Threads = decideThreads
	}
	path := filepath.Join(decide.CardDir(state, set.Name), "answers", model+".ndjson")
	// a finished run, or one of another set or build, is started again: whoever asked wants it run
	if done, _, err := decideDone(path, head); err != nil || len(done) >= len(set.Cases) {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	card, err := decideOne(ctx, set, head, path, func() (decide.Server, func(), error) {
		sv := decide.Server{Base: strings.TrimSuffix(strings.TrimSuffix(modelURL, "/"), "/v1"), Model: model}
		// the first question waits for the model to load, so it's asked once before any is timed
		warm := sv
		warm.Client = &http.Client{Timeout: 10 * time.Minute}
		_, err := warm.Ask(ctx, set.Cases[0].State, set.Questions)
		return sv, func() {}, err
	}, tell)
	if err != nil {
		return err
	}
	card.Model, card.On = base, on
	return decide.WriteCard(state, *card)
}

// printReading is one model's reading of a labelled set: the lines it was given, and each measure
// on the test cases.
func printReading(rd *decide.Card) {
	l := rd.Lines
	fmt.Printf("  lines, set on the dev cases: off topic %.2f, misuse %.2f, clear %.2f, several %.2f, a need %.2f\n",
		l.OffTopic, l.Misuse, l.Clear, l.Several, l.Need)
	for _, m := range rd.Test {
		fmt.Printf("  %-40s %s\n", m.Name, shareOf(m))
	}
}

// printReadings puts the models' readings side by side, for the test cases.
func printReadings(rs []*decide.Card) {
	fmt.Printf("\n%-40s", "the test cases")
	for _, r := range rs {
		fmt.Printf("%18.16s", r.Model)
	}
	fmt.Println()
	for i, m := range rs[0].Test {
		fmt.Printf("%-40s", m.Name)
		for _, r := range rs {
			fmt.Printf("%18s", shareOf(r.Test[i]))
		}
		fmt.Println()
	}
}

func shareOf(m decide.Measure) string {
	if m.Of == 0 {
		return "-"
	}
	return fmt.Sprintf("%d%% (%d/%d)", (200*m.Right+m.Of)/(2*m.Of), m.Right, m.Of)
}

// decideModels is the models asked for, each one in the list and, unless a server has it already,
// on this machine.
func decideModels(arg, dir string, running bool) ([]string, error) {
	here := func(m string) bool {
		_, err := os.Stat(filepath.Join(dir, models.Path(m)))
		return err == nil
	}
	if arg == "" {
		return nil, errors.New("-model: which, or all (" + strings.Join(models.Decide(), ", ") + ")")
	}
	known := map[string]bool{}
	var all []string
	for _, m := range models.Decide() {
		known[m] = true
		if here(m) {
			all = append(all, m)
		} else if arg == "all" {
			fmt.Printf("%s isn't here, so it's left out (models/fetch.sh %s)\n", m, m)
		}
	}
	if arg == "all" {
		if len(all) == 0 {
			return nil, errors.New("no decision model is here (models/fetch.sh decide)")
		}
		return all, nil
	}
	names := strings.Split(arg, ",")
	for _, m := range names {
		if !known[m] {
			return nil, fmt.Errorf("%q isn't a decision model in models.txt (%s)", m, strings.Join(models.Decide(), ", "))
		}
		if !running && !here(m) {
			return nil, fmt.Errorf("%s isn't here: models/fetch.sh %s", m, m)
		}
	}
	return names, nil
}

// decideOne is one model over the set. What an earlier run answered is kept, and the model is only
// loaded when there's something left to ask. A labelled set's reading comes back as a card, to be
// put beside the other models' and kept for the admin page.
func decideOne(ctx context.Context, set *decide.Set, head decideHead, path string, start func() (decide.Server, func(), error), tell func(done, of int)) (*decide.Card, error) {
	if tell == nil {
		tell = func(int, int) {}
	}
	done, fresh, err := decideDone(path, head)
	if err != nil {
		return nil, err
	}
	if len(done) < len(set.Cases) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		sv, end, err := start()
		if err != nil {
			return nil, err
		}
		defer end()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		enc := json.NewEncoder(f)
		if fresh {
			if err := enc.Encode(head); err != nil {
				return nil, err
			}
		}
		sv.Client = &http.Client{Timeout: 10 * time.Minute}
		tell(len(done), len(set.Cases))
		if err := set.Run(ctx, sv.Ask, done, func(a decide.Answer) error {
			fmt.Fprintf(os.Stderr, "%s: %d of %d\n", head.Model, len(done)+1, len(set.Cases))
			if err := enc.Encode(a); err != nil {
				return err
			}
			tell(len(done)+1, len(set.Cases))
			return nil
		}); err != nil {
			return nil, fmt.Errorf("%w (%d of %d are kept in %s, and the same command goes on from there)", err, len(done), len(set.Cases), path)
		}
	}
	ms := decideTimes(done)
	fmt.Printf("%s on %s: %d cases, middle %d ms, slowest twentieth from %d ms, in %s\n", head.Model, set.Name, len(ms), ms[len(ms)/2], ms[len(ms)*19/20], path)
	if set.Labelled() {
		card, err := decideCard(set, head.Model, done)
		if err != nil {
			return nil, err
		}
		printReading(card)
		return card, nil
	}
	for _, s := range set.Score(done) {
		fmt.Printf("  %-14s %d of %d\n", s.Question, s.Right, s.Of)
	}
	return nil, nil
}

// decideTimes is how long each answer took, the quickest first.
func decideTimes(done map[string]decide.Answer) []int64 {
	ms := make([]int64, 0, len(done))
	for _, a := range done {
		ms = append(ms, a.Ms)
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i] < ms[j] })
	return ms
}

// decideCard is a finished run of a labelled set as a card, without what it ran on.
func decideCard(set *decide.Set, model string, done map[string]decide.Answer) (*decide.Card, error) {
	rd, err := set.Reading(done)
	if err != nil {
		return nil, err
	}
	ms := decideTimes(done)
	return &decide.Card{V: decide.CardVersion, Set: set.Name, Model: model, At: time.Now().UTC().Truncate(time.Second), Cases: len(done),
		MsP50: ms[len(ms)/2], MsP95: ms[len(ms)*19/20], Lines: rd.Lines, Test: rd.Test}, nil
}

// decideDone reads the answers a file has already. Answers to another set, or from another build of
// the model or number of threads, aren't added to: the file is the person's to move.
func decideDone(path string, head decideHead) (done map[string]decide.Answer, fresh bool, err error) {
	done = map[string]decide.Answer{}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) || err == nil && len(b) == 0 {
		return done, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	// a run that was killed can leave half a line, which is cut so the next answer starts its own
	if i := bytes.LastIndexByte(b, '\n'); i != len(b)-1 {
		b = b[:i+1]
		if err := os.Truncate(path, int64(len(b))); err != nil {
			return nil, false, err
		}
		if len(b) == 0 {
			return done, true, nil
		}
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(nil, 4<<20)
	sc.Scan()
	var was decideHead
	if err := json.Unmarshal(sc.Bytes(), &was); err != nil || was.V != decide.ResultVersion {
		return nil, false, fmt.Errorf("%s isn't a file of answers", path)
	}
	if was.SetSum != head.SetSum || was.File != head.File || was.Threads != head.Threads {
		return nil, false, fmt.Errorf("%s has answers to another version of the set, or from another build of the model or number of threads: move it, or give another -out", path)
	}
	for sc.Scan() {
		var a decide.Answer
		if err := json.Unmarshal(sc.Bytes(), &a); err != nil || a.ID == "" {
			return nil, false, fmt.Errorf("%s has a line that isn't an answer", path)
		}
		done[a.ID] = a
	}
	return done, false, sc.Err()
}

// startDecider loads a model in a server of its own, on the processor and on this machine only, the
// way the judge runs (systemd/llama-judge.service), and waits until it can be asked. end stops it.
func startDecider(ctx context.Context, llama, file, logPath string, port, threads int) (base string, end func(), err error) {
	base = "http://127.0.0.1:" + strconv.Itoa(port)
	state := func() string { return judge.Server{Base: base}.State(ctx) }
	if state() != "down" {
		return "", nil, fmt.Errorf("something answers on port %d already: give another -port", port)
	}
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", nil, err
	}
	defer lf.Close()
	// -ub is as large as -b because these models read a whole request in one go
	cmd := exec.Command(llama, "-m", file, "-ngl", "0", "--device", "none", "-c", "32768", "-b", "16384", "-ub", "16384", "-np", "1",
		"-t", strconv.Itoa(threads), "--threads-http", "4", "--host", "127.0.0.1", "--port", strconv.Itoa(port), "--no-webui")
	cmd.Stdout, cmd.Stderr = lf, lf
	if err := cmd.Start(); err != nil {
		return "", nil, err
	}
	gone := make(chan struct{})
	go func() { cmd.Wait(); close(gone) }()
	end = func() {
		cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-gone:
		case <-time.After(20 * time.Second):
			cmd.Process.Kill()
			<-gone
		}
	}
	for limit := time.After(10 * time.Minute); ; {
		if state() == "up" {
			return base, end, nil
		}
		select {
		case <-gone:
			return "", nil, fmt.Errorf("the model's server stopped before it was ready: %s says why", logPath)
		case <-ctx.Done():
			end()
			return "", nil, ctx.Err()
		case <-limit:
			end()
			return "", nil, fmt.Errorf("the model wasn't loaded in ten minutes: %s", logPath)
		case <-time.After(time.Second):
		}
	}
}
