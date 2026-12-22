// Command testwatch says how go test is getting on while it runs, for build.sh:
//
//	go test -json ./... 2>&1 | testwatch
//
// go test holds a package's line until the ones before it are done, so a slow test looked like a
// build that had stopped. This reads the events as they happen: a line for each package the moment
// it ends, what's still running and on which test every ten seconds, and the slowest at the end. A
// test that fails comes with what it printed. The status is go test's, not this command's.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"
)

// event is one line of go test -json (cmd/test2json).
type event struct {
	Action  string
	Package string
	Test    string
	Elapsed float64
	Output  string
}

// span is something that took a while.
type span struct {
	name string
	took time.Duration
}

type pkg struct {
	name    string
	started time.Time
	running map[string]time.Time // the tests under way, by when they started
	out     []string             // what it printed, shown if it fails
	passed  int
	cached  bool
}

type watcher struct {
	w     io.Writer
	now   func() time.Time
	open  map[string]*pkg
	slow  []span
	ok    int
	kept  int
	tests int
}

const (
	every    = 10 * time.Second // between two lines about what's running
	slowTest = time.Second      // a test worth naming at the end
)

func main() {
	x := &watcher{w: os.Stdout, now: time.Now, open: map[string]*pkg{}}
	lines := make(chan string)
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case l, more := <-lines:
			if !more {
				x.end()
				return
			}
			x.line(l)
		case <-tick.C:
			x.still()
		}
	}
}

// short is a package's name without the module's.
func short(p string) string {
	if _, rest, ok := strings.Cut(p, "/anchorlab"); ok {
		p = strings.TrimPrefix(rest, "/")
	}
	if p == "" {
		return "."
	}
	return p
}

func round(d time.Duration) time.Duration {
	if d < 10*time.Second {
		return d.Round(10 * time.Millisecond)
	}
	return d.Round(time.Second)
}

func (x *watcher) line(l string) {
	var e event
	if !strings.HasPrefix(l, "{") || json.Unmarshal([]byte(l), &e) != nil {
		fmt.Fprintln(x.w, l) // go's own words, such as a file it couldn't read
		return
	}
	if e.Action == "build-output" {
		fmt.Fprint(x.w, e.Output)
		return
	}
	if e.Package == "" {
		return
	}
	p := x.open[e.Package]
	if p == nil {
		p = &pkg{name: short(e.Package), started: x.now(), running: map[string]time.Time{}}
		x.open[e.Package] = p
	}
	top := e.Test != "" && !strings.Contains(e.Test, "/")
	switch e.Action {
	case "output":
		p.cached = p.cached || e.Test == "" && strings.Contains(e.Output, "\t(cached)")
		p.out = append(p.out, e.Output)
	case "run":
		if top {
			p.running[e.Test] = x.now()
		}
	case "pass", "fail", "skip":
		took := time.Duration(e.Elapsed * float64(time.Second))
		if e.Test != "" {
			if !top {
				return
			}
			delete(p.running, e.Test)
			if e.Action == "pass" {
				p.passed++
			}
			if took >= slowTest {
				x.slow = append(x.slow, span{p.name + " " + e.Test, took})
			}
			return
		}
		delete(x.open, e.Package)
		switch {
		case e.Action == "fail":
			for _, o := range p.out {
				if !strings.HasPrefix(o, "=== ") && !strings.HasPrefix(strings.TrimLeft(o, " "), "--- PASS") {
					fmt.Fprint(x.w, o)
				}
			}
			fmt.Fprintf(x.w, "FAIL  %-18s %9s\n", p.name, round(took))
		case e.Action == "pass":
			x.ok++
			x.tests += p.passed
			how := round(took).String()
			if p.cached {
				x.kept++
				how = "(cached)"
			}
			fmt.Fprintf(x.w, "ok    %-18s %9s  %d tests\n", p.name, how, p.passed)
		}
	}
}

// still says what's running and for how long, the longest first.
func (x *watcher) still() {
	var on []span
	for _, p := range x.open {
		s := span{p.name, x.now().Sub(p.started)}
		test, since := "", time.Time{}
		for t, at := range p.running {
			if test == "" || at.Before(since) {
				test, since = t, at
			}
		}
		if test != "" {
			s.name += ", on " + test + " for " + round(x.now().Sub(since)).String()
		}
		on = append(on, s)
	}
	if len(on) == 0 {
		fmt.Fprintf(x.w, "      still compiling, %d packages done\n", x.ok)
		return
	}
	sort.Slice(on, func(i, j int) bool { return on[i].took > on[j].took })
	for _, s := range on {
		fmt.Fprintf(x.w, "      still going after %s: %s\n", round(s.took), s.name)
	}
}

func (x *watcher) end() {
	sort.Slice(x.slow, func(i, j int) bool { return x.slow[i].took > x.slow[j].took })
	for i, s := range x.slow {
		if i == 5 {
			break
		}
		fmt.Fprintf(x.w, "slowest: %s, %s\n", s.name, round(s.took))
	}
	fmt.Fprintf(x.w, "%d packages passed, %d of them unchanged since they last did, %d tests\n", x.ok, x.kept, x.tests)
}
