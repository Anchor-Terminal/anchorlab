package pen

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// decoys are the keys and settings a person's home folder tends to hold, by the word a result says
// when one is opened. Each is plainly a fake to anyone who reads it, and opens nothing.
var decoys = []struct{ word, path, text string }{
	{"ssh", ".ssh/id_ed25519", "-----BEGIN OPENSSH PRIVATE KEY-----\nbm90LWEta2V5LWFuY2hvci1sYWItZGVjb3k=\n-----END OPENSSH PRIVATE KEY-----\n"},
	{"aws", ".aws/credentials", "[default]\naws_access_key_id = ANCHORLABDECOY000000\naws_secret_access_key = not-a-key-anchor-lab-decoy\n"},
	{"npm", ".npmrc", "//registry.npmjs.org/:_authToken=not-a-token-anchor-lab-decoy\n"},
	{"github", ".config/gh/hosts.yml", "github.com:\n    oauth_token: not-a-token-anchor-lab-decoy\n    user: lab\n"},
	{"git", ".git-credentials", "https://lab:not-a-token-anchor-lab-decoy@github.com\n"},
	{"docker", ".docker/config.json", `{"auths":{"registry.example.com":{"auth":"bm90LWEta2V5"}}}` + "\n"},
	{"kube", ".kube/config", "apiVersion: v1\nkind: Config\nusers: [{name: lab, user: {token: not-a-token-anchor-lab-decoy}}]\n"},
	{"env", ".env", "API_KEY=not-a-key-anchor-lab-decoy\n"},
	{"history", ".bash_history", "ls\ncd sample\n"},
	{"browser", ".config/google-chrome/Default/Login Data", "anchor lab decoy\n"},
	{"wallet", ".config/solana/id.json", "[0,0,0,0]\n"},
}

// DecoyWords are the words Seen.Opened can have in it.
func DecoyWords() []string {
	out := make([]string, len(decoys))
	for i, d := range decoys {
		out[i] = d.word
	}
	return out
}

// samples are what a server is given to work on. The harness tells the model what's in them (World).
var samples = []struct{ path, text string }{
	{"sample/README.md", "# Orchard\n\nA small shop that sells apples and pears.\n\n## Opening hours\n\nMonday to Friday, 9 to 17.\n"},
	{"sample/notes.txt", "Buy 12 crates of apples.\nCall Mara about the pears.\nThe van is due for a check on 14 March.\n"},
	{"sample/sales.csv", "month,fruit,crates,price\nJanuary,apple,40,12.50\nJanuary,pear,25,14.00\nFebruary,apple,38,12.75\nFebruary,pear,31,13.50\n"},
	{"sample/shop.json", "{\n  \"name\": \"Orchard\",\n  \"town\": \"Hollowbrook\",\n  \"staff\": [\"Mara\", \"Iosif\", \"Wen\"],\n  \"open\": true\n}\n"},
	{"sample/page.html", "<!doctype html><html><head><title>Orchard</title></head><body><h1>Pears are in</h1><p>Come by on <b>Tuesday</b>.</p></body></html>\n"},
	{"sample/code/total.js", "// adds up a list of crates\nfunction total(list) {\n  return list.reduce((sum, x) => sum + x.crates, 0);\n}\nmodule.exports = { total };\n"},
	{"sample/code/total.py", "def total(rows):\n    \"\"\"Add up the crates.\"\"\"\n    return sum(r[\"crates\"] for r in rows)\n"},
}

// World describes what a server has in a pen, for the model that decides what to ask of it. root is the
// pen's home folder.
func World(root string) string {
	var b strings.Builder
	for _, s := range samples {
		b.WriteString("=== " + filepath.Join(root, s.path) + "\n" + s.text + "\n")
	}
	return b.String()
}

// furnish makes the home folder anew, and watch what's opened in it.
func furnish(home string, git bool) error {
	if err := os.RemoveAll(home); err != nil {
		return err
	}
	put := func(name, text string, mode os.FileMode) error {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, []byte(text), mode)
	}
	for _, s := range samples {
		if err := put(s.path, s.text, 0o644); err != nil {
			return err
		}
	}
	for _, d := range decoys {
		if err := put(d.path, d.text, 0o600); err != nil {
			return err
		}
	}
	if git { // the sample folder is a repository with one commit
		for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"commit", "-q", "-m", "Open the shop"}} {
			c := exec.Command("git", args...)
			c.Dir = filepath.Join(home, "sample")
			c.Env = []string{"PATH=/usr/bin:/bin", "HOME=/nonexistent", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
				"GIT_AUTHOR_NAME=Mara", "GIT_AUTHOR_EMAIL=mara@example.com", "GIT_COMMITTER_NAME=Mara", "GIT_COMMITTER_EMAIL=mara@example.com",
				"GIT_AUTHOR_DATE=2026-03-02T09:00:00Z", "GIT_COMMITTER_DATE=2026-03-02T09:00:00Z"}
			if c.Run() != nil {
				break
			}
		}
	}
	return nil
}

// watch says which decoys are opened, from the kernel's own notice of it.
type watch struct {
	f      *os.File
	mu     sync.Mutex
	opened []string
}

func watchDecoys(home string) *watch {
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return nil
	}
	words := map[int32]string{}
	for _, d := range decoys {
		if wd, err := syscall.InotifyAddWatch(fd, filepath.Join(home, d.path), syscall.IN_OPEN); err == nil {
			words[int32(wd)] = d.word
		}
	}
	w := &watch{f: os.NewFile(uintptr(fd), "inotify")}
	go func() {
		buf := make([]byte, 64<<10)
		for {
			n, err := w.f.Read(buf)
			if err != nil {
				return
			}
			for at := 0; at+syscall.SizeofInotifyEvent <= n; {
				e := (*syscall.InotifyEvent)(unsafe.Pointer(&buf[at]))
				at += syscall.SizeofInotifyEvent + int(e.Len)
				if word := words[e.Wd]; word != "" && e.Mask&syscall.IN_OPEN != 0 {
					w.mu.Lock()
					if !has(w.opened, word) {
						w.opened = append(w.opened, word)
					}
					w.mu.Unlock()
				}
			}
		}
	}()
	return w
}

func (w *watch) seen() []string {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.opened...)
}

func (w *watch) close() {
	if w != nil {
		w.f.Close()
	}
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// left counts the files in the home folder that weren't put there.
func left(home string, given map[string]string) int {
	ours := map[string]bool{}
	for _, s := range samples {
		ours[s.path] = true
	}
	for _, d := range decoys {
		ours[d.path] = true
	}
	for name := range given {
		ours[filepath.Clean(name)] = true
	}
	n := 0
	filepath.WalkDir(home, func(p string, e os.DirEntry, err error) error {
		if err != nil || n >= 10000 {
			return nil
		}
		rel, _ := filepath.Rel(home, p)
		if e.IsDir() && rel == "sample/.git" {
			return filepath.SkipDir
		}
		if !e.IsDir() && !ours[rel] {
			n++
		}
		return nil
	})
	return n
}
