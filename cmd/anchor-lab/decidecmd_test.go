package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/decide"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/models"
	"github.com/Anchor-Terminal/anchorlab/stats"
)

// The command over the public sample, against a stand-in for llama.cpp's server: a run that stopped
// part way goes on from there, a finished one asks nothing, and answers to another set stay as they are.
func TestDecide(t *testing.T) {
	asked, failAt := 0, 5
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked++; asked == failAt {
			http.Error(w, "out of memory", http.StatusInternalServerError)
			return
		}
		var req struct {
			Questions map[string]struct {
				Type     string
				Criteria map[string]string
			}
		}
		json.NewDecoder(r.Body).Decode(&req)
		answers := map[string]any{}
		for n, q := range req.Questions {
			p := map[string]float64{}
			for o := range q.Criteria {
				p[o] = 0.1
			}
			if answers[n] = map[string]any{"probabilities": p}; q.Type == "noul" {
				answers[n] = map[string]any{"noul": 0.2}
			} else if _, ok := p["order"]; ok {
				p["order"] = 0.7
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"answers": answers})
	}))
	defer srv.Close()
	out := t.TempDir()
	args := []string{"-model", "kev-0.8b", "-url", srv.URL, "-out", out}
	if err := decideCmd(args); err == nil || !strings.Contains(err.Error(), "4 of 6 are kept") {
		t.Fatalf("a server that failed on the fifth case: %v", err)
	}
	path := filepath.Join(out, "sample", "kev-0.8b.ndjson")
	// what a killed run leaves
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, `{"id":"s5","ms":1`...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := decideCmd(args); err != nil {
		t.Fatal(err)
	}
	if b, _ = os.ReadFile(path); strings.Count(string(b), "\n") != 7 || strings.Count(string(b), `"id":"s5"`) != 1 {
		t.Errorf("want a first line and six answers:\n%s", b)
	}
	was := asked
	if err := decideCmd(args); err != nil || asked != was {
		t.Errorf("a finished run asked %d more: %v", asked-was, err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(b), `"setSha256":"`, `"setSha256":"0`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := decideCmd(args); err == nil || !strings.Contains(err.Error(), "another version of the set") {
		t.Errorf("answers to another set: %v", err)
	}
	here := t.TempDir() // a models folder with the one model in it
	file := filepath.Join(here, models.Path("kev-0.8b"))
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, nil, 0o600)
	for what, bad := range map[string][]string{
		"no model":                 {"-url", srv.URL},
		"a model there isn't":      {"-model", "gpt-oss-120b", "-url", srv.URL},
		"a server somewhere else":  {"-model", "kev-0.8b", "-url", "http://example.com:8082"},
		"a model that isn't here":  {"-model", "kev-0.8b", "-models", out},
		"the sample without -here": {"-model", "kev-0.8b", "-models", here},
	} {
		if err := decideCmd(append(bad, "-out", t.TempDir())); err == nil {
			t.Errorf("%s was taken", what)
		}
	}
}

// The built-in set of questions put to Anchor Terminal, against a stand-in that reads every one as a
// task: every case is answered, use cases are asked after the category, and each model's answers go
// in a file of their own.
func TestDecideAsk(t *testing.T) {
	cases, usecases := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Questions map[string]struct {
				Type     string
				Criteria map[string]string
			}
		}
		json.NewDecoder(r.Body).Decode(&req)
		if _, ok := req.Questions["kind"]; ok {
			cases++
		}
		if _, ok := req.Questions["usecase"]; ok {
			usecases++
		}
		answers := map[string]any{}
		for n, q := range req.Questions {
			if q.Type == "noul" {
				answers[n] = map[string]any{"noul": 0.3}
				continue
			}
			p := map[string]float64{}
			for o := range q.Criteria {
				p[o] = 0.01
			}
			if n == "kind" {
				p["task"] = 0.9
			}
			answers[n] = map[string]any{"probabilities": p}
		}
		json.NewEncoder(w).Encode(map[string]any{"answers": answers})
	}))
	defer srv.Close()
	out, state := t.TempDir(), t.TempDir()
	for _, m := range []string{"kev-0.8b", "d3-nano"} {
		if err := decideCmd([]string{"-set", "ask", "-model", m, "-url", srv.URL, "-out", out, "-state", state}); err != nil {
			t.Fatal(err)
		}
	}
	// the copy for the admin page: the stats service reads it (stats.decideCards)
	cb, err := os.ReadFile(decide.CardFile(state, "ask", "d3-nano", ""))
	var card decide.Card
	if err != nil || json.Unmarshal(cb, &card) != nil || card.V != decide.CardVersion || card.Model != "d3-nano" || card.Cases < 150 || len(card.Test) != 15 {
		t.Errorf("the card: %v %s", err, cb)
	}
	if fi, err := os.Stat(filepath.Join(state, "decide", "ask")); err != nil || fi.Mode().Perm()&0o070 != 0o070 {
		t.Errorf("the cards' folder isn't the group's to write: %v %v", fi.Mode(), err)
	}
	// with nowhere to keep the copy (a file where its folder would go), the run still ends well
	if err := decideCmd([]string{"-set", "ask", "-model", "d3-nano", "-url", srv.URL, "-out", out, "-state", filepath.Join(out, "ask", "d3-nano.ndjson")}); err != nil {
		t.Errorf("no state: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(out, "ask", "d3-nano.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(b), "\n"); cases != 2*(lines-1) || lines < 150 || usecases == 0 {
		t.Errorf("%d cases asked, %d use cases, %d lines", cases, usecases, lines)
	}
}

