package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/agent"
	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/same"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// recipeMaker is a model that knows one converter's shape.
type recipeMaker struct{ asked int }

func (m *recipeMaker) Chat(_ context.Context, msgs []brain.Message) (string, brain.Usage, error) {
	m.asked++
	last := msgs[len(msgs)-1].Content
	switch {
	case strings.Contains(last, "Is it what the tool gives"):
		return `{"keep":true}`, brain.Usage{}, nil
	case strings.Contains(last, "Where in that is the answer"):
		return `{"at":"/km"}`, brain.Usage{}, nil
	case strings.Contains(last, "kilometres is {{value}} miles"):
		return `{"tool":"convert_units","args":{"value":"{{value}}"}}`, brain.Usage{}, nil
	}
	return `{"none":true}`, brain.Usage{}, nil
}

// Three servers that turn miles into kilometres, one of them wrong, and one that wants a key. The daily
// check finds their tools, the model makes a recipe for each between tests, and rounds from then on need no
// model. The wrong one's recipe is made again once, by a conversation that knows nothing of the first.
func TestSameQuestion(t *testing.T) {
	defer gateway.AllowLoopbackForTests()()
	server := func(per float64, shut bool) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var q struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
				Params struct {
					Arguments struct{ Value float64 } `json:"arguments"`
				} `json:"params"`
			}
			b, _ := io.ReadAll(r.Body)
			json.Unmarshal(b, &q)
			result := `{}`
			switch q.Method {
			case "initialize":
				result = `{"protocolVersion":"2025-06-18"}`
			case "tools/list":
				result = `{"tools":[{"name":"convert_units","description":"Convert a value between units, miles to kilometres.","inputSchema":{"type":"object","properties":{"value":{"type":"number"}},"required":["value"]}}]}`
			case "tools/call":
				if shut {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				result = fmt.Sprintf(`{"content":[{"type":"text","text":"{\"miles\":%v,\"km\":%v}"}]}`, q.Params.Arguments.Value, q.Params.Arguments.Value*per)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, q.ID, result)
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	state := t.TempDir()
	j, err := journal.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	lim := gateway.DefaultLimits
	lim.MinInterval = 0
	o := agent.Options{Journal: j, Limits: lim, UserAgent: "test"}
	var list []targets.Target
	for _, x := range []struct {
		slug string
		per  float64
		shut bool
	}{{"good", 1.609344, false}, {"nautical", 1.852, false}, {"fine", 1.6093, false}, {"shut", 1, true}} {
		list = append(list, targets.Target{Slug: x.slug, Company: x.slug + ".example", URL: server(x.per, x.shut).URL})
	}
	now := time.Date(2026, 12, 31, 6, 0, 0, 0, time.UTC)
	lane := newSames(state, newHosts(), o)
	var clock sync.Mutex // a round's questions look at it at once
	on := func(d time.Duration) {
		clock.Lock()
		defer clock.Unlock()
		now = now.Add(d)
	}
	lane.now = func() time.Time { clock.Lock(); defer clock.Unlock(); return now }
	lane.wait = func(context.Context, time.Duration) { on(time.Second) }
	ctx := context.Background()

	model := &recipeMaker{}
	if n := lane.recipes(ctx, model, "m", list, 9); n != 0 {
		t.Fatalf("%d recipes for servers whose tools nobody has read", n)
	}
	for _, x := range list {
		if c, ok := agent.Check(ctx, o, x); !ok || c.Status != "ok" {
			t.Fatalf("%s: %+v", x.Slug, c)
		}
	}
	if n := lane.recipes(ctx, model, "m", list, 2); n != 2 {
		t.Fatalf("%d made of the 2 asked for", n)
	}
	for lane.recipes(ctx, model, "m", list, 9) > 0 {
	}
	store := same.In(state)
	if r, ok := store.LoadRecipe("length", "good"); !ok || r.None || r.Read.At != "/km" || r.Model != "m" || r.URL == "" {
		t.Fatalf("%+v", r)
	}
	if r, ok := store.LoadRecipe("length", "shut"); !ok || !r.None {
		t.Errorf("a server that wants a key has a recipe: %+v", r)
	}
	if r, ok := store.LoadRecipe("heat", "good"); !ok || !r.None {
		t.Errorf("no tool here does Fahrenheit: %+v", r)
	}

	asked := model.asked
	for range 3 { // three rounds, six hours apart
		if d := lane.step(ctx, list); d != time.Minute {
			t.Fatalf("no round was due: wait %v", d)
		}
		if d := lane.step(ctx, list); d != 5*time.Minute {
			t.Fatalf("a round straight after the last: wait %v", d)
		}
		on(sameEvery + time.Minute)
	}
	rounds := store.Rounds(time.Time{})
	if len(rounds) != 3 || model.asked != asked {
		t.Fatalf("%d rounds, and the model was asked %d more times", len(rounds), model.asked-asked)
	}
	if rounds[0].In["value"] == rounds[1].In["value"] && rounds[1].In["value"] == rounds[2].In["value"] {
		t.Error("every round asked the same thing")
	}
	st := map[string]same.Standing{}
	for _, s := range same.Standings(rounds) {
		st[s.Slug] = s
	}
	if g, w := st["good"], st["nautical"]; g.Right != 3 || w.Right != 0 || w.Judged != 3 || w.Off < 0.15 || w.Off > 0.151 || len(st) != 3 {
		t.Errorf("%+v", st)
	}

	// wrong three times running: another conversation reads it once more, and after that it stands
	if n := lane.recipes(ctx, model, "m", list, 9); n != 1 {
		t.Fatalf("%d recipes made again, want the wrong one's", n)
	}
	if r, _ := store.LoadRecipe("length", "nautical"); r.Again != 1 {
		t.Errorf("made again %d times", r.Again)
	}
	for range 3 {
		lane.step(ctx, list)
		on(sameEvery + time.Minute)
	}
	if n := lane.recipes(ctx, model, "m", list, 9); n != 0 {
		t.Errorf("a tool that's wrong twice over is looked at a third time")
	}

	// a server another part of the lab is on isn't asked at the same time, and the others don't wait for ever
	lane.hosts.take(hostOf(list[0]))
	lane.step(ctx, list)
	rounds = store.Rounds(time.Time{})
	if a := rounds[len(rounds)-1].Answers[0]; a.Slug != "good" || a.Was != same.Failed {
		t.Errorf("%+v", a)
	}

	var out bytes.Buffer
	if err := sameCmd([]string{"-state", state, "-q", "nope"}, &out); err == nil {
		t.Error("a question that isn't one")
	}
	if err := sameCmd([]string{"-state", state, "-q", "length"}, &out); err != nil || !strings.Contains(out.String(), "nautical") || !strings.Contains(out.String(), "+15.1%") {
		t.Errorf("%v\n%s", err, out.String())
	}
	if far(same.Question{Kind: same.Number, Near: 0.01}, 0.0573) != "+5.7%" || far(same.Question{Kind: same.Day}, -1) != "-1 days" {
		t.Error("how far out it was reads wrong")
	}
}
