package pkgs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

type npmDoc struct {
	Tags     map[string]string      `json:"dist-tags"`
	Versions map[string]*npmVersion `json:"versions"`
}

type npmVersion struct {
	Name      string            `json:"name"`
	Version   string            `json:"version"`
	Deps      map[string]string `json:"dependencies"`
	Optional  map[string]string `json:"optionalDependencies"`
	Peers     map[string]string `json:"peerDependencies"`
	PeersMeta map[string]struct {
		Optional bool `json:"optional"`
	} `json:"peerDependenciesMeta"`
	Bundled    json.RawMessage `json:"bundleDependencies"`
	BundledToo json.RawMessage `json:"bundledDependencies"`
	Bin        json.RawMessage `json:"bin"`
	Engines    json.RawMessage `json:"engines"`
	OS         json.RawMessage `json:"os"`
	CPU        json.RawMessage `json:"cpu"`
	Libc       json.RawMessage `json:"libc"`
	Script     bool            `json:"hasInstallScript"`
	Deprecated json.RawMessage `json:"deprecated"`
	Locked     bool            `json:"_hasShrinkwrap"`
	Dist       struct {
		Tarball   string `json:"tarball"`
		Integrity string `json:"integrity"`
		Shasum    string `json:"shasum"`
	} `json:"dist"`
}

var npmName = regexp.MustCompile(`^(@[a-zA-Z0-9~-][a-zA-Z0-9._~-]{0,100}/)?[a-zA-Z0-9_~-][a-zA-Z0-9._~-]{0,212}$`)

func (r *Registry) npmDoc(ctx context.Context, name string) (*npmDoc, error) {
	if !npmName.MatchString(name) {
		return nil, refuse(Unsupported, "%.80q isn't a package's name", name)
	}
	r.mu.Lock()
	k, ok := r.npm[name]
	r.mu.Unlock()
	if ok && time.Since(k.at) < keepMeta {
		return k.v, nil
	}
	var d npmDoc
	// the short form: what an installer reads
	err := r.get(ctx, r.npmURL()+"/"+strings.Replace(url.PathEscape(name), "%40", "@", 1), "application/vnd.npm.install-v1+json", &d)
	if errors.Is(err, errGone) || err == nil && len(d.Versions) == 0 {
		return nil, refuse(Absent, "npm has no %s", name)
	}
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	if r.npm == nil {
		r.npm = map[string]kept[*npmDoc]{}
	}
	r.npm[name] = kept[*npmDoc]{&d, time.Now()}
	r.mu.Unlock()
	return &d, nil
}

// pick is the version npm would install for a range: the one tagged latest when it's in it, and
// otherwise the highest, one that says it runs on this Node and isn't deprecated first.
func (d *npmDoc) pick(want string, on semver) *npmVersion {
	want = strings.TrimSpace(want)
	if v, ok := d.Tags[want]; ok {
		return d.Versions[v]
	}
	rng, ok := parseRange(want)
	if !ok {
		return nil
	}
	if latest := d.Tags["latest"]; latest != "" {
		if v, ok := parseSemver(latest); ok && rng.has(v) && d.Versions[latest] != nil && d.Versions[latest].fits(on) {
			return d.Versions[latest]
		}
	}
	var best *npmVersion
	var bestV semver
	rank := func(v *npmVersion) (n int) {
		if v.fits(on) {
			n += 2
		}
		if !said(v.Deprecated) {
			n++
		}
		return n
	}
	for s, v := range d.Versions {
		sv, ok := parseSemver(s)
		if !ok || v == nil || !rng.has(sv) {
			continue
		}
		if best == nil || rank(v) > rank(best) || rank(v) == rank(best) && sv.compare(bestV) > 0 {
			best, bestV = v, sv
		}
	}
	return best
}

// fits says whether a version runs on this Node, by its own word. One that says nothing does.
func (v *npmVersion) fits(on semver) bool {
	rng, ok := parseRange(v.node())
	return !ok || rng.has(on)
}

