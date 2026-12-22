package main

import (
	"strings"
	"testing"
	"time"
)

func TestWatch(t *testing.T) {
	var out strings.Builder
	at := time.Date(2026, 12, 22, 3, 0, 0, 0, time.UTC)
	x := &watcher{w: &out, now: func() time.Time { return at }, open: map[string]*pkg{}}
	const m = `"Package":"github.com/Anchor-Terminal/anchorlab`
	for _, l := range []string{
		`{"Action":"start",` + m + `/agent"}`,
		`{"Action":"run",` + m + `/agent","Test":"TestSlow"}`,
		`{"Action":"output",` + m + `/agent","Test":"TestSlow","Output":"    said while it ran\n"}`,
	} {
		x.line(l)
	}
	at = at.Add(70 * time.Second)
	x.still()
	for _, l := range []string{
		`{"Action":"pass",` + m + `/agent","Test":"TestSlow","Elapsed":70}`,
		`{"Action":"pass",` + m + `/agent","Elapsed":70.2}`,
		`{"Action":"output",` + m + `/yaml","Output":"ok  \tyaml\t(cached)\n"}`,
		`{"Action":"pass",` + m + `/yaml","Elapsed":0}`,
		`{"Action":"skip",` + m + `/targets","Elapsed":0}`,
		`{"Action":"output",` + m + `","Test":"TestBad","Output":"=== RUN   TestBad\n"}`,
		`{"Action":"output",` + m + `","Test":"TestBad","Output":"    why it broke\n"}`,
		`{"Action":"fail",` + m + `","Test":"TestBad","Elapsed":0}`,
		`{"Action":"fail",` + m + `","Elapsed":0.1}`,
		`{"Action":"build-output","ImportPath":"x","Output":"x.go:1: no such thing\n"}`,
		`go: something it says plainly`,
	} {
		x.line(l)
	}
	x.end()
	got := out.String()
	for _, want := range []string{"still going after 1m10s: agent, on TestSlow for 1m10s", "ok    agent                  1m10s  1 tests", "ok    yaml                (cached)", "    why it broke\n", "FAIL  .",
		"x.go:1: no such thing", "go: something it says plainly", "slowest: agent TestSlow, 1m10s", "2 packages passed, 1 of them unchanged since they last did, 1 tests"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	for _, no := range []string{"said while it ran", "=== RUN", "targets"} {
		if strings.Contains(got, no) {
			t.Errorf("%q shown:\n%s", no, got)
		}
	}
}
