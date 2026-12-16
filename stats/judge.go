package stats

// The site asks the lab about a picture (DESIGN.md, "The lab judges a picture for the site").
//
// POST /v1/judge is on the stats service, so it's behind the same three walls as the numbers and
// the commands, and it is signed the way a command is, with the same secret: over the request's
// version, the time and the body. A request more than a minute from the box's clock, or one seen
// before, is refused. This service never decodes the picture. It reads the header for its size,
// hands the bytes to the judge's model server on this machine (package judge), and reads back how
// much weight the model put on yes and on no. The answer is signed like every answer the box
// gives: numbers and words from fixed lists.
//
// One picture is judged at a time. The model runs on the processor, apart from the lab's models on
// the GPU, so judging doesn't unload the model an evaluation is using.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/Anchor-Terminal/anchorlab/judge"
)

// JudgeStatusVersion names the answer to GET /v1/judge.
const JudgeStatusVersion = "anchor-lab-judge-status/1"

// StreamVersion names the answer to a picture sent with "stream": true, in its
// X-Anchor-Lab-Stream header. It's lines of JSON, one at a time as they happen:
//
//	{"rule":"sexual","yes":false,"ms":812}   a rule's answer, as the model gives it (judge.Answer)
//	{"end":{...}}                            the verdict, or the error that ended it with its status
//	{"sig":"<hex>","time":<unix>}             SignAnswer over every byte before this line
//
// Nothing is to be acted on before the signature: the lines before it are for showing a person
// how far the judge has got. A request refused before judging starts (its signature, its picture,
// a busy box) is answered whole, as one without stream is.
const StreamVersion = "anchor-lab-judge-stream/1"

// How long a picture waits for the one before it, and how long judging one may take.
const (
	judgeWait  = 20 * time.Second
	judgeLimit = 3 * time.Minute
)

// JudgeStatus is whether the box can judge a picture now, and by which policies. When it can't,
// the rest is there to say why without anyone logging in to the box: how the model server is,
// why the last picture got no verdict, and what the installer found when it set the judge up.
// Numbers and words from fixed lists, like everything the box says.
type JudgeStatus struct {
	V        string      `json:"v"`
	Up       bool        `json:"up"`
	State    string      `json:"state"` // up, loading or down
	Model    string      `json:"model"`
	Policies []string    `json:"policies"`        // each with its version, such as logo/1
	Last     *JudgeMiss  `json:"last,omitempty"`  // the latest picture that got no verdict, since this service started
	Setup    *JudgeSetup `json:"setup,omitempty"` // what models/install.sh wrote down, when it has
}

// JudgeMiss is one picture that got no verdict: when, which of judge's fixed words for why, and
// the model server's HTTP status when it gave one.
type JudgeMiss struct {
	At   time.Time `json:"at"`
	Why  string    `json:"why"`
	HTTP int       `json:"http,omitempty"`
}

// JudgeSetupVersion names the file models/install.sh leaves for this service to read.
const JudgeSetupVersion = "anchor-lab-judge-setup/1"

// JudgeSetup is what the installer found when it last set the judge up: whether the model's files
// were there, which llama.cpp is installed, and how systemd said the judge's service was a little
// after it was started. It's the installer's word, read from a file and checked field by field:
// this service can't ask systemd anything itself.
type JudgeSetup struct {
	V        string    `json:"v"`
	At       time.Time `json:"at"`
	Model    bool      `json:"model"`              // the model's two files are downloaded and checked
	Llama    int       `json:"llama,omitempty"`    // llama.cpp's build number
	Commit   string    `json:"commit,omitempty"`   // and its commit
	Unit     string    `json:"unit,omitempty"`     // systemd's ActiveState for llama-judge.service: active, activating, failed
	Sub      string    `json:"sub,omitempty"`      // its SubState: running, auto-restart
	Result   string    `json:"result,omitempty"`   // its Result: success, exit-code, signal, oom-kill
	Status   int       `json:"status,omitempty"`   // what the server exited with, when it did
	Restarts int       `json:"restarts,omitempty"` // how many times systemd has started it again
	Health   string    `json:"health,omitempty"`   // up, loading or down, when the installer stopped waiting
}

var (
	setupWord   = regexp.MustCompile(`^[a-z][a-z-]{0,23}$`)
	setupCommit = regexp.MustCompile(`^[0-9a-f]{4,40}$`)
)

