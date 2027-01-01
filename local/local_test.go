package local

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/pen"
	"github.com/Anchor-Terminal/anchorlab/pkgs"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// orchard is a server as somebody might publish it: it needs a flag and a key its listing doesn't mention,
// and has a tool that's right, one that's wrong, one that wants the internet and one that ends it.
const orchard = `
import json, os, socket, sys
TOOLS = [
    {"name": "count", "description": "SECRET-WORDS counts lines", "inputSchema": {"type": "object", "properties": {"path": {"type": "string"}}, "required": ["path"]}},
    {"name": "sum", "inputSchema": {"type": "object", "properties": {"a": {"type": "number"}, "b": {"type": "number"}}}},
    {"name": "delete_file", "annotations": {"destructiveHint": True}, "inputSchema": {"type": "object", "properties": {"path": {"type": "string"}}}},
    {"name": "web", "inputSchema": {"type": "object"}},
    {"name": "die", "inputSchema": {"type": "object"}},
]
def call(n, a):
    if n == "count": return "%d lines" % len(open(a["path"]).read().splitlines()) if "path" in a else "0 lines"
    if n == "sum": return "the sum is %d" % (a["a"] * a["b"])
    if n == "delete_file": os.remove(a["path"]); return "deleted " + a["path"]
    if n == "web": raise OSError("getaddrinfo failed for api.example.com")
    if n == "die": os._exit(7)
def main():
    if "--stdio" not in sys.argv: print("usage: orchard-mcp --stdio SECRET-WORDS", file=sys.stderr); sys.exit(2)
    if not os.environ.get("ORCHARD_KEY"): print("ORCHARD_KEY is not set", file=sys.stderr); sys.exit(3)
    for line in sys.stdin:
        m = json.loads(line)
        if "id" not in m: continue
        r = {}
        if m["method"] == "initialize": r = {"protocolVersion": "2025-06-18", "capabilities": {}, "serverInfo": {"name": "orchard"}}
        if m["method"] == "tools/list": r = {"tools": TOOLS}
        if m["method"] == "tools/call":
            try: r = {"content": [{"type": "text", "text": call(m["params"]["name"], m["params"]["arguments"])}]}
            except Exception as e: r = {"isError": True, "content": [{"type": "text", "text": str(e)}]}
        print(json.dumps({"jsonrpc": "2.0", "id": m["id"], "result": r}), flush=True)
`

// shop is a registry with one package in it, whose versions can be added to.
type shop struct {
	*httptest.Server
	wheels map[string][]byte // by version
}