// askRouter is a stand-in for the lab's model server: it answers the ask set for the model a
// request names, and runs at before each answer with how many it has been asked for that model.
func askRouter(t *testing.T, at func(model string, n int)) (*httptest.Server, map[string]int) {
	t.Helper()
	asked := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string
			Questions map[string]struct {
				Type     string
				Criteria map[string]string
			}
		}
		json.NewDecoder(r.Body).Decode(&req)
		if r.URL.Path != "/v1/systemone" || !models.IsDecide(req.Model) {
			http.Error(w, "model not found", http.StatusBadRequest)
			return
		}
		asked[req.Model]++
		if at != nil {
			at(req.Model, asked[req.Model])
		}
		answers := map[string]any{}
		for n, q := range req.Questions {
			if q.Type == "noul" {
				answers[n] = map[string]any{"noul": 0.3}
				continue
			}
			p := map[string]float64{}
			for o := range q.Criteria {
				p[o] = 0.01
			}
			answers[n] = map[string]any{"probabilities": p}
		}
		json.NewEncoder(w).Encode(map[string]any{"answers": answers})
	}))
	t.Cleanup(srv.Close)
	return srv, asked
}

func askCard(state, model string) (c decide.Card, ok bool) {
	return decide.ReadCard(state, "ask", model, "gpu")
}

func labEvents(t *testing.T, state string) string {
	t.Helper()
	paths, _ := filepath.Glob(filepath.Join(state, "events", "*.ndjson"))
	var out string
	for _, p := range paths {
		b, _ := os.ReadFile(p)
		out += string(b)
	}
	return out
}