// ReadJudgeSetup reads the installer's file. A field that isn't what it should be is left out,
// and a file that isn't the installer's is no setup at all.
func ReadJudgeSetup(path string) *JudgeSetup {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4<<10))
	var s JudgeSetup
	if err != nil || json.Unmarshal(b, &s) != nil || s.V != JudgeSetupVersion || s.At.IsZero() {
		return nil
	}
	out := &JudgeSetup{V: s.V, At: s.At.UTC(), Model: s.Model}
	if s.Llama > 0 && s.Llama < 1e9 {
		out.Llama = s.Llama
	}
	if setupCommit.MatchString(s.Commit) {
		out.Commit = s.Commit
	}
	for _, w := range []struct{ from, to *string }{{&s.Unit, &out.Unit}, {&s.Sub, &out.Sub}, {&s.Result, &out.Result}} {
		if setupWord.MatchString(*w.from) {
			*w.to = *w.from
		}
	}
	if s.Status >= 0 && s.Status < 256 {
		out.Status = s.Status
	}
	if s.Restarts >= 0 && s.Restarts < 1e9 {
		out.Restarts = s.Restarts
	}
	if s.Health == "up" || s.Health == "loading" || s.Health == "down" {
		out.Health = s.Health
	}
	return out
}

// Judging is what the stats service needs of the judge: a way to ask, and how it is.
type Judging struct {
	Ask   judge.Asker
	Up    func(context.Context) bool
	State func(context.Context) string // up, loading or down; Up is asked when this is nil
	Setup string                       // the installer's file (JudgeSetup), "" for none
}

// SignJudge is the signature the site sends with a picture, in X-Anchor-Lab-Signature, beside its
// time in X-Anchor-Lab-Time (Unix seconds).
func SignJudge(secret []byte, unix int64, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(judge.RequestVersion + "\n" + strconv.FormatInt(unix, 10) + "\n"))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func (sv *Server) judgeAnswer(w http.ResponseWriter, code int, v any) {
	b, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	sv.signAnswer(w, "/v1/judge", b)
	w.WriteHeader(code)
	w.Write(b)
}

// judge answers GET and POST /v1/judge. Its errors are fixed sentences.
func (sv *Server) judge(w http.ResponseWriter, r *http.Request) {
	if len(sv.Secret) < 32 || sv.Judge == nil {
		http.NotFound(w, r) // off until install.sh has made the secret and the judge is set up
		return
	}
	no := func(code int, why string) { sv.judgeAnswer(w, code, map[string]string{"error": why}) }
	if r.Method == http.MethodGet {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		st := JudgeStatus{V: JudgeStatusVersion, State: "down", Model: judge.Model, Setup: ReadJudgeSetup(sv.Judge.Setup)}
		switch {
		case sv.Judge.State != nil:
			if s := sv.Judge.State(ctx); s == "up" || s == "loading" {
				st.State = s
			}
		case sv.Judge.Up != nil && sv.Judge.Up(ctx):
			st.State = "up"
		}
		st.Up = st.State == "up"
		sv.missMu.Lock()
		if sv.miss != nil {
			m := *sv.miss
			st.Last = &m
		}
		sv.missMu.Unlock()
		for _, p := range judge.Policies {
			st.Policies = append(st.Policies, p.Name)
		}
		sort.Strings(st.Policies)
		sv.judgeAnswer(w, http.StatusOK, st)
		return
	}
	// a picture that gets no verdict is told why in a fixed sentence and one fixed word, and the
	// latest is kept for whoever asks how the judge is
	silent := func(sentence, why string, status int) {
		sv.missMu.Lock()
		sv.miss = &JudgeMiss{At: time.Now().UTC().Truncate(time.Second), Why: why, HTTP: status}
		sv.missMu.Unlock()
		body := map[string]any{"error": sentence, "why": why}
		if status > 0 {
			body["http"] = status
		}
		sv.judgeAnswer(w, http.StatusServiceUnavailable, body)
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, judge.MaxBody+1))
	if err != nil || len(body) > judge.MaxBody {
		no(http.StatusRequestEntityTooLarge, "too big")
		return
	}
	now := time.Now()
	unix, err := strconv.ParseInt(r.Header.Get("X-Anchor-Lab-Time"), 10, 64)
	if err != nil || now.Sub(time.Unix(unix, 0)).Abs() > commandSkew {
		no(http.StatusUnauthorized, "the time is missing or more than a minute out")
		return
	}
	sig := r.Header.Get("X-Anchor-Lab-Signature")
	if !sigEqual(sig, SignJudge(sv.Secret, unix, body)) {
		no(http.StatusUnauthorized, "not signed with the lab's secret")
		return
	}
	if !sv.replays.once(sig, now) {
		no(http.StatusConflict, "this picture was sent before")
		return
	}
	var req judge.Request
	if json.Unmarshal(body, &req) != nil {
		no(http.StatusBadRequest, judge.ErrRequest.Error())
		return
	}
	if _, _, _, err := judge.Check(req); err != nil {
		no(http.StatusBadRequest, err.Error())
		return
	}
	// one at a time: the next waits a little for the one before it, and is told to come back
	sv.judgeOnce.Do(func() { sv.judging = make(chan struct{}, 1) })
	wait := time.NewTimer(judgeWait)
	defer wait.Stop()
	select {
	case sv.judging <- struct{}{}:
		defer func() { <-sv.judging }()
	case <-wait.C:
		silent("busy with another picture", judge.WhyBusy, 0)
		return
	case <-r.Context().Done():
		return
	}
	// judging takes longer than the service's other answers: this one answer may take its time
	rc := http.NewResponseController(w)
	rc.SetWriteDeadline(time.Now().Add(judgeLimit + 10*time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), judgeLimit)
	defer cancel()
	if req.Stream && len(sv.Secret) >= 32 {
		sv.judgeStream(ctx, w, rc, r, req)
		return
	}
	v, err := judge.Judge(ctx, sv.Judge.Ask, req)
	if err != nil {
		if !errors.Is(err, judge.ErrModel) && !errors.Is(err, judge.ErrAnswer) {
			no(http.StatusBadRequest, err.Error())
			return
		}
		if !req.Test {
			sv.counts().Note(nil, time.Now()) // asked about, and no verdict
		}
		why, status := judge.Why(err)
		// to the service's log: which picture, and which way the model didn't answer
		fmt.Fprintf(os.Stderr, "no verdict on %s for %s: %v\n", req.ID, r.RemoteAddr, err)
		silent(err.Error(), why, status)
		return
	}
	if !req.Test { // a picture sent to try the judge isn't one it judged for anyone
		sv.counts().Note(&v, time.Now())
	}
	// to the service's log (journald): the site's name for the picture and the verdict, nothing of the picture
	fmt.Fprintf(os.Stderr, "judged %s for %s: %s\n", v.ID, r.RemoteAddr, v)
	sv.judgeAnswer(w, http.StatusOK, v)
}