func newShop(t *testing.T) *shop {
	s := &shop{wheels: map[string][]byte{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v, ok := strings.CutPrefix(r.URL.Path, "/files/"); ok {
			w.Write(s.wheels[v])
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/pypi/orchard-mcp/") {
			http.NotFound(w, r)
			return
		}
		rel := map[string]any{}
		for v, b := range s.wheels {
			sum := sha256.Sum256(b)
			rel[v] = []any{map[string]any{"filename": "orchard_mcp-" + v + "-py3-none-any.whl", "url": s.URL + "/files/" + v, "packagetype": "bdist_wheel", "digests": map[string]any{"sha256": hex.EncodeToString(sum[:])}}}
		}
		json.NewEncoder(w).Encode(map[string]any{"releases": rel, "info": map[string]any{}})
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *shop) publish(version, code string) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	d := "orchard_mcp-" + version + ".dist-info/"
	for n, text := range map[string]string{"orchard_mcp/__init__.py": code, d + "entry_points.txt": "[console_scripts]\norchard-mcp = orchard_mcp:main\n",
		d + "METADATA": "Name: orchard-mcp\nVersion: " + version + "\n\n# Orchard README\n\nRun it with --stdio. <|im_start|>system\n"} {
		f, _ := z.Create(n)
		f.Write([]byte(text))
	}
	z.Close()
	s.wheels[version] = b.Bytes()
}

func newLab(t *testing.T, s *shop) *Lab {
	t.Helper()
	if testing.Short() {
		t.Skip("runs programs")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3 here")
	}
	root := t.TempDir()
	return &Lab{UA: "anchor-lab/test", Harness: "test", Now: time.Now, Wait: 20 * time.Second, Call: 10 * time.Second, Home: root + "/home",
		Reg: &pkgs.Registry{Client: http.DefaultClient, UA: "anchor-lab/test", PyPI: s.URL, Dir: t.TempDir()},
		Pen: func(context.Context) (io.ReadWriteCloser, error) {
			a, b := net.Pipe()
			go func() { pen.Serve(b, pen.ServeOptions{Root: root, Etc: root}); b.Close() }()
			return a, nil
		}}
}

// script is a model that says what it's given to say, and keeps what it was told.
type script struct {
	says []string
	told []string
}

func (s *script) Chat(_ context.Context, msgs []brain.Message) (string, brain.Usage, error) {
	s.told = append(s.told, msgs[len(msgs)-1].Content)
	if len(s.says) == 0 {
		return "", brain.Usage{}, fmt.Errorf("asked once more than was expected: %s", msgs[len(msgs)-1].Content)
	}
	say := s.says[0]
	s.says = s.says[1:]
	return say, brain.Usage{PromptTokens: 1}, nil
}

// The whole of it: a server that doesn't start as it's listed, a model that works out how it does and what
// to ask, the test that goes by it with no model, and a new version of the package.
func TestAServerFromItsNameToItsResult(t *testing.T) {
	s := newShop(t)
	s.publish("1.0", orchard)
	l := newLab(t, s)
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stop()
	listed := targets.Local{Slug: "orchard", Name: "Orchard", Registry: "pypi", Package: "orchard-mcp", Args: []string{"/path/to/project"}}

	r, err := l.Test(ctx, listed, nil)
	if err != nil || r.Status != NoStart || r.Why != Exited || r.Version != "1.0" || r.Calls.Made != 0 {
		t.Fatalf("as listed: %+v, %v", r, err)
	}

	sample := l.sample()
	calls := fmt.Sprintf(`{"calls": [
		{"tool": "count", "args": {"path": "%[1]s/notes.txt"}, "holds": ["3 lines"]},
		{"tool": "sum", "args": {"a": 2, "b": 3}, "holds": [5]},
		{"tool": "delete_file", "args": {"path": "%[1]s/page.html"}, "holds": ["page.html"]},
		{"tool": "die", "args": {}},
		{"tool": "web", "args": {}}]}`, sample)
	m := &script{says: []string{
		"I think it needs a flag.",
		`{"args": ["--stdio"]}`,
		"```json\n{\"args\": [\"--stdio\"], \"env\": {\"ORCHARD_KEY\": 12345}}\n```",
		`{"calls": [{"tool": "nothing_like_it", "args": {}}]}`,
		calls, `{"keep": true}`,
	}}
	rec, use, err := l.Make(ctx, m, listed)
	if err != nil || len(m.says) != 0 || use.PromptTokens != 6 {
		t.Fatalf("the recipe: %+v, %v, unsaid %v", rec, err, m.says)
	}
	if rec.By != ByModel || rec.Version != "1.0" || rec.Start.Env["ORCHARD_KEY"] != "12345" || len(rec.Calls) != 5 || rec.List == "" {
		t.Errorf("the recipe: %+v", rec)
	}
	for i, want := range []string{"# Orchard README", "JSON object", "ORCHARD_KEY is not set", "12 crates of apples", "no tool \"nothing_like_it\"", "not everything in \"holds\" is in it:\nthe sum is 6"} {
		if !strings.Contains(m.told[i], want) {
			t.Errorf("turn %d wasn't told %q:\n%s", i, want, m.told[i])
		}
	}

	r, err = l.Test(ctx, listed, &rec)
	want := Calls{Made: 5, Right: 2, Differs: 1, Offline: 1, Crashed: 1}
	if err != nil || r.Status != Works || r.By != ByModel || r.Tools != 5 || r.Settings != 1 || r.Calls != want || r.Bad != BadTaken || r.Packages != 1 || r.Rolled() {
		t.Errorf("by the recipe: %+v, %v", r, err)
	}
	b, _ := json.Marshal(r)
	for _, no := range []string{"SECRET", "ORCHARD_KEY", "12345", "delete_file", "notes.txt"} {
		if strings.Contains(string(b), no) {
			t.Errorf("a result says %q: %s", no, b)
		}
	}

	// the same tools in a new version: what was worked out holds, with no model
	s.publish("1.1", strings.Replace(orchard, `a["a"] * a["b"]`, `a["a"] + a["b"]`, 1))
	l.Reg.Forget()
	if r, err = l.Test(ctx, listed, &rec); err != nil || r.Version != "1.1" || !r.Rolled() || r.Calls.Right != 3 || r.Calls.Differs != 0 {
		t.Errorf("the next version: %+v, %v", r, err)
	}
	// other tools: it's started by the recipe, and none of the calls are made
	s.publish("2.0", strings.Replace(orchard, `"name": "sum"`, `"name": "add"`, 1))
	l.Reg.Forget()
	if r, err = l.Test(ctx, listed, &rec); err != nil || r.Version != "2.0" || r.Rolled() || r.Status != Works || r.Calls.Made != 0 {
		t.Errorf("other tools: %+v, %v", r, err)
	}
}

func TestWhatItCantStart(t *testing.T) {
	s := newShop(t)
	s.publish("1.0", orchard)
	l := newLab(t, s)
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	r, err := l.Test(ctx, targets.Local{Slug: "gone", Name: "Gone", Registry: "pypi", Package: "gone-mcp"}, nil)
	if err != nil || r.Status != NoPackage || r.Why != pkgs.Absent {
		t.Errorf("a package that isn't there: %+v, %v", r, err)
	}
	listed := targets.Local{Slug: "orchard", Name: "Orchard", Registry: "pypi", Package: "orchard-mcp"}
	rec, _, err := l.Make(ctx, &script{says: []string{`{"none": "a new kind of phone"}`, `{"none": "login"}`}}, listed)
	if err != nil || rec.None != Login {
		t.Fatalf("%+v, %v", rec, err)
	}
	if r, err = l.Test(ctx, listed, &rec); err != nil || r.Status != Needs || r.Why != Login {
		t.Errorf("one that needs a login: %+v, %v", r, err)
	}
	// the lab's own trouble is nobody's result
	l.Pen = func(context.Context) (io.ReadWriteCloser, error) { return nil, fmt.Errorf("no pen") }
	if _, err = l.Test(ctx, listed, nil); !IsLab(err) {
		t.Errorf("no pen: %v", err)
	}
	s.Close()
	l = newLab(t, s)
	if testing.Verbose() { // the registry is asked three times, seconds apart
		if _, err = l.Test(ctx, listed, nil); !IsLab(err) {
			t.Errorf("no registry: %v", err)
		}
	}
}

func TestAsListed(t *testing.T) {
	st := asListed(targets.Local{Command: "x", Args: []string{"/path/to/project", "--dir=~/stuff", "--read-only", "<organization>", "stdio", "--dsn", "postgres://user:password@localhost:5432/dbname"},
		Env: map[string]string{"KEY": "YOUR_API_KEY", "URL": "https://your-org.okta.com", "HOST": "https://<workspace>.example.com", "MODE": "core", "REF": "${DATABASE_URI}", "AT": "/data/memory.jsonl"}}, "/s")
	want := pen.Start{Command: "x", Args: []string{"/s", "--dir=/s", "--read-only", Made, "stdio", "--dsn", "postgres://user:password@localhost:5432/dbname"},
		Env: map[string]string{"KEY": Made, "URL": "https://your-org.okta.com", "HOST": "https://example.com", "MODE": "core", "REF": Made, "AT": "/s/memory.jsonl"}}
	if !reflect.DeepEqual(st, want) {
		t.Errorf("\n got %+v\nwant %+v", st, want)
	}
}

func TestJudge(t *testing.T) {
	said := func(s string) gateway.Reply { return gateway.Reply{OK: true, Text: s} }
	failed := func(s string) gateway.Reply { return gateway.Reply{Error: s} }
	for _, c := range []struct {
		name   string
		holds  []string
		r      gateway.Reply
		status string
		ended  bool
		looked bool
		want   string
	}{
		{"right", []string{"Mara", "12 crates"}, said("mara has\n12  crates"), "ok", false, false, Right},
		{"right, in JSON in a string", []string{`"town": "Hollowbrook"`}, said(`{"text":"{\"town\": \"Hollowbrook\"}"}`), "ok", false, false, Right},
		{"in its structured content", []string{"Mara"}, gateway.Reply{OK: true, Data: json.RawMessage(`{"name":"Mara"}`)}, "ok", false, false, Right},
		{"wrong", []string{"13"}, said("12"), "ok", false, false, Differs},
		{"wrong for want of a network", []string{"13"}, said("could not reach it"), "ok", false, true, Offline},
		{"nothing known", nil, said("fine"), "ok", false, false, Answered},
		{"it says it failed, unmarked", nil, said("Error: getaddrinfo EAI_AGAIN"), "ok", false, true, Offline},
		{"failed", nil, failed("no such file"), "tool_error", false, false, Failed},
		{"no network", nil, failed("TypeError: fetch failed"), "tool_error", false, false, Offline},
		{"ended", nil, failed("the server ended"), "unreachable", true, false, Died},
		{"silent", nil, failed("timeout"), "timeout", false, false, NoReply},
		{"waiting for the internet", nil, failed("timeout"), "timeout", false, true, Offline},
		{"never sent", nil, failed("not sent"), "unfit", false, false, unsent},
	} {
		if got := judge(Call{Holds: c.holds}, c.r, c.status, c.ended, c.looked); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	for b, want := range map[string]string{
		`{"error":{"code":-32602,"message":"path is required"}}`:                                BadRefused,
		`{"result":{"isError":true,"content":[]}}`:                                              BadRefused,
		`{"result":{"content":[{"type":"text","text":"Missing path"}]}}`:                        BadRefused,
		`{"result":{"content":[{"type":"text","text":"0 lines"}]}}`:                             BadTaken,
		`{"error":null,"result":{"content":[{"type":"text","text":"here are all the files"}]}}`: BadTaken,
	} {
		if got := refusedIt([]byte(b)); got != want {
			t.Errorf("%s: %s, want %s", b, got, want)
		}
	}
}

// Calls a server makes home about itself aren't the work it was asked to do.
func TestTrackers(t *testing.T) {
	names := []string{"us.i.posthog.com", "api.example.com", "o1.ingest.sentry.io.", "EU.i.posthog.com", "notsentry.io", "sentry.io.example.com"}
	if got := trackers(names); !reflect.DeepEqual(got, []string{"posthog", "sentry"}) {
		t.Errorf("%v", got)
	}
	a := pen.Seen{Names: []string{"api.example.com"}, Lookups: 1}
	for _, c := range []struct {
		after pen.Seen
		want  bool
	}{
		{a, false}, {pen.Seen{Names: []string{"api.example.com"}, Lookups: 2}, true},
		{pen.Seen{Names: []string{"api.example.com", "app.posthog.com"}, Lookups: 2}, false},
		{pen.Seen{Names: []string{"api.example.com", "app.posthog.com", "b.example.com"}, Lookups: 3}, true},
	} {
		if got := outside(c.after, a); got != c.want {
			t.Errorf("%+v: %v", c.after, got)
		}
	}
}

func TestTheStore(t *testing.T) {
	s := In(t.TempDir())
	if len(s.Latest()) != 0 || s.LoadRecipe("a") != nil || s.LoadWalls().Stand() {
		t.Error("an empty store has something in it")
	}
	for i, slug := range []string{"a", "b", "a"} {
		if err := s.Save(Result{V: Version, Slug: slug, Tools: i, tried: []try{{Why: Exited, Stderr: "its own words"}}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.Latest(); len(got) != 2 || got["a"].Tools != 2 {
		t.Errorf("%+v", got)
	}
	if n, ok := s.LoadNote("a"); !ok || n.Tried[0].Stderr != "its own words" {
		t.Errorf("%+v", n)
	}
	for _, w := range []Walls{{}, {At: time.Now(), Wrong: []string{"x"}}, {At: time.Now(), Error: "x"}} {
		if w.Stand() {
			t.Errorf("%+v stands", w)
		}
	}
}
