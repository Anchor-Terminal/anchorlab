package stats

// The site asks for paragraphs about its listings and takes the ones that are written (package prose;
// DESIGN.md, "The lab writes what a listing is, from the site's facts").
//
// POST /v1/write leaves the site's list in the inbox, in place of the one before. It's signed as a command
// is, with a version of its own so neither can be sent as the other. GET /v1/write answers what has been
// written lately and how many are waiting. This service only carries them: the harness asks the model.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Anchor-Terminal/anchorlab/prose"
)

// SignWrite is the signature the site sends with its list, over the version, the time and the body.
func SignWrite(secret []byte, unix int64, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(prose.RequestVersion + "\n" + strconv.FormatInt(unix, 10) + "\n"))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// write answers GET and POST /v1/write. Its errors are fixed sentences.
func (sv *Server) write(w http.ResponseWriter, r *http.Request) {
	if len(sv.Secret) < 32 {
		http.NotFound(w, r)
		return
	}
	reply := func(code int, v any) {
		b, _ := json.Marshal(v)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		sv.signAnswer(w, "/v1/write", b)
		w.WriteHeader(code)
		w.Write(b)
	}
	no := func(code int, why string) { reply(code, map[string]string{"error": why}) }
	st := sv.Config.State
	switch r.Method {
	case http.MethodGet:
		done := prose.Load(st)
		if done == nil {
			done = []prose.Done{}
		}
		_, waiting := prose.Waiting(st)
		reply(http.StatusOK, prose.Written{V: prose.WrittenVersion, At: time.Now().UTC().Truncate(time.Second), Waiting: len(waiting), Voices: true, Done: done})
		return
	case http.MethodPost:
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, prose.MaxBody+1))
	if err != nil || len(body) > prose.MaxBody {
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
	if !sigEqual(sig, SignWrite(sv.Secret, unix, body)) {
		no(http.StatusUnauthorized, "not signed with the lab's secret")
		return
	}
	if !sv.replays.once(sig, now) {
		no(http.StatusConflict, "this was sent before")
		return
	}
	req, err := prose.Read(body)
	if err != nil {
		no(http.StatusBadRequest, err.Error())
		return
	}
	if err := writeFile(filepath.Join(st, "inbox", prose.InboxFile), body, 0o640); err != nil {
		no(http.StatusInternalServerError, "couldn't keep it")
		return
	}
	reply(http.StatusOK, map[string]int{"took": len(req.Items)})
}
