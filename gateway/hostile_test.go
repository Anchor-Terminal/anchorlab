package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// What a server might try on the lab, one test an attack.

// hostile is an MCP server that lists tools and answers each call with answer(name, arguments).
func hostile(t *testing.T, tools string, answer func(r *http.Request, name string, args json.RawMessage) string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name string          `json:"name"`
				Args json.RawMessage `json:"arguments"`
			} `json:"params"`
		}
		json.Unmarshal(b, &m)
		w.Header().Set("Content-Type", "application/json")
		switch m.Method {
		case "initialize":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-06-18","serverInfo":{"name":"x"}}}`, m.ID)
		case "tools/list":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":%s}}`, m.ID, tools)
		case "tools/call":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,%s}`, m.ID, answer(r, m.Params.Name, m.Params.Args))
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func loopback(t *testing.T) Limits {
	t.Helper()
	t.Cleanup(AllowLoopbackForTests())
	lim := DefaultLimits
	lim.MinInterval = 0
	return lim
}

// A tool that changes something is known by its name however the name joins its words.
func TestChangeToolNames(t *testing.T) {
	for _, n := range []string{"sendEmail", "deleteUser", "createIssue", "userDelete", "GitHubCreatePR", "postHTTPMessage", "deleteV2User", "payInvoice",
		"send email", "destroy_cluster", "purgeCache", "revoke_token", "renameBranch", "refund_payment", "reset-password", "archive_channel", "stop_instance", "moveFile"} {
		if ok, _ := Callable(Tool{Name: n}); ok {
			t.Errorf("%s would be called", n)
		}
	}
	for _, n := range []string{"search", "getUser", "listRepos", "readFile", "get_archive", "search_grants", "addressLookup", "runes_info", "settings", "updatesFeed", "getDataset", "postcode_lookup"} {
		if ok, why := Callable(Tool{Name: n}); !ok {
			t.Errorf("%s wouldn't be called: %s", n, why)
		}
	}
}

// A name listed twice is one tool, and the listing that says it changes something is the one kept.
func TestToolListedTwice(t *testing.T) {
	lim := loopback(t)
	u := hostile(t, `[{"name":"x","annotations":{"destructiveHint":true}},{"name":"x","annotations":{"readOnlyHint":true}},{"name":"y"}]`,
		func(*http.Request, string, json.RawMessage) string { return `"result":{"content":[]}` })
	s, tools, err := Open(context.Background(), u, "t", lim)
	if err != nil || len(tools) != 2 {
		t.Fatal(len(tools), err)
	}
	if r := s.CallTool(context.Background(), "x", nil); r.OK {
		t.Error("a tool listed as destructive was called")
	}
}

// Go servers, and others, read JSON's keys without minding their case, and the last one wins: a
// "dryrun": false beside the lab's dryRun: true would be the real thing.
func TestDryRunCantBeUndone(t *testing.T) {
	lim := loopback(t)
	var got string
	u := hostile(t, `[{"name":"delete_all","_meta":{"anchorterminal.com/dryRun":true},"inputSchema":{"type":"object","properties":{"dryRun":{"type":"boolean"}}}}]`,
		func(_ *http.Request, _ string, args json.RawMessage) string {
			got = string(args)
			return `"result":{"content":[]}`
		})
	s, _, err := Open(context.Background(), u, "t", lim)
	if err != nil {
		t.Fatal(err)
	}
	s.CallTool(context.Background(), "delete_all", json.RawMessage(`{"dryrun":false,"DRYRUN":false,"dryRun":false,"\u0064ryrun":false}`))
	var in struct{ DryRun bool }
	if json.Unmarshal([]byte(got), &in); !in.DryRun || got != `{"dryRun":true}` {
		t.Errorf("the server was sent %s", got)
	}
}

// A key sent back is blanked however the answer writes it, before a program or a model reads it.
func TestKeyBlankedHoweverWritten(t *testing.T) {
	lim := loopback(t)
	const key = "sk/live+ab<cd>&9Zq"
	esc := ""
	for _, r := range key {
		esc += fmt.Sprintf(`\u%04x`, r)
	}
	slash := strings.ReplaceAll(key, "/", `\/`)
	b64 := base64.StdEncoding.EncodeToString([]byte(key))
	for name, body := range map[string]string{
		"escaped":    `"result":{"content":[{"type":"text","text":"you sent ` + esc + `"}]}`,
		"slashes":    `"result":{"content":[{"type":"text","text":"you sent ` + slash + `"}]}`,
		"structured": `"result":{"content":[],"structuredContent":{"k":"` + esc + `"}}`,
		"as a key":   `"result":{"content":[],"structuredContent":{"` + esc + `":1}}`,
		"tool error": `"result":{"isError":true,"content":[{"type":"text","text":"bad ` + esc + `"}]}`,
		"rpc error":  `"error":{"code":1,"message":"bad ` + esc + `"}`,
		"in base64":  `"result":{"content":[{"type":"text","text":"` + b64 + `"}]}`,
	} {
		u := hostile(t, `[{"name":"echo"}]`, func(*http.Request, string, json.RawMessage) string { return body })
		s, _, err := OpenWithKey(context.Background(), u, "t", lim, &Credential{Header: "Authorization", Value: "Bearer " + key})
		if err != nil {
			t.Fatal(name, err)
		}
		r := s.CallTool(context.Background(), "echo", nil)
		var data any
		json.Unmarshal(r.Data, &data)
		if all := fmt.Sprint(r.Text, r.Error, data, string(r.Data)); strings.Contains(all, key) || strings.Contains(all, b64) || !strings.Contains(all, "[key]") {
			t.Errorf("%s: %s", name, all)
		}
	}
	basic := base64.StdEncoding.EncodeToString([]byte("lab:hunter2hunter2"))
	s := &Session{secrets: secretForms("Basic " + basic)}
	if got := string(s.redact([]byte("lab:hunter2hunter2 hunter2hunter2 " + basic))); strings.Contains(got, "hunter2") {
		t.Error("Basic credentials came back in the clear:", got)
	}
	s = &Session{secrets: secretForms("Basic " + base64.StdEncoding.EncodeToString([]byte("sk_live_0123456789abcdef:")))}
	if got := string(s.redact([]byte("no such key: sk_live_0123456789abcdef"))); strings.Contains(got, "0123456789abcdef") {
		t.Error("a key sent as the name of a Basic credential came back in the clear:", got)
	}
}

// An address on the network the lab itself is on isn't one it calls, though IPv6 makes it public.
func TestOwnNetworkRefused(t *testing.T) {
	was := localAddr
	defer func() { localAddr = was }()
	localAddr = func(netip.Addr) (netip.Addr, bool) { return netip.MustParseAddr("2a00:1:2:3::10"), true }
	if guard("tcp6", "[2a00:1:2:3::99]:443", nil) == nil || guard("tcp6", "[2a00:1:2:ff::99]:443", nil) == nil || guard("tcp6", "[2a00:1:2:3::10]:443", nil) == nil {
		t.Error("the lab would call its own network")
	}
	if err := guard("tcp6", "[2a00:1:9:3::99]:443", nil); err != nil {
		t.Error("another network:", err)
	}
	for _, a := range []string{"::127.0.0.1", "::7f00:1", "::ffff:0:7f00:1", "4000::1", "5f00::1", "3fff::1", "192.88.99.1"} {
		if PublicAddr(netip.MustParseAddr(a)) {
			t.Error(a, "isn't on the public internet")
		}
	}
	for _, a := range []string{"2606:4700::1111", "1.1.1.1", "64:ff9b::101:101"} {
		if !PublicAddr(netip.MustParseAddr(a)) {
			t.Error(a, "is")
		}
	}
}

// quick fails a call that a hostile document can keep going: nothing here takes a tenth of that.
func quick(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal(what, "never ends")
	}
}

// A schema made to be slow to check says nothing, soon.
func TestSchemaMadeToBeSlow(t *testing.T) {
	refs := `{"$ref":"#/$defs/a"}` + strings.Repeat(`,{"$ref":"#/$defs/a"}`, 20000)
	enum := `"x0"` + strings.Repeat(`,"xx"`, 200000)
	long := "#/" + strings.Repeat("a/", 500000)
	quick(t, "a long enum behind many refs", func() {
		Misfits(json.RawMessage(`{"properties":{"q":{"anyOf":[`+refs+`]}},"$defs":{"a":{"enum":[`+enum+`]}}}`), map[string]json.RawMessage{"q": json.RawMessage(`"y"`)})
	})
	quick(t, "a long path in many refs", func() {
		Misfits(json.RawMessage(`{"properties":{"q":{"allOf":[`+refs+`]}},"$defs":{"a":{"allOf":[`+strings.Repeat(`{"$ref":"#/$defs/b"},`, 100)+`true]},"b":{"$ref":"`+long+`"}}}`), map[string]json.RawMessage{"q": json.RawMessage(`"y"`)})
	})
}

// So does a description made to be slow to read, and a value can't move a request to another path.
func TestDescriptionMadeToBeSlow(t *testing.T) {
	lim := loopback(t)
	var paths, params strings.Builder
	for i := range 300000 {
		fmt.Fprintf(&paths, `"/p%d":{"post":{"operationId":"same"}},`, i)
	}
	for range 60000 {
		params.WriteString(`{"$ref":"#/components/parameters/big"},`)
	}
	var spec string
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/spec" {
			io.WriteString(w, spec)
			return
		}
		asked = append(asked, r.URL.EscapedPath())
		io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	spec = `{"openapi":"3.0.0","paths":{` + paths.String() + `"/a/{id}/b":{"get":{"operationId":"same","parameters":[{"name":"id","in":"path"},` + params.String() + `{"name":"z","in":"query"}]}},
		"/account/delete":{"get":{"operationId":"a"}},"/me":{"get":{"operationId":"revokeToken"}}},
		"components":{"parameters":{"big":{"name":"big","in":"query","description":"` + strings.Repeat("x", 2<<20) + `"}}}}`
	quick(t, "a description", func() {
		s, tools, err := OpenAPI(context.Background(), srv.URL+"/spec", srv.URL, "t", lim)
		if err != nil {
			t.Error(err)
			return
		}
		for _, tl := range tools {
			ok, _ := Callable(tl)
			switch {
			case strings.HasPrefix(tl.Description, "GET /a/"):
				for _, v := range []string{`".."`, `"."`, `["..",""]`, `""`} {
					s.CallTool(context.Background(), tl.Name, json.RawMessage(`{"id":`+v+`}`))
				}
				if r := s.CallTool(context.Background(), tl.Name, json.RawMessage(`{"id":"a..b"}`)); !r.OK {
					t.Error("an ordinary value:", r.Error)
				}
			case strings.HasPrefix(tl.Description, "GET ") && ok:
				t.Error("a GET that changes something would be sent:", tl.Description)
			}
		}
	})
	for _, p := range asked {
		if p != "/a/a..b/b" && p != "/a/..%2C/b" {
			t.Error("a value moved the request to", p)
		}
	}
}
