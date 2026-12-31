package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A refusal marked as an ordinary answer is counted as a refusal in a test of a listed server, and left
// to the model in the evaluation. Payment is asked for in four ways: an HTTP 402, JSON-RPC's error 402,
// an error result, and a plain result.
func TestRefusalsMarkedAsAnswers(t *testing.T) {
	defer AllowLoopbackForTests()()
	bodies := map[string]string{
		"real":      `"result":{"content":[{"type":"text","text":"{\"price\":3}"}]}`,
		"costs":     `"result":{"content":[{"type":"text","text":"{\"status\":402,\"payment_required\":true}"}]}`,
		"costs_err": `"result":{"isError":true,"content":[{"type":"text","text":"Payment required"}],"structuredContent":{"x402Version":2,"error":"Payment required","accepts":[{"payTo":"0x1"}]}}`,
		"costs_rpc": `"error":{"code":402,"message":"Payment required"}`,
		"key":       `"result":{"content":[{"type":"text","text":"{\"error\":\"API key is required for this tool.\"}"}]}`,
		"argument":  `"result":{"content":[{"type":"text","text":"{\"ok\":false,\"error\":\"city is required\"}"}]}`,
	}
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
		body := `"result":{}`
		switch q.Method {
		case "initialize":
			body = `"result":{"protocolVersion":"2025-06-18"}`
		case "tools/list":
			body = `"result":{"tools":[{"name":"real"},{"name":"costs"},{"name":"costs_err"},{"name":"costs_rpc"},{"name":"costs_http"},{"name":"key"},{"name":"argument"}]}`
		case "tools/call":
			if q.Params.Name == "costs_http" {
				w.WriteHeader(http.StatusPaymentRequired)
				return
			}
			body = bodies[q.Params.Name]
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,%s}`, q.ID, body)
	}))
	defer srv.Close()
	lim := DefaultLimits
	lim.MinInterval = 0
	for _, c := range []struct {
		tool, reading, not string // the call's status with answers read, and without
	}{
		{"real", "ok", "ok"},
		{"costs", "pay", "ok"},
		{"costs_err", "pay", "tool_error"},
		{"costs_rpc", "pay", "pay"},
		{"costs_http", "pay", "pay"},
		{"key", "auth", "ok"},
		{"argument", "tool_error", "ok"},
	} {
		for _, read := range []bool{true, false} {
			s, _, err := Open(context.Background(), srv.URL, "test", lim)
			if err != nil {
				t.Fatal(err)
			}
			s.ReadAnswers = read
			r := s.CallTool(context.Background(), c.tool, nil)
			got, want := s.Calls()[0].Status, c.not
			if read {
				want = c.reading
			}
			if got != want || r.OK != (want == "ok") || (r.Error == "") != r.OK {
				t.Errorf("%s with answers read %v: status %s, ok %v, error %q; want %s", c.tool, read, got, r.OK, r.Error, want)
			}
			s.Close()
		}
	}

	// two demands for payment and nothing that worked is a server with nothing for us, as two for a key are
	s, _, err := Open(context.Background(), srv.URL, "test", lim)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.ReadAnswers = true
	s.CallTool(context.Background(), "costs", nil)
	s.CallTool(context.Background(), "costs_http", nil)
	if r := s.CallTool(context.Background(), "real", nil); r.OK || s.Calls()[2].Status != "keyed" {
		t.Errorf("after two demands for payment the next call went out: %+v", s.Calls()[2])
	}
}
