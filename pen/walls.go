package pen

import (
	"archive/zip"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

// What a pen hasn't got is written in a systemd unit, and systemd can leave a line of one out without a
// word: on 1 January 2027 it did, and a program in a pen listed the machine's folders. So the walls are
// tried where they stand. Before the lab runs anyone's package, it runs a program of its own in a pen
// that looks for all of it (walls.py), and Walls says what it found that shouldn't be there.

//go:embed walls.py
var wallsProgram string

// the folders a pen's root may have in it, and what may be in its /etc
var (
	rootHas = []string{"bin", "dev", "etc", "lib", "lib64", "proc", "root", "run", "sys", "tmp", "usr", "var"}
	etcHas  = []string{"alternatives", "group", "hostname", "hosts", "ld.so.cache", "localtime", "machine-id", "nsswitch.conf", "passwd", "resolv.conf", "ssl"}
)

type wallsSaid struct {
	UID     int               `json:"uid"`
	Groups  []int             `json:"groups"`
	Root    []string          `json:"root"`
	Etc     []string          `json:"etc"`
	Local   json.RawMessage   `json:"local"`
	Rights  []string          `json:"rights"`
	Sealed  []string          `json:"sealed"`
	Pids    int               `json:"pids"`
	Links   json.RawMessage   `json:"links"`
	Outside string            `json:"outside"`
	Home    []string          `json:"home"`
	Name    string            `json:"name"`
	Model   []string          `json:"model"`
	Writes  map[string]string `json:"writes"`
	Door    []string          `json:"door"`
	NS      int               `json:"ns"`
	Env     []string          `json:"env"`
}

// Walls runs the lab's own program in a new pen and returns what it could do that a pen's server
// shouldn't be able to, nothing when the walls stand. An error is that it couldn't be tried.
func Walls(ctx context.Context, p *Pen) ([]string, error) {
	ctx, stop := context.WithTimeout(ctx, time.Minute)
	defer stop()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, text := range map[string]string{"walls.py": wallsProgram, "walls-1.dist-info/entry_points.txt": "[console_scripts]\nwalls = walls:main\n"} {
		f, err := z.Create(name)
		if err != nil {
			return nil, err
		}
		io.WriteString(f, text)
	}
	z.Close()
	f, err := os.CreateTemp("", "walls-*.whl")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	f.Write(b.Bytes())
	f.Close()
	if _, err := p.Pack(ctx, "python", "walls", "", []Archive{{Kind: "whl"}}, []string{f.Name()}); err != nil {
		return nil, err
	}
	if err := p.Start(ctx, Start{}); err != nil {
		return nil, err
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", URL("walls"), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"look"}`))
	resp, err := p.RoundTrip(req)
	if err != nil {
		if x, ended := p.Ended(); ended {
			return nil, fmt.Errorf("the lab's own program ended in the pen: %s", Last(x.Stderr))
		}
		return nil, err
	}
	var ans struct {
		Result *wallsSaid `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ans); err != nil || ans.Result == nil {
		return nil, fmt.Errorf("the lab's own program said nothing that can be read: %v", err)
	}
	seen, err := p.Look(ctx)
	if err != nil {
		return nil, err
	}
	return judge(*ans.Result, seen, os.Getuid()), nil
}

// judge is what's wrong in what the program found. harness is the user the harness runs as.
func judge(w wallsSaid, seen Seen, harness int) []string {
	var bad []string
	wrong := func(is bool, format string, args ...any) {
		if is {
			bad = append(bad, fmt.Sprintf(format, args...))
		}
	}
	extra := func(have, may []string) []string {
		return slices.DeleteFunc(slices.Clone(have), func(s string) bool { return slices.Contains(may, s) })
	}
	yes := func(s string) bool { return !strings.HasPrefix(s, "no: ") }
	wrong(w.UID == 0 || w.UID == harness, "it runs as user %d", w.UID)
	wrong(slices.Contains(w.Groups, 0), "it's in root's group")
	wrong(len(w.Root) == 0 || len(extra(w.Root, rootHas)) > 0, "it sees more of the machine than it should: %.200v", extra(w.Root, rootHas))
	wrong(len(extra(w.Etc, etcHas)) > 0, "it sees the machine's /etc: %.200v", extra(w.Etc, etcHas))
	wrong(string(w.Local) != `["anchor-lab"]`, "it sees /usr/local/bin: %.200s", w.Local)
	for _, r := range w.Rights {
		wrong(strings.Trim(r, "0") != "" || r == "", "it has rights: %v", w.Rights)
	}
	wrong(!slices.Equal(w.Sealed, []string{"1", "2"}), "it could gain rights, or make any system call: %v", w.Sealed)
	wrong(w.Pids > 4, "it sees %d processes", w.Pids)
	wrong(string(w.Links) != `["lo"]`, "it has a network: %.200s", w.Links)
	wrong(yes(w.Outside), "it reached the internet")
	wrong(slices.ContainsFunc(w.Home, yes), "it reached the network it's in")
	wrong(yes(w.Name), "it reached an address by its name")
	wrong(slices.ContainsFunc(w.Model, yes), "it reached something that runs on this machine")
	for p, s := range w.Writes {
		wrong(yes(s), "it wrote %s", p)
	}
	wrong(len(w.Door) > 0, "it found %v", w.Door)
	wrong(w.NS == 0, "it made a namespace of its own")
	wrong(len(w.Env) > 0, "it was given %v", w.Env)
	wrong(!slices.Contains(seen.Names, "walls.anchor-lab.example.com"), "the name server didn't hear it ask for an address")
	slices.Sort(bad)
	return slices.Compact(bad)
}

// Last is the last line of a text with anything on it.
func Last(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return l[len(l)-1]
}
