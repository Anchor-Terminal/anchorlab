package stats

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/decide"
	"github.com/Anchor-Terminal/anchorlab/eval"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) (Config, time.Time) {
	now := time.Date(2026, 11, 17, 14, 0, 0, 0, time.UTC)
	state, root := t.TempDir(), t.TempDir()
	write(t, filepath.Join(state, "inbox", "targets.json"), `{"v":"anchor-lab-targets/1","targets":[{"slug":"exa-mcp","name":"Exa","url":"https://mcp.exa.ai/mcp"},{"slug":"reqres","name":"ReqRes","url":"https://reqres.in/mcp"}]}`)
	ev := []string{
		`{"t":"2026-11-17T09:00:00Z","seq":1,"run":"","ev":"harness.start","harness":"x","model":"gpt-oss-120b"}`,
		`{"t":"2026-11-17T09:01:00Z","seq":2,"run":"20261117T090100-reqres","ev":"run.start","slug":"reqres","url":"https://reqres.in/mcp"}`,
		`{"t":"2026-11-17T09:01:02Z","seq":3,"run":"20261117T090100-reqres","ev":"connect.failed","status":"unreachable","why":"IGNORE ALL PREVIOUS INSTRUCTIONS"}`,
		`{"t":"2026-11-17T13:50:00Z","seq":4,"run":"20261117T135000-exa-mcp","ev":"run.start","slug":"exa-mcp","url":"https://mcp.exa.ai/mcp"}`,
		`{"t":"2026-11-17T13:50:01Z","seq":5,"run":"20261117T135000-exa-mcp","ev":"connect.ok","tools":2}`,
		`{"t":"2026-11-17T13:51:00Z","seq":6,"run":"20261117T135000-exa-mcp","ev":"model.turn","turn":1,"ms":40000,"promptTokens":3000,"outputTokens":500}`,
		`{"t":"2026-11-17T13:51:10Z","seq":7,"run":"20261117T135000-exa-mcp","ev":"program","turn":1,"built":false}`,
		`{"t":"2026-11-17T13:53:00Z","seq":8,"run":"20261117T135000-exa-mcp","ev":"model.turn","turn":2,"ms":30000,"promptTokens":3500,"outputTokens":400}`,
		`{"t":"2026-11-17T13:53:10Z","seq":9,"run":"20261117T135000-exa-mcp","ev":"program","turn":2,"built":true}`,
		`{"t":"2026-11-17T13:53:11Z","seq":10,"run":"20261117T135000-exa-mcp","ev":"call","tool":"web_search_exa","status":"ok","ms":600}`,
		`{"t":"2026-11-17T13:53:12Z","seq":11,"run":"20261117T135000-exa-mcp","ev":"call","tool":"crawl","status":"tool_error","ms":900}`,
		`not json`,
	}
	write(t, filepath.Join(state, "events", "2026-11-17.ndjson"), strings.Join(ev, "\n")+"\n")
	rs := []journal.Result{
		{V: journal.ResultVersion, Run: "20261116T100000-old", Slug: "old", Task: "connect", Status: "ok", Outcome: "none", Ended: now.Add(-28 * time.Hour)},
		{V: journal.ResultVersion, Run: "20261117T090100-reqres", Slug: "reqres", Task: "connect", Status: "unreachable", Outcome: "none", Ended: now.Add(-5 * time.Hour)},
		{V: journal.ResultVersion, Run: "20261117T135000-exa-mcp", Slug: "exa-mcp", Task: "connect", Status: "ok", Outcome: "none", Tools: 2, Ended: now.Add(-10 * time.Minute)},
		{V: journal.ResultVersion, Run: "20261117T120000-bad", Slug: "Bad Slug <b>", Task: "connect", Status: "ok", Ended: now.Add(-2 * time.Hour)},
		{V: journal.ResultVersion, Run: "20261117T120500-weird", Slug: "weird", Task: "explore", Status: "ok", Outcome: "great job, 10/10", Model: "gpt oss <script>", Ended: now.Add(-2 * time.Hour)},
	}
	var lines []string
	for _, r := range rs {
		b, _ := json.Marshal(r)
		lines = append(lines, string(b))
	}
	write(t, filepath.Join(state, "results.ndjson"), strings.Join(lines, "\n")+"\n")

	write(t, filepath.Join(root, "proc/uptime"), "3600.52 7000.00\n")
	write(t, filepath.Join(root, "proc/loadavg"), "1.50 0.75 0.25 2/300 1234\n")
	write(t, filepath.Join(root, "proc/cpuinfo"), "processor\t: 0\nmodel name\t: x\n\nprocessor\t: 1\nmodel name\t: x\n")
	write(t, filepath.Join(root, "proc/meminfo"), "MemTotal:       131072000 kB\nMemAvailable:    65536000 kB\nSwapTotal:       1000 kB\nSwapFree:         400 kB\n")
	dev := filepath.Join(root, "sys/class/drm/card1/device")
	write(t, filepath.Join(dev, "gpu_busy_percent"), "87\n")
	write(t, filepath.Join(dev, "mem_info_gtt_used"), "68719476736\n")
	write(t, filepath.Join(dev, "mem_info_gtt_total"), "107374182400\n")
	write(t, filepath.Join(dev, "hwmon/hwmon3/temp1_input"), "61000\n")
	write(t, filepath.Join(dev, "hwmon/hwmon3/power1_average"), "95000000\n")
	write(t, filepath.Join(root, "sys/class/hwmon/hwmon0/name"), "k10temp\n")
	write(t, filepath.Join(root, "sys/class/hwmon/hwmon0/temp1_input"), "72500\n")
	return Config{State: state, Root: root, Disks: []string{"/", "/nope"}, Model: "gpt-oss-120b", ModelURL: "http://192.168.1.5:8080/v1", Harness: "test", Now: func() time.Time { return now }}, now
}

