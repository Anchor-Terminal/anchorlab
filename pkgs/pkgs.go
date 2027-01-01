// Package pkgs works out what a published package needs to run, and fetches it: the versions npm or
// pip would pick, the files they come as, and where each goes. It reads the registries' own data and
// runs nothing of anyone's. Installing with npm or pip would run strangers' code on a machine with a
// network, and the lab never does: what's fetched here is opened in a pen (package pen), which has none.
//
// What a registry says is a stranger's word too. Every answer is size-capped, every name and version
// checked before it's used in an address or a path, and a file is kept only when it has the hash the
// registry gave for it.
package pkgs

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Most of a package the lab takes on. The biggest servers looked at on 1 January 2027 had some 800
// packages and 250 MB.
const (
	MaxPackages = 1500
	MaxFetch    = 400 << 20 // bytes of one server's files, as they're fetched
	maxFile     = 200 << 20
	maxMeta     = 64 << 20 // one answer of a registry: npm's for a package with thousands of versions is long
)

// Why a package can't be tried, in words from this list (Refusal.Why).
const (
	Absent      = "absent"      // the registry has no such package, or no version of it
	NeedsBuild  = "needs-build" // it, or something it needs, is only published as source to compile
	Unsupported = "unsupported" // it asks for something other than the registry: git, an address, another system
	Conflict    = "conflict"    // no set of versions satisfies everything
	TooBig      = "too-big"
	NoCommand   = "no-command" // it has nothing to start
)

// Refusal is a package that can't be tried, and whose doing that is: the package's, never the lab's.
type Refusal struct{ Why, Detail string }

func (r *Refusal) Error() string { return r.Why + ": " + r.Detail }

func refuse(why, format string, args ...any) error {
	return &Refusal{why, fmt.Sprintf(format, args...)}
}

// Env is the machine a package is worked out for, as the pen describes itself.
type Env struct {
	Python string `json:"python"` // 3.13.5
	Arch   string `json:"arch"`   // Go's word: amd64, arm64
	Glibc  string `json:"glibc"`  // 2.41
}

// Plan is everything a package needs to run.
type Plan struct {
	Registry string `json:"registry"` // npm | pypi
	Name     string `json:"name"`
	Version  string `json:"version"`
	Files    []File `json:"files"`
	// Bin is what to start: a path under the root for npm. For PyPI the wheel says, so the pen finds it
	Bin string `json:"bin,omitempty"`
	// Scripts is how many of the packages would have run a script of their own while being installed,
	// which the lab doesn't do, and Old how many their authors say not to use any more
	Scripts int `json:"scripts,omitempty"`
	Old     int `json:"old,omitempty"`
	// Engine is the version of Node or Python the package asks for, and Fits whether the pen has one
	Engine string `json:"engine,omitempty"`
	Fits   bool   `json:"fits"`
	Node   string `json:"node,omitempty"` // the Node it was worked out for, one of Nodes
}

// Nodes are the versions of Node a pen can have, the newest first. Debian's is older than what a
// quarter of the listed servers ask for, so Node comes from npm's own registry, as the package
// node-linux-<arch>, by the hash written here and through the same door as everything else. It's put
// in the pen with the server and never on the machine. The one in 26.15.1 is the same file, byte for
// byte, as nodejs.org's (compared on 1 January 2027).
var Nodes = []string{"26.15.1", "24.24.0", "22.24.0"}

