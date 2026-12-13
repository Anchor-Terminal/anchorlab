package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func misfits(t *testing.T, schema, args string) string {
	t.Helper()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &obj); err != nil {
		t.Fatalf("%s: %v", args, err)
	}
	return strings.Join(Misfits(json.RawMessage(schema), obj), ". ")
}

// What the lab reads of a schema, and what it says of arguments that don't fit it.
func TestMisfits(t *testing.T) {
	search := `{"type":"object","properties":{
		"query":{"type":"string","minLength":3},
		"limit":{"type":"integer","minimum":1,"maximum":20},
		"unit":{"type":"string","enum":["m","km"]},
		"tags":{"type":"array","items":{"type":"string"},"minItems":1},
		"filter":{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}},
		"required":["query"],"additionalProperties":false}`
	counts := `{"type":"object","properties":{"by":{"type":"object","additionalProperties":{"type":"integer"}}}}`
	for _, c := range []struct{ what, schema, args, want string }{
		{"arguments that fit", search, `{"query":"notes","limit":5,"unit":"km","tags":["a"],"filter":{"status":"open"}}`, ""},
		{"a whole number written with a point", search, `{"query":"notes","limit":5.0}`, ""},
		{"a required argument missing", search, `{}`, `"query" is required, and it's missing`},
		{"a number as a string", search, `{"query":"notes","limit":"5"}`, `"limit" has to be an integer, and it's "5"`},
		{"a number that isn't whole", search, `{"query":"notes","limit":2.5}`, `"limit" has to be an integer, and it's 2.5`},
		{"under the least", search, `{"query":"notes","limit":0}`, `"limit" has to be 1 or more, and it's 0`},
		{"over the most", search, `{"query":"notes","limit":50}`, `"limit" has to be 20 or less, and it's 50`},
		{"too short", search, `{"query":"no"}`, `"query" has to be at least 3 characters long, and it's 2`},
		{"not one of the values", search, `{"query":"notes","unit":"miles"}`, `"unit" has to be one of "m", "km", and it's "miles"`},
		{"an object used as a map", counts, `{"by":{"a":1,"b":"two"}}`, `"by.b" has to be an integer, and it's "two"`},
		{"a list's item", search, `{"query":"notes","tags":["a",7]}`, `"tags[1]" has to be a string, and it's 7`},
		{"an empty list", search, `{"query":"notes","tags":[]}`, `"tags" has to have at least 1 items, and it has 0`},
		{"an object as a string", search, `{"query":"notes","filter":"{\"status\":\"open\"}"}`, `"filter" has to be an object, and it's "{\"status\":\"open\"}"`},
		{"inside an object", search, `{"query":"notes","filter":{}}`, `"filter.status" is required, and it's missing`},
		{"null where a string goes", search, `{"query":null}`, `"query" has to be a string, and it's null`},
		{"every argument that's wrong, at once", search, `{"limit":"5","unit":"miles"}`,
			`"query" is required, and it's missing. "limit" has to be an integer, and it's "5". "unit" has to be one of "m", "km", and it's "miles"`},

		// an optional argument the way Pydantic writes one, and a model it points at
		{"either form fits", `{"type":"object","properties":{"n":{"anyOf":[{"type":"integer"},{"type":"null"}]}}}`, `{"n":null}`, ""},
		{"neither form fits", `{"type":"object","properties":{"n":{"anyOf":[{"type":"integer"},{"type":"null"}]}}}`, `{"n":"3"}`,
			`"n" fits none of the 2 forms its schema allows (for the first: "n" has to be an integer, and it's "3")`},
		{"a schema pointed at", `{"type":"object","properties":{"p":{"$ref":"#/$defs/Page"}},"$defs":{"Page":{"type":"object","properties":{"size":{"type":"integer"}}}}}`,
			`{"p":{"size":"big"}}`, `"p.size" has to be an integer, and it's "big"`},
		{"OpenAPI's nullable", `{"type":"object","properties":{"n":{"type":"integer","nullable":true}}}`, `{"n":null}`, ""},
		{"more than a bound that isn't part of the range", `{"type":"object","properties":{"n":{"type":"number","exclusiveMinimum":0}}}`, `{"n":0}`, `"n" has to be more than 0, and it's 0`},
		{"the older way to write that", `{"type":"object","properties":{"n":{"type":"number","minimum":0,"exclusiveMinimum":true}}}`, `{"n":0}`, `"n" has to be more than 0, and it's 0`},

		// what the lab leaves to the server
		{"a pattern", `{"type":"object","properties":{"d":{"type":"string","pattern":"^\\d{4}$","format":"date"}}}`, `{"d":"today"}`, ""},
		{"a type JSON Schema doesn't have", `{"type":"object","properties":{"d":{"type":"datetime"}}}`, `{"d":5}`, ""},
		{"a schema that isn't one", `[1,2]`, `{"d":5}`, ""},
		{"a schema that says the arguments are a list", `{"type":"array"}`, `{"d":5}`, ""},
		{"an argument the schema doesn't name, and says it won't take", search, `{"query":"notes","format":"markdown"}`, ""},
		{"a schema pointed at that isn't there", `{"type":"object","properties":{"p":{"$ref":"#/$defs/Gone"}}}`, `{"p":5}`, ""},
		{"a schema that points at itself", `{"type":"object","properties":{"p":{"$ref":"#/properties/p"}}}`, `{"p":5}`, ""},
	} {
		if got := misfits(t, c.schema, c.args); got != c.want {
			t.Errorf("%s:\n  got  %s\n  want %s", c.what, got, c.want)
		}
	}
	// no more than five arguments are named
	many := `{"type":"object","required":["a","b","c","d","e","f","g"]}`
	if got := Misfits(json.RawMessage(many), nil); len(got) != 6 || got[5] != "and more" {
		t.Errorf("seven missing arguments: %q", got)
	}
}

