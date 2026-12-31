package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

func TestLanesFor(t *testing.T) {
	for _, c := range []struct {
		rates map[int]float64
		want  int
	}{
		{map[int]float64{1: 30}, 1},
		{map[int]float64{1: 30, 2: 33, 3: 34, 4: 34}, 1},     // not worth it
		{map[int]float64{1: 30, 2: 48, 3: 60, 4: 61}, 3},     // the fourth adds nothing
		{map[int]float64{1: 30, 2: 48, 3: 60, 4: 75}, 4},     // it does here
		{map[int]float64{1: 30, 2: 45, 3: 40, 4: 28}, 2},     // more makes it worse
		{map[int]float64{1: 30, 2: 34.4, 3: 34.4, 4: 34}, 1}, // just under
	} {
		if got := lanesFor(c.rates); got != c.want {
			t.Errorf("%v: %d lanes, want %d", c.rates, got, c.want)
		}
	}
}

// fakeModel answers as llama.cpp's server does with several slots. Each conversation goes at a speed that
// depends on how many there are.
type fakeModel struct {
	*httptest.Server
	mu    sync.Mutex
	on    int
	most  int
	chats int
	down  bool
	build string
}

func newFakeModel(t *testing.T, slots, context int, took func(on int) time.Duration) *fakeModel {
	m := &fakeModel{build: "b1"}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		down, build := m.down, m.build
		m.mu.Unlock()
		if down {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/props") {
			fmt.Fprintf(w, `{"default_generation_settings":{"n_ctx":%d},"total_slots":%d,"build_info":%q}`, context, slots, build)
			return
		}
		m.mu.Lock()
		m.chats++
		m.on++
		m.most = max(m.most, m.on)
		m.mu.Unlock()
		time.Sleep(20 * time.Millisecond) // for the others to arrive
		m.mu.Lock()
		on := m.on
		m.mu.Unlock()
		time.Sleep(took(on))
		m.mu.Lock()
		m.on--
		m.mu.Unlock()
		io.WriteString(w, `{"choices":[{"message":{"content":"DONE"}}],"usage":{"prompt_tokens":100,"completion_tokens":512}}`)
	}))
	t.Cleanup(m.Close)
	return m
}

// The box measures itself once, uses what it found, gives each lane a client with its share of the
// context, and measures again for another build. A server with one slot, or one that fails, is one lane.
func TestLanesMeasure(t *testing.T) {
	two := func(on int) time.Duration { // two at once cost what one does, and more only queue
		if on <= 2 {
			return 120 * time.Millisecond
		}
		return time.Duration(on) * 75 * time.Millisecond
	}
	m := newFakeModel(t, 4, 262144, two)
	state, now := t.TempDir(), time.Now()
	client := func(model string) (*brain.Client, error) {
		return &brain.Client{URL: m.URL + "/v1", Model: model, MaxTokens: 16384, Timeout: 10 * time.Second, MaxContext: 131072}, nil
	}
	var events []string
	l := &lanes{state: state, client: client, now: func() time.Time { return now }, event: func(ev string, _ map[string]any) { events = append(events, ev) }}
	one, _ := client("m")
	ctx := context.Background()

	got := l.brains(ctx, "m", one)
	if len(got) != 2 || got[0].Share != 2 || got[0] == got[1] {
		p, _ := journal.LoadPace(state)
		t.Fatalf("%d lanes, measured %+v", len(got), p)
	}
	if n, said := got[1].Window(ctx); n != 131072 || !said {
		t.Errorf("a lane works in %d tokens, not half of the context", n)
	}
	if m.chats != 1+1+2+3+4 || m.most != 4 {
		t.Errorf("the measurement asked %d times, %d at once at most", m.chats, m.most)
	}
	if again := l.brains(ctx, "m", one); len(again) != 2 || again[0] != got[0] || m.chats != 11 {
		t.Errorf("measured again, or made new clients: %d chats", m.chats)
	}
	m.build = "b2"
	if l.brains(ctx, "m", one); m.chats != 22 || !slices.Equal(events, []string{"pace.measured", "pace.measured"}) {
		t.Errorf("another build wasn't measured: %d chats, %v", m.chats, events)
	}

	l.fixed = 3
	if got := l.brains(ctx, "m", one); len(got) != 3 || m.chats != 22 {
		t.Errorf("-lanes 3: %d lanes, %d chats", len(got), m.chats)
	}
	l.fixed = 1
	if got := l.brains(ctx, "m", one); len(got) != 1 || got[0] != one {
		t.Error("-lanes 1 isn't the client there was")
	}

	l.fixed, m.down = 0, true
	if got := l.brains(ctx, "m", one); len(got) != 1 || got[0] != one {
		t.Error("a server that's down isn't one lane")
	}

	small := newFakeModel(t, 4, 65536, two) // a context there's no dividing
	alone := &brain.Client{URL: small.URL + "/v1", Model: "m", Timeout: time.Second, MaxContext: 131072}
	if got := l.brains(ctx, "m", alone); len(got) != 1 || small.chats != 0 {
		t.Errorf("a small context: %d lanes, %d chats", len(got), small.chats)
	}

	if _, err := measure(ctx, 2, func(context.Context, int, int) (int, error) { return 0, errors.New("down") }); err == nil {
		t.Error("a measurement that failed has an answer")
	}
	if r, err := measure(ctx, 1, func(context.Context, int, int) (int, error) { time.Sleep(50 * time.Millisecond); return 10, nil }); err != nil || math.Abs(r[1]-200) > 60 {
		t.Errorf("10 tokens in 50 ms: %v %v", r, err)
	}
}