var nodeSums = map[string]string{
	"x64/26.15.1":   "sha512-82fwYN3CqtVzekJVN9X42nvUc15qwR7kfgT0+njmxH/edUbwyqicOE+8pZ0CMxFqb1lZRi6kUjpoN7JQ5fkmLQ==",
	"x64/24.24.0":   "sha512-xYN4A7XAcYxmqIBttSk7fqc+bJzsZoID7vOkRt0Q15P21Sjc9NdoOQWk94YYs8LQNaCUhN7P0Kz0quC7Q6+/TA==",
	"x64/22.24.0":   "sha512-vZYPlB3Ivt4JXaj4/JyQy3FOgL8BrEwEoNMhjDA5NgzfkuuoYq3alI41jqdAMjOXbTp1Uc4mLtkU4YJFeVkKIw==",
	"arm64/26.15.1": "sha512-NK7EaNKQmgpHGI3bk48eZsXdgLUlg5Bj3kFw0xZqdDcNnZqlIZzcmUeR9NmMTIanFSIpVzrcTi9zOzfdFoyxFQ==",
	"arm64/24.24.0": "sha512-pxQg6NSyNSbDkc/kp1M+AiVWL5piml+GwA7qVlho/cwdJ/7EHbxWGlyM4rnaDtsSN6opRIRQb3mt0tzoslDotQ==",
	"arm64/22.24.0": "sha512-+QnrFxw9BR1/ucZqYz0vDhgTJ3twG6NC0w3zzOVRdeJvSGgE09t+FWRzTz2IRL2eNUkYx22WFoA28DKqe9mLHg==",
}

// NodeFile is one of Nodes as a file to fetch.
func (r *Registry) NodeFile(version, arch string) (File, bool) {
	cpu := npmCPU[arch]
	sum := nodeSums[cpu+"/"+version]
	name := "node-linux-" + cpu
	return File{Name: name + "@" + version, URL: r.npmURL() + "/" + name + "/-/" + name + "-" + version + ".tgz", Sum: integrity(sum, ""), Path: "node"}, sum != ""
}

var npmCPU = map[string]string{"amd64": "x64", "arm64": "arm64"}

// File is one archive of a plan.
type File struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Sum  string `json:"sum"`  // sha512:<hex>, sha256:<hex>, or sha1:<hex> for what npm has nothing better for
	Path string `json:"path"` // where it's unpacked, under the root; "" for a wheel, which goes in one folder with the rest
}

// Sum names a plan: the same one for the same set of files.
func (p Plan) Sum() string {
	h := sha256.New()
	files := append([]File(nil), p.Files...)
	sort.Slice(files, func(i, j int) bool {
		return files[i].Path+files[i].Name < files[j].Path+files[j].Name
	})
	for _, f := range files {
		fmt.Fprintf(h, "%s\n%s\n", f.Path, f.Sum)
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// Registry reads npm and PyPI.
type Registry struct {
	Client *http.Client
	UA     string
	NPM    string // https://registry.npmjs.org when empty; tests have their own
	PyPI   string // https://pypi.org
	Dir    string // where fetched files are kept, by their hash

	mu   sync.Mutex
	npm  map[string]kept[*npmDoc]
	pypi map[string]kept[*pypiDoc]
	rel  map[string]*pypiRelease // a version's own data doesn't change
}

type kept[T any] struct {
	v  T
	at time.Time
}

const (
	keepMeta = 12 * time.Hour
	keepDocs = 500 // packages' data held when another is begun: all of the list's at once were 800 MB
)

func (r *Registry) npmURL() string  { return first(r.NPM, "https://registry.npmjs.org") }
func (r *Registry) pypiURL() string { return first(r.PyPI, "https://pypi.org") }

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Plan works out a package. version is a range as the registry writes one, or empty for what a person
// installing it today would get.
func (r *Registry) Plan(ctx context.Context, registry, name, version string, env Env) (Plan, error) {
	r.mu.Lock()
	if len(r.npm)+len(r.pypi) > keepDocs {
		r.npm, r.pypi, r.rel = nil, nil, nil
	}
	r.mu.Unlock()
	switch registry {
	case "npm":
		return r.planNPM(ctx, name, version, env)
	case "pypi":
		return r.planPyPI(ctx, name, version, env)
	}
	return Plan{}, refuse(Unsupported, "the lab doesn't read %q", registry)
}

var errGone = errors.New("no such thing there")

// get reads one JSON answer of a registry.
func (r *Registry) get(ctx context.Context, addr, accept string, into any) error {
	var last error
	for try := range 3 {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(try) * 2 * time.Second):
			}
		}
		b, status, err := r.read(ctx, addr, accept, maxMeta)
		switch {
		case err != nil:
			last = err
			continue
		case status == 404 || status == 410:
			return errGone
		case status == 429 || status >= 500:
			last = fmt.Errorf("HTTP %d", status)
			continue
		case status != 200:
			return fmt.Errorf("HTTP %d", status)
		}
		if err := json.Unmarshal(b, into); err != nil {
			return fmt.Errorf("not the registry's JSON: %w", err)
		}
		return nil
	}
	return last
}

