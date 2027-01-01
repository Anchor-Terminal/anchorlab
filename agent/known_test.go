package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/cell"
	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// A server over five days. The model finds the call for one tool, then for another, and gives up on a
// third after two days of trying. From then on a test needs no model: the calls it found are made again,
// the third is tried once, and when that's mended the test sees it.
func TestKnownTools(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles Go programs")
	}
	defer gateway.AllowLoopbackForTests()()
	broken, down, extra := true, false, ""
	find, rates := `{"name":"find"}`, `{"name":"rates"}`
	var called []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name string            `json:"name"`
				Args map[string]string `json:"arguments"`
			} `json:"params"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &q)
		result := `{}`
		switch q.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-06-18","serverInfo":{"name":"known"}}`
		case "tools/list":
			result = `{"tools":[` + find + `,{"name":"by_id","inputSchema":{"type":"object","properties":{"id":{"type":"string"}}}},` + rates + `,{"name":"delete_all"}` + extra + `]}`
		case "tools/call":
			called = append(called, q.Params.Name+q.Params.Args["id"])
			result = `{"content":[{"type":"text","text":"fine"}]}`
			if q.Params.Name == "by_id" && q.Params.Args["id"] != "7" || q.Params.Name == "rates" && broken || q.Params.Name == "find" && down {
				result = `{"content":[{"type":"text","text":"no such thing"}],"isError":true}`
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, q.ID, result)
	}))
	defer srv.Close()
	j, err := journal.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	past := map[string]Past{}
	day := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	lim := gateway.DefaultLimits
	lim.MinInterval = 0
	run := func(replies ...string) (journal.Result, *scripted) {
		t.Helper()
		called = nil
		model := &scripted{replies: replies}
		o := Options{
			Journal: j, Brain: model, Model: "scripted", Limits: lim, UserAgent: "anchor-lab/test", Version: "test", MaxTurns: 6, JobTimeout: 30 * time.Second, Attempts: 3,
			Past: func(targets.Target, bool) map[string]Past { return past }, now: func() time.Time { return day },
			Dial: func(context.Context) (io.ReadWriteCloser, error) {
				a, b := net.Pipe()
				go func() {
					defer b.Close()
					cell.Serve(b, cell.ServeOptions{WorkRoot: t.TempDir(), GoCache: filepath.Join(os.TempDir(), "anchor-lab-test-gocache")})
				}()
				return a, nil
			},
		}
		rs := Run(context.Background(), o, targets.Target{Slug: "known", URL: srv.URL, Company: "known.example"})
		e := rs[len(rs)-1]
		if e.Task != "explore" {
			t.Fatalf("no explore: %+v", rs)
		}
		for _, tr := range e.PerTool {
			past[tr.Name] = past[tr.Name].Add(tr, e.Ended)
		}
		day = day.Add(24 * time.Hour)
		return e, model
	}
	call := func(tools ...string) string {
		var b strings.Builder
		for _, x := range tools {
			name, id, _ := strings.Cut(x, ":")
			fmt.Fprintf(&b, "\t{\n\t\tr, _ := tool.Call(%q, map[string]any{\"id\": %q})\n\t\tfmt.Println(r.OK)\n\t}\n", name, id)
		}
		return program(b.String())
	}
	held := func(r journal.Result) string {
		var out []string
		for _, x := range r.PerTool {
			if x.Held != "" {
				out = append(out, x.Name+" "+x.Held)
			}
		}
		return strings.Join(out, ", ")
	}

	e, m := run(call("find", "by_id:1", "rates"))
	if e.ToolsOK != 1 || e.Kept+e.Left != 0 || e.Turns != 2 || strings.Contains(m.heard[0], "already") {
		t.Fatalf("the first test: %+v", e)
	}

	e, m = run(call("by_id:7", "rates"))
	if e.ToolsOK != 2 || e.Kept != 1 || e.Left != 0 || held(e) != "find kept" || called[0] != "find" || len(m.heard) == 0 {
		t.Errorf("the second: %d answered, held %q, called %v, the model asked %d times", e.ToolsOK, held(e), called, len(m.heard))
	}
	for _, want := range []string{"- find {", "which are the ones to work on: by_id, rates.", "## find ["} {
		if len(m.heard) > 0 && !strings.Contains(m.heard[0], want) {
			t.Errorf("the model wasn't told %q:\n%s", want, m.heard[0])
		}
	}

	e, m = run(call("rates"))
	if len(m.heard) != 0 || e.Turns != 0 || e.Kept != 2 || e.Left != 1 || held(e) != "by_id kept, find kept, rates left" || e.ToolsOK != 2 || e.ToolsTried != 3 || e.Outcome != "partial" {
		t.Errorf("the third needs no model: asked %d times, held %q, %+v", len(m.heard), held(e), e)
	}
	if n := slices.Index(called, "rates"); n < 0 || slices.Contains(called[n+1:], "rates") {
		t.Errorf("the tool it gave up on is tried once: %v", called)
	}

	broken = false
	if e, m = run(); len(m.heard) != 0 || e.ToolsOK != 3 || e.Outcome != "success" {
		t.Errorf("a mended tool: asked %d times, %+v", len(m.heard), e)
	}

	// a call that worked and doesn't now goes back to the model, with all its tries
	down = true
	if e, m = run(call("find"), call("find"), call("find")); e.Kept != 2 || e.ToolsOK != 2 || len(m.heard) != 3 || past["find"].Missed != 1 {
		t.Errorf("a tool that broke: asked %d times, held %q, past %+v", len(m.heard), held(e), past["find"])
	}
	down = false

	// a new tool, and one that's called another way: the model is asked about those two and no others
	extra = `,{"name":"brand_new"}`
	find = `{"name":"find","inputSchema":{"type":"object","properties":{"q":{"type":"string"}}}}`
	if e, m = run(call("find", "brand_new")); held(e) != "by_id kept, rates kept" || len(m.heard) != 1 || e.ToolsOK != 4 || !strings.Contains(m.heard[0], "work on: find, brand_new.") {
		t.Errorf("a changed list: asked %d times, held %q, %+v", len(m.heard), held(e), e)
	}
	// what's only said about a tool is no reason to ask again about one that answers
	find = `{"name":"find","description":"Finds things. It's 14:02:11.","inputSchema":{"type":"object","properties":{"q":{"type":"string","description":"what"}}}}`
	if e, m = run(); e.Kept != 4 || len(m.heard) != 0 {
		t.Errorf("a reworded tool: asked %d times, held %q", len(m.heard), held(e))
	}
	// and is a reason to ask again about one the model gave up on
	broken, past["rates"] = true, Past{Missed: 2, First: day.Add(-48 * time.Hour), Last: day.Add(-24 * time.Hour)}
	if e, m = run(); e.Kept != 3 || e.Left != 1 || len(m.heard) != 0 {
		t.Errorf("one it gave up on: asked %d times, held %q", len(m.heard), held(e))
	}
	rates = `{"name":"rates","description":"Rates. Updated 2026-12-02."}`
	if e, m = run(call("rates")); e.Left != 0 || len(m.heard) == 0 {
		t.Errorf("one it gave up on that says something new: asked %d times, held %q", len(m.heard), held(e))
	}
	rates = `{"name":"rates","description":"Rates. Updated 2026-12-03."}`
	if e, m = run(); e.Left != 1 || len(m.heard) != 0 {
		t.Errorf("another date isn't something new: asked %d times, held %q", len(m.heard), held(e))
	}
	broken = false

	// and so it has when what it found is four weeks old
	day = day.Add(keepFor)
	if e, m = run(call("find", "by_id:7", "rates", "brand_new")); e.Kept != 0 || len(m.heard) != 1 {
		t.Errorf("after four weeks: asked %d times, kept %d", len(m.heard), e.Kept)
	}
}

