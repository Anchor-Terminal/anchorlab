package letme

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// stub answers as letme.dev does, busy for the first request to /, and keeps what it was sent.
func stub(t *testing.T) (*httptest.Server, *[]map[string]any) {
	t.Helper()
	busy, sent := true, &[]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		json.Unmarshal(b, &body)
		say := func(code int, s string) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Signature", "letme=:c2ln:")
			w.WriteHeader(code)
			io.WriteString(w, s)
		}
		if r.URL.Path == "/" && busy {
			busy = false
			w.Header().Set("Retry-After", "0")
			say(429, `{"error":"rate_limited","detail":"slow down"}`)
			return
		}
		*sent = append(*sent, body)
		switch {
		case r.URL.Path == "/report":
			say(202, `{"ok":true,"counted":true,"confirmed":true}`)
		case r.URL.Path == "/exa-mcp":
			say(200, `{"tool":{"slug":"exa-mcp","endpoint":"https://mcp.exa.ai/mcp"}}`)
		case r.URL.Path == "/down":
			w.Header().Set("Retry-After", "3600")
			say(503, `{"error":"starting","detail":"an hour"}`)
		case r.URL.Path == "/html":
			w.WriteHeader(502)
			io.WriteString(w, "<h1>Bad gateway</h1>")
		case body["job"] == "nothing":
			say(200, `{"pick":null,"why":"none fits"}`)
		case body["job"] == "zzzz":
			say(404, `{"error":"not_found","detail":"no such job"}`)
		default:
			say(200, `{"capability":"messaging.sms","pick":{"slug":"twilio","grade":"AA","endpoint":"https://api.twilio.com","connect":{"http":"curl"}},"why":"because","alternatives":[{"slug":"bird"}],"reportToken":"tok"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, sent
}

func TestClient(t *testing.T) {
	srv, sent := stub(t)
	var log bytes.Buffer
	c := &Client{Base: srv.URL + "/", Log: &log}
	ctx := context.Background()
	zero := 0
	a, err := c.Pick(ctx, "send an sms", Filters{Keyless: true, MinGrade: "BB", N: &zero})
	if err != nil || a.Pick == nil || a.Pick.Slug != "twilio" || a.Capability != "messaging.sms" || len(a.Alternatives) != 1 || !strings.Contains(string(a.Pick.Raw), "connect") {
		t.Fatalf("pick, after a busy answer: %+v %v", a, err)
	}
	if b := (*sent)[0]; b["job"] != "send an sms" || b["keyless"] != true || b["minGrade"] != "BB" || b["n"] != 0.0 || b["max"] != nil || b["not"] != nil {
		t.Errorf("sent %v", b)
	}
	counted, err := c.Report(ctx, a, Outcome{OK: true, Status: 200, Took: 1500 * time.Millisecond})
	if b := (*sent)[1]; err != nil || !counted || b["tool"] != "twilio" || b["token"] != "tok" || b["ok"] != true || b["ms"] != 1500.0 {
		t.Errorf("report: %v %v %v", counted, err, b)
	}
	if a, err := c.About(ctx, "exa-mcp"); err != nil || a.Tool == nil || a.Tool.Endpoint == "" {
		t.Errorf("about: %+v %v", a, err)
	}
	var e *Error
	if _, err := c.Pick(ctx, "zzzz", Filters{}); !errors.As(err, &e) || e.Code != "not_found" || e.Status != 404 {
		t.Errorf("an unknown job: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	var l map[string]any
	if len(lines) != 3 || json.Unmarshal([]byte(lines[0]), &l) != nil || l["slug"] != "twilio" || l["asked"] != "send an sms" || l["signature"] == nil || l["status"] != 200.0 {
		t.Errorf("the log:\n%s", log.String())
	}
}

func TestWhatGoesWrong(t *testing.T) {
	srv, _ := stub(t)
	c := &Client{Base: srv.URL}
	ctx := context.Background()
	c.Pick(ctx, "", Filters{}) // the busy one
	a, err := c.Pick(ctx, "nothing", Filters{})
	if err != nil || a.Pick != nil {
		t.Fatalf("no pick: %+v %v", a, err)
	}
	if _, err := c.Report(ctx, a, Outcome{}); err == nil {
		t.Error("a report on no pick was sent")
	}
	var e *Error
	began := time.Now()
	if _, err := c.About(ctx, "down"); !errors.As(err, &e) || e.Code != "starting" || time.Since(began) > 5*time.Second {
		t.Errorf("an hour's Retry-After: %v after %v", err, time.Since(began))
	}
	if _, err := c.About(ctx, "html"); !errors.As(err, &e) || e.Code != "http_502" {
		t.Errorf("an answer that isn't letme's: %v", err)
	}
}
