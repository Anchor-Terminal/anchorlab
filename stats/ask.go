package stats

// The site asks the lab's decision model about a text (DESIGN.md, "The lab answers questions about
// a text for the site").
//
// POST /v1/ask is on the stats service, behind the same three walls as the rest, and signed the
// way a picture for the judge is, but with a secret of its own (AskSecret): the part of the site
// that answers the public holds that one, and it signs nothing else. The text is never logged and
// never written down.
//
// One request is answered at a time and a few may wait, so a rush of them is told to come back
// instead of piling up on the GPU.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/Anchor-Terminal/anchorlab/ask"
	"github.com/Anchor-Terminal/anchorlab/judge"
)

// AskStatusVersion names the answer to GET /v1/ask.
const AskStatusVersion = "anchor-lab-ask-status/1"

// How many requests may be in hand, the one being answered included, how long one waits for the
// ones before it, and how long answering one may take.
const (
	askQueue = 4
	askWait  = 20 * time.Second
	askLimit = 30 * time.Second
)

// Asking is what the stats service needs of the decision model: a way to ask, how it is, and what
// the service keeps about it.
type Asking struct {
	Ask   ask.Asker
	State func(context.Context) string // up, loading or down

	once sync.Once
	hand chan struct{} // a place for each request in hand
	turn chan struct{} // the one being answered

	mu    sync.Mutex
	model string     // the one that last answered
	miss  *JudgeMiss // the latest request that got no answer
}

// AskStatus is whether the box can answer now, and by which model once it has answered.
type AskStatus struct {
	V     string     `json:"v"`
	Up    bool       `json:"up"`
	State string     `json:"state"` // up, loading or down
	Model string     `json:"model,omitempty"`
	Last  *JudgeMiss `json:"last,omitempty"` // the latest request that got no answer, since this service started
}

// AskSecret is the secret questions are signed with, worked out from the command secret. It only
// goes one way: whoever holds this one can ask, and can't sign a command or a picture. The site
// works out the same, so there's no second secret to carry between the machines.
func AskSecret(command []byte) []byte {
	m := hmac.New(sha256.New, command)
	m.Write([]byte("anchor-lab-ask-secret/1"))
	return []byte(hex.EncodeToString(m.Sum(nil)))
}

// SignAsk is the signature the site sends with a request, in X-Anchor-Lab-Signature, beside its
// time in X-Anchor-Lab-Time (Unix seconds). The secret is AskSecret's.
func SignAsk(secret []byte, unix int64, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(ask.RequestVersion + "\n" + strconv.FormatInt(unix, 10) + "\n"))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// ask answers GET and POST /v1/ask. Its errors are fixed sentences.
func (sv *Server) ask(w http.ResponseWriter, r *http.Request) {
	a := sv.Ask
	if len(sv.Secret) < 32 || a == nil {
		http.NotFound(w, r)
		return
	}
	a.once.Do(func() { a.hand, a.turn = make(chan struct{}, askQueue), make(chan struct{}, 1) })
	secret := AskSecret(sv.Secret)
	reply := func(code int, v any) {
		b, _ := json.Marshal(v)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		signWith(w, secret, "/v1/ask", b)
		w.WriteHeader(code)
		w.Write(b)
	}
	no := func(code int, why string) { reply(code, map[string]string{"error": why}) }
	silent := func(sentence, why string, status int) {
		a.mu.Lock()
		a.miss = &JudgeMiss{At: time.Now().UTC().Truncate(time.Second), Why: why, HTTP: status}
		a.mu.Unlock()
		body := map[string]any{"error": sentence, "why": why}
		if status > 0 {
			body["http"] = status
		}
		reply(http.StatusServiceUnavailable, body)
	}
	switch r.Method {
	case http.MethodGet:
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		st := AskStatus{V: AskStatusVersion, State: "down"}
		if a.State != nil {
			if s := a.State(ctx); s == "up" || s == "loading" {
				st.State = s
			}
		}
		st.Up = st.State == "up"
		a.mu.Lock()
		st.Model = a.model
		if a.miss != nil {
			m := *a.miss
			st.Last = &m
		}
		a.mu.Unlock()
		reply(http.StatusOK, st)
		return
	case http.MethodPost:
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, ask.MaxBody+1))
	if err != nil || len(body) > ask.MaxBody {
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
	if !sigEqual(sig, SignAsk(secret, unix, body)) {
		no(http.StatusUnauthorized, "not signed with the lab's secret for questions")
		return
	}
	if !sv.replays.once(sig, now) {
		no(http.StatusConflict, "this was sent before")
		return
	}
	var req ask.Request
	if json.Unmarshal(body, &req) != nil {
		no(http.StatusBadRequest, ask.ErrRequest.Error())
		return
	}
	if _, err := ask.Check(req); err != nil {
		no(http.StatusBadRequest, err.Error())
		return
	}
	select {
	case a.hand <- struct{}{}:
		defer func() { <-a.hand }()
	default:
		silent(ask.Busy, judge.WhyBusy, 0)
		return
	}
	// waiting and answering can take longer than the service's other answers may
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(askWait + askLimit + 10*time.Second))
	wait := time.NewTimer(askWait)
	defer wait.Stop()
	select {
	case a.turn <- struct{}{}:
		defer func() { <-a.turn }()
	case <-wait.C:
		silent(ask.Busy, judge.WhyBusy, 0)
		return
	case <-r.Context().Done():
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), askLimit)
	defer cancel()
	got, err := ask.Ask(ctx, a.Ask, req)
	if err != nil {
		if r.Context().Err() != nil {
			return // whoever asked has gone: that says nothing about the model
		}
		why, status, sentence := ask.Why(err)
		fmt.Fprintf(os.Stderr, "no answer to %s for %s: %s\n", req.ID, r.RemoteAddr, why)
		silent(sentence, why, status)
		return
	}
	a.mu.Lock()
	a.model = got.Model
	a.mu.Unlock()
	// to the service's log: the site's name for the request and the time, nothing of what was asked
	fmt.Fprintf(os.Stderr, "answered %s for %s\n", got, r.RemoteAddr)
	reply(http.StatusOK, got)
}
