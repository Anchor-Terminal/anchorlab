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
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/cell"
	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// A server that lists its tools to anyone and wants a key to run them. After its second refusal the
// gateway sends it nothing, so the model isn't asked again (it was, up to twelve times, on 29 December
// 2026). Once it's known to be locked, a few calls with no model ask whether it still is, and one tool
// that answers brings the model back with a clean run.
func TestLockedServer(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles Go programs")
	}
	defer gateway.AllowLoopbackForTests()()
	open := ""          // the tool that needs no key
	var called []string // the tools the server was asked for, in order
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &q)
		result := `{}`
		switch q.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-06-18","serverInfo":{"name":"locked"}}`
		case "tools/list":
			result = `{"tools":[{"name":"a"},{"name":"b"},{"name":"by_id","inputSchema":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}},{"name":"c"},{"name":"delete_all"},{"name":"d"}]}`
		case "tools/call":
			called = append(called, q.Params.Name)
			if q.Params.Name != open {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			result = `{"content":[{"type":"text","text":"fine"}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, q.ID, result)
	}))
	defer srv.Close()
	run := func(locked bool, reply string) (journal.Result, int) {
		t.Helper()
		called = nil
		j, err := journal.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		lim := gateway.DefaultLimits
		lim.MinInterval = 0
		model := &scripted{replies: slices.Repeat([]string{reply}, 20)}
		o := Options{
			Journal: j, Brain: model, Model: "scripted", Limits: lim, UserAgent: "anchor-lab/test", Version: "test", MaxTurns: 6, JobTimeout: 30 * time.Second, Attempts: 3,
			Locked: func(targets.Target) bool { return locked },
			Dial: func(context.Context) (io.ReadWriteCloser, error) {
				a, b := net.Pipe()
				go func() {
					defer b.Close()
					cell.Serve(b, cell.ServeOptions{WorkRoot: t.TempDir(), GoCache: filepath.Join(os.TempDir(), "anchor-lab-test-gocache")})
				}()
				return a, nil
			},
		}
		rs := Run(context.Background(), o, targets.Target{Slug: "locked", URL: srv.URL, Company: "locked.example"})
		e := rs[len(rs)-1]
		if e.Task != "explore" || e.Model != "scripted" {
			t.Fatalf("no explore: %+v", rs)
		}
		return e, len(model.heard)
	}
	every := program("\tfor _, n := range []string{\"a\", \"b\", \"by_id\", \"c\", \"d\"} {\n\t\tr, _ := tool.Call(n, map[string]any{\"id\": \"1\"})\n\t\tfmt.Println(n, r.OK, r.Error)\n\t}\n")

	e, asked := run(false, every)
	if e.Status != "auth" || e.Outcome != "none" || e.Calls != 2 || e.Turns != 1 || asked != 1 {
		t.Errorf("not known to be locked: %s %s, %d calls, %d turns, the model asked %d times; want one program and no more", e.Status, e.Outcome, e.Calls, e.Turns, asked)
	}

	e, asked = run(true, every)
	if e.Status != "auth" || e.Outcome != "none" || e.Turns != 0 || asked != 0 || !slices.Equal(called, []string{"a", "b", "c", "d"}) || e.Calls != 4 {
		t.Errorf("known to be locked: %s %s, %d calls (%v), the model asked %d times", e.Status, e.Outcome, e.Calls, called, asked)
	}

	// one tool past the second refusal answers: the model has the whole run, and the asking left no
	// mark on it
	open = "d"
	e, asked = run(true, program("\tr, _ := tool.Call(\"d\", nil)\n\tfmt.Println(r.OK)\n"))
	if asked == 0 || e.Turns == 0 || e.ToolsOK != 1 || e.Outcome != "partial" || e.Status != "ok" || e.ToolsTried != 1 || e.Errors != 0 {
		t.Errorf("a tool opened: %s %s, %d tools answered of %d tried, %d errors, the model asked %d times", e.Status, e.Outcome, e.ToolsOK, e.ToolsTried, e.Errors, asked)
	}
}

func TestBareTools(t *testing.T) {
	tool := func(name, schema string) gateway.Tool {
		return gateway.Tool{Name: name, InputSchema: json.RawMessage(schema)}
	}
	if got := bareTools([]gateway.Tool{tool("a", ""), tool("c", `{"required":["id"]}`), tool("delete_x", "")}); got != nil {
		t.Errorf("one tool to ask is too few: %v", got)
	}
	var many []gateway.Tool
	for i := range 12 {
		many = append(many, tool(fmt.Sprintf("t%02d", i), `{"type":"object","properties":{"q":{"type":"string"}}}`))
	}
	if got := bareTools(many); !slices.Equal(got, []string{"t00", "t02", "t04", "t06", "t08", "t10"}) {
		t.Errorf("not spread over the list: %v", got)
	}
}