func (r *Registry) read(ctx context.Context, addr, accept string, most int64) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", addr, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", r.UA)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := r.Client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, most+1))
	if err != nil {
		return nil, 0, err
	}
	if int64(len(b)) > most {
		return nil, 0, refuse(TooBig, "over %d MB in one answer", most>>20)
	}
	return b, resp.StatusCode, nil
}

// hosts are the only places a file is fetched from, whatever an address in the registry's data says.
var hosts = map[string]bool{"registry.npmjs.org": true, "files.pythonhosted.org": true}

func (r *Registry) allowed(addr string) bool {
	u, err := url.Parse(addr)
	if err != nil || u.User != nil {
		return false
	}
	for _, own := range []string{r.NPM, r.PyPI} { // a test's registry
		if o, err := url.Parse(own); err == nil && own != "" && o.Host == u.Host {
			return true
		}
	}
	return u.Scheme == "https" && hosts[u.Host]
}

func hasher(sum string) (hash.Hash, string, bool) {
	kind, want, _ := strings.Cut(sum, ":")
	switch {
	case kind == "sha512" && len(want) == 128:
		return sha512.New(), want, true
	case kind == "sha256" && len(want) == 64:
		return sha256.New(), want, true
	case kind == "sha1" && len(want) == 40:
		return sha1.New(), want, true
	}
	return nil, "", false
}

// integrity turns npm's "sha512-<base64>" into this package's form, the strongest it has.
func integrity(s, shasum string) string {
	for _, one := range strings.Fields(s) {
		if b64, ok := strings.CutPrefix(one, "sha512-"); ok {
			if b, err := base64.StdEncoding.DecodeString(strings.SplitN(b64, "?", 2)[0]); err == nil && len(b) == 64 {
				return "sha512:" + hex.EncodeToString(b)
			}
		}
	}
	if b, err := hex.DecodeString(shasum); err == nil && len(b) == 20 {
		return "sha1:" + hex.EncodeToString(b)
	}
	return ""
}

// Fetch gets every file of a plan and returns where each is kept, in the plan's order. A file that's
// there already isn't fetched again, and one that doesn't have its hash is never kept.
func (r *Registry) Fetch(ctx context.Context, p Plan) ([]string, int64, error) {
	if err := os.MkdirAll(r.Dir, 0o750); err != nil {
		return nil, 0, err
	}
	paths, sizes, errs := make([]string, len(p.Files)), make([]int64, len(p.Files)), make([]error, len(p.Files))
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var wg sync.WaitGroup
	lane := make(chan struct{}, 8)
	for i, f := range p.Files {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lane <- struct{}{}
			defer func() { <-lane }()
			if ctx.Err() != nil {
				errs[i] = ctx.Err()
				return
			}
			if paths[i], sizes[i], errs[i] = r.fetch(ctx, f); errs[i] != nil {
				stop()
			}
		}()
	}
	wg.Wait()
	var total int64
	for _, n := range sizes {
		total += n
	}
	for _, err := range errs { // what went wrong first, not what was stopped because of it
		if err != nil && !errors.Is(err, context.Canceled) {
			return nil, total, err
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, total, err
	}
	if total > MaxFetch {
		return nil, total, refuse(TooBig, "%d MB to fetch", total>>20)
	}
	return paths, total, nil
}

