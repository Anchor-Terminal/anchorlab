package stats

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/journal"
)

// An answer held for a line has it as soon as it's written, over a real server that ends its answers
// sooner than that; one with something to say already isn't held, and neither is a fifth.
func TestResultsWait(t *testing.T) {
	was := resultsLook
	resultsLook = 10 * time.Millisecond
	t.Cleanup(func() { resultsLook = was })
	state := t.TempDir()
	file := filepath.Join(state, "results.ndjson")
	add := func(line string) {
		f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(line)
		f.Close()
	}
	sv := &Server{Config: Config{State: state}, Allow: []net.IP{net.ParseIP("127.0.0.1")}}
	hs := httptest.NewUnstartedServer(sv)
	hs.Config.ReadTimeout, hs.Config.WriteTimeout = 200*time.Millisecond, 200*time.Millisecond
	hs.Start()
	t.Cleanup(hs.Close)
	get := func(q string) (int, string, time.Duration) {
		start := time.Now()
		resp, err := http.Get(hs.URL + "/v1/results" + q)
		if err != nil {
			t.Error(err)
			return 0, "", 0
		}
		defer resp.Body.Close()
		var b strings.Builder
		if _, err := io.Copy(&b, resp.Body); err != nil {
			t.Error(err)
		}
		return resp.StatusCode, b.String(), time.Since(start)
	}

	add("one\n")
	if _, body, took := get("?after=0&v=2&wait=30"); !strings.HasSuffix(body, "\none\n") || took > 5*time.Second {
		t.Errorf("a line was there already: %q in %s", body, took)
	}
	// a half-written line isn't one yet
	done := make(chan string)
	go func() {
		_, body, _ := get("?after=1&v=2&wait=30")
		done <- body
	}()
	time.Sleep(300 * time.Millisecond) // past the server's own limit
	add("tw")
	select {
	case body := <-done:
		t.Fatalf("answered with half a line: %q", body)
	case <-time.After(100 * time.Millisecond):
	}
	add("o\n")
	select {
	case body := <-done:
		if !strings.HasPrefix(body, journal.ExportNamedVersion+" 2 ") || !strings.HasSuffix(body, "\ntwo\n") {
			t.Errorf("held for it: %q", body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still held after the line came")
	}
	// a file with fewer lines than were read was started again: said at once
	if _, body, took := get("?after=9&wait=30"); body != journal.ExportVersion+" 2\n" || took > 5*time.Second {
		t.Errorf("a file started again: %q in %s", body, took)
	}
	// nothing comes: the first line alone, when the time's up
	if code, body, took := get("?after=2&wait=1"); code != 200 || body != journal.ExportVersion+" 2\n" || took < 900*time.Millisecond {
		t.Errorf("nothing came: %d %q in %s", code, body, took)
	}
	sv.held.Store(resultsHeld)
	if _, _, took := get("?after=2&wait=30"); took > 5*time.Second {
		t.Errorf("one more than are held waited %s", took)
	}
	if n := sv.held.Load(); n != resultsHeld {
		t.Errorf("%d held after, not %d", n, resultsHeld)
	}
	for _, q := range []string{"?after=0&wait=51", "?after=0&wait=-1", "?after=0&wait=x"} {
		if code, _, _ := get(q); code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, code)
		}
	}
}