// FitsNode says whether a package says it runs on a version of Node. One that says nothing runs on any.
func (p Plan) FitsNode(version string) bool {
	on, ok := parseSemver(version)
	rng, says := parseRange(p.Engine)
	return ok && (!says || p.Engine == "" || rng.has(on))
}

func (v *npmVersion) node() string {
	var e struct {
		Node string `json:"node"`
	}
	json.Unmarshal(v.Engines, &e)
	return e.Node
}

func said(m json.RawMessage) bool {
	s := strings.TrimSpace(string(m))
	return s != "" && s != "null" && s != "false" && s != `""`
}

func words(m json.RawMessage) []string {
	var many []string
	if json.Unmarshal(m, &many) == nil {
		return many
	}
	var one string
	if json.Unmarshal(m, &one) == nil && one != "" {
		return []string{one}
	}
	return nil
}

// allows reads os, cpu and libc: a list of what's allowed, or of what isn't with a ! before it.
func allows(list []string, have string) bool {
	if len(list) == 0 {
		return true
	}
	yes := false
	for _, w := range list {
		if w == "!"+have {
			return false
		}
		yes = yes || w == have || w == "any" || strings.HasPrefix(w, "!")
	}
	return yes
}

func (v *npmVersion) runs(env Env) bool {
	cpu := npmCPU[env.Arch]
	if strings.HasSuffix(v.Name, "-musl") || strings.Contains(v.Name, "-musl-") || strings.Contains(v.Name, "linuxmusl") {
		return false // the other libc's build of the same thing, when the registry's short form leaves that out
	}
	return allows(words(v.OS), "linux") && allows(words(v.CPU), cpu) && allows(words(v.Libc), "glibc")
}

// node is a package in its place in the tree of node_modules folders.
type node struct {
	name   string // the folder's, which an alias can make different from the package's
	v      *npmVersion
	parent *node
	kids   map[string]*node
	uses   map[string]*node // what each name it asked for resolved to
	lock   []File           // what its own lock file says it comes with, in place of what it asks for
}

func (n *node) path() string {
	if n.parent == nil {
		return ""
	}
	return path.Join(n.parent.path(), "node_modules", n.name)
}

func (n *node) under(top *node) bool {
	for ; n != nil; n = n.parent {
		if n == top {
			return true
		}
	}
	return false
}

// spec splits what a package wrote for a dependency into the package and the range: "npm:other@^1" is
// another package under this name. ok is false for git, an address or a file.
func spec(name, want string) (pkg, rng string, ok bool) {
	if s, is := strings.CutPrefix(want, "npm:"); is {
		if i := strings.LastIndex(s, "@"); i > 0 {
			return s[:i], s[i+1:], true
		}
		return s, "", true
	}
	if strings.ContainsAny(want, ":/") {
		return "", "", false
	}
	return name, want, true
}