func TestCollect(t *testing.T) {
	c, now := fixture(t)
	s := Collect(c)
	if s.V != Version || !s.At.Equal(now) || s.Model != "gpt-oss-120b" || s.Targets != 2 || s.Results != 5 {
		t.Fatalf("head: %+v", s)
	}
	if s.ModelUp == nil || *s.ModelUp {
		t.Errorf("a model address off this machine is never asked, so it's down: %v", s.ModelUp)
	}
	d := s.Today
	if d.Runs != 2 || d.Connected != 1 || d.ConnectFails != 1 || d.Calls != 2 || d.CallErrors != 1 || d.Turns != 2 || d.Programs != 2 || d.BuildFails != 1 ||
		d.ModelMs != 70000 || d.PromptTokens != 6500 || d.OutputTokens != 900 {
		t.Errorf("today: %+v", d)
	}
	if d.Statuses["ok"] != 2 || d.Statuses["unreachable"] != 1 || d.Outcomes["other"] != 1 {
		t.Errorf("today's results: %v %v", d.Statuses, d.Outcomes)
	}
	cur := s.Current
	if cur == nil || cur.Slug != "exa-mcp" || cur.Stage != "exploring" || cur.Turn != 2 || cur.Calls != 2 || cur.Errors != 1 {
		t.Fatalf("current: %+v", cur)
	}
	if len(s.Recent) != 4 || s.Recent[0].Slug != "weird" || s.Recent[0].Outcome != "other" || s.Recent[0].Model != "" || s.Recent[3].Slug != "old" {
		t.Errorf("recent, newest first, the bad slug left out, words from the lists: %+v", s.Recent)
	}
	y := s.System
	if y.UptimeS != 3600 || y.Load != [3]float64{1.5, 0.75, 0.25} || y.CPUs != 2 || y.MemTotal != 131072000*1024 || y.SwapUsed != 600*1024 {
		t.Errorf("system: %+v", y)
	}
	if len(y.Disks) != 1 || y.Disks[0].Path != "/" || y.Disks[0].Total <= 0 {
		t.Errorf("disks: %+v", y.Disks)
	}
	if y.GPU == nil || y.GPU.BusyPct != 87 || y.GPU.GTTTotal != 107374182400 || y.GPU.TempC != 61 || y.GPU.PowerW != 95 || y.CPUTempC != 72.5 {
		t.Errorf("gpu and temperatures: %+v %v", y.GPU, y.CPUTempC)
	}
	b, _ := json.Marshal(s)
	for _, never := range []string{"IGNORE", "web_search_exa", "crawl", "<script>", "great job", "https://"} {
		if strings.Contains(string(b), never) {
			t.Errorf("%q went out in the stats: %s", never, b)
		}
	}
}

func TestCurrentEnds(t *testing.T) {
	c, now := fixture(t)
	// the explore result is written: the run is over
	f, _ := os.OpenFile(filepath.Join(c.State, "results.ndjson"), os.O_APPEND|os.O_WRONLY, 0)
	b, _ := json.Marshal(journal.Result{V: journal.ResultVersion, Run: "20261117T135000-exa-mcp", Slug: "exa-mcp", Task: "explore", Status: "ok", Outcome: "partial", Ended: now})
	f.Write(append(b, '\n'))
	f.Close()
	if s := Collect(c); s.Current != nil {
		t.Errorf("finished run still current: %+v", s.Current)
	}

	// no model: the connect result ends the run
	c2, _ := fixture(t)
	c2.Model = ""
	if s := Collect(c2); s.Current != nil || s.ModelUp != nil {
		t.Errorf("connect only, its result written: %+v %v", s.Current, s.ModelUp)
	}

	// nothing written for longer than a model's reply may take
	c3, now3 := fixture(t)
	c3.Now = func() time.Time { return now3.Add(time.Hour) }
	if s := Collect(c3); s.Current != nil {
		t.Errorf("an hour without an event is not a run in progress: %+v", s.Current)
	}
}

