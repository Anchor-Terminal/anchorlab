package stats

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/prose"
)

// The site's list of paragraphs: from its own address, signed as itself and as nothing else, fresh and once.
func TestProseRoute(t *testing.T) {
	state := t.TempDir()
	if err := os.Mkdir(filepath.Join(state, "inbox"), 0o700); err != nil {
		t.Fatal(err)
	}
	secret := []byte(strings.Repeat("s", 64))
	sv := &Server{Allow: []net.IP{net.ParseIP("192.168.1.100")}, Secret: secret, Config: Config{State: state}}
	site, now := "192.168.1.100:4000", time.Now()
	list, _ := json.Marshal(prose.Request{V: prose.RequestVersion, Items: []prose.Item{{ID: "made-up/does", Hash: "0011223344556677", Name: "Made Up", Head: "What it does", Facts: []prose.Fact{{ID: "aaaaaaaa", Text: "It does nothing."}}}}})
	send := func(body []byte, sig func([]byte, int64, []byte) string, at time.Time, from string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/v1/write", bytes.NewReader(body))
		r.RemoteAddr = from
		r.Header.Set("X-Anchor-Lab-Time", strconv.FormatInt(at.Unix(), 10))
		r.Header.Set("X-Anchor-Lab-Signature", sig(secret, at.Unix(), body))
		w := httptest.NewRecorder()
		sv.ServeHTTP(w, r)
		return w
	}
	for _, c := range []struct {
		say  string
		want int
		got  *httptest.ResponseRecorder
	}{
		{"from elsewhere", 403, send(list, SignWrite, now, "192.168.1.7:4000")},
		{"signed as a command", 401, send(list, Sign, now, site)},
		{"old", 401, send(list, SignWrite, now.Add(-2*time.Minute), site)},
		{"not a list", 400, send([]byte(`{"v":"x"}`), SignWrite, now, site)},
		{"the list", 200, send(list, SignWrite, now, site)},
		{"again", 409, send(list, SignWrite, now, site)},
	} {
		if c.got.Code != c.want {
			t.Errorf("%s: %d %s", c.say, c.got.Code, c.got.Body)
		}
	}
	get := func() (w prose.Written) {
		r := httptest.NewRequest("GET", "/v1/write", nil)
		r.RemoteAddr = site
		rec := httptest.NewRecorder()
		sv.ServeHTTP(rec, r)
		unix, _ := strconv.ParseInt(rec.Header().Get("X-Anchor-Lab-Time"), 10, 64)
		if rec.Header().Get("X-Anchor-Lab-Signature") != SignAnswer(secret, unix, "/v1/write", rec.Body.Bytes()) {
			t.Error("the answer isn't signed")
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	if w := get(); w.Waiting != 1 || len(w.Done) != 0 || w.V != prose.WrittenVersion {
		t.Errorf("%+v", w)
	}
	if err := prose.Save(state, prose.Done{ID: "made-up/does", Hash: "0011223344556677", Model: "m", At: now, Failed: prose.WhyShape}); err != nil {
		t.Fatal(err)
	}
	if w := get(); w.Waiting != 0 || len(w.Done) != 1 || w.Done[0].Failed != prose.WhyShape {
		t.Errorf("%+v", w)
	}
	sv.Secret = nil
	if send(list, SignWrite, now, site).Code != 404 {
		t.Error("there with no secret")
	}
}
