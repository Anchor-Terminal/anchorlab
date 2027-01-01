// Package journal is what the lab writes down as it works: every event the moment it happens, the
// big things (code, output, what the model said) in a folder a run, and one line a finished run in
// the file the site's server collects.
//
//	<state>/events/2026-11-15.ndjson                       every event of every run, in order; tail -f follows the lab
//	<state>/research/<model>/<company>/<tool>/<run>/       code-1.go, output-1.txt, model-1.txt, tools.json
//	<state>/results.ndjson                                 one Result a finished run; Export reads it, for `anchor-lab sync export` and the stats server's /v1/results
//
// Only results.ndjson leaves the box, and a Result holds numbers, names from fixed lists and the
// server's own tool names: no sentence a model or a tool wrote (DESIGN.md).
package journal

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ResultVersion names the format of a line in results.ndjson. A change to what a field means is a
// new version, and the collector on the site's side refuses a version it doesn't know.
const ResultVersion = "anchor-lab-result/1"

// Result is one finished run of one task against one listing.
type Result struct {
	V       string    `json:"v"`
	Run     string    `json:"run"`
	Slug    string    `json:"slug"`
	Company string    `json:"company,omitempty"` // the company's id from the list, "" when the list had none
	Task    string    `json:"task"`              // connect | explore
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended"`
	Harness string    `json:"harness"`
	Model   string    `json:"model,omitempty"` // the model that wrote the code, "" for a task with none
	// Key is true when the run used a key we were given for the server (package seal): its numbers
	// are what an account gets, not what anyone gets
	Key bool `json:"key,omitempty"`

	// Status is how far the connection got: ok | auth (the server wants credentials) | unreachable
	// (no answer, TLS or DNS) | refused (an address we don't call) | error (it answered, not as MCP).
	// On an explore, auth means it listed its tools without a key but answered every call with 401
	// or 403, and the outcome is none.
	Status string `json:"status"`
	// Wants is "pay" on a run with status auth where the server asked to be paid for a call, and
	// empty where every refusal was for want of a key.
	Wants       string `json:"wants,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	Tools       int    `json:"tools"`
	SchemaBytes int    `json:"schemaBytes"`
	InitMs      int    `json:"initMs"`
	ListMs      int    `json:"listMs"`

	// Outcome is worked out from the calls, never taken from the model: success (every tool we may
	// call answered without an error at least once) | partial | failure | none (nothing to call).
	Outcome      string `json:"outcome"`
	Calls        int    `json:"calls"`
	Errors       int    `json:"errors"`
	P50Ms        int    `json:"p50Ms"`
	P95Ms        int    `json:"p95Ms"`
	OKP50Ms      int    `json:"okP50Ms,omitempty"` // the same two over the calls that answered without an error, 0 when none did
	OKP95Ms      int    `json:"okP95Ms,omitempty"`
	ToolsTried   int    `json:"toolsTried"`
	ToolsOK      int    `json:"toolsOk"`
	ToolsRefused int    `json:"toolsRefused"` // tools the policy doesn't call (they may change something)
	Turns        int    `json:"turns"`
	// Kept is the tools whose call from an earlier test was made again and answered, so the model
	// wasn't asked about them, and Left the ones it wasn't asked about because its last tests got
	// nothing from them. With both and no turns, no model was asked anything
	Kept       int   `json:"kept,omitempty"`
	Left       int   `json:"left,omitempty"`
	Builds     int   `json:"builds"`
	BuildFails int   `json:"buildFails"`
	WallMs     int64 `json:"wallMs"`

	// What the run cost, for cost per job: the model's time and tokens as its server counted them,
	// and the cells' time building and running the programs. The box's model is local, so the cost
	// is time and power, not a bill; tokens make it comparable with a hosted model's price.
	ModelMs      int64 `json:"modelMs"`
	PromptTokens int   `json:"promptTokens"`
	OutputTokens int   `json:"outputTokens"`
	CellMs       int64 `json:"cellMs"`

	PerTool []ToolResult `json:"perTool,omitempty"`

	// Withheld is an explore the box failed under (the model's server or a cell, before every
	// tool had answered), which is never written: it would put our failing on the server's
	// record. The harness tests the server again sooner. Not part of the format.
	Withheld string `json:"-"`
}

// ToolResult is what happened to one tool of the server in a run.
type ToolResult struct {
	Name     string `json:"name"`
	Refused  bool   `json:"refused,omitempty"`
	DryRun   bool   `json:"dryRun,omitempty"` // a change tool the lab called only in the dry run it declares
	Calls    int    `json:"calls"`
	OK       int    `json:"ok"`
	Errors   int    `json:"errors"`
	FirstOK  int    `json:"firstOk,omitempty"`  // which attempt first answered without an error, 0 for never
	Refusals int    `json:"refusals,omitempty"` // tries at a tool the lab doesn't call, which the model was told not to call
	MedianMs int    `json:"medianMs,omitempty"`
	Held     string `json:"held,omitempty"` // HeldKept or HeldLeft when the model wasn't asked about it, "" when it was
	New      bool   `json:"new,omitempty"`  // it wasn't on the list at the last test, or is called another way now
}

// Why a model wasn't asked about a tool in a run (Result.Kept, Result.Left).
const (
	HeldKept = "kept" // the call a model found in an earlier test was made again, and answered
	HeldLeft = "left" // the model's last tests got no answer from it: its last call was made once more
)

// ToolName is what a tool's name has to look like to be written into a Result. The name comes from
// the server under test, so it's the one string in a Result a stranger chose.
var ToolName = regexp.MustCompile(`^[A-Za-z0-9_.:/-]{1,96}$`)

// Journal writes all three. Safe for use by several goroutines.
type Journal struct {
	dir string
	now func() time.Time

	mu     sync.Mutex
	day    string
	f      *os.File
	seq    uint64
	places map[string]string // run → its folder under research/
}

// Open makes the folders under dir and returns a journal that appends to them.
func Open(dir string) (*Journal, error) {
	for _, d := range []string{"events", "research"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o750); err != nil {
			return nil, err
		}
	}
	return &Journal{dir: dir, now: time.Now}, nil
}

// Dir is the folder it writes in, the lab's state.
func (j *Journal) Dir() string { return j.dir }

// Event appends one event to today's file and syncs it, so the file is what happened even if the
// box loses power on the next line. fields is copied into the line beside t, seq, run and ev.
func (j *Journal) Event(run, ev string, fields map[string]any) {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := j.now().UTC()
	if day := now.Format("2006-01-02"); day != j.day || j.f == nil {
		if j.f != nil {
			j.f.Close()
		}
		path := filepath.Join(j.dir, "events", day+".ndjson")
		if err := MendTail(path); err != nil {
			fmt.Fprintln(os.Stderr, "journal:", err)
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
		if err != nil {
			fmt.Fprintln(os.Stderr, "journal:", err)
			return
		}
		j.f, j.day = f, day
	}
	j.seq++
	line := map[string]any{"t": now.Format(time.RFC3339Nano), "seq": j.seq, "run": run, "ev": ev}
	for k, v := range fields {
		if _, taken := line[k]; !taken {
			line[k] = v
		}
	}
	b, err := json.Marshal(line)
	if err != nil {
		b, _ = json.Marshal(map[string]any{"t": line["t"], "seq": j.seq, "run": run, "ev": ev, "journalError": err.Error()})
	}
	j.f.Write(append(b, '\n'))
	j.f.Sync()
}

// Folder is where a run's files go, under the state: research/<model>/<company>/<tool>/<run>, by
// model first so one model's work can be read, compared or deleted as a whole. A run with no model
// (connect only) goes under no-model, and one whose list didn't name a company under unknown. Each
// part is cut down to letters, digits, dots, dashes and underscores, so no name from a list or a
// setting can reach outside the folder.
func Folder(model, company, tool, run string) string {
	return filepath.Join("research", part(model, "no-model"), part(company, "unknown"), part(tool, "unknown"), part(run, "run"))
}

func part(s, empty string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
			b[i] = '-'
		}
	}
	out := strings.Trim(string(b), ".-")
	if out == "" || len(out) > 120 {
		return empty
	}
	return out
}

// Place says which folder a run's files go in (Folder). A run that wasn't placed goes under
// research/no-model/unknown/unknown/<run>.
func (j *Journal) Place(run, model, company, tool string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.places == nil {
		j.places = map[string]string{}
	}
	j.places[run] = Folder(model, company, tool, run)
}

// RunDir is the run's folder, under the state.
func (j *Journal) RunDir(run string) string {
	j.mu.Lock()
	rel, ok := j.places[run]
	j.mu.Unlock()
	if !ok {
		rel = Folder("", "", "", run)
	}
	return filepath.Join(j.dir, rel)
}

// Artifact keeps something too big for an event line in the run's folder. It stays on the box.
func (j *Journal) Artifact(run, name string, b []byte) {
	dir := j.RunDir(run)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return
	}
	os.WriteFile(filepath.Join(dir, filepath.Base(name)), b, 0o640)
}

// Result appends a finished run to results.ndjson.
func (j *Journal) Result(r Result) error {
	r.V = ResultVersion
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	path := filepath.Join(j.dir, "results.ndjson")
	if err := MendTail(path); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

// Results reads results.ndjson, the lines after the first skip, calling fn for each. It returns how
// many lines the file has. A line that isn't a Result is counted and skipped.
func Results(dir string, skip int, fn func(n int, line []byte, r Result)) (int, error) {
	f, err := os.Open(filepath.Join(dir, "results.ndjson"))
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	n := 0
	for sc.Scan() {
		n++
		if n <= skip {
			continue
		}
		var r Result
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.V == ResultVersion {
			fn(n, sc.Bytes(), r)
		}
	}
	return n, sc.Err()
}

// InboxModel is the model the lab has been told to use, from <state>/inbox/model, which
// `anchor-lab model use` writes: ok false when there's no such file (the -model flag and
// ANCHOR_LAB_MODEL then decide), and "" for connect only. The inbox is the group's to write, so
// switching the model needs no root and no restart: the harness reads it before each test.
func InboxModel(state string) (model string, ok bool) {
	b, err := os.ReadFile(filepath.Join(state, "inbox", "model"))
	if err != nil {
		return "", false
	}
	m := strings.TrimSpace(string(b))
	if m == "none" {
		m = ""
	}
	return m, true
}

// WriteInbox puts a file in <state>/inbox in one rename, readable by the harness whoever writes it.
func WriteInbox(state, name string, b []byte) error {
	inbox := filepath.Join(state, "inbox")
	tmp, err := os.CreateTemp(inbox, "."+name+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(inbox, filepath.Base(name)))
}

// BenchRequests are the models waiting to be benched, from <state>/inbox/bench-*.request, oldest
// first. `anchor-lab bench -model <name>` writes one when it can't run the bench itself, and the
// harness runs it as its own user between tests.
func BenchRequests(state string) (models []string, files []string) {
	return modelRequests(state, "bench-")
}

// EvalRequests are the models waiting to be evaluated, from <state>/inbox/eval-*.request, oldest
// first, the same way.
func EvalRequests(state string) (models []string, files []string) {
	return modelRequests(state, "eval-")
}

// DecideRequests are the decision models waiting to be put through the ask set, from
// <state>/inbox/decide-*.request, oldest first, the same way.
func DecideRequests(state string) (models []string, files []string) {
	return modelRequests(state, "decide-")
}

func modelRequests(state, prefix string) (models []string, files []string) {
	paths, _ := filepath.Glob(filepath.Join(state, "inbox", prefix+"*.request"))
	type req struct {
		path, model string
		at          int64
	}
	var rs []req
	for _, p := range paths {
		model, at, ok := readRequest(p)
		if !ok {
			continue
		}
		rs = append(rs, req{p, model, at})
	}
	sort.SliceStable(rs, func(i, j int) bool {
		if rs[i].at != rs[j].at {
			return rs[i].at < rs[j].at
		}
		return rs[i].path < rs[j].path
	})
	for _, r := range rs {
		models, files = append(models, r.model), append(files, r.path)
	}
	return models, files
}

// readRequest reads a model request: the first line is the model; the second, when it's there, is
// when it was asked for in nanoseconds (queueModel). A file's own time is only as fine as the
// filesystem's clock tick, so requests made a few milliseconds apart would tie and run in name
// order. A third line, when there is one, is the mode or the set.
func readRequest(path string) (model string, at int64, ok bool) {
	b, err := os.ReadFile(path)
	fi, err2 := os.Stat(path)
	if err != nil || err2 != nil || len(b) > 4<<10 {
		return "", 0, false
	}
	model, rest, _ := strings.Cut(string(b), "\n")
	stamp, _, _ := strings.Cut(rest, "\n")
	at = fi.ModTime().UnixNano()
	if n, err := strconv.ParseInt(strings.TrimSpace(stamp), 10, 64); err == nil && n > 0 {
		at = n
	}
	return strings.TrimSpace(model), at, true
}

// RequestAt is when a bench, evaluation or skip request was asked for, in nanoseconds, or 0 when
// the file can't be read (it's gone).
func RequestAt(path string) int64 {
	_, at, ok := readRequest(path)
	if !ok {
		return 0
	}
	return at
}

// QueueSkip asks the harness to skip a model: to drop its evaluation or bench in progress, and the
// ones waiting in the inbox, that were asked for before the skip. One asked for after it runs as
// usual. A skip request in the inbox, named and written like the others (queueModel), except that
// asking again moves its time on to now.
func QueueSkip(state, model string) error {
	name := filepath.Base(skipName(model))
	return WriteInbox(state, name, []byte(model+"\n"+strconv.FormatInt(time.Now().UnixNano(), 10)+"\n"))
}

func skipName(model string) string {
	return "skip-" + strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			return r
		}
		return '-'
	}, model) + ".request"
}

// SkipRequests are the skips waiting: for each model, the latest time a skip was asked for, and
// every skip request's file.
func SkipRequests(state string) (asked map[string]int64, files []string) {
	models, files := modelRequests(state, "skip-")
	asked = map[string]int64{}
	for i, m := range models {
		if at := RequestAt(files[i]); at > asked[m] {
			asked[m] = at
		}
	}
	return asked, files
}

// SkipAsked says whether a skip of model was asked for at or after `since` (nanoseconds).
func SkipAsked(state, model string, since int64) bool {
	asked, _ := SkipRequests(state)
	at, ok := asked[model]
	return ok && at >= since
}

// DoneSkip removes the skip requests for model, once the harness has acted on them.
func DoneSkip(state, model string) {
	models, files := modelRequests(state, "skip-")
	for i, m := range models {
		if m == model {
			os.Remove(files[i])
		}
	}
}

// ExportVersion is the first line of an export: the format, then the line the next ask starts after.
const ExportVersion = "anchor-lab-export/1"

// ExportNamedVersion is the same with a third field, the file the lines come from (ExportNamed).
const ExportNamedVersion = "anchor-lab-export/2"

// Export writes results.ndjson from the line after `after`: a first line "anchor-lab-export/1 N",
// then the lines as they are in the file. N is the line the next ask should start after. At most
// max lines are sent when max is above 0, and N then stops at the last one sent. A last line with
// no newline yet is being written and waits for the next ask. N below after means the file is
// shorter than the asker thinks, and it should start again from 0.
func Export(dir string, after, max int, w io.Writer) error { return export(dir, after, max, w, false) }

// ExportNamed is Export with the file named: a first line "anchor-lab-export/2 N F", where F is
// the first 16 hex digits of the SHA-256 of the file's first whole line, "-" while it has none. The
// harness only ever appends, so F stays the same for the life of the file; a file started again
// (a box set up afresh) has a new first line and a new F. A count alone can't tell: a new file that
// has already grown past where the site read up to looks like the old one, and its first lines
// would be skipped (Anchor Terminal's docs/design/state-machines.md, LabCursor).
func ExportNamed(dir string, after, max int, w io.Writer) error {
	return export(dir, after, max, w, true)
}

func export(dir string, after, max int, w io.Writer, named bool) error {
	head := func(n int, file string) string {
		if named {
			return fmt.Sprintf("%s %d %s\n", ExportNamedVersion, n, file)
		}
		return fmt.Sprintf("%s %d\n", ExportVersion, n)
	}
	f, err := os.Open(filepath.Join(dir, "results.ndjson"))
	if os.IsNotExist(err) {
		_, err = io.WriteString(w, head(0, "-"))
		return err
	}
	if err != nil {
		return err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64<<10)
	var lines [][]byte
	n := 0
	file := "-"
	for {
		line, err := br.ReadBytes('\n')
		if err != nil { // io.EOF, with or without a half-written line
			break
		}
		n++
		if n == 1 {
			sum := sha256.Sum256(line)
			file = hex.EncodeToString(sum[:8])
		}
		if n > after {
			lines = append(lines, line)
			if max > 0 && len(lines) == max {
				break
			}
		}
	}
	bw := bufio.NewWriter(w)
	bw.WriteString(head(n, file))
	for _, l := range lines {
		bw.Write(l)
	}
	return bw.Flush()
}

// RetestRequest is a list of servers to test again with one model, from
// <state>/inbox/retest-*.request: the model on the first line, a slug a line after it.
// `anchor-lab retest` writes them, and the harness runs them between tests, oldest first.
type RetestRequest struct {
	Model string
	Slugs []string
	File  string
}

// RetestRequests are the retests waiting, oldest first.
func RetestRequests(state string) []RetestRequest {
	paths, _ := filepath.Glob(filepath.Join(state, "inbox", "retest-*.request"))
	type req struct {
		RetestRequest
		at time.Time
	}
	var rs []req
	for _, p := range paths {
		b, err := os.ReadFile(p)
		fi, err2 := os.Stat(p)
		if err != nil || err2 != nil || len(b) > 64<<10 {
			continue
		}
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		r := req{RetestRequest{Model: strings.TrimSpace(lines[0]), File: p}, fi.ModTime()}
		for _, l := range lines[1:] {
			if l = strings.TrimSpace(l); l != "" {
				r.Slugs = append(r.Slugs, l)
			}
		}
		rs = append(rs, r)
	}
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].at.Before(rs[j].at) })
	out := make([]RetestRequest, len(rs))
	for i, r := range rs {
		out[i] = r.RetestRequest
	}
	return out
}

// KeyFile is where the sealed key for a listing waits: <state>/inbox/keys/<slug>.json. The site's
// command puts it there (package stats); only the harness, which holds the box's key, can open it.
func KeyFile(state, slug string) string {
	return filepath.Join(state, "inbox", "keys", filepath.Base(slug)+".json")
}

// QueueRetest asks the harness to test servers again with a model: a retest request in the inbox.
// slugs ["*"] is every server on the list.
func QueueRetest(state, model string, slugs []string) error {
	body := model + "\n" + strings.Join(slugs, "\n") + "\n"
	return WriteInbox(state, "retest-"+strconv.FormatInt(time.Now().UnixNano(), 10)+".request", []byte(body))
}

// QueueBench asks the harness to bench a model: a bench request in the inbox.
func QueueBench(state, model string) error { return queueModel(state, "bench-", model) }

// QueueDecide asks the harness to put a decision model through the ask set: a decide request in the
// inbox.
func QueueDecide(state, model string) error { return queueModel(state, "decide-", model) }

// QueueEval asks the harness to evaluate a model: an eval request in the inbox.
func QueueEval(state, model string) error { return queueModel(state, "eval-", model) }

// QueueEvalCode asks for an evaluation in code mode, which isn't the Lab score: its request has a
// name of its own, so it waits beside an either-mode one for the same model, and says code on its
// third line.
func QueueEvalCode(state, model string) error { return queueModel(state, "eval-code-", model, "code") }

// QueueEvalHard asks for an evaluation on the hard set, which isn't the Lab score either: a name of
// its own again, and hard on its third line. It runs in either mode.
func QueueEvalHard(state, model string) error { return queueModel(state, "eval-hard-", model, "hard") }

// EvalSet is the set an evaluation request asks for: hard when its third line says so, and
// otherwise normal.
func EvalSet(file string) string {
	b, err := os.ReadFile(file)
	if err != nil {
		return "normal"
	}
	lines := strings.SplitN(string(b), "\n", 4)
	if len(lines) >= 3 && strings.TrimSpace(lines[2]) == "hard" {
		return "hard"
	}
	return "normal"
}

// EvalMode is the mode an evaluation request asks for: code when its third line says so, and
// otherwise either, the Lab score's.
func EvalMode(file string) string {
	b, err := os.ReadFile(file)
	if err != nil {
		return "either"
	}
	lines := strings.SplitN(string(b), "\n", 4)
	if len(lines) >= 3 && strings.TrimSpace(lines[2]) == "code" {
		return "code"
	}
	return "either"
}

// QueueEvalForced asks for an evaluation of a model even if the lab found it too slow to test
// (eval.SlowQuestion): "force" on the request's third line, which reads as the normal set in
// either mode, the Lab score's. A request already waiting keeps its place and gains the force.
func QueueEvalForced(state, model string) error {
	name := "eval-" + strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			return r
		}
		return '-'
	}, model) + ".request"
	stamp := strconv.FormatInt(time.Now().UnixNano(), 10)
	if m, at, ok := readRequest(filepath.Join(state, "inbox", name)); ok && m == model {
		stamp = strconv.FormatInt(at, 10)
	}
	return WriteInbox(state, name, []byte(model+"\n"+stamp+"\nforce\n"))
}

// EvalForced says whether an evaluation request asks to run even for a model found too slow.
func EvalForced(file string) bool {
	b, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	lines := strings.Split(string(b), "\n")
	for i := 2; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "force" {
			return true
		}
	}
	return false
}

func queueModel(state, prefix, model string, extra ...string) error {
	name := prefix + strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			return r
		}
		return '-'
	}, model) + ".request"
	// a model already waiting keeps its place: asking again doesn't send it to the back
	if b, err := os.ReadFile(filepath.Join(state, "inbox", name)); err == nil {
		if first, _, _ := strings.Cut(string(b), "\n"); strings.TrimSpace(first) == model {
			return nil
		}
	}
	body := model + "\n" + strconv.FormatInt(time.Now().UnixNano(), 10) + "\n"
	for _, e := range extra {
		body += e + "\n"
	}
	return WriteInbox(state, name, []byte(body))
}

// FailedWith is the servers whose latest explore with this model came out failure or partial.
func FailedWith(state, model string) []string {
	type latest struct {
		at      time.Time
		outcome string
	}
	by := map[string]latest{}
	Results(state, 0, func(_ int, _ []byte, r Result) {
		if r.Task != "explore" || r.Model != model {
			return
		}
		if l, ok := by[r.Slug]; !ok || r.Ended.After(l.at) {
			by[r.Slug] = latest{r.Ended, r.Outcome}
		}
	})
	var out []string
	for s, l := range by {
		if l.outcome == "failure" || l.outcome == "partial" {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// MaxPause is the longest a pause may ask for: a lab paused and forgotten would stop for ever.
const MaxPause = 24 * time.Hour

// Pause asks the harness to stop working until a time: <state>/inbox/pause, holding it. It
// finishes the test or the question in progress, then waits, and goes on by itself at that time.
func Pause(state string, until time.Time) error {
	return WriteInbox(state, "pause", []byte(until.UTC().Format(time.RFC3339)+"\n"))
}

// Resume ends a pause now.
func Resume(state string) error {
	if err := os.Remove(filepath.Join(state, "inbox", "pause")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// PauseUnlessPaused is Pause for a deploy: a pause that holds already is somebody's own, so it
// stays as it is. It says when the pause that now holds ends, and whether this call set it.
func PauseUnlessPaused(state string, until time.Time) (holds time.Time, set bool, err error) {
	if was, ok := PausedUntil(state, time.Now()); ok {
		return was, false, nil
	}
	until = until.UTC().Truncate(time.Second) // as the file has it, for ResumeOnly
	return until, true, Pause(state, until)
}

// ResumeOnly ends the pause that ends at until, and no other: one somebody set since stays. It says
// when that one ends, zero when nothing holds any more.
func ResumeOnly(state string, until time.Time) (still time.Time, err error) {
	if now, ok := PausedUntil(state, time.Now()); ok && !now.Equal(until) {
		return now, nil
	}
	return time.Time{}, Resume(state)
}

// PausedUntil is when the pause in the inbox ends, if one holds now. A time past, one further off
// than a pause may ask for, or a file that isn't a time is no pause: the lab works.
func PausedUntil(state string, now time.Time) (time.Time, bool) {
	b, err := os.ReadFile(filepath.Join(state, "inbox", "pause"))
	if err != nil {
		return time.Time{}, false
	}
	until, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	if err != nil || !until.After(now) || until.Sub(now) > MaxPause+time.Minute {
		return time.Time{}, false
	}
	return until.UTC(), true
}

// MendTail ends a file's last line when a stop in the middle of a write left it cut short, so the
// next line appended starts on a line of its own. Without it the next line is joined to the
// broken one and lost with it on the next read. The broken line stays, as a line on its own
// that readers skip, so a reader that counts lines (Results) keeps its place. A file that
// doesn't exist, is empty or already ends a line is left alone.
func MendTail(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return err
	}
	last := make([]byte, 1)
	if _, err := f.ReadAt(last, st.Size()-1); err != nil {
		return err
	}
	if last[0] == '\n' {
		return nil
	}
	// appended, not written at the size read: another writer may have added to the file since
	a, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer a.Close()
	if _, err := a.Write([]byte{'\n'}); err != nil {
		return err
	}
	return a.Sync()
}

// AppendLine appends one line to a file of lines, made if it's missing: the last line mended
// first (MendTail), and the file synced, so a score written is a score kept.
func AppendLine(path string, line []byte) error {
	if err := MendTail(path); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return err
	}
	return f.Sync()
}
