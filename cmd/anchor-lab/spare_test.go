package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/journal"
)

// fuzzStub is a program that talks as Go's fuzzing does. FuzzGood finds something new and goes on, FuzzDull
// finds nothing, FuzzBad breaks and FuzzDies is killed.
const fuzzStub = `#!/bin/sh
case "$*" in
*-test.list*) printf 'FuzzGood\nFuzzDull\nFuzzBad\nFuzzDies\nok\n' ;;
*FuzzBad*)
  mkdir -p testdata/fuzz/FuzzBad; echo 'go test fuzz v1' > testdata/fuzz/FuzzBad/0123abcd
  echo '--- FAIL: FuzzBad (0.01s)'; echo '    Failing input written to testdata/fuzz/FuzzBad/0123abcd'; exit 1 ;;
*FuzzDies*) kill -9 $$ ;;
*FuzzDull*) echo 'fuzz: elapsed: 3s, execs: 1000 (10/sec), new interesting: 0 (total: 9)'; echo PASS ;;
*) echo 'fuzz: elapsed: 3s, execs: 500 (10/sec), new interesting: 4 (total: 9)'; sleep 30 ;;
esac
`

func newSpare(t *testing.T) *spare {
	t.Helper()
	state, dir := inbox(t), t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gateway.test"), []byte(fuzzStub), 0o755); err != nil {
		t.Fatal(err)
	}
	s := &spare{state: state, dir: dir, most: 4, now: time.Now, slice: time.Second, poll: 10 * time.Millisecond}
	if err := s.load(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSpareTurns(t *testing.T) {
	s := newSpare(t)
	if len(s.work.Tasks) != 4 {
		t.Fatalf("targets: %+v", s.work.Tasks)
	}
	at := map[string]*journal.SpareTarget{}
	for i := range s.work.Tasks {
		at[strings.TrimPrefix(s.work.Tasks[i].Name, "gateway ")] = &s.work.Tasks[i]
	}
	s.fixed = true
	ctx := context.Background()

	s.turn(ctx, at["FuzzBad"], 4, false)
	if x := at["FuzzBad"]; x.Found != 1 {
		t.Errorf("a broken rule: %+v", x)
	}
	kept, _ := filepath.Glob(filepath.Join(s.state, "spare", "found", "gateway-FuzzBad-*"))
	if len(kept) != 2 {
		t.Errorf("kept: %v", kept)
	}
	s.turn(ctx, at["FuzzDies"], 4, false)
	if x := at["FuzzDies"]; x.Found != 0 || !x.Rest.After(time.Now()) {
		t.Errorf("one that was killed isn't a broken rule, and waits: %+v", x)
	}
	// a target gets an hour of a core for a new program, a day's rest, and ten minutes after it
	dull := at["FuzzDull"]
	if dull.Due != int(spareFirst.Seconds()) {
		t.Errorf("a new program: %+v", dull)
	}
	s.turn(ctx, dull, 4, false)
	if dull.Runs != 1000 || !dull.Rest.IsZero() {
		t.Errorf("its time isn't up: %+v", dull)
	}
	dull.CoreSecs = dull.Due
	s.turn(ctx, dull, 4, false)
	if dull.Runs != 2000 || dull.Rest.Before(time.Now().Add(spareRest-time.Minute)) || dull.Due != dull.CoreSecs+int(spareAgain.Seconds()) {
		t.Errorf("its time is up: %+v", dull)
	}

	// what's left is the good one, whose turn ends when the cores are wanted
	if n := s.next(false); n != at["FuzzGood"] {
		t.Errorf("next is %+v", n)
	}
	journal.SaveSpare(s.state, journal.Spare{Cores: 4, At: time.Now()})
	go func() { time.Sleep(300 * time.Millisecond); journal.HoldSpare(s.state, true) }()
	began := time.Now()
	s.turn(ctx, at["FuzzGood"], 4, false)
	if x := at["FuzzGood"]; time.Since(began) > 10*time.Second || x.Runs != 500 || !x.Rest.IsZero() || x.Found != 0 {
		t.Errorf("held after %v: %+v", time.Since(began), x)
	}

	// a restart knows it all, and another build of the program starts again
	again := &spare{state: s.state, dir: s.dir, now: time.Now}
	if err := again.load(ctx); err != nil || again.work.Tasks[0].Found+again.work.Tasks[1].Found+again.work.Tasks[2].Found+again.work.Tasks[3].Found != 1 {
		t.Errorf("after a restart: %v %+v", err, again.work.Tasks)
	}
	os.WriteFile(filepath.Join(s.dir, "gateway.test"), []byte(fuzzStub+"# another build\n"), 0o755)
	if err := again.load(ctx); err != nil || again.next(false) == nil || again.work.Tasks[0].Runs != 0 {
		t.Errorf("after a new build: %v %+v", err, again.work.Tasks)
	}
	for _, x := range again.work.Tasks {
		if x.Found != 0 {
			t.Errorf("a new build is still broken: %+v", x)
		}
	}
}

// A target is never given more time than it has left, and the cores it has count.
func TestSpareTime(t *testing.T) {
	s := newSpare(t)
	os.WriteFile(filepath.Join(s.dir, "gateway.test"), []byte("#!/bin/sh\ncase \"$*\" in *-test.list*) echo FuzzGood ;; *) echo \"$*\" >> asked; sleep 1.2 ;; esac\n"), 0o755)
	if err := s.load(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.fixed, s.slice = true, 10*time.Minute
	x := &s.work.Tasks[0]
	x.CoreSecs = x.Due - 80
	s.turn(context.Background(), x, 4, false)
	if x.CoreSecs != x.Due-76 {
		t.Errorf("a second of four cores is %d seconds of one", x.CoreSecs-(x.Due-80))
	}
	s.turn(context.Background(), x, 4, true)
	b, _ := os.ReadFile(filepath.Join(s.state, "spare", "run", "gateway", "asked"))
	if got := string(b); !strings.Contains(got, "-test.fuzztime=20s") || !strings.Contains(got, "-test.fuzztime=600s") {
		t.Errorf("asked for %s", got)
	}
}

func TestSpareMay(t *testing.T) {
	s := newSpare(t)
	may := func(want int, why string) {
		t.Helper()
		if n, _ := s.may(); n != want {
			t.Errorf("%s: %d cores, want %d", why, n, want)
		}
	}
	may(0, "the harness hasn't said")
	journal.SaveSpare(s.state, journal.Spare{Cores: 16})
	may(4, "never more than its own most")
	journal.HoldSpare(s.state, true)
	may(0, "held")
	journal.HoldSpare(s.state, false)
	may(4, "and let go")
	journal.SaveSpare(s.state, journal.Spare{Cores: 2, Trial: true, At: time.Now().Add(-time.Hour)})
	may(0, "a trial left behind")
	journal.SaveSpare(s.state, journal.Spare{Cores: 2})
	if err := journal.Pause(s.state, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	may(0, "the lab is paused")
}

func TestSpareCores(t *testing.T) {
	for _, c := range []struct {
		costs map[int]float64 // cores -> the model's speed beside them
		want  int
	}{
		{map[int]float64{0: 100, 16: 97}, 16},
		{map[int]float64{0: 100, 16: 80, 8: 91, 4: 96}, 4},
		{map[int]float64{0: 100, 16: 50, 8: 60, 4: 70, 2: 80, 1: 90}, 0},
	} {
		on := 0
		n, alone, _, err := spareCores(16, func() (float64, error) { return c.costs[on], nil }, func(n int) bool { on = n; return true })
		if err != nil || n != c.want || alone != 100 {
			t.Errorf("%v: %d cores, %v", c.costs, n, err)
		}
	}
	if _, _, _, err := spareCores(4, func() (float64, error) { return 1, nil }, func(n int) bool { return n == 0 }); !errors.Is(err, errNoSpare) {
		t.Errorf("a service that doesn't follow: %v", err)
	}
}

// The harness and the service together: it measures once, says how many cores, and the service uses them.
func TestSpareMeasured(t *testing.T) {
	s := newSpare(t)
	os.WriteFile(filepath.Join(s.dir, "gateway.test"), []byte("#!/bin/sh\ncase \"$*\" in *-test.list*) echo FuzzGood ;; *) sleep 30 ;; esac\n"), 0o755)
	if err := s.load(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { s.run(ctx); close(ended) }()
	defer func() { stop(); <-ended }()
	m := newFakeModel(t, 1, 262144, func(int) time.Duration { // slower beside more than two cores
		if w, ok := journal.LoadSpareWork(s.state); ok && w.Cores > 2 {
			return 160 * time.Millisecond
		}
		return 80 * time.Millisecond
	})
	client := func(model string) (*brain.Client, error) {
		return &brain.Client{URL: m.URL + "/v1", Model: model, MaxTokens: 16384, Timeout: 10 * time.Second, MaxContext: 131072}, nil
	}
	var events []string
	l := &lanes{state: s.state, client: client, now: time.Now, event: func(ev string, _ map[string]any) { events = append(events, ev) }}
	one, _ := client("m")
	time.Sleep(100 * time.Millisecond)
	l.brains(ctx, "m", one)
	got, _ := journal.LoadSpare(s.state)
	if got.Cores != 2 || got.Trial || got.Model != "m" || got.Lanes != 1 || got.With < 0.95*got.Alone {
		t.Fatalf("measured %+v, %v", got, events)
	}
	chats := m.chats
	if l.brains(ctx, "m", one); m.chats != chats {
		t.Error("measured twice")
	}
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		if w, _ := journal.LoadSpareWork(s.state); w.Cores == 2 {
			break
		}
	}
	if w, _ := journal.LoadSpareWork(s.state); w.Cores != 2 {
		t.Errorf("the service uses %d cores", w.Cores)
	}
}