// The lab itself, with a model that takes three conversations: every server is tested once, three at a
// time, never two on one host, and a bench asked for meanwhile doesn't wait for the whole list.
func TestRunTestsSideBySide(t *testing.T) {
	defer gateway.AllowLoopbackForTests()()
	m := newFakeModel(t, 3, 262144, func(int) time.Duration { return 150 * time.Millisecond })
	var mu sync.Mutex
	opened := map[string]int{}
	var list []targets.Target
	for i := range 9 {
		slug := fmt.Sprintf("s%d", i)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var q struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			json.NewDecoder(r.Body).Decode(&q)
			result := `{}`
			switch q.Method {
			case "initialize":
				mu.Lock()
				opened[slug]++
				mu.Unlock()
				result = `{"protocolVersion":"2025-06-18","serverInfo":{"name":"x"}}`
			case "tools/list":
				result = `{"tools":[{"name":"a"}]}`
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, q.ID, result)
		}))
		defer srv.Close()
		list = append(list, targets.Target{Slug: slug, Name: slug, Company: slug + ".example", URL: srv.URL})
	}
	state := inbox(t)
	if err := writeList(state, targets.File{V: targets.Version, Made: time.Now(), Targets: list}); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() {
		ended <- run([]string{"-state", state, "-model-url", m.URL + "/v1", "-model", "m", "-lanes", "3", "-daily", "0", "-same=false", "-pause", "1ms", "-box-key", "", "-unsafe-cells"})
	}()
	explored := func() map[string]int {
		got := map[string]int{}
		journal.Results(state, 0, func(_ int, _ []byte, r journal.Result) {
			if r.Task == "explore" {
				got[r.Slug]++
			}
		})
		return got
	}
	for until := time.Now().Add(20 * time.Second); len(explored()) < len(list) && time.Now().Before(until); {
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	syscall.Kill(syscall.Getpid(), syscall.SIGINT)
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the harness didn't stop")
	}
	got := explored()
	mu.Lock()
	defer mu.Unlock()
	for _, x := range list {
		if got[x.Slug] != 1 || opened[x.Slug] != 1 {
			t.Errorf("%s: %d results, opened %d times", x.Slug, got[x.Slug], opened[x.Slug])
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.most != 3 {
		t.Errorf("%d at once at most", m.most)
	}
}

// inbox is a state with an inbox in it.
func inbox(t *testing.T) string {
	t.Helper()
	state := t.TempDir()
	if err := os.MkdirAll(filepath.Join(state, "inbox"), 0o750); err != nil {
		t.Fatal(err)
	}
	return state
}

func TestAsked(t *testing.T) {
	state := inbox(t)
	if asked(state, true) {
		t.Error("an empty inbox wants nothing")
	}
	if err := journal.QueueEval(state, "m"); err != nil {
		t.Fatal(err)
	}
	if asked(state, false) || !asked(state, true) {
		t.Error("an evaluation is asked for once it's due")
	}
	if err := queueBench(state, "m"); err != nil {
		t.Fatal(err)
	}
	if !asked(state, false) {
		t.Error("a bench is asked for at once")
	}
}
