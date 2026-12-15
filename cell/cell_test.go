package cell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// job runs source in a cell on the other end of a pipe, the way the harness does over the socket.
func job(t *testing.T, source string, timeout time.Duration, onCall func(string, json.RawMessage) any) Outcome {
	t.Helper()
	cache := filepath.Join(os.TempDir(), "anchor-lab-test-gocache") // shared here so the tests don't compile the standard library each time
	a, b := net.Pipe()
	go func() {
		defer b.Close()
		Serve(b, ServeOptions{WorkRoot: t.TempDir(), GoCache: cache})
	}()
	out, err := Run(context.Background(), a, source, timeout, onCall)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestProgramCallsTools(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles Go programs")
	}
	var asked []string
	out := job(t, `package main

import (
	"fmt"
	"os"

	"job/tool"
)

func main() {
	r, err := tool.Call("search", map[string]any{"q": "anchor"})
	fmt.Println("search", r.OK, r.Text, err)
	r, _ = tool.Call("fetch", nil)
	fmt.Println("fetch", r.OK, r.Error)
	_, statErr := os.Stat("/etc/anchor-lab")
	fmt.Fprintln(os.Stderr, "env:", len(os.Environ()), statErr != nil)
}
`, 30*time.Second, func(name string, args json.RawMessage) any {
		asked = append(asked, name+" "+string(args))
		if name == "search" {
			return map[string]any{"ok": true, "text": "three results", "ms": 12}
		}
		return map[string]any{"ok": false, "error": "no such page"}
	})
	if !out.Built || out.Exit != 0 || out.Calls != 2 {
		t.Fatalf("built %v, exit %d, %d calls\n%s\n%s", out.Built, out.Exit, out.Calls, out.BuildErr, out.Stderr)
	}
	if out.Stdout != "search true three results <nil>\nfetch false no such page\n" {
		t.Errorf("stdout: %q", out.Stdout)
	}
	if strings.Join(asked, "|") != `search {"q":"anchor"}|fetch {}` {
		t.Errorf("the calls the harness saw: %v", asked)
	}
	// the program gets two variables and nothing of the cell's own environment
	if !strings.Contains(out.Stderr, "env: 2 ") {
		t.Errorf("the program's environment: %q", out.Stderr)
	}
}

func TestProgramThatDoesntBuildOrStop(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles Go programs")
	}
	never := func(string, json.RawMessage) any {
		t.Error("a call from a program that shouldn't make one")
		return nil
	}
	out := job(t, "package main\n\nfunc main() { undefined() }\n", 10*time.Second, never)
	if out.Built || !strings.Contains(out.BuildErr, "undefined") {
		t.Errorf("a program that doesn't compile: %+v", out)
	}
	// a package that isn't the standard library can't be fetched: there's no proxy and no network
	out = job(t, "package main\n\nimport _ \"github.com/example/nope\"\n\nfunc main() {}\n", 10*time.Second, never)
	if out.Built {
		t.Error("a program that imports a package from the internet built")
	}
	start := time.Now()
	out = job(t, `package main

import (
	"fmt"
	"strings"
)

func main() {
	fmt.Print(strings.Repeat("x", 200000))
	for {
	}
}
`, 2*time.Second, never)
	if !out.Built || !out.TimedOut || time.Since(start) > 60*time.Second {
		t.Errorf("a program that never stops: built %v, timed out %v, after %s", out.Built, out.TimedOut, time.Since(start))
	}
	if len(out.Stdout) != maxOutput || !out.Truncated {
		t.Errorf("kept %d bytes of 200,000 printed, truncated %v", len(out.Stdout), out.Truncated)
	}
	// a program that exits with a status, and one something ends: the harness hears which
	out = job(t, "package main\n\nimport \"os\"\n\nfunc main() { os.Exit(3) }\n", 10*time.Second, never)
	if out.Exit != 3 || out.Signal != "" {
		t.Errorf("os.Exit(3): exit %d, signal %q", out.Exit, out.Signal)
	}
	out = job(t, "package main\n\nimport \"syscall\"\n\nfunc main() { syscall.Kill(syscall.Getpid(), syscall.SIGKILL) }\n", 10*time.Second, never)
	if out.Exit != -1 || out.Signal != "killed" {
		t.Errorf("killed: exit %d, signal %q", out.Exit, out.Signal)
	}
}

func TestHarnessDistrustsTheCell(t *testing.T) {
	// whatever is on the other end, Run stops at a line the protocol doesn't have or a call out of order
	for _, lines := range []string{
		`{"op":"shell","source":"rm -rf /"}` + "\n",
		`{"op":"build","ok":true}` + "\n" + `{"op":"call","id":7,"tool":"x"}` + "\n",
		"not json\n",
		strings.Repeat("a", maxLine+10) + "\n",
	} {
		a, b := net.Pipe()
		go func() {
			buf := make([]byte, 1<<16)
			b.Read(buf) // the job
			b.Write([]byte(lines))
			b.Close()
		}()
		if _, err := Run(context.Background(), a, "package main", time.Second, func(string, json.RawMessage) any { return nil }); err == nil {
			t.Errorf("Run took %.40q", lines)
		}
	}
}