func TestPast(t *testing.T) {
	at := func(d int) time.Time { return time.Date(2026, 12, d, 12, 0, 0, 0, time.UTC) }
	miss := journal.ToolResult{Calls: 3, Errors: 3}
	p := Past{}.Add(miss, at(1)).Add(miss, at(1).Add(time.Hour))
	if p.held(at(2), false) != "" {
		t.Error("two tests on one day aren't enough to give a tool up")
	}
	p = p.Add(journal.ToolResult{}, at(2)).Add(miss, at(3))
	if p.held(at(4), false) != journal.HeldLeft || p.held(at(3).Add(leaveFor), false) != "" {
		t.Errorf("given up for a week: %+v", p)
	}
	again := p.Add(miss, at(11))
	if again.held(at(11).Add(leaveFor), false) != journal.HeldLeft || again.held(at(11).Add(leaveLong), false) != "" {
		t.Errorf("given up once more, for three weeks: %+v", again)
	}
	anew := miss
	anew.New = true
	if q := again.Add(anew, at(12)); q.Missed != 1 || q.held(at(13), false) != "" {
		t.Errorf("a tool that changed starts again: %+v", q)
	}
	left := miss
	left.Held = journal.HeldLeft
	if q := p.Add(left, at(5)); q != p {
		t.Errorf("a test that didn't ask the model moved the week on: %+v", q)
	}
	left.OK = 1
	if q := p.Add(left, at(5)); q.held(at(6), true) != journal.HeldKept || q.held(at(6), false) != "" {
		t.Errorf("a mended tool: %+v", q)
	}
	kept := journal.ToolResult{Calls: 1, OK: 1, Held: journal.HeldKept}
	if q := (Past{Answered: at(1)}).Add(kept, at(20)); !q.Answered.Equal(at(1)) {
		t.Error("a call made again isn't the model finding it again")
	}
}

