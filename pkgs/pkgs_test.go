package pkgs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRanges(t *testing.T) {
	for _, c := range []struct{ rng, in, out string }{
		{"^1.2.3", "1.2.3 1.9.0", "1.2.2 2.0.0 2.0.0-rc.1 1.3.0-beta.1"},
		{"^0.2.3", "0.2.3 0.2.9", "0.3.0 0.2.2"}, {"^0.0.3", "0.0.3", "0.0.4"}, {"^1", "1.0.0 1.9.9", "2.0.0"},
		{"~1.2.3", "1.2.3 1.2.9", "1.3.0"}, {"~1", "1.0.0 1.9.0", "2.0.0"},
		{"1.x", "1.0.0 1.5.0", "2.0.0 0.9.0"}, {"*", "0.0.1 9.9.9", ""}, {"", "1.0.0", ""},
		{">=18", "18.0.0 26.15.1", "17.9.9"}, {">= 18.0.0 <21", "18.0.0 20.9.0", "21.0.0"}, {">18", "19.0.0", "18.5.0"}, {"<=2.1", "2.1.9 1.0.0", "2.2.0"},
		{"1.2.3 - 2.3.4", "1.2.3 2.3.4", "2.3.5"}, {"1.2 - 2", "1.2.0 2.9.9", "3.0.0"},
		{"^18 || ^20 || >=22", "18.1.0 20.0.0 23.0.0", "19.0.0 21.0.0"},
		{"1.2.3", "1.2.3 v1.2.3", "1.2.4"}, {"=1.2.3", "1.2.3", "1.2.4"},
		{"^1.2.3-beta.2", "1.2.3-beta.2 1.2.3-beta.10 1.2.3 1.5.0", "1.2.3-beta.1 1.2.4-beta.5"},
	} {
		r, ok := parseRange(c.rng)
		if !ok {
			t.Errorf("%q isn't read", c.rng)
			continue
		}
		for _, v := range strings.Fields(c.in) {
			if sv, ok := parseSemver(v); !ok || !r.has(sv) {
				t.Errorf("%q leaves out %s", c.rng, v)
			}
		}
		for _, v := range strings.Fields(c.out) {
			if sv, ok := parseSemver(v); !ok || r.has(sv) {
				t.Errorf("%q has %s", c.rng, v)
			}
		}
	}
	order := strings.Fields("1.0.0-alpha 1.0.0-alpha.1 1.0.0-alpha.beta 1.0.0-beta 1.0.0-beta.2 1.0.0-beta.11 1.0.0-rc.1 1.0.0 1.0.1 1.10.0")
	for i := 1; i < len(order); i++ {
		a, _ := parseSemver(order[i-1])
		b, _ := parseSemver(order[i])
		if a.compare(b) >= 0 || b.compare(a) <= 0 {
			t.Errorf("%s isn't before %s", order[i-1], order[i])
		}
	}
	for _, v := range []string{"", "1", "1.2", "a.b.c", "1.2.3.4", "99999999999999999999.0.0"} {
		if _, ok := parseSemver(v); ok {
			t.Errorf("%q is a version", v)
		}
	}
}