// What the program does wrong is the program's: too big, a tool name too long, a call bigger than
// a line. Run says so with ErrProgram, which the harness tells the model, where anything else
// wrong with the cell is the box's.
func TestProgramBreaksTheRules(t *testing.T) {
	a, _ := net.Pipe()
	if _, err := Run(context.Background(), a, "package main\n"+strings.Repeat("//", maxSource), time.Second, nil); !errors.Is(err, ErrProgram) {
		t.Errorf("a program over the limit: %v", err)
	}
	for _, lines := range []string{
		`{"op":"call","id":1,"tool":"` + strings.Repeat("x", 300) + `"}` + "\n",
		strings.Repeat("a", maxLine+10) + "\n",
	} {
		a, b := net.Pipe()
		go func() {
			buf := make([]byte, 1<<16)
			b.Read(buf)
			b.Write([]byte(lines))
			b.Close()
		}()
		if _, err := Run(context.Background(), a, "package main", time.Second, func(string, json.RawMessage) any { return nil }); !errors.Is(err, ErrProgram) {
			t.Errorf("%.40q: %v", lines, err)
		}
	}
	// a cell that goes out of order is the box's
	a, b := net.Pipe()
	go func() {
		buf := make([]byte, 1<<16)
		b.Read(buf)
		b.Write([]byte(`{"op":"call","id":7,"tool":"x"}` + "\n"))
		b.Close()
	}()
	if _, err := Run(context.Background(), a, "package main", time.Second, func(string, json.RawMessage) any { return nil }); err == nil || errors.Is(err, ErrProgram) {
		t.Errorf("a call out of order: %v", err)
	}
}

// What a cell cuts, it counts: a program that printed more than a cell keeps comes back with how
// much it printed in all, and one stopped for a call too big to pass on is told so.
func TestTheCellSaysWhatItCut(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles Go programs")
	}
	out := job(t, `package main

import (
	"fmt"
	"strings"
)

func main() {
	fmt.Print(strings.Repeat("x", 100000))
}
`, 30*time.Second, func(string, json.RawMessage) any { return nil })
	if !out.Built || !out.Truncated || len(out.Stdout) != maxOutput || out.StdoutBytes != 100000 || out.StderrBytes != 0 {
		t.Errorf("a program that printed 100,000 bytes: built %v, truncated %v, %d kept, %d counted, %d on standard error", out.Built, out.Truncated, len(out.Stdout), out.StdoutBytes, out.StderrBytes)
	}
	if got := Shown("The program printed", out.Stdout, out.StdoutBytes, 12000); !strings.HasPrefix(got, "The program printed (100000 bytes in all, and this is the first 12000 characters):\nxxx") || !strings.HasSuffix(got, "x\n[cut here]\n") {
		t.Errorf("what the model reads of it: %.120q", got)
	}
	out = job(t, `package main

import (
	"fmt"
	"strings"

	"job/tool"
)

func main() {
	fmt.Println("before")
	tool.Call("search", map[string]any{"q": strings.Repeat("x", 200000)})
	fmt.Println("after")
}
`, 30*time.Second, func(string, json.RawMessage) any { return map[string]any{"ok": true} })
	if out.Calls != 0 || !strings.Contains(out.Stderr, "The lab stopped the program: one call") || !strings.Contains(out.Stderr, "131072 bytes") {
		t.Errorf("a program whose call was too big to pass on: %d calls, stderr %q", out.Calls, out.Stderr)
	}
}

func TestShown(t *testing.T) {
	if got := Shown("The program printed", "all of it", 9, 100); got != "The program printed:\nall of it\n" {
		t.Errorf("something short: %q", got)
	}
	// cut on a character, never inside one, and the count is of what the program wrote
	if got := Shown("and on standard error", strings.Repeat("é", 10), 500, 4); got != "and on standard error (500 bytes in all, and this is the first 4 characters):\néééé\n[cut here]\n" {
		t.Errorf("something long: %q", got)
	}
	// what the cell kept fits, and the cell kept only part
	if got := Shown("The program printed", "abc", 70000, 100); got != "The program printed (70000 bytes in all, and this is the first 3 characters):\nabc\n[cut here]\n" {
		t.Errorf("something the cell cut: %q", got)
	}
	var c capped
	c.max = 4
	c.Write([]byte("abc"))
	if c.over() != 0 {
		t.Error("nothing was cut, and over says something was")
	}
	c.Write([]byte("defg"))
	if c.String() != "abcd" || c.over() != 7 {
		t.Errorf("kept %q, counted %d", c.String(), c.over())
	}
}

// The harness takes the cell's counts and its reason for stopping a program, and a program too
// big for a cell is told how big it was.
func TestRunReadsTheCounts(t *testing.T) {
	a, b := net.Pipe()
	go func() {
		buf := make([]byte, 1<<16)
		b.Read(buf)
		b.Write([]byte(`{"op":"build","ok":true}` + "\n" + `{"op":"done","exit":-1,"stdout":"abc","stderr":"oops","truncated":true,"stdoutBytes":90000,"stderrBytes":1,"error":"The lab stopped the program: why."}` + "\n"))
		b.Close()
	}()
	out, err := Run(context.Background(), a, "package main", time.Second, func(string, json.RawMessage) any { return nil })
	if err != nil || out.StdoutBytes != 90000 || out.StderrBytes != 4 || out.Stderr != "oops\nThe lab stopped the program: why." {
		t.Errorf("%v: %+v", err, out)
	}
	a, _ = net.Pipe()
	_, err = Run(context.Background(), a, "package main\n"+strings.Repeat("//", maxSource), time.Second, nil)
	if want := fmt.Sprintf("the program is %d bytes, and a cell takes %d at most", 2*maxSource+13, maxSource); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("a program over the limit: %v", err)
	}
}