// On a list that takes several messages, a tool that has answered takes none of them and can be called.
func TestListingLeavesOutWhatAnswered(t *testing.T) {
	k := &known{held: map[string]string{}, args: map[string]json.RawMessage{}}
	tools := many(100)
	for i := 1; i <= 70; i++ {
		k.held[fmt.Sprintf("t%03d", i)] = journal.HeldKept
	}
	l := newListing(tools, k)
	if l.batches != 1 || len(l.first) != 30 || l.waiting("t001") {
		t.Errorf("%d batches, %d first", l.batches, len(l.first))
	}
	intro := l.intro()
	if !strings.Contains(intro, "100 the lab will call, and 1 it won't") || strings.Contains(intro, "t001") || !strings.Contains(intro, "## t071 [") {
		t.Errorf("the first message:\n%.600s", intro)
	}
}

// A tool is the same one while it's called the same way, whatever is written beside it.
func TestLook(t *testing.T) {
	tool := func(said, schema string) gateway.Tool {
		return gateway.Tool{Name: "records", Description: said, InputSchema: json.RawMessage(schema)}
	}
	const schema = `{"type":"object","required":["title"],"properties":{"title":{"type":"string","description":"Default=today(). i.e. 2027-01-01T22:15:49+01:00"},"kind":{"enum":["a","b"],"default":"a"}}}`
	was := look(tool("Lists records.", schema))
	for what, c := range map[string]struct {
		said, schema string
		call, words  bool // that's the same
	}{
		"a clock in a description": {"Lists records.", strings.ReplaceAll(schema, "22:15:49", "23:07:10"), true, true},
		"another description":      {"Lists the newest records.", schema, true, false},
		"another default":          {"Lists records.", strings.ReplaceAll(schema, `"default":"a"`, `"default":"b"`), true, false},
		"spaces and order":         {"Lists records.", `{"required": ["title"], "properties": {"kind":{"default":"a","enum":["a","b"]}, "title":{"description":"x","type":"string"}}, "type": "object"}`, true, false},
		"a parameter less":         {"Lists records.", `{"type":"object","required":["title"],"properties":{"kind":{"enum":["a","b"]}}}`, false, false},
		"another value to choose":  {"Lists records.", strings.ReplaceAll(schema, `["a","b"]`, `["a","c"]`), false, false},
		"not required any more":    {"Lists records.", strings.ReplaceAll(schema, `["title"]`, `[]`), false, false},
	} {
		now := look(tool(c.said, c.schema))
		if (now.Call == was.Call) != c.call || (now.Said == was.Said) != c.words {
			t.Errorf("%s: %+v, was %+v", what, now, was)
		}
	}
	if look(tool("x", `{"a`)).Call == look(tool("x", `{"b`)).Call {
		t.Error("two schemas that aren't JSON are one")
	}
	w := works("u", []gateway.Tool{tool("Lists records.", schema)}, nil, time.Time{})
	if changed(w, []gateway.Tool{tool("Other words.", schema)}) || !changed(w, nil) || !changed(w, []gateway.Tool{{Name: "other"}}) || !changed(w, []gateway.Tool{tool("x", `{}`)}) {
		t.Error("a list that changed, or one that didn't")
	}
	old := w
	old.Each = nil // from before this was kept
	if changed(old, []gateway.Tool{tool("Other words.", schema)}) || !changed(old, []gateway.Tool{tool("x", `{}`)}) {
		t.Error("a file from before")
	}
}
