// Package answer reads what a tool sent back and says whether it's an answer at all.
//
// MCP marks a call that failed (isError) and HTTP has its status codes, and plenty of servers use
// neither: "you have to pay first", "no API key" and "city is required" come back as an ordinary
// result. An agent that got one of those got nothing, so the lab doesn't count it as answered
// (DESIGN.md, "A refusal marked as an answer isn't one").
//
// It's strict on purpose. A tool may be about payments, keys or errors, and its real answer then has
// all of those words in it. So a body is only a refusal when it's shaped like one from its first
// level, or is one short line that says so, and anything in doubt is an answer.
package answer

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Kind is what came back, a word from a fixed list.
type Kind string

const (
	Real   Kind = ""       // an answer, or nothing that says it isn't one
	Pay    Kind = "pay"    // a demand for payment
	Key    Kind = "key"    // a demand for a key or a sign-in
	Failed Kind = "failed" // an error in the body: what was asked for wasn't done
)

const (
	maxLine = 400 // characters in a line of plain text that can be a refusal
	deepest = 3   // wrappers opened to get to the body: {"data": {"error": …}}
)

// Read says what a tool's answer is, from its text and its structured content, either of which may be
// missing. Structured content is the server's own account of the same thing, so a refusal in either is one.
func Read(text string, data json.RawMessage) Kind {
	if k := body(data, 0); k != Real {
		return k
	}
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "{") {
		return body(json.RawMessage(text), 0)
	}
	return line(text)
}

var (
	payWords = regexp.MustCompile(`(?i)\bpayment[ _-]?required\b|\bHTTP 402\b|\b402 payment\b`)
	keyWords = regexp.MustCompile(`(?i)\b(un-?authori[sz]ed|unauthenticated|not[ _-]?authenticated|authentication[ _-](is[ _-])?(required|needed)|auth[ _-]required|not[ _-]signed[ _-]in|(sign|log)[ _-]?in[ _-](is[ _-])?required|login[ _-]required|(missing|invalid|no|bad|incorrect|provide|requires?|needs?)[ _-](an?[ _-]|your[ _-]|valid[ _-]|the[ _-])*([a-z0-9]+[ _-]){0,2}(api[ _-]?key|access[ _-]?token|bearer[ _-]?token|credentials?)|(api[ _-]?key|access[ _-]?token|credentials?)[ _-](is|are|was|were)?[ _-]?(required|missing|invalid|needed|not[ _-](configured|provided|set|found|valid)))\b`)
	// errLine is a line that says it's an error before it says anything else
	errLine = regexp.MustCompile(`(?i)^(❌|⚠️)?\s*\**(error|failed|failure|exception|invalid (request|input|argument|parameter)s?|bad request|internal server error|request failed)\b\**\s*([:.!(\-–—]|\d|$|executing|calling|fetching|running|while|in\b|from\b|to\b)`)
)

// line reads plain text: one short paragraph that is itself the refusal.
func line(s string) Kind {
	if s == "" || len(s) > maxLine || strings.Count(s, "\n") > 4 {
		return Real
	}
	switch {
	case payWords.MatchString(s):
		return Pay
	case errLine.MatchString(s) && keyWords.MatchString(s):
		return Key
	case errLine.MatchString(s):
		return Failed
	}
	return Real
}

// body reads a JSON object. Only its own first level counts, or that of the one object it wraps.
func body(raw json.RawMessage, depth int) Kind {
	var o map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &o) != nil || len(o) == 0 {
		return Real
	}
	f := map[string]json.RawMessage{} // by its key in small letters, with no joins: payment_required, paymentRequired
	for k, v := range o {
		f[strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(k))] = v
	}
	code := number(f["status"])
	if code == 0 {
		code = max(number(f["statuscode"]), number(f["code"]), number(f["httpstatus"]))
	}
	why := said(f)
	bad := why != "" || no(f["ok"]) || no(f["success"])
	switch {
	case yes(f["paymentrequired"]), code == 402, payWords.MatchString(why):
		return Pay
	case full(f["accepts"]) && f["x402version"] != nil && bad:
		return Pay // x402's own body for a 402
	case holds(f["paid"], "accepts") && !full(f["data"]) && !full(f["result"]):
		return Pay // how to pay for the call, in place of what it asked for
	case (code == 401 || code == 403) && bad:
		return Key
	case bad && keyWords.MatchString(why+" "+text(f["message"])+" "+text(f["detail"])):
		return Key
	case bad && why+text(f["message"])+text(f["detail"]) != "" && nothingElse(f):
		return Failed
	}
	// {"data": {…}} and {"result": {…}}: the same question of what's inside
	if depth < deepest {
		for _, k := range []string{"data", "result", "response", "structuredcontent"} {
			if k := body(f[k], depth+1); k != Real {
				return k
			}
		}
	}
	return Real
}

// said is the error a body gives, "" for none: a sentence, a code, or an object that holds one. An empty
// list, null and false are how a body says there was no error.
func said(f map[string]json.RawMessage) string {
	for _, k := range []string{"error", "errors", "errorcode", "errormessage"} {
		v := f[k]
		var s string
		var o map[string]json.RawMessage
		var l []json.RawMessage
		switch {
		case len(v) == 0:
		case json.Unmarshal(v, &s) == nil && strings.TrimSpace(s) != "":
			return s
		case json.Unmarshal(v, &o) == nil && len(o) > 0, json.Unmarshal(v, &l) == nil && len(l) > 0:
			return string(v)
		case yes(v):
			if m := text(f["message"]); m != "" {
				return m
			}
			return "error"
		}
	}
	return ""
}

// aboutIt are the keys an error is described with. A body with an error and anything else in it may
// well be an answer: a check of a site that's down has an error in it, and that's what it was asked.
var aboutIt = map[string]bool{"error": true, "errors": true, "errorcode": true, "errormessage": true, "errortype": true, "ok": true, "success": true,
	"status": true, "statuscode": true, "httpstatus": true, "code": true, "message": true, "msg": true, "detail": true, "details": true, "hint": true, "reason": true,
	"requestid": true, "traceid": true, "timestamp": true, "documentation": true, "docs": true, "docsurl": true, "example": true, "actionrequired": true, "retryable": true, "tool": true}

func nothingElse(f map[string]json.RawMessage) bool {
	for k, v := range f {
		if !aboutIt[k] && full(v) {
			return false
		}
	}
	return true
}

// holds says whether v is an object with something under key.
func holds(v json.RawMessage, key string) bool {
	var o map[string]json.RawMessage
	return json.Unmarshal(v, &o) == nil && full(o[key])
}

// full says a value has something in it.
func full(v json.RawMessage) bool {
	s := strings.Join(strings.Fields(string(v)), "")
	return s != "" && s != "null" && s != "{}" && s != "[]" && s != `""` && s != "false" && s != "0"
}

func yes(v json.RawMessage) bool { return strings.TrimSpace(string(v)) == "true" }
func no(v json.RawMessage) bool  { return strings.TrimSpace(string(v)) == "false" }

func text(v json.RawMessage) string {
	var s string
	json.Unmarshal(v, &s)
	return s
}

// number is a status code, whether it's written 402 or "402".
func number(v json.RawMessage) int {
	var n int
	if json.Unmarshal(v, &n) == nil {
		return n
	}
	json.Unmarshal([]byte(text(v)), &n)
	return n
}
