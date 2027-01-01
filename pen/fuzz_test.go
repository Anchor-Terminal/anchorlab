package pen

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An archive puts nothing outside its folder, whatever its names are, and makes no links.
func FuzzUnpack(f *testing.F) {
	f.Add("package/a.js", "package/../../b", byte(tar.TypeReg), "x")
	f.Add("/abs", "package/node_modules/../../..", byte(tar.TypeSymlink), "/etc/passwd")
	f.Add("./package/./x", `package\..\..\y`, byte(tar.TypeLink), "..")
	f.Fuzz(func(t *testing.T, a, b string, kind byte, link string) {
		var buf bytes.Buffer
		z := gzip.NewWriter(&buf)
		w := tar.NewWriter(z)
		for i, name := range []string{a, b} {
			h := &tar.Header{Name: name, Mode: 0o777, Size: 1, Typeflag: tar.TypeReg}
			if i == 1 {
				h.Typeflag, h.Linkname = kind, link
				if kind != tar.TypeReg {
					h.Size = 0
				}
			}
			if w.WriteHeader(h) != nil {
				return
			}
			if h.Size == 1 {
				w.Write([]byte("x"))
			}
		}
		w.Close()
		z.Close()
		top := t.TempDir()
		root := filepath.Join(top, "a", "b", "app")
		(&unpacker{root: root}).tgz(bytes.NewReader(buf.Bytes()), "node_modules/x", nil)
		filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && (!strings.HasPrefix(p, filepath.Join(root, "node_modules", "x")+"/") || !d.Type().IsRegular()) {
				t.Fatalf("%q and %q made %s, %v", a, b, p, d.Type())
			}
			return nil
		})
		if at := inside(root, a); at != "" && !strings.HasPrefix(at, root+"/") {
			t.Fatalf("%q goes to %s", a, at)
		}
	})
}

// The harness's end of a pen belongs to whoever has the other: a server could have taken it over. Whatever
// it sends, what the harness makes of it is capped and in words it knows, and it never falls over.
func FuzzThePensOtherEnd(f *testing.F) {
	f.Add([]byte(`{"op":"seen","ok":true,"body":{"names":["a.example.com"],"opened":["ssh","made up"]}}`))
	f.Add([]byte("{\"op\":\"exit\",\"body\":{\"code\":1,\"stderr\":\"\\u001b[2J\"}}\n{\"op\":\"exit\"}\n{\"op\":\"out\",\"line\":\"{\\\"id\\\":1,\\\"method\\\":\\\"ping\\\"}\"}"))
	f.Add([]byte("not a line\n{\"op\":\"out\"}"))
	f.Fuzz(func(t *testing.T, sent []byte) {
		a, b := net.Pipe()
		p := Open(a)
		go func() {
			b.SetDeadline(time.Now().Add(5 * time.Second))
			go func() { // what the harness says is read, and ignored
				buf := make([]byte, 4096)
				for {
					if _, err := b.Read(buf); err != nil {
						return
					}
				}
			}()
			b.Write(append(sent, '\n'))
			b.Close()
		}()
		<-p.gone
		p.Close()
		if x, ended := p.Ended(); ended && (len(x.Stderr) > maxStderr || strings.ContainsRune(x.Stderr, 0x1b) || len(x.Signal) > 40) {
			t.Fatalf("%+v", x)
		}
	})
}

// A name server's question is read without going past its end, and what's kept of it can be written down.
func FuzzQuestion(f *testing.F) {
	f.Add([]byte("\x12\x34\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x03API\x07example\x03com\x00\x00\x01\x00\x01"))
	f.Fuzz(func(t *testing.T, b []byte) {
		name, end := question(b)
		if end > len(b) || end == 0 && name != "" {
			t.Fatalf("%q ends at %d of %d", name, end, len(b))
		}
	})
}

// A package says what its commands are, and where: none of them is outside it.
func FuzzCommands(f *testing.F) {
	f.Add(`{"bin":{"a":"./x.js","../b":"x.js","c":"../../x.js"}}`, "[console_scripts]\na = b:c\n")
	f.Fuzz(func(t *testing.T, pkg, entries string) {
		root := t.TempDir()
		dir := filepath.Join(root, "node_modules", "p")
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkg), 0o644)
		os.WriteFile(filepath.Join(dir, "x.js"), nil, 0o644)
		os.WriteFile(filepath.Join(root, "x.js"), nil, 0o644)
		for _, c := range npmCommands(root, "p") {
			if !commandOK.MatchString(c.name) || !strings.HasPrefix(c.file, "node_modules/p/") {
				b, _ := json.Marshal(pkg)
				t.Fatalf("%s has a command %+v", b, c)
			}
		}
		info := filepath.Join(root, "site", "p-1.dist-info")
		os.MkdirAll(info, 0o755)
		os.WriteFile(filepath.Join(info, "entry_points.txt"), []byte(entries), 0o644)
		for _, c := range pythonCommands(root, "p") {
			if !commandOK.MatchString(c.name) || strings.ContainsAny(c.call, " \n\"'();") {
				t.Fatalf("%q has a command %+v", entries, c)
			}
		}
	})
}
