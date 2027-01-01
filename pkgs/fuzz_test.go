package pkgs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
	"time"
)

// What a registry says of versions is anybody's text. Comparing two is the same from both sides, and nothing
// that's read hangs or falls over.
func FuzzVersions(f *testing.F) {
	for _, s := range []string{"1.2.3", "^1.2.3-beta.1 || >=2 <3", "1!2.0rc1.post2.dev3+a.b", "~=1.4,!=1.5.*", `python_version < "3.9" and (extra == 'x' or "a" in os_name)`, "name[a,b]>=1 ; x", "name @ https://x"} {
		f.Add(s, "1.2.3")
	}
	// two of the same release, which is where comparing them is hard and chance seldom goes
	f.Add("1.2.3-alpha.beta", "1.2.3-alpha.1")
	f.Add("2.0rc1.post2.dev3+a.b", "2.0rc1.dev3+a.1")
	f.Fuzz(func(t *testing.T, a, b string) {
		if v, ok := parseSemver(a); ok {
			if w, ok := parseSemver(b); ok && v.compare(w) != -w.compare(v) {
				t.Fatalf("%q and %q", a, b)
			}
			if v.compare(v) != 0 {
				t.Fatalf("%q isn't itself", a)
			}
			if r, ok := parseRange(a); ok && !r.has(v) {
				t.Fatalf("the range %q hasn't got itself", a)
			}
		}
		if r, ok := parseRange(a); ok {
			if v, ok := parseSemver(b); ok {
				r.has(v)
			}
		}
		if v, ok := parsePy(a); ok {
			if w, ok := parsePy(b); ok && v.compare(w) != -w.compare(v) {
				t.Fatalf("%q and %q", a, b)
			}
		}
		if s, ok := parseSpecs(a); ok {
			if v, ok := parsePy(b); ok {
				s.has(v)
			}
		}
		parseRequirement(a)
		applies(a, box.markers(), b)
		box.wheel(a)
		integrity(a, b)
	})
}

type direct struct{ http.Handler }

func (d direct) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	d.ServeHTTP(w, r)
	return w.Result(), nil
}

// A package's own data, whatever it is, puts files nowhere but under the root, and fetches none from
// anywhere but the registry.
func FuzzPackage(f *testing.F) {
	f.Add(`{"dependencies":{"x":"1","y":"npm:x@*"},"bin":"./a.js"}`, `{"dependencies":{"x":"*"}}`)
	f.Add(`{"bin":{"x":"../../etc/passwd"},"peerDependencies":{"x":"1"}}`, `{"os":["!linux"]}`)
	f.Add(`{"bin":"a","dependencies":{"../../up":"1","x":"file:../y"}}`, `{"bundleDependencies":true}`)
	f.Fuzz(func(t *testing.T, top, dep string) {
		// no server of its own: the spare cores' service, which runs this, may open no network socket
		answer := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			v := map[string]any{}
			name := strings.TrimPrefix(r.URL.Path, "/")
			switch name {
			case "srv":
				json.Unmarshal([]byte(top), &v)
			case "x":
				json.Unmarshal([]byte(dep), &v)
			default:
				http.NotFound(w, r)
				return
			}
			if v == nil {
				v = map[string]any{}
			}
			v["name"], v["version"] = name, "1.0.0"
			v["dist"] = map[string]any{"tarball": "https://registry.npmjs.org/a.tgz", "integrity": "sha512-82fwYN3CqtVzekJVN9X42nvUc15qwR7kfgT0+njmxH/edUbwyqicOE+8pZ0CMxFqb1lZRi6kUjpoN7JQ5fkmLQ=="}
			json.NewEncoder(w).Encode(map[string]any{"dist-tags": map[string]any{"latest": "1.0.0"}, "versions": map[string]any{"1.0.0": v}})
		})
		ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
		defer stop()
		r := &Registry{Client: &http.Client{Transport: direct{answer}}, NPM: "http://registry.invalid"}
		p, err := r.Plan(ctx, "npm", "srv", "", box)
		if ctx.Err() != nil {
			t.Fatal("it never ends")
		}
		if err != nil {
			return
		}
		for _, f := range p.Files {
			if f.Path != path.Clean(f.Path) || !strings.HasPrefix(f.Path, "node_modules/") || strings.Contains(f.Path, "..") {
				t.Fatalf("%q is unpacked at %q", f.Name, f.Path)
			}
		}
		if p.Bin != path.Clean(p.Bin) || !strings.HasPrefix(p.Bin, "node_modules/srv/") {
			t.Fatalf("it starts %q", p.Bin)
		}
	})
}
