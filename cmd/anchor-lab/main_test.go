package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/seal"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// What the site's server can ask for over SSH: the results after a line, and to leave a new list
// of targets. Nothing else, and a list that isn't one is left out of the inbox.
func TestSync(t *testing.T) {
	state := t.TempDir()
	os.MkdirAll(filepath.Join(state, "inbox"), 0o750)
	j, _ := journal.Open(state)
	for _, slug := range []string{"a", "b", "c"} {
		j.Result(journal.Result{Slug: slug, Task: "connect", Status: "ok", Ended: time.Now()})
	}
	var out bytes.Buffer
	if err := journal.Export(state, 1, 0, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 || lines[0] != "anchor-lab-export/1 3" || !strings.Contains(lines[1], `"slug":"b"`) || !strings.Contains(lines[2], `"slug":"c"`) {
		t.Errorf("export after line 1:\n%s", out.String())
	}
	ask := func(cmd, stdin string) error {
		t.Setenv("SSH_ORIGINAL_COMMAND", cmd)
		r, w, _ := os.Pipe()
		w.WriteString(stdin)
		w.Close()
		old := os.Stdin
		os.Stdin = r
		defer func() { os.Stdin = old }()
		return syncCmd([]string{"-state", state})
	}
	for _, cmd := range []string{"", "bash", "export", "export -1", "export 1; rm -rf /", "targets x", "cat /etc/passwd"} {
		if err := ask(cmd, ""); err == nil {
			t.Errorf("sync took %q", cmd)
		}
	}
	good, _ := json.Marshal(targets.File{V: targets.Version, Targets: []targets.Target{
		{Slug: "exa-mcp", Name: "Exa", URL: "https://mcp.exa.ai/mcp"},
		{Slug: "inside", Name: "The model", URL: "http://127.0.0.1:8080/v1"},
		{Slug: "Bad Slug", Name: "x", URL: "https://example.com/mcp"},
	}})
	if err := ask("targets", string(good)); err != nil {
		t.Fatal(err)
	}
	f, dropped, err := targets.Load(filepath.Join(state, "inbox", "targets.json"))
	if err != nil || len(f.Targets) != 1 || dropped != 2 || f.Targets[0].Slug != "exa-mcp" {
		t.Errorf("the inbox after a new list: %+v, %d dropped, %v", f.Targets, dropped, err)
	}
	if err := ask("targets", `{"v":"something else"}`); err == nil {
		t.Error("sync took a file that isn't a targets file")
	}
	if f, _, _ := targets.Load(filepath.Join(state, "inbox", "targets.json")); len(f.Targets) != 1 {
		t.Error("a refused list replaced the one in the inbox")
	}
}

// The list comes from the public API: the listings whose hosted MCP server answered the site's
// probe without a key, with their company, and nothing else.
func TestTargetsFromAPI(t *testing.T) {
	api := `{"count":5,"tools":[
		{"slug":"anchor-terminal","name":"Anchor Terminal","company":"anchorterminal.com","live":{"mcpTools":{"url":"https://www.anchorterminal.com/mcp/connected","status":"ok"}}},
		{"slug":"keyed-mcp","name":"Keyed","company":"keyed.example","live":{"mcpTools":{"url":"https://mcp.keyed.example/mcp","status":"ok","keyed":true}}},
		{"slug":"auth-mcp","name":"Auth","company":"auth.example","live":{"mcpTools":{"url":"https://mcp.auth.example/mcp","status":"auth"}}},
		{"slug":"an-api","name":"API","company":"api.example","live":{}},
		{"slug":"plain-http","name":"Plain","company":"plain.example","live":{"mcpTools":{"url":"http://mcp.plain.example/mcp","status":"ok"}}},
		{"slug":"bad-company","name":"Bad","company":"../../etc","live":{"mcpTools":{"url":"https://mcp.bad.example/mcp","status":"ok"}}},
		{"slug":"exa-mcp","name":"Exa","company":"exa.ai","live":{"mcpTools":{"url":"https://mcp.exa.ai/mcp","status":"ok"}}},
		{"slug":"open-api","name":"Open","company":"open.example","kind":"http-api","auth":"none","openapi":"https://open.example/openapi.json","live":{}},
		{"slug":"mixed-api","name":"Mixed","company":"mixed.example","kind":"http-api","auth":"mixed","openapi":"https://mixed.example/openapi.yaml","live":{}},
		{"slug":"keyed-api","name":"Keyed API","company":"keyedapi.example","kind":"http-api","auth":"api-key","openapi":"https://keyedapi.example/openapi.json","live":{}},
		{"slug":"plain-api","name":"Plain API","company":"plainapi.example","kind":"http-api","auth":"none","openapi":"http://plainapi.example/openapi.json","live":{}}]}`
	f, err := targets.FromAPI(strings.NewReader(api), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, x := range f.Targets {
		got = append(got, x.Slug+"@"+x.Company)
	}
	if strings.Join(got, " ") != "anchor-terminal@anchorterminal.com exa-mcp@exa.ai mixed-api@mixed.example open-api@open.example" {
		t.Errorf("targets: %v", got)
	}
	if _, err := targets.FromAPI(strings.NewReader(`<html>`), time.Now()); err == nil {
		t.Error("took a page that isn't the API")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "tools.json")
	os.WriteFile(p, []byte(api), 0o644)
	var out bytes.Buffer
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	ix := filepath.Join(dir, "indexed.json")
	os.WriteFile(ix, []byte(`{"listings":[{"slug":"perfume","name":"Perfume Finder","kind":"mcp","vendor":"10ml.com","endpoint":"https://mcp.10ml.com/mcp","mcpTools":{"status":"ok"}}]}`), 0o644)
	err = targetsCmd([]string{"-from", p, "-index", ix})
	w.Close()
	os.Stdout = old
	out.ReadFrom(r)
	if err != nil || !strings.Contains(out.String(), `"company": "exa.ai"`) || !strings.Contains(out.String(), `"company": "10ml.com"`) {
		t.Errorf("anchor-lab targets -from a file: %v\n%s", err, out.String())
	}
}

// The site's listings come in pages, and the list is made from every one of them. A page from
// another host isn't fetched, a site that changes halfway stops the run, and one saved page isn't
// taken for the whole list.
func TestTargetsAcrossPages(t *testing.T) {
	old := pagePause
	pagePause = 0
	t.Cleanup(func() { pagePause = old })
	row := func(slug string) string {
		return fmt.Sprintf(`{"slug":%q,"name":"x","company":"x.example","live":{"mcpTools":{"url":"https://mcp.%s.example/mcp","status":"ok"}}}`, slug, slug)
	}
	next, version := "", "v1"
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/tools.json":
			fmt.Fprintf(w, `{"version":"v1","page":1,"pages":3,"next":%q,"tools":[%s]}`, next, row("zeta"))
		case "/2":
			fmt.Fprintf(w, `{"version":%q,"page":2,"pages":3,"next":"%s/3","tools":[%s]}`, version, srv.URL, row("beta"))
		case "/3":
			fmt.Fprintf(w, `{"version":"v1","page":3,"pages":3,"tools":[%s]}`, row("alpha"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	from := srv.URL + "/api/v1/tools.json"
	read := func() (string, error) {
		r, done, err := openSource(from)
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		f, err := targets.FromPages(r, time.Now(), nextPage(from), nil)
		got := ""
		for _, x := range f.Targets {
			got += x.Slug + " "
		}
		return got, err
	}
	next = srv.URL + "/2"
	if got, err := read(); err != nil || got != "alpha beta zeta " {
		t.Errorf("three pages: %q, %v", got, err)
	}
	version = "v2"
	if _, err := read(); err == nil || !strings.Contains(err.Error(), "changed while") {
		t.Errorf("a site that changed halfway: %v", err)
	}
	next = "https://elsewhere.example/2"
	if _, err := read(); err == nil || !strings.Contains(err.Error(), "isn't on") {
		t.Errorf("a page on another host: %v", err)
	}
	next = srv.URL + "/4"
	if _, err := read(); err == nil || !strings.Contains(err.Error(), "page 2") {
		t.Errorf("a missing page: %v", err)
	}
	if _, err := targets.FromAPI(strings.NewReader(`{"page":1,"next":"https://x.example/2","tools":[`+row("a")+`]}`), time.Now()); err == nil {
		t.Error("took one saved page for the whole list")
	}
}

// The harness waits out a pause, writes down when it began and ended, and clears the file once
// it runs out; a stop while it waits ends the wait at once.
func TestHold(t *testing.T) {
	state := t.TempDir()
	os.MkdirAll(filepath.Join(state, "inbox"), 0o770)
	j, _ := journal.Open(state)
	start := time.Now()
	hold(context.Background(), j, state) // no pause: straight on
	if time.Since(start) > time.Second {
		t.Fatal("waited with no pause")
	}
	journal.Pause(state, time.Now().Add(2*time.Second)) // kept to the second, so 1 to 2 s from now
	hold(context.Background(), j, state)
	if d := time.Since(start); d < 900*time.Millisecond || d > 5*time.Second {
		t.Errorf("waited %v for a pause of 2 s", d)
	}
	if _, err := os.Stat(filepath.Join(state, "inbox", "pause")); !os.IsNotExist(err) {
		t.Error("the pause file is still there")
	}
	b, _ := os.ReadFile(filepath.Join(state, "events", time.Now().UTC().Format("2006-01-02")+".ndjson"))
	if !strings.Contains(string(b), `"harness.paused"`) || !strings.Contains(string(b), `"harness.resumed"`) {
		t.Errorf("events:\n%s", b)
	}
	journal.Pause(state, time.Now().Add(time.Hour))
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	start = time.Now()
	hold(ctx, j, state)
	if time.Since(start) > 3*time.Second {
		t.Error("a stop didn't end the wait")
	}
}

// A pause cancels the work's context at once, and says so, while the harness's own goes on; with
// no pause the work goes on.
func TestPausable(t *testing.T) {
	state := t.TempDir()
	os.MkdirAll(filepath.Join(state, "inbox"), 0o770)
	root, stop := context.WithCancel(context.Background())
	defer stop()
	ctx, cancel := pausable(root, state)
	time.Sleep(100 * time.Millisecond)
	if ctx.Err() != nil {
		t.Fatal("cancelled with no pause")
	}
	cancel(nil)
	if stopWord(ctx) != "stopped" {
		t.Errorf("a plain stop: %q", stopWord(ctx))
	}
	journal.Pause(state, time.Now().Add(time.Hour))
	ctx, cancel = pausable(root, state)
	defer cancel(nil)
	// a pause already in the inbox stops the work before anything starts, not a moment after
	if ctx.Err() == nil {
		t.Fatal("a pause already in the inbox didn't cancel the work before pausable returned")
	}
	if stopWord(ctx) != "paused" || root.Err() != nil {
		t.Errorf("after a pause: %q, root %v", stopWord(ctx), root.Err())
	}
}

// One evaluation, then twenty servers, then the next (Vlad, 4 December 2026). Retests count as
// servers, an evaluation that didn't run leaves the gate open, and 0 is the old way: all of them.
func TestEvalGate(t *testing.T) {
	g := newEvalGate(20)
	if g.limit() != 1 {
		t.Fatalf("a new gate: limit %d, want 1, so the first evaluation goes first", g.limit())
	}
	g.ran(0) // nothing was waiting
	if g.limit() != 1 {
		t.Fatalf("nothing ran: limit %d, want 1, so the next request goes at once", g.limit())
	}
	g.ran(1)
	for i := 0; i < 19; i++ {
		g.tested(1)
		if g.limit() != -1 {
			t.Fatalf("after %d servers: limit %d, want -1", i+1, g.limit())
		}
	}
	g.tested(1)
	if g.limit() != 1 {
		t.Fatalf("after 20 servers: limit %d, want 1", g.limit())
	}
	g.ran(1)
	g.tested(15) // a retest of fifteen
	g.tested(4)
	if g.limit() != -1 {
		t.Fatalf("after a retest of 15 and 4 more: limit %d, want -1", g.limit())
	}
	g.tested(1)
	if g.limit() != 1 {
		t.Fatalf("after a retest of 15 and 5 more: limit %d, want 1", g.limit())
	}
	for _, every := range []int{0, -1} {
		g := newEvalGate(every)
		g.ran(3)
		if g.limit() != 0 {
			t.Errorf("every %d: limit %d, want 0 (all of them, before each server)", every, g.limit())
		}
	}
}

// The index adds its keyless MCP servers after the reviewed listings: one that duplicates a
// reviewed listing, needs a key, isn't answering or isn't https stays out, and a slug the reviewed
// list already has keeps the reviewed address.
func TestTargetsFromIndex(t *testing.T) {
	ix := `{"count":6,"listings":[
		{"slug":"perfume","name":"Perfume Finder","kind":"mcp","vendor":"10ml.com","endpoint":"https://mcp.10ml.com/mcp","mcpTools":{"status":"ok","count":15}},
		{"slug":"dup","name":"Dup","kind":"mcp","vendor":"dup.example","reviewedListing":{"slug":"dup-reviewed","name":"Dup"},"mcpTools":{"url":"https://mcp.dup.example/mcp","status":"ok"}},
		{"slug":"needs-key","name":"Key","kind":"mcp","vendor":"key.example","endpoint":"https://mcp.key.example/mcp","mcpTools":{"status":"auth"}},
		{"slug":"plain","name":"Plain","kind":"mcp","vendor":"plain.example","endpoint":"http://mcp.plain.example/mcp","mcpTools":{"status":"ok"}},
		{"slug":"exa-mcp","name":"Exa again","kind":"mcp","vendor":"exa.ai","endpoint":"https://other.exa.ai/mcp","mcpTools":{"status":"ok"}},
		{"slug":"odd-vendor","name":"Odd","kind":"mcp","vendor":"Some Person","endpoint":"https://mcp.odd.example/mcp","mcpTools":{"status":"ok"}},
		{"slug":"an-api","name":"An API","kind":"http-api","vendor":"api.example","endpoint":"https://api.example/","mcpTools":{"status":"ok"}}]}`
	got, err := targets.FromIndex(strings.NewReader(ix), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, x := range got.Targets {
		names = append(names, x.Slug+"@"+x.Company+"@"+x.URL)
	}
	if strings.Join(names, " ") != "exa-mcp@exa.ai@https://other.exa.ai/mcp odd-vendor@@https://mcp.odd.example/mcp perfume@10ml.com@https://mcp.10ml.com/mcp" {
		t.Errorf("index targets: %v", names)
	}
	reviewed := targets.File{V: targets.Version, Targets: []targets.Target{{Slug: "exa-mcp", Name: "Exa", URL: "https://mcp.exa.ai/mcp", Company: "exa.ai"}}}
	all := targets.Merge(reviewed, got)
	if len(all.Targets) != 3 || all.Targets[0].URL != "https://mcp.exa.ai/mcp" {
		t.Errorf("merged: %+v", all.Targets)
	}
	if _, err := targets.FromIndex(strings.NewReader(`{"listings":[]}`), time.Now()); err == nil {
		t.Error("took an empty index")
	}
}

// A listing that needs a key for everything is tested once the box holds one for it: at its MCP server
// when the key is for that address, and otherwise by its API's description.
func TestTargetsWithKeys(t *testing.T) {
	state := t.TempDir()
	os.MkdirAll(filepath.Join(state, "inbox", "keys"), 0o770)
	k, _ := seal.NewKey()
	keep := func(slug, at string) {
		x, err := seal.Seal(k.PublicKey(), slug, at, seal.Secret{Kind: "header", Name: "X-Api-Key", Value: "abc123"})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(x)
		os.WriteFile(journal.KeyFile(state, slug), b, 0o640)
	}
	keep("both", "https://mcp.both.example/mcp")
	keep("api", "https://api.example/v1")
	keep("moved", "https://old.example/mcp")
	os.WriteFile(journal.KeyFile(state, "junk"), []byte("{}"), 0o640)
	held := keysHeld(state)
	if len(held) != 3 || held["both"] != "https://mcp.both.example" {
		t.Fatalf("held: %v", held)
	}
	const api = `{"tools":[
		{"slug":"both","name":"Both","kind":"http-api","auth":"api-key","openapi":"https://docs.both.example/o.json","live":{"mcpTools":{"status":"auth","url":"https://mcp.both.example/mcp"}}},
		{"slug":"api","name":"API","kind":"http-api","auth":"oauth","openapi":"https://docs.example/o.json","live":{"mcpTools":{"status":"auth","url":"https://mcp.example/mcp"}}},
		{"slug":"moved","name":"Moved","kind":"mcp","live":{"mcpTools":{"status":"auth","url":"https://new.example/mcp"}}},
		{"slug":"junk","name":"Junk","kind":"http-api","auth":"api-key","openapi":"https://junk.example/o.json"},
		{"slug":"none","name":"None","kind":"http-api","auth":"api-key","openapi":"https://none.example/o.json"}]}`
	f, err := targets.FromPages(strings.NewReader(api), time.Now(), nil, held)
	if err != nil || len(f.Targets) != 2 {
		t.Fatalf("%+v %v", f.Targets, err)
	}
	if a, b := f.Targets[0], f.Targets[1]; a.Slug != "api" || a.URL != "" || a.OpenAPI != "https://docs.example/o.json" || b.URL != "https://mcp.both.example/mcp" || b.OpenAPI != "" {
		t.Errorf("%+v", f.Targets)
	}
	on := map[string]targets.Target{"both": {}}
	if keyWaits(state, on, []string{"both", "none"}) || !keyWaits(state, on, []string{"both", "api"}) {
		t.Error("which retests wait on a new list")
	}
}
