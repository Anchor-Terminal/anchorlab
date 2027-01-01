package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Anchor-Terminal/anchorlab/journal"
)

// The spare cores fuzz the lab's own code: they make up answers no server has sent yet, and look for one
// that breaks a rule the code has to keep, such as a key never being left in what's kept (DESIGN.md, "The
// spare cores try to break the lab's own code"). It's a service of its own, last in line for a core, with
// no network and no key.
const (
	spareSlice = 10 * time.Minute // one target's turn
	spareFirst = time.Hour        // of one core's time, for a target whose program is new
	spareAgain = 10 * time.Minute // and after each rest
	spareRest  = 24 * time.Hour
	spareBeat  = 3 * time.Second  // how often it says what it's doing
	spareTrial = 10 * time.Minute // a trial older than this is one the harness left behind
)

type spare struct {
	state, dir string
	most       int // cores at most
	fixed      bool
	now        func() time.Time
	slice      time.Duration
	poll       time.Duration

	work journal.SpareWork
	bins map[string]spareBin // by target
}

type spareBin struct{ path, pkg, name, build string }

// spareCmd is anchor-lab spare.
func spareCmd(args []string) error {
	fs := flag.NewFlagSet("spare", flag.ExitOnError)
	state := fs.String("state", defaultState, "the lab's state")
	dir := fs.String("dir", "/usr/local/lib/anchor-lab/fuzz", "the fuzz binaries build.sh makes")
	most := fs.String("cores", "", "cores to use at most: empty for half of them, 0 for none")
	always := fs.Bool("always", false, "use that many without waiting for the harness to say how many the model can spare")
	fs.Parse(args)
	n := runtime.NumCPU() / 2
	if *most != "" {
		var err error
		if n, err = strconv.Atoi(*most); err != nil || n < 0 {
			return fmt.Errorf("-cores %s isn't a number of cores", *most)
		}
	}
	n = min(n, runtime.NumCPU())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// absolute, since each program runs in a folder of its own
	where, err := filepath.Abs(*state)
	bins, err2 := filepath.Abs(*dir)
	if err := errors.Join(err, err2); err != nil {
		return err
	}
	s := &spare{state: where, dir: bins, most: n, fixed: *always, now: time.Now, slice: spareSlice, poll: time.Second}
	if err := s.load(ctx); err != nil {
		return err
	}
	return s.run(ctx)
}

var spareName = regexp.MustCompile(`^Fuzz[A-Za-z0-9_]{0,60}$`)

// load finds the targets, and what's known of each from before.
func (s *spare) load(ctx context.Context) error {
	files, _ := filepath.Glob(filepath.Join(s.dir, "*.test"))
	if len(files) == 0 {
		return fmt.Errorf("no fuzz binaries in %s: ./build.sh makes them and install.sh puts them there", s.dir)
	}
	was := map[string]journal.SpareTarget{}
	if w, ok := journal.LoadSpareWork(s.state); ok {
		for _, t := range w.Tasks {
			was[t.Name] = t
		}
	}
	s.bins, s.work = map[string]spareBin{}, journal.SpareWork{Most: s.most}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		build, pkg := hex.EncodeToString(sum[:6]), strings.TrimSuffix(filepath.Base(f), ".test")
		out, err := exec.CommandContext(ctx, f, "-test.list", "^Fuzz").Output()
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(f), err)
		}
		for _, name := range strings.Fields(string(out)) {
			if !spareName.MatchString(name) {
				continue
			}
			t := journal.SpareTarget{Name: pkg + " " + name, Build: build}
			if old := was[t.Name]; old.Build == build {
				t = old
			}
			if t.Due == 0 {
				t.Due = int(spareFirst.Seconds())
			}
			s.bins[t.Name] = spareBin{path: f, pkg: pkg, name: name, build: build}
			s.work.Tasks = append(s.work.Tasks, t)
		}
	}
	return nil
}

// may is how many cores can work now, and whether that's for a measurement.
func (s *spare) may() (cores int, trial bool) {
	if _, paused := journal.PausedUntil(s.state, s.now()); paused {
		return 0, false
	}
	sp, ok := journal.LoadSpare(s.state)
	switch {
	case ok && sp.Held:
		return 0, false
	case s.fixed:
		return s.most, false
	case !ok || sp.Trial && s.now().Sub(sp.At) > spareTrial:
		return 0, false
	}
	return max(0, min(sp.Cores, s.most)), sp.Trial
}

// next is the target that has waited longest, passing over the ones at rest unless it's a measurement.
func (s *spare) next(trial bool) *journal.SpareTarget {
	var best *journal.SpareTarget
	for i := range s.work.Tasks {
		t := &s.work.Tasks[i]
		if t.Found > 0 || !trial && t.Rest.After(s.now()) { // one that's broken says the same until it's fixed
			continue
		}
		if best == nil || t.Last.Before(best.Last) {
			best = t
		}
	}
	return best
}

