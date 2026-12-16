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
	"os"
	"path/filepath"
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
	asked := 0
	ask := func(_ context.Context, _, query, _ string, _ []byte) (float64, error) {
		asked++
		if down {
			return 0, &judge.Refused{HTTP: 500, Kind: "server_error"}
		}
		for k, v := range yes {
			if strings.Contains(query, k) {
				return v, nil
			}
		}
		return .02, nil
	}
	setup := filepath.Join(t.TempDir(), "judge.json")
	os.WriteFile(setup, []byte(`{"v":"anchor-lab-judge-setup/1","at":"2026-12-14T21:25:55Z","model":true,"llama":7421,"commit":"0a1b2c3","unit":"activating","sub":"auto-restart","result":"exit-code","status":1,"restarts":3,"health":"down"}`), 0o600)
	state := func(context.Context) string {
		if down {
			return "loading"
		}
		return "up"
	}
	sv := &Server{Allow: []net.IP{net.ParseIP("192.168.1.100")}, Secret: secret, Counts: OpenJudged("", time.Now()), Judge: &Judging{Ask: ask, State: state, Setup: setup}}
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
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || !v.OK || v.ID != "u1" || v.Policy != "logo/2" || len(v.Scores) != len(judge.Policies["logo"].Rules) {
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

	// a picture sent to try the judge is judged the same way and counted nowhere
	before := sv.Counts.View()
	try := req
	try.Test = true
	if w := send(try, good, now, site); w.Code != 200 {
		t.Errorf("a test picture: %d %s", w.Code, w.Body)
	}
	if after := sv.Counts.View(); after.OK != before.OK || after.No != before.No || after.Failed != before.Failed {
		t.Errorf("a test picture was counted: %+v, then %+v", before, after)
	}

	// streamed: each rule asked as the model answers it, then the verdict, then the signature over
	// all of it (StreamVersion); counted as one picture
	delete(yes, "nudity")
	yes["AI system"] = .9
	before = sv.Counts.View()
	streamed := req
	streamed.Stream, streamed.Rules = true, []string{"sexual", "contact", "instructions"}
	w = send(streamed, good, now, site)
	lines := strings.Split(strings.TrimSuffix(w.Body.String(), "\n"), "\n")
	if w.Code != 200 || w.Header().Get("X-Anchor-Lab-Stream") != StreamVersion || len(lines) != 5 {
		t.Fatalf("a streamed picture: %d %q", w.Code, w.Body)
	}
	var a judge.Answer
	if json.Unmarshal([]byte(lines[0]), &a); a.Rule != "sexual" || a.Yes {
		t.Errorf("first line: %s", lines[0])
	}
	if json.Unmarshal([]byte(lines[2]), &a); a.Rule != "instructions" || !a.Yes {
		t.Errorf("third line: %s", lines[2])
	}
	var end struct{ End judge.Verdict }
	if json.Unmarshal([]byte(lines[3]), &end); end.End.OK || strings.Join(end.End.Flags, ",") != "instructions" || strings.Join(end.End.Asked, ",") != "sexual,contact,instructions" {
		t.Errorf("the end: %s", lines[3])
	}
	var sig struct {
		Sig  string
		Time int64
	}
	signed := strings.Join(lines[:4], "\n") + "\n"
	if json.Unmarshal([]byte(lines[4]), &sig); sig.Sig != SignAnswer(secret, sig.Time, "/v1/judge", []byte(signed)) {
		t.Errorf("the stream isn't signed over what came before: %s", lines[4])
	}
	if after := sv.Counts.View(); after.No != before.No+1 {
		t.Errorf("a streamed picture counted %+v, then %+v", before, after)
	}
	delete(yes, "AI system")

	// the model not answering: a 503 with the sentence, the fixed word for which way, and the
	// model server's own status, signed like any answer
	down = true
	w = send(req, good, now, site)
	var said struct {
		Error, Why string
		HTTP       int
	}
	if json.Unmarshal(w.Body.Bytes(), &said); w.Code != 503 || said.Why != judge.WhyRefused || said.HTTP != 500 || said.Error != "the judge's model isn't answering: its server turned the question down (HTTP 500, server_error)" {
		t.Errorf("the model down: %d %s", w.Code, w.Body)
	}
	at, _ = strconv.ParseInt(w.Header().Get("X-Anchor-Lab-Time"), 10, 64)
	if got := w.Header().Get("X-Anchor-Lab-Signature"); got == "" || got != SignAnswer(secret, at, "/v1/judge", w.Body.Bytes()) {
		t.Error("the reason isn't signed as the box's answers are")
	}
	if got := sv.Counts.View(); got.Failed != before.Failed+1 {
		t.Errorf("a picture with no verdict wasn't counted: %+v", got)
	}
	if w := send(try, good, now, site); w.Code != 503 || sv.Counts.View().Failed != before.Failed+1 {
		t.Errorf("a test picture with no verdict: %d, counted %d", w.Code, sv.Counts.View().Failed)
	}

	// GET says whether the box can judge now and by which policies, and when it can't, what there
	// is to go on: how the model server is, why the last picture got no verdict, and what the
	// installer wrote down
	r := httptest.NewRequest("GET", "/v1/judge", nil)
	r.RemoteAddr = site
	rec := httptest.NewRecorder()
	sv.ServeHTTP(rec, r)
	var st JudgeStatus
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &st) != nil || st.V != JudgeStatusVersion || st.Up || st.State != "loading" || st.Model != judge.Model || len(st.Policies) != 1 || st.Policies[0] != "logo/2" {
		t.Errorf("status: %d %s", rec.Code, rec.Body)
	}
	if st.Last == nil || st.Last.Why != judge.WhyRefused || st.Last.HTTP != 500 || time.Since(st.Last.At) > time.Minute {
		t.Errorf("the last picture with no verdict: %+v", st.Last)
	}
	if s := st.Setup; s == nil || !s.Model || s.Llama != 7421 || s.Commit != "0a1b2c3" || s.Unit != "activating" || s.Sub != "auto-restart" || s.Result != "exit-code" || s.Status != 1 || s.Restarts != 3 || s.Health != "down" {
		t.Errorf("what the installer wrote down: %+v", st.Setup)
	}
	// the installer's file is read field by field: what isn't a number or one of systemd's words
	// is left out, and a file that isn't the installer's is no setup
	os.WriteFile(setup, []byte(`{"v":"anchor-lab-judge-setup/1","at":"2026-12-14T21:25:55Z","model":true,"llama":-4,"commit":"not hex","unit":"Active; rm -rf","sub":"running","result":"<b>","status":9000,"health":"fine"}`), 0o600)
	if s := ReadJudgeSetup(setup); s == nil || s.Llama != 0 || s.Commit != "" || s.Unit != "" || s.Sub != "running" || s.Result != "" || s.Status != 0 || s.Health != "" {
		t.Errorf("a file with fields that aren't right: %+v", s)
	}
	os.WriteFile(setup, []byte(`{"v":"something-else/1","at":"2026-12-14T21:25:55Z"}`), 0o600)
	if ReadJudgeSetup(setup) != nil || ReadJudgeSetup(filepath.Join(t.TempDir(), "none")) != nil || ReadJudgeSetup("") != nil {
		t.Error("a file that isn't the installer's, or isn't there, read as a setup")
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