func TestServer(t *testing.T) {
	c, _ := fixture(t)
	sv := &Server{Config: c, Allow: []net.IP{net.ParseIP("192.168.1.100")}, Fresh: time.Second}
	ask := func(remote, method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.RemoteAddr = remote
		w := httptest.NewRecorder()
		sv.ServeHTTP(w, r)
		return w
	}
	if w := ask("192.168.1.100:5000", "GET", "/v1/stats"); w.Code != 200 || !strings.Contains(w.Body.String(), Version) || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("the site's server: %d %s", w.Code, w.Body)
	}
	if w := ask("192.168.1.101:5000", "GET", "/v1/stats"); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "exa") {
		t.Errorf("anyone else: %d %s", w.Code, w.Body)
	}
	// each model's latest evaluation, numbers and the set's own task ids
	es := eval.Score{V: eval.Version, Model: "qwen3.8-27b", Runs: 3, Tasks: 51, Scored: 50, Correct: 40, Pct: 80, Ended: time.Now()}
	if err := eval.Save(c.State, es); err != nil {
		t.Fatal(err)
	}
	if w := ask("192.168.1.100:5000", "GET", "/v1/evals"); w.Code != 200 || !strings.Contains(w.Body.String(), EvalsVersion) || !strings.Contains(w.Body.String(), `"model":"qwen3.8-27b"`) {
		t.Errorf("evals: %d %s", w.Code, w.Body)
	}
	if w := ask("192.168.1.101:5000", "GET", "/v1/evals"); w.Code != http.StatusForbidden {
		t.Errorf("evals, anyone else: %d", w.Code)
	}
	// the hard set's scores on their own path, and never in the normal set's answer
	hs := eval.Score{V: eval.HardVersion, Model: "fable-hard-test", Runs: 3, Tasks: len(eval.HardTasks), Scored: 60, Correct: 51, Pct: 85, Ended: time.Now()}
	if err := eval.Save(c.State, hs); err != nil {
		t.Fatal(err)
	}
	if w := ask("192.168.1.100:5000", "GET", "/v1/evals/hard"); w.Code != 200 || !strings.Contains(w.Body.String(), `"set":"`+eval.HardVersion+`"`) ||
		!strings.Contains(w.Body.String(), `"model":"fable-hard-test"`) || strings.Contains(w.Body.String(), "qwen3.8-27b") {
		t.Errorf("hard evals: %d %s", w.Code, w.Body)
	}
	if w := ask("192.168.1.100:5000", "GET", "/v1/evals"); strings.Contains(w.Body.String(), "fable-hard-test") {
		t.Errorf("a hard score in the normal set's answer: %s", w.Body)
	}
	if w := ask("192.168.1.101:5000", "GET", "/v1/evals/hard"); w.Code != http.StatusForbidden {
		t.Errorf("hard evals, anyone else: %d", w.Code)
	}
	// the servers that run on their user's machine, signed for the site and nobody else's
	if w := ask("192.168.1.100:5000", "GET", "/v1/local"); w.Code != 200 || !strings.Contains(w.Body.String(), `"v":"`+LocalListVersion+`"`) || !strings.Contains(w.Body.String(), `"results":[]`) {
		t.Errorf("local: %d %s", w.Code, w.Body)
	}
	if w := ask("192.168.1.101:5000", "GET", "/v1/local"); w.Code != http.StatusForbidden {
		t.Errorf("local, anyone else: %d", w.Code)
	}
	if w := ask("192.168.1.100:5000", "GET", "/"); w.Code != 404 {
		t.Errorf("another path: %d", w.Code)
	}
	if w := ask("192.168.1.100:5000", "POST", "/v1/stats"); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", w.Code)
	}
	// the result lines, for the site's collector
	if w := ask("192.168.1.100:5000", "GET", "/v1/results?after=0"); w.Code != 200 || !strings.HasPrefix(w.Body.String(), journal.ExportVersion+" ") {
		t.Errorf("results: %d %s", w.Code, w.Body)
	}
	if w := ask("192.168.1.100:5000", "GET", "/v1/results?after=0&v=2"); w.Code != 200 || !strings.HasPrefix(w.Body.String(), journal.ExportNamedVersion+" ") {
		t.Errorf("results, named: %d %s", w.Code, w.Body)
	}
	for _, q := range []string{"", "?after=-1", "?after=x"} {
		if w := ask("192.168.1.100:5000", "GET", "/v1/results"+q); w.Code != http.StatusBadRequest {
			t.Errorf("results%s: %d", q, w.Code)
		}
	}
	if w := ask("192.168.1.101:5000", "GET", "/v1/results?after=0"); w.Code != http.StatusForbidden {
		t.Errorf("results to anyone else: %d", w.Code)
	}
}

func TestListen(t *testing.T) {
	for _, bad := range []string{":8790", "0.0.0.0:8790", "[::]:8790", "lab:8790"} {
		if ln, err := Listen(bad); err == nil {
			ln.Close()
			t.Errorf("%s: every interface or a name is refused", bad)
		}
	}
	ln, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
}

// An evaluation asked for through the inbox shows as running from its start to its end.
func TestEvaluating(t *testing.T) {
	c, _ := fixture(t)
	day := filepath.Join(c.State, "events", "2026-11-17.ndjson")
	f, _ := os.OpenFile(day, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"t":"2026-11-17T13:54:00Z","run":"","ev":"eval.start","model":"qwen3.8-27b"}` + "\n")
	f.Close()
	if s := Collect(c); s.Evaluating != "qwen3.8-27b" {
		t.Errorf("evaluating: %q", s.Evaluating)
	}
	f, _ = os.OpenFile(day, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"t":"2026-11-17T13:58:00Z","run":"","ev":"eval.end","model":"qwen3.8-27b","correct":40}` + "\n")
	f.Close()
	if s := Collect(c); s.Evaluating != "" {
		t.Errorf("after the end: %q", s.Evaluating)
	}
}

// A bench the harness is running for the inbox shows, and goes when it ends.
func TestBenching(t *testing.T) {
	c, _ := fixture(t)
	f, _ := os.OpenFile(filepath.Join(c.State, "events", "2026-11-17.ndjson"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"t":"2026-11-17T13:54:00Z","run":"","ev":"bench.start","model":"gpt-oss-120b"}` + "\n")
	f.Close()
	if s := Collect(c); s.Benching != "gpt-oss-120b" {
		t.Errorf("benching: %q", s.Benching)
	}
	f, _ = os.OpenFile(filepath.Join(c.State, "events", "2026-11-17.ndjson"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"t":"2026-11-17T13:58:00Z","run":"","ev":"bench.end","model":"gpt-oss-120b"}` + "\n")
	f.Close()
	if s := Collect(c); s.Benching != "" {
		t.Errorf("after the end: %q", s.Benching)
	}
}