// schemaServer is an MCP server that says what it was sent: sum, which fits its schema; knot,
// whose schema no arguments can fit; and form, which wants an argument its schema doesn't have, of
// a kind its schema rules out, and says so.
func schemaServer(t *testing.T, sent *[]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		switch req.Method {
		case "initialize":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-06-18","serverInfo":{"name":"fake"}}}`, req.ID)
		case "tools/list":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":[
				{"name":"sum","inputSchema":{"type":"object","properties":{"a":{"type":"integer"},"b":{"type":"integer"}},"required":["a","b"]}},
				{"name":"knot","inputSchema":{"type":"object","properties":{"a":{"type":"string","enum":[1,2]}},"required":["a"]}},
				{"name":"form","inputSchema":{"type":"object","properties":{"size":{"type":"integer"}}}},
				{"name":"long"},{"name":"wide"},{"name":"bulk"}]}}`, req.ID)
		case "tools/call":
			*sent = append(*sent, req.Params.Name+" "+string(req.Params.Arguments))
			switch req.Params.Name {
			case "form":
				if !strings.Contains(string(req.Params.Arguments), `"size":"A4"`) {
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"content":[{"type":"text","text":"size must be a paper size, such as A4"}],"isError":true}}`, req.ID)
					return
				}
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"content":[{"type":"text","text":"ok"}]}}`, req.ID)
			case "long":
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"content":[{"type":"text","text":%q}]}}`, req.ID, strings.Repeat("é", 50))
			case "bulk":
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"content":[],"structuredContent":{"rows":%q}}}`, req.ID, strings.Repeat("r", 100))
			case "wide":
				w.Header().Set("Content-Length", "5000")
				w.Write([]byte(strings.Repeat(" ", 5000)))
			default:
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"content":[{"type":"text","text":"ok"}]}}`, req.ID)
			}
		}
	}))
}

