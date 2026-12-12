package stats

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/judge"
)

// The count: passed, refused by rule, and asked about with no verdict, by day and in all. It
// comes back from its file, and a file that isn't the count is started again.
func TestJudgedLedger(t *testing.T) {
	dir := t.TempDir()
	day1 := time.Date(2026, 12, 12, 23, 50, 0, 0, time.UTC)
	l := OpenJudged(dir, day1)
	l.Note(&judge.Verdict{OK: true, Millis: 2000}, day1)
	l.Note(&judge.Verdict{OK: false, Flags: []string{"contact", "code", "made-up"}, Millis: 4000}, day1)
	l.Note(nil, day1)
	l.Note(&judge.Verdict{OK: false, Flags: []string{"contact"}, Millis: 3000}, day1.Add(20*time.Minute)) // past midnight
	check := func(v *Judged) {
		t.Helper()
		if v.OK != 1 || v.No != 2 || v.Failed != 1 || v.Ms != 9000 || v.Flags["contact"] != 2 || v.Flags["code"] != 1 || len(v.Flags) != 2 {
			t.Fatalf("in all: %+v", v)
		}
		if len(v.Days) != 2 || v.Days[0] != (JudgedDay{Day: "2026-12-12", OK: 1, No: 1, Failed: 1}) || v.Days[1] != (JudgedDay{Day: "2026-12-13", No: 1}) {
			t.Fatalf("by day: %+v", v.Days)
		}
		if !v.Since.Equal(day1) || !v.Last.Equal(day1.Add(20*time.Minute)) {
			t.Fatalf("since %v, last %v", v.Since, v.Last)
		}
	}
	check(l.View())
	// read again from the file, as after a restart: the same count, and its own since
	check(OpenJudged(dir, day1.Add(48*time.Hour)).View())
	// what the file holds is numbers and the rules' names, and nothing of a picture
	b, err := os.ReadFile(filepath.Join(dir, judgedFile))
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); strings.Contains(s, "made-up") || strings.Contains(s, `"id"`) || strings.Contains(s, "scores") {
		t.Errorf("the file: %s", s)
	}
	if fi, _ := os.Stat(filepath.Join(dir, judgedFile)); fi.Mode().Perm() != 0o600 {
		t.Errorf("the file's mode: %v", fi.Mode())
	}
	// a file that isn't the count: started again, from now
	os.WriteFile(filepath.Join(dir, judgedFile), []byte(`{"v":"something-else/9","days":{"2026-01-01":{"ok":99}}}`), 0o600)
	if v := OpenJudged(dir, day1).View(); v.OK != 0 || len(v.Days) != 0 || !v.Since.Equal(day1) {
		t.Errorf("after a file that isn't the count: %+v", v)
	}
	// with no directory it's kept in memory, and nil counts nothing
	m := OpenJudged("", day1)
	m.Note(&judge.Verdict{OK: true}, day1)
	if v := m.View(); v.OK != 1 {
		t.Errorf("in memory: %+v", v)
	}
	var none *JudgedLedger
	none.Note(nil, day1)
	if none.View() != nil {
		t.Error("no ledger has a view")
	}
}

// The stats carry the latest 30 days with any, and days older than 400 are added up, so the
// totals stay whole.
func TestJudgedDaysKept(t *testing.T) {
	start := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	l := OpenJudged("", start)
	for i := 0; i < judgedKept+50; i++ {
		l.Note(&judge.Verdict{OK: i%2 == 0, Flags: []string{"hate"}, Millis: 10}, start.AddDate(0, 0, i))
	}
	v := l.View()
	if v.OK+v.No != judgedKept+50 || v.Flags["hate"] != (judgedKept+50)/2 || v.Ms != int64(10*(judgedKept+50)) {
		t.Errorf("the totals: ok %d no %d flags %v ms %d", v.OK, v.No, v.Flags, v.Ms)
	}
	if len(v.Days) != JudgedDays || v.Days[len(v.Days)-1].Day != start.AddDate(0, 0, judgedKept+49).Format(time.DateOnly) || v.Days[0].Day >= v.Days[1].Day {
		t.Errorf("the days: %d, %+v", len(v.Days), v.Days[len(v.Days)-1])
	}
	if len(l.d.Days) != judgedKept || l.d.Before.OK+l.d.Before.No != 50 {
		t.Errorf("kept %d days one by one, %d added up", len(l.d.Days), l.d.Before.OK+l.d.Before.No)
	}
}

// A picture judged through the route is counted, and the stats say so: one passed, one refused
// for its rule, one the model gave no verdict on. A request refused before the model isn't one.
func TestJudgedInStats(t *testing.T) {
	secret := []byte(strings.Repeat("s", 64))
	mode := "yes"
	ask := func(_ context.Context, _, query, _ string, _ []byte) (float64, error) {
		switch {
		case mode == "down":
			return 0, judge.ErrModel
		case mode == "contact" && strings.Contains(query, "web address"):
			return .98, nil
		}
		return .01, nil
	}
	sv := &Server{Allow: []net.IP{net.ParseIP("192.168.1.100")}, Secret: secret, Config: Config{State: t.TempDir()},
		Judge: &Judging{Ask: ask, Up: func(context.Context) bool { return true }}, Counts: OpenJudged(t.TempDir(), time.Now())}
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8)))
	send := func(id, pic string) int {
		b, _ := json.Marshal(judge.Request{V: judge.RequestVersion, ID: id, Policy: "logo", Image: pic})
		now := time.Now().Unix()
		r := httptest.NewRequest("POST", "/v1/judge", bytes.NewReader(b))
		r.RemoteAddr = "192.168.1.100:4000"
		r.Header.Set("X-Anchor-Lab-Time", strconv.FormatInt(now, 10))
		r.Header.Set("X-Anchor-Lab-Signature", SignJudge(secret, now, b))
		w := httptest.NewRecorder()
		sv.ServeHTTP(w, r)
		return w.Code
	}
	pic := base64.StdEncoding.EncodeToString(buf.Bytes())
	if c := send("a1", pic); c != 200 {
		t.Fatalf("a yes: %d", c)
	}
	mode = "contact"
	if c := send("a2", pic); c != 200 {
		t.Fatalf("a no: %d", c)
	}
	mode = "down"
	if c := send("a3", pic); c != 503 {
		t.Fatalf("no verdict: %d", c)
	}
	if c := send("a4", "not a picture"); c != 400 {
		t.Fatalf("not a picture: %d", c)
	}
	r := httptest.NewRequest("GET", "/v1/stats", nil)
	r.RemoteAddr = "192.168.1.100:4000"
	w := httptest.NewRecorder()
	sv.ServeHTTP(w, r)
	var st Stats
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &st) != nil || st.Judged == nil {
		t.Fatalf("the stats: %d %s", w.Code, w.Body.String()[:min(200, w.Body.Len())])
	}
	if j := st.Judged; j.OK != 1 || j.No != 1 || j.Failed != 1 || j.Flags["contact"] != 1 || len(j.Days) != 1 || j.Last.IsZero() {
		t.Errorf("counted: %+v", j)
	}
	// a box that judges nothing says nothing of it
	plain := &Server{Allow: sv.Allow, Config: sv.Config}
	w = httptest.NewRecorder()
	plain.ServeHTTP(w, r)
	if strings.Contains(w.Body.String(), `"judged"`) {
		t.Error("a box with no judge has a count of pictures")
	}
}