func TestPythonVersions(t *testing.T) {
	order := strings.Fields("1.0.dev1 1.0a1 1.0b2 1.0rc1 1.0 1.0.post1 1.1 1.10 2024.1 1!0.1")
	for i := 1; i < len(order); i++ {
		a, ok1 := parsePy(order[i-1])
		b, ok2 := parsePy(order[i])
		if !ok1 || !ok2 || a.compare(b) >= 0 {
			t.Errorf("%s isn't before %s", order[i-1], order[i])
		}
	}
	for _, c := range []struct{ spec, in, out string }{
		{">=1.2,<2", "1.2 1.9", "2.0 1.1"}, {"~=1.4.2", "1.4.2 1.4.9", "1.5 1.4.1"}, {"~=1.4", "1.4 1.9", "2.0"},
		{"==1.2.*", "1.2 1.2.9", "1.3"}, {"!=1.5.*,>1", "1.4 1.6", "1.5.1 1.0"}, {"==1.0", "1.0 1.0.0 1.0+local", "1.0.1"},
		{">1.0", "1.1", "1.0 1.0.post1"}, {"", "1 2", ""},
	} {
		s, ok := parseSpecs(c.spec)
		if !ok {
			t.Errorf("%q isn't read", c.spec)
			continue
		}
		for _, v := range strings.Fields(c.in) {
			if pv, _ := parsePy(v); !s.has(pv) {
				t.Errorf("%q leaves out %s", c.spec, v)
			}
		}
		for _, v := range strings.Fields(c.out) {
			if pv, _ := parsePy(v); s.has(pv) {
				t.Errorf("%q has %s", c.spec, v)
			}
		}
	}
	env := Env{Python: "3.13.5", Arch: "amd64", Glibc: "2.41"}
	for marker, want := range map[string]bool{
		`python_version >= "3.9"`: true, `python_version < "3.11"`: false, `sys_platform == "win32"`: false, `sys_platform != "win32" and python_version>"3"`: true,
		`extra == "mcp"`: false, `platform_machine == "x86_64" or (os_name == "nt" and extra == "x")`: true, `"linux" in sys_platform`: true, `python_full_version < "3.13.4"`: false,
		`platform_python_implementation != 'PyPy'`: true, `extra == 'cli' and sys_platform == "linux"`: true,
	} {
		if got := applies(marker, env.markers(), "cli"); got != want {
			t.Errorf("%s: %v", marker, got)
		}
	}
	for name, can := range map[string]bool{
		"a-1.0-py3-none-any.whl": true, "a-1.0-cp313-cp313-manylinux_2_17_x86_64.manylinux2014_x86_64.whl": true, "a-1.0-cp39-abi3-manylinux_2_28_x86_64.whl": true,
		"a-1.0-cp313-cp313-manylinux_2_99_x86_64.whl": false, "a-1.0-cp312-cp312-manylinux_2_17_x86_64.whl": false, "a-1.0-cp313-cp313t-manylinux_2_17_x86_64.whl": false,
		"a-1.0-cp313-cp313-musllinux_1_2_x86_64.whl": false, "a-1.0-cp313-cp313-macosx_11_0_arm64.whl": false, "a-1.0-cp313-cp313-manylinux_2_17_aarch64.whl": false, "a-1.0.tar.gz": false,
	} {
		if (env.wheel(name) > 0) != can {
			t.Errorf("%s: %v", name, env.wheel(name))
		}
	}
}

// fake is both registries, with what a test puts in them.
type fake struct {
	*httptest.Server
	npm   map[string]map[string]any // name to its document
	pypi  map[string]map[string]any
	files map[string][]byte
	asked map[string]int
}