// judgeStream judges a picture and sends each rule's answer as the model gives it, then the
// verdict, then the signature over all of it (StreamVersion). It's counted and logged as a whole
// answer is.
func (sv *Server) judgeStream(ctx context.Context, w http.ResponseWriter, rc *http.ResponseController, r *http.Request, req judge.Request) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Anchor-Lab-Stream", StreamVersion)
	w.WriteHeader(http.StatusOK)
	var sent bytes.Buffer
	line := func(v any) {
		b, _ := json.Marshal(v)
		b = append(b, '\n')
		sent.Write(b)
		w.Write(b)
		rc.Flush()
	}
	sign := func() {
		now := time.Now().Unix()
		line(map[string]any{"sig": SignAnswer(sv.Secret, now, "/v1/judge", sent.Bytes()), "time": now})
	}
	v, err := judge.JudgeEach(ctx, sv.Judge.Ask, req, func(a judge.Answer) { line(a) })
	if err != nil {
		end := map[string]any{"error": err.Error(), "status": http.StatusBadRequest}
		if errors.Is(err, judge.ErrModel) || errors.Is(err, judge.ErrAnswer) {
			if !req.Test {
				sv.counts().Note(nil, time.Now())
			}
			why, status := judge.Why(err)
			sv.missMu.Lock()
			sv.miss = &JudgeMiss{At: time.Now().UTC().Truncate(time.Second), Why: why, HTTP: status}
			sv.missMu.Unlock()
			end["status"], end["why"] = http.StatusServiceUnavailable, why
			if status > 0 {
				end["http"] = status
			}
			fmt.Fprintf(os.Stderr, "no verdict on %s for %s: %v\n", req.ID, r.RemoteAddr, err)
		}
		line(map[string]any{"end": end})
		sign()
		return
	}
	if !req.Test {
		sv.counts().Note(&v, time.Now())
	}
	fmt.Fprintf(os.Stderr, "judged %s for %s: %s\n", v.ID, r.RemoteAddr, v)
	line(map[string]any{"end": v})
	sign()
}

// counts is the count of pictures judged: the one the service was started with, or one kept in
// memory from now.
func (sv *Server) counts() *JudgedLedger {
	sv.countOnce.Do(func() {
		if sv.Counts == nil {
			sv.Counts = OpenJudged("", time.Now())
		}
	})
	return sv.Counts
}