func (s *spare) beat(cores int, on string) {
	s.work.At, s.work.Cores, s.work.On = s.now().UTC(), cores, on
	if err := journal.SaveSpareWork(s.state, s.work); err != nil {
		fmt.Fprintln(os.Stderr, "spare:", err)
	}
}

func (s *spare) run(ctx context.Context) error {
	for ctx.Err() == nil {
		cores, trial := s.may()
		var t *journal.SpareTarget
		if cores > 0 {
			t = s.next(trial)
		}
		if t == nil {
			s.beat(0, "")
			sleep(ctx, min(s.poll*3, spareBeat))
			continue
		}
		s.turn(ctx, t, cores, trial)
	}
	s.beat(0, "")
	return nil
}

var (
	spareLine = regexp.MustCompile(`^fuzz: elapsed: .*, execs: (\d+) `)
	spareKept = regexp.MustCompile(`Failing input written to (testdata/fuzz/[A-Za-z0-9_]+/[0-9a-f]+)`)
)

// turn gives one target its time on that many cores, and stops as soon as the cores are wanted back.
func (s *spare) turn(ctx context.Context, t *journal.SpareTarget, cores int, trial bool) {
	b := s.bins[t.Name]
	work, cache := filepath.Join(s.state, "spare", "run", b.pkg), filepath.Join(s.state, "spare", "cache", b.pkg)
	if err := errors.Join(os.MkdirAll(work, 0o750), os.MkdirAll(cache, 0o750)); err != nil {
		fmt.Fprintln(os.Stderr, "spare:", err)
		t.Last, t.Rest = s.now().UTC(), s.now().Add(time.Hour).UTC()
		return
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	// no longer than it has left before its rest, except for a measurement
	last := s.slice
	if left := time.Duration(t.Due-t.CoreSecs) * time.Second / time.Duration(cores); !trial {
		last = min(last, left)
	}
	c := exec.CommandContext(ctx, b.path, "-test.run=^$", "-test.fuzz=^"+b.name+"$", "-test.fuzzcachedir="+cache,
		fmt.Sprintf("-test.fuzztime=%ds", max(1, int(last.Seconds()))), "-test.fuzzminimizetime=10x", "-test.parallel="+strconv.Itoa(cores))
	c.Dir, c.Env = work, append(os.Environ(), "GOMAXPROCS="+strconv.Itoa(cores))
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // its workers go with it
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 5 * time.Second
	r, w := io.Pipe()
	c.Stdout, c.Stderr = w, w
	began := s.now()
	if err := c.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "spare:", err)
		t.Last, t.Rest = began.UTC(), began.Add(time.Hour).UTC()
		return
	}
	type tally struct {
		runs   int64
		kept   []string
		failed bool
		tail   []string
	}
	lines, ended := make(chan string), make(chan error, 1)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(r)
		sc.Buffer(nil, 16<<20)
		for sc.Scan() {
			lines <- sc.Text()
		}
		io.Copy(io.Discard, r)
	}()
	go func() { ended <- c.Wait(); w.Close() }()
	var got tally
	base := *t
	count := func() {
		now := s.now()
		secs := int(now.Sub(began).Round(time.Second).Seconds())
		t.Runs, t.Secs, t.CoreSecs, t.Last = base.Runs+got.runs, base.Secs+secs, base.CoreSecs+secs*cores, now.UTC()
	}
	tick := time.NewTicker(s.poll)
	defer tick.Stop()
	s.beat(cores, t.Name)
	for open := true; open; {
		select {
		case l, ok := <-lines:
			if !ok {
				open = false
				break
			}
			if m := spareLine.FindStringSubmatch(l); m != nil {
				got.runs, _ = strconv.ParseInt(m[1], 10, 64)
				break
			}
			if m := spareKept.FindStringSubmatch(l); m != nil {
				got.kept = append(got.kept, m[1])
			}
			got.failed = got.failed || strings.HasPrefix(strings.TrimSpace(l), "--- FAIL: ")
			if got.tail = append(got.tail, l); len(got.tail) > 20 {
				got.tail = got.tail[1:]
			}
		case <-tick.C:
			if n, tr := s.may(); n != cores || tr != trial {
				stop()
			}
			if s.now().Sub(s.work.At) >= min(spareBeat, 3*s.poll) {
				count()
				s.beat(cores, t.Name)
			}
		}
	}
	err := <-ended
	count()
	switch {
	case got.failed:
		t.Found++
		s.keep(b, got.kept, got.tail)
	case err != nil && ctx.Err() == nil: // it stopped by itself and says nothing of a rule: out of memory, say
		fmt.Fprintf(os.Stderr, "spare: %s stopped: %v\n%s\n", t.Name, err, strings.Join(got.tail, "\n"))
		t.Rest = s.now().Add(time.Hour).UTC()
	case t.CoreSecs >= t.Due:
		t.Rest, t.Due = s.now().Add(spareRest).UTC(), t.CoreSecs+int(spareAgain.Seconds())
	}
	s.beat(0, "")
}