func newFake(t *testing.T) (*fake, *Registry) {
	f := &fake{npm: map[string]map[string]any{}, pypi: map[string]map[string]any{}, files: map[string][]byte{}, asked: map[string]int{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b, ok := f.files[r.URL.Path]; ok {
			w.Write(b)
			return
		}
		if name, ok := strings.CutPrefix(r.URL.Path, "/pypi/"); ok {
			name = strings.TrimSuffix(name, "/json")
			if d, ok := f.pypi[name]; ok {
				json.NewEncoder(w).Encode(d)
				return
			}
		} else if d, ok := f.npm[strings.TrimPrefix(r.URL.Path, "/")]; ok {
			json.NewEncoder(w).Encode(d)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(f.Close)
	return f, &Registry{Client: http.DefaultClient, UA: "anchor-lab/test", NPM: f.URL, PyPI: f.URL, Dir: t.TempDir()}
}

// node publishes a version on npm. more is its package.json, as JSON.
func (f *fake) node(name, version, more string) {
	d := f.npm[name]
	if d == nil {
		d = map[string]any{"dist-tags": map[string]any{}, "versions": map[string]any{}}
		f.npm[name] = d
	}
	v := map[string]any{}
	if err := json.Unmarshal([]byte("{"+more+"}"), &v); err != nil {
		panic(more + ": " + err.Error())
	}
	at := "/f/" + name + "-" + version + ".tgz"
	f.files[at] = []byte(name + version)
	sum := sha512.Sum512(f.files[at])
	v["name"], v["version"] = name, version
	v["dist"] = map[string]any{"tarball": f.URL + at, "integrity": "sha512-" + base64.StdEncoding.EncodeToString(sum[:])}
	d["versions"].(map[string]any)[version] = v
	d["dist-tags"].(map[string]any)["latest"] = version
}

// wheel publishes one on PyPI, or only its source when tag is empty.
func (f *fake) wheel(name, version, tag string, requires ...string) {
	if f.pypi[name] == nil {
		f.pypi[name] = map[string]any{"releases": map[string]any{}}
	}
	file, kind := name+"-"+version+"-"+tag+".whl", "bdist_wheel"
	if tag == "" {
		file, kind = name+"-"+version+".tar.gz", "sdist"
	}
	f.files["/f/"+file] = []byte(file)
	sum := sha256.Sum256([]byte(file))
	f.pypi[name]["releases"].(map[string]any)[version] = []any{map[string]any{"filename": file, "url": f.URL + "/f/" + file, "packagetype": kind, "digests": map[string]any{"sha256": hex.EncodeToString(sum[:])}}}
	f.pypi[name+"/"+version] = map[string]any{"info": map[string]any{"requires_dist": requires}}
}

func placed(p Plan) (out []string) {
	for _, f := range p.Files {
		out = append(out, strings.TrimSpace(strings.TrimPrefix(f.Path, "node_modules/")+" "+f.Name))
	}
	slices.Sort(out)
	return out
}

var box = Env{Python: "3.13.5", Arch: "amd64", Glibc: "2.41"}

func TestAnNPMPackage(t *testing.T) {
	f, r := newFake(t)
	f.node("dep", "1.4.0", `"hasInstallScript":true`)
	f.node("dep", "2.0.0", ``)
	f.node("old", "1.0.0", `"dependencies":{"dep":"^1.0.0"},"deprecated":"use another"`)
	f.node("peer", "3.1.0", ``)
	f.node("win", "1.0.0", `"os":["win32"]`)
	f.node("lin", "1.0.0", `"os":["linux"],"cpu":["x64"]`)
	f.node("@lab/srv-mcp", "0.9.0", `"bin":"old.js"`)
	f.node("@lab/srv-mcp", "1.0.0", `"bin":{"srv-mcp":"./bin/cli.js"},"engines":{"node":">=22 <25"},"dependencies":{"dep":"^2","old":"*","also":"npm:dep@1"},"optionalDependencies":{"win":"1","lin":"1","nowhere":"1"},"peerDependencies":{"peer":">=3"}`)
	ctx := context.Background()
	p, err := r.Plan(ctx, "npm", "@lab/srv-mcp", "", box)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"@lab/srv-mcp @lab/srv-mcp@1.0.0", "also dep@1.4.0", "dep dep@2.0.0", "lin lin@1.0.0", "old old@1.0.0", "old/node_modules/dep dep@1.4.0", "peer peer@3.1.0"}
	if got := placed(p); !slices.Equal(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
	if p.Bin != "node_modules/@lab/srv-mcp/bin/cli.js" || p.Node != "24.24.0" || p.Scripts != 2 || p.Old != 1 || !p.Fits || p.FitsNode("26.15.1") || !p.FitsNode("22.24.0") {
		t.Errorf("%+v", p)
	}
	if v, err := r.Latest(ctx, "npm", "@lab/srv-mcp", box); v != "1.0.0" || err != nil {
		t.Errorf("latest %q, %v", v, err)
	}
	f.node("lib", "1.0.0", ``)
	f.node("git", "1.0.0", `"bin":"x.js","dependencies":{"dep":"github:some/one"}`)
	f.node("lost", "1.0.0", `"bin":"x.js","dependencies":{"dep":"^9"}`)
	for name, why := range map[string]string{"nobody": Absent, "lib": NoCommand, "git": Unsupported, "lost": Absent, "../x": Unsupported} {
		_, err := r.Plan(ctx, "npm", name, "", box)
		var no *Refusal
		if !errors.As(err, &no) || no.Why != why {
			t.Errorf("%s: %v, want %s", name, err, why)
		}
	}
}

func TestAPythonPackage(t *testing.T) {
	f, r := newFake(t)
	f.wheel("base", "1.0", "py3-none-any")
	f.wheel("base", "2.0", "py3-none-any")
	f.wheel("base", "3.0b1", "py3-none-any")
	f.wheel("fast", "1.0", "cp313-cp313-manylinux_2_17_x86_64")
	f.wheel("fast", "1.1", "cp313-cp313-win_amd64")
	f.wheel("only-source", "1.0", "")
	f.wheel("pins", "1.0", "py3-none-any", "base<2")
	f.wheel("extra-thing", "1.0", "py3-none-any")
	f.wheel("srv-mcp", "1.0", "py3-none-any", "Base>=1", "pins", "fast; sys_platform == 'linux'", "only_source; sys_platform == 'win32'", "extra.thing; extra == 'mcp'")
	ctx := context.Background()
	p, err := r.Plan(ctx, "pypi", "Srv_MCP[mcp]", "", box)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"base@1.0", "extra-thing@1.0", "fast@1.0", "pins@1.0", "srv-mcp@1.0"}
	if got := placed(p); !slices.Equal(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
	if p, err = r.Plan(ctx, "pypi", "srv-mcp", "", box); err != nil || len(p.Files) != 4 {
		t.Errorf("without the extra: %q, %v", placed(p), err)
	}
	// two of its needs clash in their newest versions, and one has an older version that suits the other
	for _, v := range []string{"5.0", "5.1", "5.2", "6.0"} {
		f.wheel("shared", v, "py3-none-any")
		f.wheel("tool", v, "py3-none-any", "shared=="+v)
	}
	f.wheel("core", "1.0", "py3-none-any", "shared==5.1")
	f.wheel("clash", "1.0", "py3-none-any", "tool>=5", "core")
	if p, err = r.Plan(ctx, "pypi", "clash", "", box); err != nil || !slices.Equal(placed(p), []string{"clash@1.0", "core@1.0", "shared@5.1", "tool@5.1"}) {
		t.Errorf("going back: %q, %v", placed(p), err)
	}
	f.wheel("moved-on", "1.0", "py3-none-any")
	f.wheel("moved-on", "2.0", "py3-none-any", "only-source")
	f.wheel("a", "1.0", "py3-none-any", "base>=2", "pins")
	f.wheel("b", "1.0", "py3-none-any", "x @ https://example.com/x.whl")
	for name, why := range map[string]string{"nobody": Absent, "only-source": NeedsBuild, "moved-on": NeedsBuild, "a": Conflict, "b": Unsupported} {
		_, err := r.Plan(ctx, "pypi", name, "", box)
		var no *Refusal
		if !errors.As(err, &no) || no.Why != why {
			t.Errorf("%s: %v, want %s", name, err, why)
		}
	}
}

// A file is kept when it's what the registry's hash says, from the registry, and at no other time.
func TestFetch(t *testing.T) {
	f, r := newFake(t)
	f.node("one", "1.0.0", `"bin":"x.js"`)
	ctx := context.Background()
	p, err := r.Plan(ctx, "npm", "one", "", box)
	if err != nil {
		t.Fatal(err)
	}
	paths, size, err := r.Fetch(ctx, p)
	if err != nil || len(paths) != 1 || size != int64(len("one1.0.0")) {
		t.Fatalf("%v %d %v", paths, size, err)
	}
	if b, _ := os.ReadFile(paths[0]); !bytes.Equal(b, []byte("one1.0.0")) {
		t.Errorf("kept %q", b)
	}
	f.files["/f/one-1.0.0.tgz"] = []byte("another") // it's here, so it isn't fetched
	if again, _, err := r.Fetch(ctx, p); err != nil || again[0] != paths[0] {
		t.Errorf("the second time: %v", err)
	}
	for name, bad := range map[string]File{
		"elsewhere":          {Name: "x", URL: "https://example.com/x.tgz", Sum: "sha256:" + strings.Repeat("0", 64)},
		"with no hash":       {Name: "x", URL: f.URL + "/f/one-1.0.0.tgz"},
		"with a user":        {Name: "x", URL: "https://registry.npmjs.org@example.com/x", Sum: "sha256:" + strings.Repeat("0", 64)},
		"in the clear":       {Name: "x", URL: "http://registry.npmjs.org/x", Sum: "sha256:" + strings.Repeat("0", 64)},
		"with a path for it": {Name: "x", URL: f.URL + "/f/one-1.0.0.tgz", Sum: "sha256:../../../../etc/passwd"},
	} {
		if _, _, err := r.Fetch(ctx, Plan{Files: []File{bad}}); err == nil {
			t.Errorf("a file %s was fetched", name)
		}
	}
	if testing.Short() {
		return // the next is tried three times, seconds apart
	}
	wrong := p.Files[0]
	wrong.Sum = fmt.Sprintf("sha256:%064d", 1)
	if _, _, err := r.Fetch(ctx, Plan{Files: []File{wrong}}); err == nil {
		t.Error("a file that isn't its hash was kept")
	}
	if kept, _ := os.ReadDir(r.Dir); len(kept) != 1 {
		t.Errorf("%d files are kept", len(kept))
	}
	r.Sweep(time.Now().Add(time.Hour))
	if kept, _ := os.ReadDir(r.Dir); len(kept) != 0 {
		t.Errorf("%d files after a sweep", len(kept))
	}
}

// The Node in a pen is one this file names by its hash, for both kinds of machine.
func TestNodes(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, v := range Nodes {
			f, ok := (&Registry{}).NodeFile(v, arch)
			if _, _, good := hasher(f.Sum); !ok || !good || !strings.HasPrefix(f.URL, "https://registry.npmjs.org/node-linux-") {
				t.Errorf("%s %s: %+v", arch, v, f)
			}
		}
	}
	if _, ok := (&Registry{}).NodeFile("26.15.1", "riscv64"); ok {
		t.Error("a Node for a machine there's none for")
	}
}
