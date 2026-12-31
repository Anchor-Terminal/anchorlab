package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// A check opens the server, makes the calls that worked again with the same arguments, and says when
// one stopped working or the tool list changed. It never calls a tool that changes something, sends
// nothing to another address, and none of the arguments reach an event.
func TestCheck(t *testing.T) {
	defer gateway.AllowLoopbackForTests()()
	broken, flaky, extra, shut := false, 0, "", false
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if shut {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"params"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &req)
		w.Header().Set("Content-Type", "application/json")
		result := `{}`
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-06-18","serverInfo":{"name":"fake"}}`
		case "tools/list":
			result = `{"tools":[{"name":"search","inputSchema":{"type":"object"}},{"name":"fetch"},{"name":"delete_all"}` + extra + `]}`
		case "tools/call":
			got = append(got, req.Params.Name+string(req.Params.Arguments))
			result = `{"content":[{"type":"text","text":"fine"}]}`
			if (broken && req.Params.Name == "search") || (req.Params.Name == "fetch" && flaky > 0) {
				flaky--
				result = `{"content":[{"type":"text","text":"no"}],"isError":true}`
			}
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, req.ID, result)
	}))
	defer srv.Close()
	state := t.TempDir()
	j, err := journal.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	lim := gateway.DefaultLimits
	lim.MinInterval = time.Millisecond
	o := Options{Journal: j, Limits: lim, UserAgent: "test", Version: "test"}
	x := targets.Target{Slug: "fake", Name: "Fake", URL: srv.URL}
	check := func() journal.Check {
		t.Helper()
		got = nil
		c, ok := Check(context.Background(), o, x)
		if !ok || c.At.IsZero() {
			t.Fatalf("the check was cut short: %+v", c)
		}
		return c
	}

	if c := check(); c.Status != "ok" || c.Tools != 3 || c.Repeated != 0 || c.Changed || len(got) != 0 {
		t.Errorf("a server never explored is opened and no more: %+v, calls %v", c, got)
	}

	_, tools, err := gateway.Open(context.Background(), srv.URL, "test", lim)
	if err != nil {
		t.Fatal(err)
	}
	w := works(srv.URL, tools, []gateway.Call{
		{Tool: "search", Status: "tool_error", Args: json.RawMessage(`{"q":""}`)},
		{Tool: "search", Status: "ok", Args: json.RawMessage(`{"q":"a-models-word"}`)},
		{Tool: "search", Status: "ok", Args: json.RawMessage(`{"q":"second"}`)},
		{Tool: "fetch", Status: "ok"},
		{Tool: "delete_all", Status: "ok", Args: json.RawMessage(`{}`)},
	}, time.Now())
	if err := j.SaveWorks("fake", w); err != nil {
		t.Fatal(err)
	}
	if c := check(); c.Repeated != 2 || c.Worked != 2 || c.Changed || strings.Join(got, " ") != `fetch{} search{"q":"a-models-word"}` {
		t.Errorf("the calls that worked, once each: %+v, calls %v", c, got)
	}
	if flaky = 1; true {
		if c := check(); c.Worked != 2 || c.Changed || len(got) != 3 {
			t.Errorf("one bad answer isn't a broken tool: %+v, calls %v", c, got)
		}
	}
	broken = true
	if c := check(); c.Repeated != 2 || c.Worked != 1 || !c.Changed {
		t.Errorf("a tool that stopped working: %+v", c)
	}
	broken, extra = false, `,{"name":"brand_new"}`
	if c := check(); c.Worked != 2 || !c.Changed || strings.Contains(strings.Join(got, " "), "brand_new") {
		t.Errorf("a tool list with a new tool: %+v, calls %v", c, got)
	}
	extra, shut = "", true
	if c := check(); c.Status != "auth" || c.Repeated != 0 {
		t.Errorf("a server that wants a key now: %+v", c)
	}
	shut = false
	if _, ok := journal.LoadWorks(state, "fake", "https://elsewhere.example/mcp"); ok {
		t.Error("arguments that worked at one address were handed over for another")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := Check(ctx, o, x); ok {
		t.Error("a check cut short by a stop says something about the server")
	}
	events, _ := filepath.Glob(filepath.Join(state, "events", "*"))
	for _, p := range events {
		if b, _ := os.ReadFile(p); strings.Contains(string(b), "a-models-word") || !strings.Contains(string(b), "check.end") {
			t.Errorf("the events: %s", b)
		}
	}
	if _, err := os.Stat(filepath.Join(state, "results.ndjson")); err == nil {
		t.Error("a check wrote a result, which the site scores")
	}
}

// Every call wanted paying for: a finding about the server, as a key is, and the result says which.
func TestTallyWantsPay(t *testing.T) {
	tools := []gateway.Tool{{Name: "a"}, {Name: "b"}}
	for _, c := range []struct {
		statuses               []string
		status, outcome, wants string
	}{
		{[]string{"pay", "pay"}, "auth", "none", "pay"},
		{[]string{"auth", "pay"}, "auth", "none", "pay"},
		{[]string{"auth", "auth"}, "auth", "none", ""},
		{[]string{"pay", "ok"}, "ok", "partial", ""},
		{[]string{"pay", "tool_error"}, "ok", "failure", ""},
	} {
		r := journal.Result{Status: "ok"}
		var calls []gateway.Call
		for i, s := range c.statuses {
			calls = append(calls, gateway.Call{Tool: tools[i].Name, Status: s, Ms: 10})
		}
		tally(&r, tools, calls)
		if r.Status != c.status || r.Outcome != c.outcome || r.Wants != c.wants {
			t.Errorf("%v: %s, %s, wants %q; want %s, %s, %q", c.statuses, r.Status, r.Outcome, r.Wants, c.status, c.outcome, c.wants)
		}
	}
}