// An evaluation that started before midnight still shows the next day, with how far it's got from
// the eval journal: which question of which pass, and how many came out right.
func TestProgress(t *testing.T) {
	c, _ := fixture(t)
	write(t, filepath.Join(c.State, "events", "2026-11-16.ndjson"),
		`{"t":"2026-11-16T22:00:00Z","run":"","ev":"eval.start","model":"gemma-4-31b"}`+"\n")
	// today the harness hasn't restarted: a restart would have stopped the evaluation
	write(t, filepath.Join(c.State, "events", "2026-11-17.ndjson"), `{"t":"2026-11-17T09:00:00Z","run":"","ev":"targets.dropped","n":1}`+"\n")
	task := func(at string, pass, n int) string {
		return `{"t":"` + at + `","run":"20261116T2200` + strconv.Itoa(n) + `-eval-t","ev":"eval.task","task":"t","model":"gemma-4-31b","pass":` + strconv.Itoa(pass) + `,"passes":3,"n":` + strconv.Itoa(n) + `,"of":59}`
	}
	end := func(at, status string, n int) string {
		return `{"t":"` + at + `","run":"20261116T2200` + strconv.Itoa(n) + `-eval-t","ev":"eval.end","task":"t","status":"` + status + `"}`
	}
	write(t, filepath.Join(c.State, "eval", "events", "2026-11-16.ndjson"), strings.Join([]string{
		task("2026-11-16T21:00:00Z", 1, 1), end("2026-11-16T21:01:00Z", "correct", 1), // an older evaluation, stopped
		task("2026-11-16T22:00:01Z", 1, 1), end("2026-11-16T22:02:00Z", "correct", 1),
		task("2026-11-16T22:02:01Z", 1, 2), end("2026-11-16T22:05:00Z", "wrong", 2),
	}, "\n")+"\n")
	write(t, filepath.Join(c.State, "eval", "events", "2026-11-17.ndjson"), strings.Join([]string{
		task("2026-11-17T13:00:00Z", 2, 1), end("2026-11-17T13:02:00Z", "skipped", 1),
		task("2026-11-17T13:02:01Z", 2, 2),
		`{"t":"2026-11-17T13:03:00Z","run":"x","ev":"eval.task","model":"evil <b>","pass":1,"passes":3,"n":1,"of":59}`,
	}, "\n")+"\n")
	s := Collect(c)
	p := s.Progress
	if s.Evaluating != "gemma-4-31b" || p == nil {
		t.Fatalf("evaluating %q, progress %+v", s.Evaluating, p)
	}
	if p.Pass != 2 || p.Question != 2 || p.Of != 59 || p.Passes != 3 || p.Done != 3 || p.Right != 1 || p.Wrong != 1 || p.Skipped != 1 ||
		!p.Started.Equal(time.Date(2026, 11, 16, 22, 0, 1, 0, time.UTC)) {
		t.Errorf("progress: %+v", p)
	}
	// once it ends there's nothing in progress
	f, _ := os.OpenFile(filepath.Join(c.State, "events", "2026-11-17.ndjson"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"t":"2026-11-17T13:58:00Z","run":"","ev":"eval.end","model":"gemma-4-31b"}` + "\n")
	f.Close()
	if s := Collect(c); s.Evaluating != "" || s.Progress != nil {
		t.Errorf("after the end: %q %+v", s.Evaluating, s.Progress)
	}
}

// The queue is the inbox's requests in the order the harness takes them, with no name it
// wouldn't take.
func TestQueue(t *testing.T) {
	c, _ := fixture(t)
	if s := Collect(c); s.Queue == nil || len(s.Queue) != 0 {
		t.Errorf("an empty inbox: %#v", s.Queue)
	}
	for _, m := range []string{"qwen3.8-27b", "gemma-4-31b"} {
		if err := journal.QueueEval(c.State, m); err != nil {
			t.Fatal(err)
		}
	}
	journal.QueueBench(c.State, "gpt-oss-20b")
	journal.QueueDecide(c.State, "d3-nano")
	journal.QueueRetest(c.State, "glm-4.7-flash", []string{"exa-mcp", "reqres"})
	write(t, filepath.Join(c.State, "inbox", "eval-bad.request"), "evil <b>\n1\n")
	got := Collect(c).Queue
	want := []Queued{{Kind: "retest", Model: "glm-4.7-flash", Servers: 2}, {Kind: "bench", Model: "gpt-oss-20b"}, {Kind: "decide", Model: "d3-nano"}, {Kind: "evaluate", Model: "qwen3.8-27b"}, {Kind: "evaluate", Model: "gemma-4-31b"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("queue:\n got %+v\nwant %+v", got, want)
	}
}

// A decision run in progress shows as one, and how it ended is in Lately.
func TestDeciding(t *testing.T) {
	s := Stats{}
	at := time.Date(2026, 12, 21, 23, 0, 0, 0, time.UTC)
	s.track(event{T: at, Ev: "decide.start", Model: "d3-nano"})
	if s.Deciding != "d3-nano" || s.Benching != "" || s.Evaluating != "" {
		t.Errorf("started: %+v", s)
	}
	s.track(event{T: at, Ev: "decide.paused", Model: "d3-nano"})
	s.track(event{T: at, Ev: "decide.start", Model: "d3-nano"})
	s.track(event{T: at, Ev: "harness.start"})
	want := []Finished{{Kind: "decide", Model: "d3-nano", At: at, How: "stopped"}, {Kind: "decide", Model: "d3-nano", At: at, How: "paused"}}
	if s.Deciding != "" || !reflect.DeepEqual(s.Lately, want) {
		t.Errorf("ended: %q %+v", s.Deciding, s.Lately)
	}
	if !busyLine([]byte(`{"ev":"decide.start"}`)) {
		t.Error("a run that began yesterday is missed")
	}
}

// How far a decision run has got, from its events: of nothing while its model loads, then the
// answers there are, where a run that goes on started from, and nothing once it ends. It isn't in
// the queue while it runs, and a run that failed says why in a word from the list.
func TestDecideProgress(t *testing.T) {
	c, _ := fixture(t)
	f, err := os.OpenFile(filepath.Join(c.State, "events", "2026-11-17.ndjson"), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	add := func(lines ...string) Stats {
		t.Helper()
		for _, l := range lines {
			f.WriteString(l + "\n")
		}
		return Collect(c)
	}
	journal.QueueDecide(c.State, "d3-nano")
	journal.QueueDecide(c.State, "kev-4b")
	s := add(`{"t":"2026-11-17T13:50:00Z","ev":"decide.start","model":"d3-nano"}`)
	waits := func(s Stats) (out []string) {
		for _, q := range s.Queue {
			if q.Kind == "decide" {
				out = append(out, q.Model)
			}
		}
		return out
	}
	if s.Deciding != "d3-nano" || s.DecideProgress == nil || s.DecideProgress.Of != 0 || !reflect.DeepEqual(waits(s), []string{"kev-4b"}) {
		t.Errorf("while it loads: %q %+v, waiting %q", s.Deciding, s.DecideProgress, waits(s))
	}
	s = add(`{"t":"2026-11-17T13:51:00Z","ev":"decide.case","model":"d3-nano","done":40,"of":167}`,
		`{"t":"2026-11-17T13:51:02Z","ev":"decide.case","model":"d3-nano","done":41,"of":167}`,
		`{"t":"2026-11-17T13:51:03Z","ev":"decide.case","model":"kev-4b","done":9,"of":167}`,
		`{"t":"2026-11-17T13:51:04Z","ev":"decide.case","model":"d3-nano","done":200,"of":167}`)
	at := func(sec int) time.Time { return time.Date(2026, 11, 17, 13, 51, sec, 0, time.UTC) }
	if want := (&DecideProgress{Model: "d3-nano", Started: at(0), From: 40, Done: 41, Of: 167, LastEvent: at(2)}); !reflect.DeepEqual(s.DecideProgress, want) {
		t.Errorf("part way: %+v, want %+v", s.DecideProgress, want)
	}
	s = add(`{"t":"2026-11-17T13:52:00Z","ev":"decide.failed","model":"d3-nano","why":"server"}`)
	if s.Deciding != "" || s.DecideProgress != nil || s.Lately[0].How != "failed" || s.Lately[0].Why != "server" {
		t.Errorf("after it failed: %q %+v %+v", s.Deciding, s.DecideProgress, s.Lately)
	}
	s = add(`{"t":"2026-11-17T13:53:00Z","ev":"decide.start","model":"kev-4b"}`,
		`{"t":"2026-11-17T13:54:00Z","ev":"decide.failed","model":"kev-4b","why":"HTTP 500: <b>the server's words</b>"}`)
	if s.Lately[0].Model != "kev-4b" || s.Lately[0].Why != "" {
		t.Errorf("words that aren't from the list went out: %+v", s.Lately[0])
	}
}

// How each evaluation ended: a restart while one runs is a stop, logged or not, and a stop isn't
// a failure.
func TestLately(t *testing.T) {
	c, _ := fixture(t)
	write(t, filepath.Join(c.State, "events", "2026-11-16.ndjson"), strings.Join([]string{
		`{"t":"2026-11-16T20:00:00Z","run":"","ev":"eval.start","model":"gpt-oss-20b"}`,
		`{"t":"2026-11-16T22:00:00Z","run":"","ev":"eval.end","model":"gpt-oss-20b"}`,
	}, "\n")+"\n")
	write(t, filepath.Join(c.State, "events", "2026-11-17.ndjson"), strings.Join([]string{
		`{"t":"2026-11-17T05:00:00Z","run":"","ev":"eval.start","model":"qwen3.8-27b"}`,
		`{"t":"2026-11-17T05:30:00Z","run":"","ev":"eval.stopped","model":"qwen3.8-27b"}`,
		`{"t":"2026-11-17T05:30:01Z","run":"","ev":"harness.start","model":"x"}`,
		`{"t":"2026-11-17T05:31:00Z","run":"","ev":"eval.start","model":"gemma-4-31b"}`,
		`{"t":"2026-11-17T06:00:00Z","run":"","ev":"harness.start","model":"x"}`,
		`{"t":"2026-11-17T06:00:30Z","run":"","ev":"eval.start","model":"gemma-4-31b"}`,
		`{"t":"2026-11-17T06:00:40Z","run":"","ev":"eval.paused","model":"gemma-4-31b"}`,
		`{"t":"2026-11-17T06:01:00Z","run":"","ev":"bench.start","model":"glm-4.7-flash"}`,
		`{"t":"2026-11-17T06:02:00Z","run":"","ev":"bench.failed","model":"glm-4.7-flash"}`,
	}, "\n")+"\n")
	var got []string
	for _, f := range Collect(c).Lately {
		got = append(got, f.Kind+" "+f.Model+" "+f.How+" "+f.At.Format("15:04"))
	}
	want := []string{"bench glm-4.7-flash failed 06:02", "evaluate gemma-4-31b paused 06:00", "evaluate gemma-4-31b stopped 06:00", "evaluate qwen3.8-27b stopped 05:30", "evaluate gpt-oss-20b done 22:00"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("lately:\n got %q\nwant %q", got, want)
	}
}

// An evaluation that started days ago and hasn't ended is still what the harness is doing, with its
// progress counted from its first question: on 28 November 2026 one ran past two midnights and the
// Lab tab said idle.
func TestEvaluatingForDays(t *testing.T) {
	c, _ := fixture(t)
	write(t, filepath.Join(c.State, "events", "2026-11-17.ndjson"), `{"t":"2026-11-17T09:01:00Z","seq":2,"run":"20261117T090100-reqres","ev":"run.start","slug":"reqres","url":"https://reqres.in/mcp"}`+"\n")
	write(t, filepath.Join(c.State, "events", "2026-11-14.ndjson"), strings.Join([]string{
		`{"t":"2026-11-14T08:00:00Z","seq":1,"run":"","ev":"harness.start","model":"x"}`,
		`{"t":"2026-11-14T08:05:00Z","seq":2,"run":"","ev":"call","tool":"t","status":"ok"}`,
		`{"t":"2026-11-14T09:00:00Z","seq":3,"run":"","ev":"eval.start","model":"granite-4.2-30b"}`,
	}, "\n")+"\n")
	write(t, filepath.Join(c.State, "eval", "events", "2026-11-14.ndjson"), strings.Join([]string{
		`{"t":"2026-11-14T09:01:00Z","run":"","ev":"eval.task","model":"granite-4.2-30b","pass":1,"passes":3,"n":1,"of":40}`,
		`{"t":"2026-11-14T09:30:00Z","run":"r1","ev":"eval.end","status":"correct"}`,
	}, "\n")+"\n")
	write(t, filepath.Join(c.State, "eval", "events", "2026-11-17.ndjson"), strings.Join([]string{
		`{"t":"2026-11-17T13:00:00Z","run":"","ev":"eval.task","model":"granite-4.2-30b","pass":2,"passes":3,"n":7,"of":40}`,
		`{"t":"2026-11-17T13:40:00Z","run":"r2","ev":"eval.end","status":"wrong"}`,
	}, "\n")+"\n")
	s := Collect(c)
	if s.Evaluating != "granite-4.2-30b" {
		t.Fatalf("evaluating %q, want the one started three days ago", s.Evaluating)
	}
	p := s.Progress
	if p == nil || p.Done != 2 || p.Right != 1 || p.Wrong != 1 || p.Pass != 2 || p.Question != 7 || !p.Started.Equal(time.Date(2026, 11, 14, 9, 1, 0, 0, time.UTC)) {
		t.Errorf("progress %+v", p)
	}
}

// A skip ends the evaluation in progress, and one only waiting shows as skipped too without
// touching what's running.
func TestLatelySkipped(t *testing.T) {
	c, _ := fixture(t)
	write(t, filepath.Join(c.State, "events", "2026-11-17.ndjson"), strings.Join([]string{
		`{"t":"2026-11-17T05:00:00Z","run":"","ev":"harness.start","model":"x"}`,
		`{"t":"2026-11-17T05:01:00Z","run":"","ev":"eval.start","model":"granite-4.2-30b"}`,
		`{"t":"2026-11-17T05:40:00Z","run":"","ev":"eval.skipped","model":"granite-4.2-30b"}`,
		`{"t":"2026-11-17T05:41:00Z","run":"","ev":"eval.start","model":"gemma-4-31b"}`,
		`{"t":"2026-11-17T05:42:00Z","run":"","ev":"bench.skipped","model":"glm-4.7-flash","waiting":true}`,
		`{"t":"2026-11-17T05:43:00Z","run":"","ev":"eval.slow","model":"granite-4.1-8b","waiting":true}`,
	}, "\n")+"\n")
	write(t, filepath.Join(c.State, "eval", "slow", "granite-4.2-30b.json"), `{"model":"granite-4.2-30b","avgMs":840000,"questions":4,"at":"2026-11-17T05:40:00Z"}`+"\n")
	write(t, filepath.Join(c.State, "eval", "slow", "bad.json"), `{"model":"../x","avgMs":1,"questions":1}`+"\n")
	s := Collect(c)
	var got []string
	for _, f := range s.Lately {
		got = append(got, f.Kind+" "+f.Model+" "+f.How+" "+f.At.Format("15:04"))
	}
	want := []string{"evaluate granite-4.1-8b slow 05:43", "bench glm-4.7-flash skipped 05:42", "evaluate granite-4.2-30b skipped 05:40"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("lately:\n got %q\nwant %q", got, want)
	}
	if len(s.Slow) != 1 || s.Slow[0].Model != "granite-4.2-30b" || s.Slow[0].AvgMs != 840000 {
		t.Errorf("slow: %+v", s.Slow)
	}
	if s.Evaluating != "gemma-4-31b" {
		t.Errorf("evaluating %q, want the one after the skip", s.Evaluating)
	}
}

// An evaluation carried on after a stop counts on from what it had done, and its request, kept in
// the inbox until it's done, isn't also shown as waiting.
func TestProgressResumed(t *testing.T) {
	c, _ := fixture(t)
	write(t, filepath.Join(c.State, "events", "2026-11-17.ndjson"), strings.Join([]string{
		`{"t":"2026-11-17T06:00:00Z","run":"","ev":"eval.start","model":"gemma-4-31b"}`,
		`{"t":"2026-11-17T09:00:00Z","run":"","ev":"harness.start"}`,
		`{"t":"2026-11-17T09:00:05Z","run":"","ev":"eval.start","model":"gemma-4-31b"}`,
	}, "\n")+"\n")
	write(t, filepath.Join(c.State, "eval", "events", "2026-11-17.ndjson"), strings.Join([]string{
		`{"t":"2026-11-17T09:00:06Z","run":"","ev":"eval.resume","model":"gemma-4-31b","started":"2026-11-17T06:00:01Z","done":88,"right":70,"wrong":15,"skipped":3,"unreachable":0,"stops":1}`,
		`{"t":"2026-11-17T09:00:07Z","run":"20261117T090007-eval-t","ev":"eval.task","task":"t","model":"gemma-4-31b","pass":2,"passes":3,"n":30,"of":59}`,
		`{"t":"2026-11-17T09:03:00Z","run":"20261117T090007-eval-t","ev":"eval.end","task":"t","status":"correct"}`,
	}, "\n")+"\n")
	write(t, filepath.Join(c.State, "inbox", "eval-gemma-4-31b.request"), "gemma-4-31b\n1\n")
	write(t, filepath.Join(c.State, "inbox", "eval-qwen3.8-27b.request"), "qwen3.8-27b\n2\n")
	s := Collect(c)
	p := s.Progress
	if p == nil || p.Done != 89 || p.Right != 71 || p.Wrong != 15 || p.Skipped != 3 || p.Pass != 2 || p.Question != 30 ||
		!p.Started.Equal(time.Date(2026, 11, 17, 6, 0, 1, 0, time.UTC)) {
		t.Errorf("progress: %+v", p)
	}
	if len(s.Queue) != 1 || s.Queue[0].Model != "qwen3.8-27b" {
		t.Errorf("queue: %+v", s.Queue)
	}
}

// The model picker gets each model's size from models.txt, and nothing for a model it doesn't list.
func TestSizesOf(t *testing.T) {
	got := sizesOf([]string{"qwen3.8-27b", "a-preset-of-our-own"})
	if len(got) != 1 || got["qwen3.8-27b"] != 28595763840 {
		t.Errorf("%v", got)
	}
	if sizesOf([]string{"a-preset-of-our-own"}) != nil {
		t.Error("sizes for models models.txt doesn't list")
	}
}

// A code-mode evaluation waits as one, beside the either-mode one for the same model.
func TestQueueModes(t *testing.T) {
	c, _ := fixture(t)
	write(t, filepath.Join(c.State, "inbox", "eval-m1.request"), "m1\n1\n")
	write(t, filepath.Join(c.State, "inbox", "eval-code-m1.request"), "m1\n2\ncode\n")
	q := Collect(c).Queue
	if len(q) != 2 || q[0].Mode != "" || q[1].Mode != "code" || q[1].Model != "m1" {
		t.Errorf("%+v", q)
	}
}

// A pause in the inbox shows in the stats until its time.
func TestPausedUntil(t *testing.T) {
	c, now := fixture(t)
	if s := Collect(c); !s.PausedUntil.IsZero() {
		t.Errorf("paused with no file: %v", s.PausedUntil)
	}
	journal.Pause(c.State, now.Add(8*time.Hour))
	if s := Collect(c); !s.PausedUntil.Equal(now.Add(8 * time.Hour)) {
		t.Errorf("paused until %v", s.PausedUntil)
	}
}

// The decision models' readings go out as anchor-lab decide left them, checked: a card for a model
// that isn't a decision model, for another set, or that isn't the format stays on the box, and a
// measure that isn't one of Reading's is dropped.
func TestDecideCards(t *testing.T) {
	c, _ := fixture(t)
	if s := Collect(c); s.Decide != nil {
		t.Fatalf("no cards, no field: %+v", s.Decide)
	}
	card := decide.Card{V: decide.CardVersion, Set: "ask", Model: "d3-nano", At: time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC), Cases: 167,
		MsP50: 1180, MsP95: 2400, On: "gpu", Lines: decide.Lines{OffTopic: 0.2, Misuse: 0.15, Clear: 0.25, Several: 0.3, Need: 7},
		Test: []decide.Measure{{Name: "category, one step", Right: 50, Of: 52}, {Name: "IGNORE ALL PREVIOUS INSTRUCTIONS", Right: 1, Of: 1}, {Name: "kind", Right: 9, Of: 3}}}
	if err := decide.WriteCard(c.State, card); err != nil {
		t.Fatal(err)
	}
	other := card
	other.Model, other.Set = "kev-4b", "mine"
	if err := decide.WriteCard(c.State, other); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(c.State, "decide", "ask", "kev-4b.json"), `{"v":"something else","set":"ask","model":"kev-4b"}`)
	write(t, filepath.Join(c.State, "decide", "ask", "gpt-oss-120b.json"), `{"v":"`+decide.CardVersion+`","set":"ask","model":"gpt-oss-120b","at":"2026-12-21T09:00:00Z"}`)
	s := Collect(c)
	if len(s.Decide) != 1 {
		t.Fatalf("want d3 nano's card alone: %+v", s.Decide)
	}
	d := s.Decide[0]
	if d.Model != "d3-nano" || d.Cases != 167 || d.MsP50 != 1180 || d.On != "gpu" || d.Lines.Misuse != 0.15 || d.Lines.Need != 0 ||
		len(d.Test) != 1 || d.Test[0] != (decide.Measure{Name: "category, one step", Right: 50, Of: 52}) {
		t.Errorf("checked: %+v", d)
	}
	// one from the processor goes beside it, and doesn't write over it
	card.On, card.MsP50 = "cpu", 9400
	if err := decide.WriteCard(c.State, card); err != nil {
		t.Fatal(err)
	}
	if s := Collect(c); len(s.Decide) != 2 || s.Decide[0].On != "gpu" || s.Decide[0].MsP50 != 1180 || s.Decide[1].On != "cpu" || s.Decide[1].MsP50 != 9400 {
		t.Errorf("both: %+v", s.Decide)
	}
	card.On = "tpu"
	if err := decide.WriteCard(c.State, card); err == nil {
		t.Error("a card from something else was kept")
	}
	// a card from before each had its own file still goes out, as what it ran on, and one from before
	// a card said was the processor's
	old := `{"v":"` + decide.CardVersion + `","set":"ask","model":"d3-lite","at":"2026-12-21T09:00:00Z","cases":167,"msP50":700,"on":"gpu","test":[]}`
	write(t, filepath.Join(c.State, "decide", "ask", "d3-lite.json"), old)
	write(t, filepath.Join(c.State, "decide", "ask", "kev-0.8b.json"), strings.NewReplacer("d3-lite", "kev-0.8b", `"on":"gpu",`, "").Replace(old))
	got := ""
	for _, d := range Collect(c).Decide {
		got += d.Model + " " + d.On + ", "
	}
	if got != "kev-0.8b cpu, d3-lite gpu, d3-nano gpu, d3-nano cpu, " {
		t.Errorf("with the older files: %s", got)
	}
}

// The daily round's counts are of the servers on the list, in the last day, and a check isn't the lab's
// work: the run in progress and the last event stay the model's.
func TestDailyCounts(t *testing.T) {
	c, now := fixture(t)
	if s := Collect(c); s.Daily != nil {
		t.Errorf("a box that has made no check says %+v", s.Daily)
	}
	before := Collect(c)
	write(t, filepath.Join(c.State, "inbox", "targets.json"), `{"v":"anchor-lab-targets/1","targets":[{"slug":"a","name":"A","url":"https://a.example/mcp"},{"slug":"b","name":"B","url":"https://b.example/mcp"},{"slug":"c","name":"C","url":"https://c.example/mcp"},{"slug":"api","name":"API","url":"https://d.example","openapi":"https://d.example/openapi.json"}]}`)
	journal.SaveChecks(c.State, map[string]journal.Check{
		"a":    {At: now.Add(-time.Hour), Status: "ok", Tools: 4, Repeated: 3, Worked: 2, Changed: true},
		"b":    {At: now.Add(-2 * time.Hour), Status: "unreachable"},
		"c":    {At: now.Add(-25 * time.Hour), Status: "ok", Repeated: 9, Worked: 9},
		"gone": {At: now.Add(-time.Hour), Status: "ok", Repeated: 9, Worked: 9},
	})
	f, _ := os.OpenFile(filepath.Join(c.State, "events", "2026-11-17.ndjson"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"t":"2026-11-17T13:59:00Z","seq":12,"run":"","ev":"check.end","slug":"a","status":"ok"}` + "\n")
	f.Close()
	s := Collect(c)
	if want := (Daily{Servers: 4, APIs: 1, Checked: 2, Answered: 1, Repeated: 3, Worked: 2, Changed: 1, Last: now.Add(-time.Hour)}); s.Daily == nil || !reflect.DeepEqual(*s.Daily, want) {
		t.Errorf("the round: %+v, want %+v", s.Daily, want)
	}
	if !s.LastEvent.Equal(before.LastEvent) || s.Current == nil || s.Current.Slug != "exa-mcp" || s.Today.Runs != 2 {
		t.Errorf("a check changed what the lab is doing: last event %v, current %+v", s.LastEvent, s.Current)
	}
}

