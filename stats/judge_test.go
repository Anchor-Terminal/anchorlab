package stats

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/judge"
)

// The site asks about a picture: only from its own address, signed, fresh and once. The answer is
// signed, carries the site's own name for the picture, and says no by fixed words. A model that
// isn't answering is a 503, so the site keeps the picture waiting and asks again.
func TestJudgeRoute(t *testing.T) {
	secret := []byte(strings.Repeat("s", 64))
	yes := map[string]float64{}
	var down bool
	ask := func(_ context.Context, _, query, _ string, _ []byte) (float64, error) {
		if down {
			return 0, judge.ErrModel
		}
		for k, v := range yes {
			if strings.Contains(query, k) {
				return v, nil
			}
		}
		return .02, nil
	}
	sv := &Server{Allow: []net.IP{net.ParseIP("192.168.1.100")}, Secret: secret, Judge: &Judging{Ask: ask, Up: func(context.Context) bool { return !down }}}
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8)))
	pic := base64.StdEncoding.EncodeToString(buf.Bytes())
	site := "192.168.1.100:4000"
	n := 0
	send := func(req judge.Request, sign func(int64, []byte) string, at time.Time, remote string) *httptest.ResponseRecorder {
		n++
		if req.ID == "" {
			req.ID = "u" + strconv.Itoa(n) // each its own, so no two bodies are the same
		}
		b, _ := json.Marshal(req)
		r := httptest.NewRequest("POST", "/v1/judge", bytes.NewReader(b))
		r.RemoteAddr = remote
		r.Header.Set("X-Anchor-Lab-Time", strconv.FormatInt(at.Unix(), 10))
		r.Header.Set("X-Anchor-Lab-Signature", sign(at.Unix(), b))
		w := httptest.NewRecorder()
		sv.ServeHTTP(w, r)
		return w
	}
	good := func(u int64, b []byte) string { return SignJudge(secret, u, b) }
	now := time.Now()
	req := judge.Request{V: judge.RequestVersion, Policy: "logo", Image: pic}

	w := send(req, good, now, site)
	var v judge.Verdict
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || !v.OK || v.ID != "u1" || v.Policy != "logo/1" || len(v.Scores) != len(judge.Policies["logo"].Rules) {
		t.Fatalf("a clean picture: %d %s", w.Code, w.Body)
	}
	at, _ := strconv.ParseInt(w.Header().Get("X-Anchor-Lab-Time"), 10, 64)
	if got := w.Header().Get("X-Anchor-Lab-Signature"); got == "" || got != SignAnswer(secret, at, "/v1/judge", w.Body.Bytes()) {
		t.Error("the verdict isn't signed as the box's answers are")
	}

	yes["nudity"] = .97
	w = send(req, good, now, site)
	if json.Unmarshal(w.Body.Bytes(), &v); w.Code != 200 || v.OK || len(v.Flags) != 1 || v.Flags[0] != "sexual" {
		t.Errorf("a picture the model says yes to: %d %s", w.Code, w.Body)
	}

	for name, c := range map[string]struct {
		req    judge.Request
		sign   func(int64, []byte) string
		at     time.Time
		remote string
		code   int
	}{
		"another address":       {req, good, now, "192.168.1.50:4000", 403},
		"not signed":            {req, func(int64, []byte) string { return strings.Repeat("0", 64) }, now, site, 401},
		"a command's signature": {req, func(u int64, b []byte) string { return Sign(secret, u, b) }, now, site, 401},
		"an old one":            {req, good, now.Add(-5 * time.Minute), site, 401},
		"an unknown policy":     {judge.Request{V: judge.RequestVersion, Policy: "anything", Image: pic}, good, now, site, 400},
		"not a picture":         {judge.Request{V: judge.RequestVersion, Policy: "logo", Image: "AAAA"}, good, now, site, 400},
	} {
		if w := send(c.req, c.sign, c.at, c.remote); w.Code != c.code {
			t.Errorf("%s: %d %s, want %d", name, w.Code, w.Body, c.code)
		}
	}

	// the same request again is refused: a picture is judged once for each time the site asks
	same := judge.Request{V: judge.RequestVersion, ID: "again", Policy: "logo", Image: pic}
	if w := send(same, good, now, site); w.Code != 200 {
		t.Fatalf("first: %d %s", w.Code, w.Body)
	}
	if w := send(same, good, now, site); w.Code != 409 {
		t.Errorf("sent again: %d %s", w.Code, w.Body)
	}

	down = true
	if w := send(req, good, now, site); w.Code != 503 || !strings.Contains(w.Body.String(), "isn't answering") {
		t.Errorf("the model down: %d %s", w.Code, w.Body)
	}

	// GET says whether the box can judge now, and by which policies
	r := httptest.NewRequest("GET", "/v1/judge", nil)
	r.RemoteAddr = site
	rec := httptest.NewRecorder()
	sv.ServeHTTP(rec, r)
	var st JudgeStatus
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &st) != nil || st.V != JudgeStatusVersion || st.Up || st.Model != judge.Model || len(st.Policies) != 1 || st.Policies[0] != "logo/1" {
		t.Errorf("status: %d %s", rec.Code, rec.Body)
	}

	// with no judge set up, or no secret, the route isn't there
	for name, s := range map[string]*Server{"no judge": {Allow: sv.Allow, Secret: secret}, "no secret": {Allow: sv.Allow, Judge: sv.Judge}} {
		r := httptest.NewRequest("GET", "/v1/judge", nil)
		r.RemoteAddr = site
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, r)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
}
