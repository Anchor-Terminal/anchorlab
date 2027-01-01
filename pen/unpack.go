package pen

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// unpacker opens archives into the pen's own folder. They're a stranger's: a name that leaves the
// folder, a link, a device or too much of anything isn't followed.
type unpacker struct {
	root  string // app/
	files int
	bytes int64
}

var errTooMuch = errors.New("the package unpacks to more than a pen takes")

// inside is where a name from an archive goes under dir, "" for nowhere.
func inside(dir, name string) string {
	if name == "" || strings.ContainsRune(name, 0) || path.IsAbs(name) || strings.Contains(name, `\`) {
		return ""
	}
	c := path.Clean(name)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") {
		return ""
	}
	return filepath.Join(dir, filepath.FromSlash(c))
}

func (u *unpacker) put(to string, r io.Reader, run bool) error {
	if u.files++; u.files > maxFiles {
		return errTooMuch
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if run {
		mode = 0o755
	}
	f, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, maxUnpacked-u.bytes+1))
	if u.bytes += n; u.bytes > maxUnpacked {
		err = errTooMuch
	}
	return errors.Join(err, f.Close())
}

// tgz unpacks npm's archive at a path: what's under its one top folder, whatever that's called. only
// keeps the files it says, nil for all.
func (u *unpacker) tgz(r io.Reader, at string, only func(string) bool) error {
	dir := inside(u.root, at)
	if dir == "" {
		return errors.New("an archive with nowhere to go")
	}
	z, err := gzip.NewReader(bufio.NewReaderSize(r, 256<<10))
	if err != nil {
		return err
	}
	t := tar.NewReader(z)
	for {
		h, err := t.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		_, name, ok := strings.Cut(strings.TrimPrefix(h.Name, "./"), "/")
		if !ok || h.Typeflag != tar.TypeReg || only != nil && !only(name) {
			continue // npm leaves links out too
		}
		to := inside(dir, name)
		if to == "" {
			continue
		}
		if err := u.put(to, t, h.Mode&0o111 != 0); err != nil {
			return err
		}
	}
}

// whl unpacks a wheel into the one folder they all share.
func (u *unpacker) whl(f *os.File, size int64) error {
	z, err := zip.NewReader(f, size)
	if err != nil {
		return err
	}
	for _, e := range z.File {
		if !e.Mode().IsRegular() {
			continue
		}
		name, run := e.Name, false
		if i := strings.Index(name, ".data/"); i > 0 && !strings.Contains(name[:i], "/") {
			kind, rest, _ := strings.Cut(name[i+len(".data/"):], "/")
			switch kind {
			case "purelib", "platlib":
				name = "site/" + rest
			case "scripts":
				name, run = "bin/"+rest, true
			case "data":
				name = rest // share/ and the like, beside the rest
			default:
				continue
			}
		} else {
			name = "site/" + name
		}
		to := inside(u.root, name)
		if to == "" {
			continue
		}
		r, err := e.Open()
		if err != nil {
			return err
		}
		err = u.put(to, r, run || e.Mode()&0o111 != 0)
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// command is one thing a package can start.
type command struct {
	name string
	file string // npm: the file, under the root
	call string // Python: module:function
}

var commandOK = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,80}$`)

// npmCommands are the commands a package in the tree has, and links each beside the others, where a
// program started by npx finds them.
func npmCommands(root string, pkg string) []command {
	dir := filepath.Join(root, "node_modules", filepath.FromSlash(pkg))
	b, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return nil
	}
	var p struct {
		Bin json.RawMessage `json:"bin"`
	}
	json.Unmarshal(b, &p)
	many := map[string]string{}
	var one string
	if json.Unmarshal(p.Bin, &one) == nil && one != "" {
		many[pkg[strings.LastIndex(pkg, "/")+1:]] = one
	} else {
		json.Unmarshal(p.Bin, &many)
	}
	var out []command
	for name, file := range many {
		at := inside(dir, strings.TrimPrefix(file, "/"))
		if !commandOK.MatchString(name) || at == "" {
			continue
		}
		if st, err := os.Stat(at); err != nil || !st.Mode().IsRegular() {
			continue
		}
		os.Chmod(at, 0o755)
		rel, _ := filepath.Rel(root, at)
		out = append(out, command{name: name, file: rel})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

func linkCommands(root string) {
	bins := filepath.Join(root, "node_modules", ".bin")
	os.MkdirAll(bins, 0o755)
	tops, _ := filepath.Glob(filepath.Join(root, "node_modules", "*"))
	scoped, _ := filepath.Glob(filepath.Join(root, "node_modules", "@*", "*"))
	for _, d := range append(tops, scoped...) {
		pkg, _ := filepath.Rel(filepath.Join(root, "node_modules"), d)
		for _, c := range npmCommands(root, filepath.ToSlash(pkg)) {
			os.Symlink(filepath.Join(root, c.file), filepath.Join(bins, c.name))
		}
	}
}

var (
	entryLine = regexp.MustCompile(`^\s*([A-Za-z0-9][A-Za-z0-9._-]{0,80})\s*=\s*([A-Za-z_][A-Za-z0-9_.]{0,200}):([A-Za-z_][A-Za-z0-9_.]{0,100})\s*(?:\[.*\])?\s*$`)
	distSeps  = regexp.MustCompile(`[-_.]+`)
)

// distInfo is the folder that describes an installed Python package.
func distInfo(root, pkg string) string {
	want := strings.ToLower(distSeps.ReplaceAllString(pkg, "-"))
	dirs, _ := filepath.Glob(filepath.Join(root, "site", "*.dist-info"))
	for _, d := range dirs {
		name, _, _ := strings.Cut(strings.TrimSuffix(filepath.Base(d), ".dist-info"), "-")
		if strings.ToLower(distSeps.ReplaceAllString(name, "-")) == want {
			return d
		}
	}
	return ""
}

func pythonCommands(root, pkg string) []command {
	b, err := os.ReadFile(filepath.Join(distInfo(root, pkg), "entry_points.txt"))
	if err != nil {
		return nil
	}
	var out []command
	in := false
	for _, l := range strings.Split(string(b), "\n") {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "[") {
			in = t == "[console_scripts]"
			continue
		}
		if m := entryLine.FindStringSubmatch(l); in && m != nil {
			out = append(out, command{name: m[1], call: m[2] + ":" + m[3]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

// readme is what the package says of itself, for the model to read.
func readme(root, runtime, pkg string) string {
	var b []byte
	if runtime == "node" {
		dir := filepath.Join(root, "node_modules", filepath.FromSlash(pkg))
		names, _ := os.ReadDir(dir)
		for _, e := range names {
			if n := strings.ToLower(e.Name()); e.Type().IsRegular() && (n == "readme.md" || n == "readme" || n == "readme.markdown" || n == "readme.txt") {
				b, _ = os.ReadFile(filepath.Join(dir, e.Name()))
				break
			}
		}
	} else if b, _ = os.ReadFile(filepath.Join(distInfo(root, pkg), "METADATA")); b != nil {
		if _, body, ok := strings.Cut(string(b), "\n\n"); ok {
			b = []byte(body)
		}
	}
	s := strings.ToValidUTF8(string(b), "")
	if len(s) > maxReadme {
		s = strings.ToValidUTF8(s[:maxReadme], "") + "\n[cut here: it goes on]"
	}
	return s
}

func (u *unpacker) archive(a Archive, r io.Reader) error {
	r = io.LimitReader(r, a.Size)
	defer io.Copy(io.Discard, r) // whatever it is, the next one starts after it
	switch a.Kind {
	case "tgz":
		return u.tgz(r, a.Path, nil)
	case "node":
		if err := u.tgz(r, "node", func(name string) bool { return name == "bin/node" }); err != nil {
			return err
		}
		return os.Chmod(filepath.Join(u.root, "node", "bin", "node"), 0o755)
	case "whl":
		f, err := os.CreateTemp(u.root, ".whl-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		defer f.Close()
		if _, err := io.Copy(f, r); err != nil {
			return err
		}
		return u.whl(f, a.Size)
	}
	return fmt.Errorf("an archive of a kind there isn't: %.20q", a.Kind)
}
