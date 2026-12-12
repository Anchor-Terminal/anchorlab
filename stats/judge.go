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
	"sort"
	"strconv"
	"time"

	"github.com/Anchor-Terminal/anchorlab/judge"
)

// JudgeStatusVersion names the answer to GET /v1/judge.
const JudgeStatusVersion = "anchor-lab-judge-status/1"

// How long a picture waits for the one before it, and how long judging one may take.
const (
	judgeWait  = 20 * time.Second
	judgeLimit = 3 * time.Minute
)

// JudgeStatus is whether the box can judge a picture now, and by which policies.
type JudgeStatus struct {
	V        string   `json:"v"`
	Up       bool     `json:"up"`
	Model    string   `json:"model"`
	Policies []string `json:"policies"` // each with its version, such as logo/1
}

// Judging is what the stats service needs of the judge: a way to ask, and whether it's there.
type Judging struct {
	Ask judge.Asker
	Up  func(context.Context) bool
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
		st := JudgeStatus{V: JudgeStatusVersion, Up: sv.Judge.Up != nil && sv.Judge.Up(ctx), Model: judge.Model}
		for _, p := range judge.Policies {
			st.Policies = append(st.Policies, p.Name)
		}
		sort.Strings(st.Policies)
		sv.judgeAnswer(w, http.StatusOK, st)
		return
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
		no(http.StatusServiceUnavailable, "busy with another picture")
		return
	case <-r.Context().Done():
		return
	}
	// judging takes longer than the service's other answers: this one answer may take its time
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(judgeLimit + 10*time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), judgeLimit)
	defer cancel()
	v, err := judge.Judge(ctx, sv.Judge.Ask, req)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, judge.ErrModel) || errors.Is(err, judge.ErrAnswer) {
			code = http.StatusServiceUnavailable
		}
		if code == http.StatusServiceUnavailable {
			sv.counts().Note(nil, time.Now()) // asked about, and no verdict
		}
		no(code, err.Error())
		return
	}
	sv.counts().Note(&v, time.Now())
	// to the service's log (journald): the site's name for the picture and the verdict, nothing of the picture
	fmt.Fprintf(os.Stderr, "judged %s for %s: %s\n", v.ID, r.RemoteAddr, v)
	sv.judgeAnswer(w, http.StatusOK, v)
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