// A call whose arguments don't fit the tool's schema is held back and told why, twice a tool; the
// third goes to the server as it is. A held-back call isn't one the server was sent. And once the
// server has turned a call to a tool down in its own words, the lab's reading of the schema is
// out of it.
func TestCallsHeldBack(t *testing.T) {
	allowLoopback = true
	defer func() { allowLoopback = false }()
	var sent []string
	srv := schemaServer(t, &sent)
	defer srv.Close()
	lim := DefaultLimits
	lim.MinInterval = 0
	s, _, err := Open(context.Background(), srv.URL, "anchor-lab/test", lim)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r := s.CallTool(ctx, "sum", json.RawMessage(`{"a":"1"}`))
	if r.OK || !strings.HasPrefix(r.Error, "not sent: ") || !strings.Contains(r.Error, `"b" is required, and it's missing`) || !strings.Contains(r.Error, `"a" has to be an integer, and it's "1"`) {
		t.Errorf("arguments that don't fit: %+v", r)
	}
	if r := s.CallTool(ctx, "sum", json.RawMessage(`{"a":1,"b":2}`)); !r.OK || len(sent) != 1 {
		t.Errorf("arguments that fit: %+v, sent %q", r, sent)
	}
	// a schema nothing fits: held back twice, then the server is asked and answers
	for i := 1; i <= 3; i++ {
		r := s.CallTool(ctx, "knot", json.RawMessage(`{"a":"x"}`))
		if i == 1 && !strings.Contains(r.Error, `"a" has to be one of 1, 2, and it's "x"`) {
			t.Errorf("why the first was held back: %s", r.Error)
		}
		if held := strings.HasPrefix(r.Error, "not sent: "); held != (i <= HeldBack) || r.OK != (i > HeldBack) {
			t.Errorf("try %d at a tool whose schema nothing fits: %+v", i, r)
		}
	}
	if len(sent) != 2 || sent[1] != `knot {"a":"x"}` {
		t.Errorf("what the server was sent: %q", sent)
	}
	var statuses []string
	n := 0
	for _, c := range s.Calls() {
		statuses = append(statuses, c.Status)
		if Sent(c.Status) {
			n++
		}
	}
	if got := strings.Join(statuses, " "); got != "unfit ok unfit unfit ok" || n != 2 {
		t.Errorf("the record of the calls: %s, %d of them sent", got, n)
	}
	// the server says what it wants, which isn't what its schema says: the call that follows its
	// words goes to it, though it doesn't fit the schema
	if r := s.CallTool(ctx, "form", json.RawMessage(`{"size":3}`)); r.OK || !strings.Contains(r.Error, "size must be a paper size") {
		t.Errorf("a call that fits the schema and not the server: %+v", r)
	}
	if r := s.CallTool(ctx, "form", json.RawMessage(`{"size":"A4"}`)); !r.OK {
		t.Errorf("the call the server asked for: %+v", r)
	}
}

// What's cut or turned away for its size says how big it was and what the most is.
func TestSizesAreSaid(t *testing.T) {
	allowLoopback = true
	defer func() { allowLoopback = false }()
	var sent []string
	srv := schemaServer(t, &sent)
	defer srv.Close()
	lim := DefaultLimits
	lim.MinInterval, lim.MaxArgs, lim.MaxText, lim.MaxBody = 0, 20, 10, 1000
	s, _, err := Open(context.Background(), srv.URL, "anchor-lab/test", lim)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if r := s.CallTool(ctx, "long", json.RawMessage(`{"padding":"0123456789"}`)); r.Error != "the arguments are 24 bytes, and a call takes 20 at most" {
		t.Errorf("arguments too big: %+v", r)
	}
	// 50 characters of two bytes each: the first 10 are handed over, and 40 are said to be missing
	r := s.CallTool(ctx, "long", nil)
	if !r.OK || r.Text != strings.Repeat("é", 10) || r.Cut != 40 {
		t.Errorf("an answer longer than a program is handed: %+v", r)
	}
	calls := s.Calls()
	if c := calls[len(calls)-1]; !c.Cut || c.Left != 40 {
		t.Errorf("the call's record: %+v", c)
	}
	if note := CutNote(calls, lim.MaxText); !strings.Contains(note, "first 10 characters") || !strings.Contains(note, "long (40 more characters)") {
		t.Errorf("what the model is told: %q", note)
	}
	if CutNote(calls[:1], lim.MaxText) != "" {
		t.Error("a note with nothing cut")
	}
	// structured content too long to hand over, and no text beside it: its first part is the text
	if r := s.CallTool(ctx, "bulk", nil); !r.OK || r.Text != `{"rows":"r` || r.Cut != 101 || len(r.Data) != 0 {
		t.Errorf("an answer that's only structured content, and long: %+v", r)
	}
	if r := s.CallTool(ctx, "wide", nil); r.OK || r.Error != "too_big: the answer is 5000 bytes by the server's own count, and the lab reads 1000 at most: ask for less" {
		t.Errorf("an answer over the most the lab reads: %+v", r)
	}
	if got := Short(strings.Repeat("é", 12), 10); got != strings.Repeat("é", 10)+" [cut here: 2 more characters]" {
		t.Errorf("Short: %q", got)
	}
	if got := Short("short", 10); got != "short" {
		t.Errorf("Short of something short: %q", got)
	}
}
