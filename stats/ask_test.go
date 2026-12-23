package stats

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/ask"
	"github.com/Anchor-Terminal/anchorlab/judge"
)

// The site asks about a text: only from its own address, signed with the secret for questions and
// no other, fresh and once. The answer is signed with the same, and neither it nor the log has
// the text in it.
func TestAskRoute(t *testing.T) {
	command := []byte(strings.Repeat("s", 64))
	secret := AskSecret(command)
	if len(secret) != 64 || bytes.Equal(secret, command) || string(secret) != string(AskSecret(command)) {
		t.Fatal("the secret for questions")
	}
	var down bool
	hold := make(chan struct{})
	close(hold)
	asker := func(ctx context.Context, _ string, _ json.RawMessage) (string, map[string]ask.Weights, error) {
		<-hold
		if down {
			return "", nil, &judge.Refused{HTTP: 500}
		}
		return "d3-flash", map[string]ask.Weights{"cost": {"yes": .9}}, nil
	}
	sv := &Server{Allow: []net.IP{net.ParseIP("192.168.1.100")}, Secret: command, Ask: &Asking{Ask: asker, State: func(context.Context) string { return "up" }}}
	site := "192.168.1.100:4000"
	var mu sync.Mutex
	n := 0
	send := func(text string, sign func(int64, []byte) string, at time.Time, remote string) *httptest.ResponseRecorder {
		mu.Lock()
		n++
		id := "q" + strconv.Itoa(n)
		mu.Unlock()
		b, _ := json.Marshal(ask.Request{V: ask.RequestVersion, ID: id, Text: text, Questions: json.RawMessage(`{"cost":{"type":"noul","instructions":"Does the price matter?"}}`)})
		r := httptest.NewRequest("POST", "/v1/ask", bytes.NewReader(b))
		r.RemoteAddr = remote
		r.Header.Set("X-Anchor-Lab-Time", strconv.FormatInt(at.Unix(), 10))
		r.Header.Set("X-Anchor-Lab-Signature", sign(at.Unix(), b))
		w := httptest.NewRecorder()
		sv.ServeHTTP(w, r)
		return w
	}
	good := func(u int64, b []byte) string { return SignAsk(secret, u, b) }
	now := time.Now()

	// what the service logs, while it answers and while it can't
	old, pr, pw := os.Stderr, (*os.File)(nil), (*os.File)(nil)
	pr, pw, _ = os.Pipe()
	os.Stderr = pw
	w := send("my platypus invoices", good, now, site)
	down = true
	bad := send("my platypus invoices", good, now, site)
	down = false
	os.Stderr = old
	pw.Close()
	log, _ := io.ReadAll(pr)

	var a ask.Answer
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &a) != nil || a.ID != "q1" || a.Model != "d3-flash" || a.Answers["cost"]["yes"] != .9 {
		t.Fatalf("a question: %d %s", w.Code, w.Body)
	}
	at, _ := strconv.ParseInt(w.Header().Get("X-Anchor-Lab-Time"), 10, 64)
	if w.Header().Get("X-Anchor-Lab-Signature") != SignAnswer(secret, at, "/v1/ask", w.Body.Bytes()) {
		t.Error("the answer isn't signed with the secret for questions")
	}
	if bad.Code != 503 || !strings.Contains(bad.Body.String(), `"why":"refused"`) {
		t.Errorf("a model that turns it down: %d %s", bad.Code, bad.Body)
	}
	if !strings.Contains(string(log), "answered q1") || !strings.Contains(string(log), "no answer to q2") || strings.Contains(string(log)+w.Body.String()+bad.Body.String(), "platypus") {
		t.Errorf("the log: %s", log)
	}

	for name, c := range map[string]struct {
		text   string
		sign   func(int64, []byte) string
		at     time.Time
		remote string
		code   int
	}{
		"another address":    {"a", good, now, "192.168.1.50:4000", 403},
		"not signed":         {"a", func(int64, []byte) string { return "" }, now, site, 401},
		"the command secret": {"a", func(u int64, b []byte) string { return SignAsk(command, u, b) }, now, site, 401},
		"as a picture":       {"a", func(u int64, b []byte) string { return SignJudge(secret, u, b) }, now, site, 401},
		"an old one":         {"a", good, now.Add(-5 * time.Minute), site, 401},
		"no text":            {"", good, now, site, 400},
	} {
		if w := send(c.text, c.sign, c.at, c.remote); w.Code != c.code {
			t.Errorf("%s: %d %s, want %d", name, w.Code, w.Body, c.code)
		}
	}
	// and the secret for questions signs no command
	b := []byte(`{"v":"anchor-lab-command/1","do":"resume"}`)
	r := httptest.NewRequest("POST", "/v1/command", bytes.NewReader(b))
	r.RemoteAddr = site
	r.Header.Set("X-Anchor-Lab-Time", strconv.FormatInt(now.Unix(), 10))
	r.Header.Set("X-Anchor-Lab-Signature", Sign(secret, now.Unix(), b))
	cw := httptest.NewRecorder()
	if sv.ServeHTTP(cw, r); cw.Code != 401 {
		t.Errorf("a command signed with the secret for questions: %d", cw.Code)
	}

	// a rush: as many as there are places are answered, one at a time, and the rest are told at once
	hold = make(chan struct{})
	codes := make(chan int, askQueue+3)
	for i := 0; i < askQueue+3; i++ {
		go func() { codes <- send("a", good, now, site).Code }()
	}
	for i := 0; i < 3; i++ {
		if c := <-codes; c != 503 {
			t.Errorf("one too many: %d", c)
		}
	}
	close(hold)
	for i := 0; i < askQueue; i++ {
		if c := <-codes; c != 200 {
			t.Errorf("one that waited: %d", c)
		}
	}

	r = httptest.NewRequest("GET", "/v1/ask", nil)
	r.RemoteAddr = site
	w = httptest.NewRecorder()
	sv.ServeHTTP(w, r)
	var st AskStatus
	if json.Unmarshal(w.Body.Bytes(), &st); w.Code != 200 || !st.Up || st.State != "up" || st.Model != "d3-flash" || st.Last == nil || st.Last.Why != judge.WhyBusy {
		t.Errorf("how it is: %d %s", w.Code, w.Body)
	}
	sv.Ask = nil
	w = httptest.NewRecorder()
	if sv.ServeHTTP(w, r); w.Code != 404 {
		t.Errorf("off: %d", w.Code)
	}
}