func (r *Registry) planNPM(ctx context.Context, name, version string, env Env) (Plan, error) {
	p := Plan{Registry: "npm", Name: name}
	d, err := r.npmDoc(ctx, name)
	if err != nil {
		return p, err
	}
	// the newest Node the package says it runs on, and the newest there is when it says none of them
	var on semver
	var top *npmVersion
	for _, n := range append(slices.Clone(Nodes), Nodes[0]) {
		on, _ = parseSemver(n)
		p.Node = n
		if top = d.pick(first(version, "latest"), on); top == nil || top.fits(on) {
			break
		}
	}
	if top == nil {
		return p, refuse(Absent, "npm has no version %q of %s", version, name)
	}
	if !top.runs(env) {
		return p, refuse(Unsupported, "%s isn't published for this system", name)
	}
	p.Version = top.Version
	if p.Bin = top.command(name); p.Bin == "" {
		return p, refuse(NoCommand, "%s has no command", name)
	}
	p.Bin = path.Join("node_modules", name, p.Bin)
	p.Engine, p.Fits = top.node(), top.fits(on)

	root := &node{kids: map[string]*node{}, uses: map[string]*node{}}
	t := &tree{r: r, env: env, on: on, root: root, all: []*node{root}}
	if _, err := t.need(ctx, root, name, top.Version, false); err != nil {
		return p, err
	}
	// breadth first, as npm goes, so what's near the top is what's shared
	for i := 1; i < len(t.all); i++ {
		n := t.all[i]
		if n.v.Locked {
			if n.lock, err = r.locked(ctx, n.v, env); err != nil {
				return p, err
			}
			if n.lock != nil {
				if t.locked += len(n.lock); t.locked+len(t.all) > MaxPackages {
					return p, refuse(TooBig, "over %d packages", MaxPackages)
				}
				continue
			}
		}
		t.ahead(ctx, n)
		have := bundled(n.v)
		for _, set := range []struct {
			deps map[string]string
			kind string
		}{{n.v.Deps, ""}, {n.v.Optional, "optional"}, {n.v.Peers, "peer"}} {
			names := make([]string, 0, len(set.deps))
			for k := range set.deps {
				names = append(names, k)
			}
			sort.Strings(names)
			for _, dep := range names {
				_, opt := n.v.Optional[dep]
				if have[dep] || set.kind == "" && opt { // an optional one is in both lists
					continue
				}
				if set.kind == "peer" {
					if n.v.PeersMeta[dep].Optional || n.find(dep) != nil {
						continue
					}
					_, err = t.need(ctx, n.parent, dep, set.deps[dep], true)
				} else {
					_, err = t.need(ctx, n, dep, set.deps[dep], set.kind == "optional")
				}
				if err != nil {
					return p, err
				}
			}
		}
	}
	if err := t.check(); err != nil {
		return p, err
	}
	for _, n := range t.all[1:] {
		f := File{Name: n.v.Name + "@" + n.v.Version, URL: n.v.Dist.Tarball, Sum: integrity(n.v.Dist.Integrity, n.v.Dist.Shasum), Path: n.path()}
		p.Files = append(p.Files, f)
		for _, l := range n.lock {
			l.Path = path.Join(f.Path, l.Path)
			p.Files = append(p.Files, l)
		}
		if n.v.Script {
			p.Scripts++
		}
		if said(n.v.Deprecated) {
			p.Old++
		}
	}
	return p, nil
}

func bundled(v *npmVersion) map[string]bool {
	out := map[string]bool{}
	for _, m := range []json.RawMessage{v.Bundled, v.BundledToo} {
		if strings.TrimSpace(string(m)) == "true" {
			for d := range v.Deps {
				out[d] = true
			}
		}
		for _, d := range words(m) {
			out[d] = true
		}
	}
	return out
}

// command is the file npx would start, "" for none: the command named like the package, or the only
// one, and otherwise one that says it's an MCP server.
func (v *npmVersion) command(name string) string {
	var bin string
	var one string
	many := map[string]string{}
	if json.Unmarshal(v.Bin, &one) == nil {
		bin = one
	} else if json.Unmarshal(v.Bin, &many) == nil && len(many) > 0 {
		names := make([]string, 0, len(many))
		for k := range many {
			names = append(names, k)
		}
		sort.Strings(names)
		i := slices.Index(names, name[strings.LastIndex(name, "/")+1:])
		if i < 0 && len(names) > 1 {
			i = slices.IndexFunc(names, func(s string) bool { return strings.Contains(s, "mcp") })
		}
		bin = many[names[max(i, 0)]]
	}
	if bin = path.Clean("/" + bin); bin == "/" {
		return ""
	}
	return bin[1:]
}

type tree struct {
	r    *Registry
	env  Env
	on   semver // the Node it's for
	root *node
	all  []*node

	locked int // files that came from lock files
}

// find is the package a require from n would get, nil for none.
func (n *node) find(name string) *node {
	for at := n; at != nil; at = at.parent {
		if k := at.kids[name]; k != nil {
			return k
		}
	}
	return nil
}