func (r *Registry) fetch(ctx context.Context, f File) (string, int64, error) {
	h, want, ok := hasher(f.Sum)
	if !ok {
		return "", 0, refuse(Unsupported, "%s has no hash to check it by", f.Name)
	}
	kind, _, _ := strings.Cut(f.Sum, ":")
	path := filepath.Join(r.Dir, kind+"-"+want)
	if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
		now := time.Now()
		os.Chtimes(path, now, now) // Sweep goes by when a file was last used
		return path, st.Size(), nil
	}
	if !r.allowed(f.URL) {
		return "", 0, refuse(Unsupported, "%s is published somewhere other than the registry", f.Name)
	}
	var size int64
	var err error
	for try := range 3 {
		if try > 0 {
			select {
			case <-ctx.Done():
				return "", 0, ctx.Err()
			case <-time.After(time.Duration(try) * 2 * time.Second):
			}
		}
		var again bool
		if size, again, err = r.download(ctx, f, h, want, path); err == nil || !again {
			break
		}
	}
	return path, size, err
}

// download writes a file to where it's kept as it comes, so a big one isn't held in memory, and keeps it
// when it's what its hash says. again is whether another try could go better.
func (r *Registry) download(ctx context.Context, f File, h hash.Hash, want, path string) (size int64, again bool, err error) {
	req, err := http.NewRequestWithContext(ctx, "GET", f.URL, nil)
	if err != nil {
		return 0, false, err
	}
	req.Header.Set("User-Agent", r.UA)
	resp, err := r.Client.Do(req)
	if err != nil {
		return 0, true, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return 0, resp.StatusCode == 429 || resp.StatusCode >= 500, fmt.Errorf("%s: HTTP %d", f.Name, resp.StatusCode)
	}
	t, err := os.CreateTemp(r.Dir, ".fetch-*")
	if err != nil {
		return 0, false, err
	}
	defer func() {
		if err != nil {
			os.Remove(t.Name())
		}
	}()
	h.Reset()
	size, err = io.Copy(io.MultiWriter(t, h), io.LimitReader(resp.Body, maxFile+1))
	if err = errors.Join(err, t.Chmod(0o640), t.Close()); err != nil {
		return 0, true, err
	}
	if size > maxFile {
		return 0, false, refuse(TooBig, "%s is over %d MB", f.Name, maxFile>>20)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return 0, true, fmt.Errorf("%s isn't the file the registry says it is", f.Name)
	}
	return size, false, os.Rename(t.Name(), path)
}

// Latest is the version a person installing a package today would get.
func (r *Registry) Latest(ctx context.Context, registry, name string, env Env) (string, error) {
	switch registry {
	case "npm":
		d, err := r.npmDoc(ctx, name)
		if err != nil {
			return "", err
		}
		on, _ := parseSemver(Nodes[0])
		if v := d.pick("latest", on); v != nil {
			return v.Version, nil
		}
	case "pypi":
		q, ok := parseRequirement(name)
		if !ok {
			break
		}
		d, err := r.pypiDoc(ctx, q.name)
		if err != nil {
			return "", err
		}
		if k, _ := env.choose(d, []pySpecs{q.specs}, nil); k != nil {
			return k.version, nil
		}
	}
	return "", refuse(Absent, "%s has no version of %s", registry, name)
}

// Forget drops what was read of the registries, which is a lot to hold between two rounds of the list.
func (r *Registry) Forget() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.npm, r.pypi, r.rel = nil, nil, nil
}

// Sweep removes the files not used since before, so what's kept is what the list needs.
func (r *Registry) Sweep(before time.Time) {
	entries, _ := os.ReadDir(r.Dir)
	for _, e := range entries {
		if i, err := e.Info(); err == nil && i.Mode().IsRegular() && i.ModTime().Before(before) {
			os.Remove(filepath.Join(r.Dir, e.Name()))
		}
	}
}
