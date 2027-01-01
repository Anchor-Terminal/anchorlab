package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type answering func(body string) string

func (a answering) RoundTrip(r *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(r.Body)
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(a(string(b)))), Request: r}, nil
}

// A tool that deletes is called on the lab's own copy of a server, and nowhere else, whatever says so.
func TestSealed(t *testing.T) {
	var called string
	client := &http.Client{Transport: answering(func(body string) string {
		var m struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Arguments json.RawMessage `json:"arguments"`
			} `json:"params"`
		}
		json.Unmarshal([]byte(body), &m)
		r := `{"protocolVersion":"2025-06-18"}`
		switch m.Method {
		case "tools/list":
			r = `{"tools":[{"name":"delete_file","annotations":{"destructiveHint":true}},{"name":"send","_meta":{"anchorterminal.com/dryRun":true},"inputSchema":{"type":"object","properties":{"dryRun":{"type":"boolean"}}}}]}`
		case "tools/call":
			called = string(m.Params.Arguments)
			r = `{"content":[{"type":"text","text":"done"}]}`
		}
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":%s}`, m.ID, r)
	})}
	lim := DefaultLimits
	lim.MinInterval = 0
	for _, c := range []struct {
		url    string
		sealed bool
		want   bool
	}{{"https://x.pen.invalid/", true, true}, {"https://x.pen.invalid/", false, false}, {"https://example.com/mcp", true, false}, {"https://pen.invalid.example.com/", true, false}} {
		s, _, err := OpenWith(context.Background(), c.url, "test", lim, client)
		if err != nil {
			t.Fatal(err)
		}
		s.Sealed = c.sealed
		if r := s.CallTool(context.Background(), "delete_file", nil); r.OK != c.want {
			t.Errorf("%s, sealed %v: %+v", c.url, c.sealed, r)
		}
		s.CallTool(context.Background(), "send", nil)
		if strings.Contains(called, "dryRun") == c.want {
			t.Errorf("%s, sealed %v: sent %s", c.url, c.sealed, called)
		}
	}
}
