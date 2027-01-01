package local

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Anchor-Terminal/anchorlab/gateway"
)

// What a server answers, whatever it is, is one of the words a result may have.
func FuzzJudge(f *testing.F) {
	f.Add("12 crates", "12", true, "ok", false, true)
	f.Add("getaddrinfo ENOTFOUND", "", false, "tool_error", false, false)
	f.Add("\\\"\\n\xff", "\\", true, "timeout", true, false)
	f.Fuzz(func(t *testing.T, said, want string, ok bool, status string, ended, looked bool) {
		r := gateway.Reply{OK: ok, Text: said}
		if !ok {
			r = gateway.Reply{Error: said}
		}
		was := judge(Call{Holds: []string{want}}, r, status, ended, looked)
		var c Calls
		c.add(was)
		if was != unsent && c.Right+c.Differs+c.Answered+c.Offline+c.Failed+c.Silent+c.Crashed != 1 {
			t.Fatalf("%q is counted nowhere", was)
		}
		if was == Right && strings.TrimSpace(want) != "" && strings.TrimSpace(said) == "" {
			t.Fatalf("%q was in nothing", want)
		}
		if b := refusedIt([]byte(said)); b != BadRefused && b != BadTaken {
			t.Fatalf("%q", b)
		}
		if v := word(said); v != "" && (len(v) > 60 || strings.ContainsAny(v, " \n\"<")) {
			t.Fatalf("%q is a version", v)
		}
	})
}

// A model that read a stranger's words may say anything. What's taken from it is held to what a start and a
// call may be.
func FuzzModel(f *testing.F) {
	f.Add(`{"command":"x","args":["--stdio",1],"env":{"A":true},"files":{"a/b":"c"}}`)
	f.Add(`{"calls":[{"tool":"read","args":{"path":"x"},"holds":["a",1,null]}]}`)
	f.Add(`{"none":"service"} {"keep":true}`)
	f.Fuzz(func(t *testing.T, reply string) {
		st, none, err := readStart(reply)
		if err == nil && (len(st.Args) > 40 || len(st.Env) > 60 || len(st.Files) > 10 || len(none) > 10) {
			t.Fatalf("%+v %q", st, none)
		}
		calls, _, err := readCalls(reply, map[string]bool{"read": true})
		if err != nil {
			return
		}
		if len(calls) > mostCalls {
			t.Fatalf("%d calls", len(calls))
		}
		for _, c := range calls {
			var obj map[string]any
			if c.Tool != "read" || json.Unmarshal(c.Args, &obj) != nil || len(c.Holds) > 8 {
				t.Fatalf("%+v", c)
			}
		}
	})
}
