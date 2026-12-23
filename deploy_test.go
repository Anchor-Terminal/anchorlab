// Package anchorlab has the tests of deploy.sh. The lab itself is in the folders.
package anchorlab

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// deployBox is a clone with the real deploy.sh and stand-ins for all it runs: sudo, systemctl, go,
// the build, the installs, the models' download and the harness. Each writes a line in calls.
type deployBox struct {
	t                  *testing.T
	dir, clone, origin string
	env                []string
}

func (b *deployBox) write(path, body string) {
	b.t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		b.t.Fatal(err)
	}
}

func (b *deployBox) git(dir string, args ...string) string {
	b.t.Helper()
	c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-C", dir}, args...)...)
	// nobody's own git settings: one that signs commits would wait here for a passphrase
	c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_TERMINAL_PROMPT=0")
	out, err := c.CombinedOutput()
	if err != nil {
		b.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// push changes a file at the origin
func (b *deployBox) push(file, body string) {
	b.t.Helper()
	b.write(filepath.Join(b.origin, file), body)
	b.git(b.origin, "add", "-A")
	b.git(b.origin, "commit", "-qm", "change "+file)
}

// deploy runs it and answers what it printed, the calls it made and whether it worked
func (b *deployBox) deploy(args ...string) (out, calls string, ok bool) {
	b.t.Helper()
	log := filepath.Join(b.dir, "calls")
	os.Remove(log)
	c := exec.Command("bash", append([]string{"./deploy.sh"}, args...)...)
	c.Dir, c.Env = b.clone, b.env
	o, err := c.CombinedOutput()
	got, _ := os.ReadFile(log)
	return string(o), string(got), err == nil
}

func newDeployBox(t *testing.T) *deployBox {
	for _, need := range []string{"bash", "git", "flock", "sha256sum", "awk"} {
		if _, err := exec.LookPath(need); err != nil {
			t.Skipf("no %s here", need)
		}
	}
	dir := t.TempDir()
	b := &deployBox{t: t, dir: dir, clone: filepath.Join(dir, "clone"), origin: filepath.Join(dir, "origin")}
	say := `echo "$(basename "$0") $*" >> ` + dir + "/calls\n"
	stub := func(name, body string) { b.write(filepath.Join(dir, "bin", name), "#!/usr/bin/env bash\n"+body) }
	stub("sudo", `case "$*" in *-v) exit 0 ;; esac`+"\n"+say+`[ ! -e `+dir+`/broken ] || { echo "it broke"; exit 1; }`+"\n"+`[ "$2" != install.sh ] || cp ./anchor-lab `+dir+`/installed`)
	stub("systemctl", `[ ! -e `+dir+`/stopped ]`)
	stub("getent", "echo anchorlab:x:1:tester")
	stub("id", `case "$1" in -u) echo 1000 ;; -un) echo tester ;; *) echo tester anchorlab ;; esac`)
	stub("go", "echo go version go1.27")
	stub("curl", "exit 1")
	os.MkdirAll(b.origin, 0o755)
	for _, f := range []string{"deploy.sh", "deploylib.sh"} {
		body, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		b.write(filepath.Join(b.origin, f), string(body))
	}
	lab := "#!/usr/bin/env bash\n" + `echo "lab $*" >> ` + dir + `/calls
case "$*" in
version) echo anchor-lab test ;;
"pause -unless-paused"*)
	if [ -e ` + dir + `/night ]; then echo "kept 2099-01-01T06:00:00Z"; exit; fi
	mkdir -p "$ANCHOR_LAB_STATE/events"
	echo '{"t":"2099-01-01T00:00:00Z","ev":"harness.paused"}' >> "$ANCHOR_LAB_STATE/events/$(date -u +%F).ndjson"
	echo "set 2099-01-01T00:30:00Z" ;;
esac
`
	b.write(filepath.Join(b.origin, "build.sh"), "#!/usr/bin/env bash\necho build >> "+dir+"/calls\ncat > anchor-lab <<'LAB'\n"+lab+"LAB\nchmod +x anchor-lab\n")
	b.write(filepath.Join(b.origin, "models/fetch.sh"), "#!/usr/bin/env bash\n[ ! -e "+dir+"/newmodel ] || { mkdir -p \"$MODELS\"; touch \"$MODELS/a.sha256\"; }\n")
	b.write(filepath.Join(b.origin, "models/install.sh"), "#1\n")
	b.write(filepath.Join(b.origin, "install.sh"), "#1\n")
	b.write(filepath.Join(b.origin, "agent/agent.go"), "package agent\n")
	b.write(filepath.Join(b.origin, "README.md"), "read me\n")
	b.write(filepath.Join(b.origin, ".gitignore"), "/anchor-lab\n/private/\n")
	b.write(filepath.Join(dir, "llama-server"), "")
	stub("llama-server", "")
	b.git(b.origin, "init", "-q", "-b", "main")
	b.git(b.origin, "add", "-A")
	b.git(b.origin, "commit", "-qm", "first")
	b.git(dir, "clone", "-q", b.origin, b.clone)
	for _, kv := range os.Environ() { // build.sh runs this inside a deploy, whose own settings aren't this one's
		if !strings.HasPrefix(kv, "ANCHOR_LAB_") {
			b.env = append(b.env, kv)
		}
	}
	b.env = append(b.env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "XDG_STATE_HOME="+filepath.Join(dir, "keep"),
		"ANCHOR_LAB_STATE="+filepath.Join(dir, "state"), "ANCHOR_LAB_BIN="+filepath.Join(dir, "installed"), "MODELS="+filepath.Join(dir, "models"), "HOME="+dir)
	return b
}

var stamped = regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d  \S| {3}`)

const (
	callBuild  = "build\n"
	callModels = "sudo bash models/install.sh"
	callLab    = "sudo bash install.sh"
	callPause  = "lab pause -unless-paused"
	callLift   = "lab pause -off -only 2099-01-01T00:30:00Z"
	callList   = "lab targets"
)

// What a deploy does goes by what changed (DESIGN.md, "A deploy installs what changed").
func TestDeploy(t *testing.T) {
	if testing.Short() {
		t.Skip("it runs a dozen deploys, and the box is in the middle of one")
	}
	b := newDeployBox(t)
	all := []string{callBuild, callModels, callLab, callPause, callLift, callList}
	check := func(what string, args []string, worked bool, want ...string) string {
		t.Helper()
		out, calls, ok := b.deploy(args...)
		if ok != worked {
			t.Fatalf("%s: worked %v\n%s", what, ok, out)
		}
		for _, c := range all {
			wanted := false
			for _, w := range want {
				wanted = wanted || w == c
			}
			if strings.Contains(calls, c) != wanted {
				t.Errorf("%s: %q called %v, want %v\n%s\n%s", what, strings.TrimSpace(c), !wanted, wanted, calls, out)
			}
		}
		return out
	}

	check("the first", nil, true, callBuild, callModels, callLab, callList) // nothing's running yet, so nothing to pause
	check("nothing new", nil, true, callList)
	b.push("README.md", "read me again\n")
	b.push("agent/agent_test.go", "package agent\n")
	check("notes and tests", nil, true, callList)
	b.push("agent/agent.go", "package agent // changed\n")
	if out := check("a plan", []string{"-plan"}, true); !strings.Contains(out, "nothing the lab is made of changed") {
		t.Errorf("a plan pulled, or didn't say:\n%s", out)
	}
	if out := check("the lab's code", nil, true, all...); !strings.Contains(out, "agent/agent.go") {
		t.Errorf("it didn't say what changed:\n%s", out)
	}
	b.push("models/install.sh", "#2\n")
	check("the model server's installer", nil, true, callModels, callPause, callLift, callList)
	os.WriteFile(filepath.Join(b.dir, "newmodel"), nil, 0o644)
	check("a model that came", nil, true, callModels, callPause, callLift, callList)
	os.WriteFile(filepath.Join(b.dir, "stopped"), nil, 0o644)
	check("the lab isn't running", nil, true, all...)
	os.Remove(filepath.Join(b.dir, "stopped"))
	check("everything, asked for", []string{"-full"}, true, all...)

	// an install that fails lifts the pause, and the next deploy does it all again
	b.push("agent/agent.go", "package agent // again\n")
	os.WriteFile(filepath.Join(b.dir, "broken"), nil, 0o644)
	check("an install that fails", nil, false, callBuild, callModels, callPause, callLift)
	os.Remove(filepath.Join(b.dir, "broken"))
	check("after it", nil, true, all...)

	// somebody's own pause stays
	os.WriteFile(filepath.Join(b.dir, "night"), nil, 0o644)
	if out := check("paused for the night", []string{"-full"}, true, callBuild, callModels, callLab, callPause, callList); !strings.Contains(out, "still paused until 2099-01-01T06:00:00Z") {
		t.Errorf("it didn't say the pause stays:\n%s", out)
	}
	os.Remove(filepath.Join(b.dir, "night"))

	// a deploy.sh that came with the pull carries on, holding the same lock
	body, _ := os.ReadFile("deploylib.sh")
	b.push("deploylib.sh", string(body)+"# newer\n")
	b.push("agent/agent.go", "package agent // and again\n")
	if out := check("a new deploy.sh", nil, true, all...); !strings.Contains(out, "the new one carries on") {
		t.Errorf("the old deploy.sh went on:\n%s", out)
	}

	// a decision model's runs in a terminal are read for their scores, when there are any
	if _, calls, _ := b.deploy(); strings.Contains(calls, "decide -kept") {
		t.Errorf("it looked for runs that aren't there:\n%s", calls)
	}
	os.MkdirAll(filepath.Join(b.clone, "private/decide/ask"), 0o755)
	if out, calls, ok := b.deploy(); !ok || !strings.Contains(calls, "lab decide -kept -state") {
		t.Errorf("the runs in private/ weren't read:\n%s\n%s", calls, out)
	}

	// every line says when, and it ends with what each step took
	out := check("the clock", nil, true, callList)
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l != "" && !stamped.MatchString(l) {
			t.Errorf("a line with no time: %q", l)
		}
	}
	if i := strings.Index(out, "== deployed "); i < 0 || !strings.Contains(out[i:], "the list of servers to test") {
		t.Errorf("no list of steps at the end:\n%s", out)
	}

	// one at a time
	hold := exec.Command("flock", filepath.Join(b.dir, "keep/anchorlab/deploy.lock"), "sleep", "30")
	if err := hold.Start(); err != nil {
		t.Fatal(err)
	}
	for range 50 {
		if exec.Command("flock", "-n", filepath.Join(b.dir, "keep/anchorlab/deploy.lock"), "true").Run() != nil {
			break
		}
	}
	if out := check("a second at once", nil, false); !strings.Contains(out, "running already") {
		t.Errorf("a second deploy:\n%s", out)
	}
	hold.Process.Kill()
	hold.Wait()

	log, _, _ := b.deploy("-log")
	if !strings.Contains(log, "failed at \"the model server\"") || !strings.Contains(log, "change agent/agent.go") || !strings.Contains(log, "nothing to install") || strings.Count(log, "done") < 5 {
		t.Errorf("the log:\n%s", log)
	}
	if out, _, ok := b.deploy("-times"); !ok || !strings.Contains(out, "build and test") {
		t.Errorf("the times:\n%s", out)
	}
}