// ahead reads what a package's dependencies are all at once, so the walk doesn't wait for them in turn.
func (t *tree) ahead(ctx context.Context, n *node) {
	var wg sync.WaitGroup
	lane := make(chan struct{}, 12)
	for _, set := range []map[string]string{n.v.Deps, n.v.Optional} {
		for dep, want := range set {
			if pkg, _, ok := spec(dep, want); ok && n.find(dep) == nil {
				wg.Add(1)
				go func() {
					defer wg.Done()
					lane <- struct{}{}
					defer func() { <-lane }()
					t.r.npmDoc(ctx, pkg)
				}()
			}
		}
	}
	wg.Wait()
}

// need makes sure a require of name from n gets a version in the range, and puts one in the tree when
// nothing there will do. An optional one that can't be had is left out.
func (t *tree) need(ctx context.Context, n *node, name, want string, optional bool) (*node, error) {
	pkg, rng, ok := spec(name, want)
	if !ok || !npmName.MatchString(name) {
		if optional {
			return nil, nil
		}
		return nil, refuse(Unsupported, "%s comes from %.80q and not from npm", name, want)
	}
	near := n.find(name)
	if near != nil && near.v.Name == pkg {
		if r, ok := parseRange(rng); ok {
			if v, ok := parseSemver(near.v.Version); ok && r.has(v) {
				n.uses[name] = near
				return near, nil
			}
		}
	}
	d, err := t.r.npmDoc(ctx, pkg)
	var v *npmVersion
	if err == nil {
		v = d.pick(rng, t.on)
	}
	switch {
	case v != nil && optional && !v.runs(t.env), err != nil && optional && ctx.Err() == nil, v == nil && err == nil && optional:
		return nil, nil
	case err != nil:
		return nil, err
	case v == nil:
		return nil, refuse(Absent, "npm has no version %.60q of %s, which %s needs", rng, pkg, n.label())
	case !v.runs(t.env):
		return nil, refuse(Unsupported, "%s isn't published for this system", pkg)
	}
	if v.Name == "" || v.Name != pkg {
		return nil, refuse(Unsupported, "npm's %s calls itself something else", pkg)
	}
	// as near the top as it can go: up to the folder below the one that has another version of it
	at := n
	for at.parent != nil && at.kids[name] == nil && at.parent.kids[name] == nil {
		at = at.parent
	}
	if at.kids[name] != nil {
		if optional { // a peer that's there in another version: the installer warns and goes on
			return at.kids[name], nil
		}
		return nil, refuse(Conflict, "%s is needed in two versions in one place", name)
	}
	if at != n && near != nil && t.hides(at, name, near) {
		at = n
	}
	k := &node{name: name, v: v, parent: at, kids: map[string]*node{}, uses: map[string]*node{}}
	at.kids[name], n.uses[name] = k, k
	if t.all = append(t.all, k); len(t.all) > MaxPackages {
		return nil, refuse(TooBig, "over %d packages", MaxPackages)
	}
	return k, nil
}

// check goes over a finished tree the way Node will: every package finds what it asked for, in a version it
// asked for. When one doesn't, the mistake is this file's, so it isn't a Refusal and no server is marked for it.
func (t *tree) check() error {
	for _, n := range t.all[1:] {
		if n.lock != nil {
			continue
		}
		have := bundled(n.v)
		for dep, want := range n.v.Deps {
			if _, opt := n.v.Optional[dep]; opt || have[dep] {
				continue
			}
			pkg, rng, _ := spec(dep, want)
			k := n.find(dep)
			if k == nil || k.v.Name != pkg {
				return fmt.Errorf("worked out wrong: %s doesn't find %s", n.label(), dep)
			}
			r, ok := parseRange(rng)
			if !ok {
				continue // a tag, such as latest
			}
			if v, ok := parseSemver(k.v.Version); !ok || !r.has(v) {
				return fmt.Errorf("worked out wrong: %s asks for %s %s and finds %s", n.label(), dep, rng, k.v.Version)
			}
		}
	}
	return nil
}

// hides says whether a new copy of a package in at would come between one under it and the copy it has.
func (t *tree) hides(at *node, name string, near *node) bool {
	for _, n := range t.all {
		if n.uses[name] == near && n.under(at) {
			return true
		}
	}
	return false
}

func (n *node) label() string {
	if n.v == nil {
		return "the lab"
	}
	return n.v.Name
}