// keep puts what broke a rule where a person finds it: the input, as Go writes one for testdata, and
// what the test said about it. It stays on the box.
func (s *spare) keep(b spareBin, files, said []string) {
	dir := filepath.Join(s.state, "spare", "found")
	os.MkdirAll(dir, 0o750)
	name := b.pkg + "-" + b.name + "-" + b.build
	for _, f := range files {
		if in, err := os.ReadFile(filepath.Join(s.state, "spare", "run", b.pkg, f)); err == nil {
			os.WriteFile(filepath.Join(dir, name+"-"+filepath.Base(f)), in, 0o640)
		}
	}
	os.WriteFile(filepath.Join(dir, name+".txt"), []byte(strings.Join(said, "\n")+"\n"), 0o640)
	// the next build of the same target starts without it: the test that fixes it has it by then
	os.RemoveAll(filepath.Join(s.state, "spare", "run", b.pkg, "testdata", "fuzz", b.name))
	fmt.Fprintf(os.Stderr, "spare: %s %s is broken by an input, kept in %s\n", b.pkg, b.name, dir)
}

// spareCores finds how many of the spare cores can work before n conversations with the model lose more
// than spareLoss of their speed together. rate measures that speed as things are; set lets the service
// have a number of cores and waits until that many are at work, false when they never are.
func spareCores(most int, rate func() (float64, error), set func(cores int) bool) (cores int, alone, with float64, err error) {
	if !set(0) {
		return 0, 0, 0, errNoSpare
	}
	if alone, err = rate(); err != nil {
		return 0, 0, 0, err
	}
	for cores = most; cores > 0; cores /= 2 {
		if !set(cores) {
			return 0, 0, 0, errNoSpare
		}
		if with, err = rate(); err != nil {
			return 0, 0, 0, err
		}
		if with >= (1-spareLoss)*alone {
			return cores, alone, with, nil
		}
	}
	return 0, alone, with, nil
}

const spareLoss = 0.05

var errNoSpare = errors.New("the spare service didn't follow")

// spare measures how many cores the spare service may use beside n lanes of this model, when it runs and
// that isn't known. Between tests only: nothing else has the model.
func (l *lanes) spare(ctx context.Context, model string, n int, props func() (string, error)) {
	w, ok := journal.LoadSpareWork(l.state)
	if !ok || l.now().Sub(w.At) > time.Minute || w.Most < 1 || l.now().Sub(l.spareFailed) < time.Hour {
		return
	}
	build, err := props()
	if err != nil {
		return
	}
	have, known := journal.LoadSpare(l.state)
	if known && !have.Trial && have.Model == model && have.Build == build && have.Lanes == n && have.Cores <= w.Most && l.now().Sub(have.At) < paceAgain {
		return
	}
	if !slices.ContainsFunc(w.Tasks, func(t journal.SpareTarget) bool { return t.Found == 0 }) {
		return // every target is waiting for a fix
	}
	began := l.now()
	round := 0
	say := l.say(model)
	cores, alone, with, err := spareCores(w.Most, func() (float64, error) {
		sum := 0.0
		for range 2 {
			round--
			r, err := together1(ctx, n, round, say)
			if err != nil {
				return 0, err
			}
			sum += r / 2
		}
		return sum, nil
	}, func(cores int) bool {
		from := l.now()
		if journal.SaveSpare(l.state, journal.Spare{Cores: cores, Trial: true, At: from.UTC()}) != nil {
			return false
		}
		for ctx.Err() == nil && l.now().Sub(from) < 45*time.Second {
			if w, ok := journal.LoadSpareWork(l.state); ok && w.Cores == cores && w.At.After(from) {
				sleep(ctx, l.settle) // the workers start one after another
				return true
			}
			sleep(ctx, 250*time.Millisecond)
		}
		return false
	})
	s := journal.Spare{Cores: cores, Model: model, Build: build, Lanes: n, Alone: alone, With: with, At: l.now().UTC()}
	if err != nil {
		s = journal.Spare{At: l.now().UTC()}
		if ctx.Err() == nil {
			l.spareFailed = l.now()
			l.event("spare.failed", map[string]any{"model": model})
		}
	} else {
		l.event("spare.measured", map[string]any{"model": model, "lanes": n, "cores": cores, "alone": alone, "with": with, "ms": l.now().Sub(began).Milliseconds()})
	}
	if journal.SaveSpare(l.state, s) != nil {
		l.spareFailed = l.now()
	}
}

// timed runs something whose times are compared with others', with the spare cores idle.
func timed(state string, waiting bool, do func()) {
	if waiting {
		journal.HoldSpare(state, true)
		defer journal.HoldSpare(state, false)
	}
	do()
}