// anchor-lab decide -set ask asks the lab, and starts nothing in the terminal; the harness runs it
// through its own model server and keeps the card, marked as run on the GPU.
func TestDecideThroughTheHarness(t *testing.T) {
	state, j := skipState(t)
	dir := t.TempDir()
	for _, m := range []string{"kev-0.8b", "d3-nano"} {
		p := filepath.Join(dir, models.Path(m))
		os.MkdirAll(filepath.Dir(p), 0o700)
		os.WriteFile(p, nil, 0o600)
	}
	if err := decideCmd([]string{"-set", "ask", "-model", "all", "-models", dir, "-state", state, "-llama", "/nonexistent", "-out", t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if m, _ := journal.DecideRequests(state); len(m) != 2 {
		t.Fatalf("queued %q", m)
	}
	journal.QueueDecide(state, "gpt-oss-120b") // not a decision model
	srv, asked := askRouter(t, nil)
	decideQueued(context.Background(), j, state, srv.URL+"/v1")
	if m, _ := journal.DecideRequests(state); len(m) != 0 {
		t.Errorf("left waiting: %q", m)
	}
	for _, m := range []string{"kev-0.8b", "d3-nano"} {
		if c, ok := askCard(state, m); !ok || c.On != "gpu" || c.Cases < 150 || len(c.Test) != 15 {
			t.Errorf("%s's card: %v %+v", m, ok, c)
		}
	}
	ev := labEvents(t, state)
	if strings.Count(ev, `"decide.start"`) != 2 || strings.Count(ev, `"decide.end"`) != 2 || strings.Count(ev, `"decide.refused"`) != 1 {
		t.Errorf("events:\n%s", ev)
	}
	// how far it has got is written down: once the model is loaded, then after each answer
	if strings.Count(ev, `"decide.case"`) != 2*168 || !strings.Contains(ev, `"done":0,`) || !strings.Contains(ev, `"done":167,`) {
		t.Errorf("%d lines of progress, want 168 a model", strings.Count(ev, `"decide.case"`))
	}
	// asked for again, it runs again
	was := asked["d3-nano"]
	journal.QueueDecide(state, "d3-nano")
	decideQueued(context.Background(), j, state, srv.URL+"/v1")
	if asked["d3-nano"] != 2*was {
		t.Errorf("a second run asked %d, the first %d", asked["d3-nano"]-was, was)
	}
}

// A pause stops a decision run part way: the request stays, no card is written, and after the
// pause it goes on from the answers it kept.
func TestDecidePaused(t *testing.T) {
	defer func(d time.Duration) { pauseEvery = d }(pauseEvery)
	pauseEvery = 5 * time.Millisecond
	state, j := skipState(t)
	hold := true
	srv, asked := askRouter(t, func(_ string, n int) {
		if hold && n == 40 {
			journal.Pause(state, time.Now().Add(time.Hour))
			time.Sleep(100 * time.Millisecond)
		}
	})
	journal.QueueDecide(state, "kev-4b")
	ctx, cancel := pausable(context.Background(), state)
	decideQueued(ctx, j, state, srv.URL)
	cancel(nil)
	if n := asked["kev-4b"]; n > 41 {
		t.Errorf("asked %d after the pause", n-40)
	}
	if m, _ := journal.DecideRequests(state); len(m) != 1 || !strings.Contains(labEvents(t, state), `"decide.paused"`) {
		t.Errorf("waiting %q, events:\n%s", m, labEvents(t, state))
	}
	if _, ok := askCard(state, "kev-4b"); ok {
		t.Error("a card from half a run")
	}
	hold = false
	journal.Resume(state)
	first := asked["kev-4b"]
	ctx, cancel = pausable(context.Background(), state)
	defer cancel(nil)
	decideQueued(ctx, j, state, srv.URL)
	if _, ok := askCard(state, "kev-4b"); !ok {
		t.Fatal("no card after the pause")
	}
	whole, wasked := askRouter(t, nil)
	other, oj := skipState(t)
	journal.QueueDecide(other, "kev-4b")
	decideQueued(context.Background(), oj, other, whole.URL)
	if second := asked["kev-4b"] - first; second >= wasked["kev-4b"]-20 {
		t.Errorf("asked %d after the pause, and a whole run is %d: it started again", second, wasked["kev-4b"])
	}
}

// Why a run failed is a word from the list, and the server's own words stay in the harness's log.
func TestDecideWhy(t *testing.T) {
	for _, c := range []struct {
		why    string
		status int
	}{{"old", http.StatusNotFound}, {"server", http.StatusInternalServerError}, {"server", http.StatusBadRequest}} {
		state, j := skipState(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "the server's own words", c.status)
		}))
		journal.QueueDecide(state, "kev-4b")
		decideQueued(context.Background(), j, state, srv.URL)
		srv.Close()
		if ev := labEvents(t, state); !strings.Contains(ev, `"why":"`+c.why+`"`) || strings.Contains(ev, "own words") {
			t.Errorf("HTTP %d: want %q in\n%s", c.status, c.why, ev)
		}
	}
	if got := decideWhy(fmt.Errorf("case 3: %w", context.DeadlineExceeded)); got != "timeout" {
		t.Errorf("a question that took too long: %q", got)
	}
	if got := decideWhy(os.ErrPermission); got != "other" || !stats.DecideWhys[got] {
		t.Errorf("a file it can't write: %q", got)
	}
}

// Skip on the Lab tab stops a decision run and moves on to the next.
func TestDecideSkipped(t *testing.T) {
	defer func(d time.Duration) { skipEvery = d }(skipEvery)
	skipEvery = 5 * time.Millisecond
	state, j := skipState(t)
	srv, _ := askRouter(t, func(m string, n int) {
		if m == "kev-4b" && n == 10 {
			journal.QueueSkip(state, "kev-4b")
			time.Sleep(100 * time.Millisecond)
		}
	})
	journal.QueueDecide(state, "kev-4b")
	time.Sleep(time.Millisecond)
	journal.QueueDecide(state, "d3-lite")
	decideQueued(context.Background(), j, state, srv.URL)
	_, skipped := askCard(state, "kev-4b")
	_, next := askCard(state, "d3-lite")
	if m, _ := journal.DecideRequests(state); skipped || !next || len(m) != 0 {
		t.Errorf("the skipped one's card %v, the next one's %v, waiting %q", skipped, next, m)
	}
}