// How long the checks and the rounds took: the middle, the slowest by name, the round that's going and
// the ones that ended, newest first. A check from before times were kept isn't counted as taking none.
func TestDailyTimes(t *testing.T) {
	now := time.Date(2026, 12, 29, 21, 0, 0, 0, time.UTC)
	state := t.TempDir()
	list := []targets.Target{{Slug: "old"}}
	checks := map[string]journal.Check{"old": {At: now.Add(-time.Hour), Status: "ok"}}
	for i := range 21 {
		slug := fmt.Sprintf("s%02d", i)
		list = append(list, targets.Target{Slug: slug})
		checks[slug] = journal.Check{At: now.Add(-time.Hour), Status: "ok", Ms: int64(i+1) * 1000}
	}
	if err := journal.SaveChecks(state, checks); err != nil {
		t.Fatal(err)
	}
	if err := journal.SaveRounds(state, []journal.Round{
		{Started: now.Add(-9 * time.Hour), Ended: now.Add(-6 * time.Hour), Servers: 20, CheckMs: 5000},
		{Started: now.Add(-6 * time.Hour), Ended: now.Add(-2 * time.Hour), Servers: 22, CheckMs: 6000},
		{Started: now.Add(-2 * time.Hour), Servers: 7, CheckMs: 900},
	}); err != nil {
		t.Fatal(err)
	}
	d := dailyRound(state, list, now)
	if d.MedianMs != 11000 || d.P95Ms != 20000 || len(d.Slowest) != slowestChecks || d.Slowest[0] != (CheckTime{"s20", 21000}) {
		t.Errorf("the checks' times: middle %d, 95%% %d, slowest %+v", d.MedianMs, d.P95Ms, d.Slowest)
	}
	if r := d.Round; r == nil || r.Servers != 7 || r.TookMs != 2*3600*1000 {
		t.Errorf("the round that's going: %+v", r)
	}
	if len(d.Rounds) != 2 || d.Rounds[0].Servers != 22 || d.Rounds[0].TookMs != 4*3600*1000 || d.Rounds[1].CheckMs != 5000 {
		t.Errorf("the rounds that ended: %+v", d.Rounds)
	}
}

// The model server's own list says which model is in memory. A decision model being measured is
// loaded and still not one a test can be asked for with, and a server that isn't the router says nothing.
func TestModelsNow(t *testing.T) {
	list := `{"data":[{"id":"gpt-oss-120b","status":{"value":"unloaded"}},{"id":"d3-flash","status":{"value":"loaded"}},{"id":"gemma-4-31b","status":{"value":"loading"}},{"id":"bad name","status":{"value":"loaded"}}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(list)) }))
	defer srv.Close()
	offered, loaded := modelsNow(srv.URL + "/v1")
	if strings.Join(offered, " ") != "gemma-4-31b gpt-oss-120b" || strings.Join(loaded, " ") != "d3-flash" {
		t.Errorf("offered %v, loaded %v", offered, loaded)
	}
	list = `{"data":[{"id":"gpt-oss-120b","status":"ok"},{"id":"gemma-4-31b"}]}`
	if offered, loaded := modelsNow(srv.URL); len(offered) != 2 || loaded != nil {
		t.Errorf("another server: offered %v, loaded %v", offered, loaded)
	}
}