// A run in a terminal waits for a pause, stops at one, and goes on after it.
func TestOutsidePauses(t *testing.T) {
	defer func(d time.Duration) { pauseEvery = d }(pauseEvery)
	pauseEvery = 5 * time.Millisecond
	state, _ := skipState(t)
	runs := 0
	card, err := outsidePauses(context.Background(), state, func(ctx context.Context) (*decide.Card, error) {
		if runs++; runs == 1 {
			journal.Pause(state, time.Now().Add(time.Hour))
			<-ctx.Done()
			time.AfterFunc(50*time.Millisecond, func() { journal.Resume(state) })
			return nil, ctx.Err()
		}
		if _, ok := journal.PausedUntil(state, time.Now()); ok {
			t.Error("it ran during the pause")
		}
		return &decide.Card{Model: "d3-nano"}, nil
	})
	if err != nil || card == nil || runs != 2 {
		t.Errorf("%v %v after %d runs", card, err, runs)
	}
	failed := errors.New("out of memory")
	if _, err := outsidePauses(context.Background(), state, func(context.Context) (*decide.Card, error) { return nil, failed }); err != failed {
		t.Errorf("a failure of its own: %v", err)
	}
}

// The same models on the processor: a run of its own through the harness, under its second name, with
// answers and a card beside the GPU's.
func TestDecideOnTheProcessor(t *testing.T) {
	state, j := skipState(t)
	dir := t.TempDir()
	p := filepath.Join(dir, models.Path("d3-nano"))
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, nil, 0o600)
	args := []string{"-set", "ask", "-model", "d3-nano", "-models", dir, "-state", state, "-llama", "/nonexistent"}
	for _, a := range [][]string{args, append(args, "-cpu")} {
		if err := decideCmd(a); err != nil {
			t.Fatal(err)
		}
	}
	if m, _ := journal.DecideRequests(state); len(m) != 2 || m[0] != "d3-nano" || m[1] != "d3-nano+cpu" {
		t.Fatalf("queued %q", m)
	}
	srv, asked := askRouter(t, nil)
	decideQueued(context.Background(), j, state, srv.URL+"/v1")
	if asked["d3-nano"] < 150 || asked["d3-nano"] != asked["d3-nano+cpu"] {
		t.Errorf("asked %v", asked)
	}
	for _, on := range []string{"gpu", "cpu"} {
		if c, ok := decide.ReadCard(state, "ask", "d3-nano", on); !ok || c.On != on || c.Model != "d3-nano" || c.Cases < 150 {
			t.Errorf("the %s card: %v %+v", on, ok, c)
		}
	}
}

// The answers a run on the processor left in a terminal become a card, with nothing loaded: with the
// time it ran, not over a newer one, and not from half a run or somebody else's server.
func TestDecideKept(t *testing.T) {
	state, j := skipState(t)
	srv, _ := askRouter(t, nil)
	journal.QueueDecide(state, "d3-nano")
	decideQueued(context.Background(), j, state, srv.URL)
	b, err := os.ReadFile(filepath.Join(state, "decide", "ask", "answers", "d3-nano.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	os.MkdirAll(filepath.Join(out, "ask"), 0o700)
	put := func(m, body string) string {
		p := filepath.Join(out, "ask", m+".ndjson")
		body = strings.Replace(body, models.File("d3-nano"), models.File(m), 1)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cpu := strings.Replace(string(b), `"harness"`, `"threads":8,"harness"`, 1)
	whole := put("d3-nano", cpu)
	put("kev-4b", cpu[:len(cpu)/2])
	put("d3-lite", string(b)) // no threads: a run with -url
	ran := time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC)
	os.Chtimes(whole, ran, ran)
	kept := func() {
		t.Helper()
		if err := decideCmd([]string{"-kept", "-out", out, "-state", state, "-llama", "/nonexistent"}); err != nil {
			t.Fatal(err)
		}
	}
	kept()
	if c, ok := decide.ReadCard(state, "ask", "d3-nano", "cpu"); !ok || !c.At.Equal(ran) || c.Cases < 150 || len(c.Test) != 15 {
		t.Errorf("the card: %v %+v", ok, c)
	}
	if c, ok := askCard(state, "d3-nano"); !ok || c.On != "gpu" {
		t.Errorf("the GPU's card went: %v %+v", ok, c)
	}
	for _, m := range []string{"kev-4b", "d3-lite"} {
		if _, ok := decide.ReadCard(state, "ask", m, "cpu"); ok {
			t.Errorf("%s got a card", m)
		}
	}
	newer := decide.Card{V: decide.CardVersion, Set: "ask", Model: "d3-nano", On: "cpu", At: ran.Add(time.Hour), Cases: 1}
	if err := decide.WriteCard(state, newer); err != nil {
		t.Fatal(err)
	}
	kept()
	if c, _ := decide.ReadCard(state, "ask", "d3-nano", "cpu"); c.Cases != 1 {
		t.Error("an older run was put over a newer card")
	}
}
