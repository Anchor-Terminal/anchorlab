package pkgs

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type pypiFile struct {
	Name     string `json:"filename"`
	URL      string `json:"url"`
	Kind     string `json:"packagetype"`
	Yanked   bool   `json:"yanked"`
	Requires string `json:"requires_python"`
	Digests  struct {
		SHA256 string `json:"sha256"`
	} `json:"digests"`
}

type pypiDoc struct {
	Releases map[string][]pypiFile `json:"releases"`
}

type pypiRelease struct {
	Info struct {
		Requires []string `json:"requires_dist"`
		Python   string   `json:"requires_python"`
	} `json:"info"`
}

func (r *Registry) pypiDoc(ctx context.Context, name string) (*pypiDoc, error) {
	r.mu.Lock()
	k, ok := r.pypi[name]
	r.mu.Unlock()
	if ok && time.Since(k.at) < keepMeta {
		return k.v, nil
	}
	var d pypiDoc
	err := r.get(ctx, r.pypiURL()+"/pypi/"+name+"/json", "", &d)
	if errors.Is(err, errGone) || err == nil && len(d.Releases) == 0 {
		return nil, refuse(Absent, "PyPI has no %s", name)
	}
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	if r.pypi == nil {
		r.pypi = map[string]kept[*pypiDoc]{}
	}
	r.pypi[name] = kept[*pypiDoc]{&d, time.Now()}
	r.mu.Unlock()
	return &d, nil
}

func (r *Registry) pypiRelease(ctx context.Context, name, version string) (*pypiRelease, error) {
	key := name + "/" + version
	r.mu.Lock()
	k := r.rel[key]
	r.mu.Unlock()
	if k != nil {
		return k, nil
	}
	var d pypiRelease
	if err := r.get(ctx, r.pypiURL()+"/pypi/"+key+"/json", "", &d); err != nil {
		return nil, err
	}
	r.mu.Lock()
	if r.rel == nil {
		r.rel = map[string]*pypiRelease{}
	}
	r.rel[key] = &d
	r.mu.Unlock()
	return &d, nil
}

var wheelOK = regexp.MustCompile(`^[A-Za-z0-9_.]+-[A-Za-z0-9_.!+]+(?:-\d[A-Za-z0-9_.]*)?-([A-Za-z0-9_.]+)-([A-Za-z0-9_.]+)-([A-Za-z0-9_.]+)\.whl$`)

// wheel says how well a wheel suits the pen: higher is closer, 0 is that it doesn't run there.
func (e Env) wheel(name string) int {
	m := wheelOK.FindStringSubmatch(name)
	if m == nil {
		return 0
	}
	parts := strings.SplitN(e.Python, ".", 3)
	if len(parts) < 2 {
		return 0
	}
	minor, _ := strconv.Atoi(parts[1])
	glibc := 0
	if _, g, ok := strings.Cut(e.Glibc, "."); ok {
		glibc, _ = strconv.Atoi(g)
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[e.Arch]
	here := 0
	for _, p := range strings.Split(m[3], ".") {
		switch {
		case p == "any":
			here = max(here, 1)
		case !strings.HasSuffix(p, "_"+arch):
		case strings.HasPrefix(p, "manylinux1_"), strings.HasPrefix(p, "manylinux2010_"), strings.HasPrefix(p, "manylinux2014_"), strings.HasPrefix(p, "linux_"):
			here = 2
		case strings.HasPrefix(p, "manylinux_2_"):
			n, err := strconv.Atoi(strings.SplitN(strings.TrimPrefix(p, "manylinux_2_"), "_", 2)[0])
			if err == nil && n <= glibc {
				here = 2
			}
		}
	}
	if here == 0 {
		return 0
	}
	best := 0
	for _, py := range strings.Split(m[1], ".") {
		for _, abi := range strings.Split(m[2], ".") {
			n, err := strconv.Atoi(strings.TrimPrefix(py, "cp3"))
			cp := strings.HasPrefix(py, "cp3") && err == nil
			switch {
			case cp && n == minor && abi == py:
				best = max(best, 40)
			case cp && n <= minor && abi == "abi3":
				best = max(best, 30)
			case cp && n == minor && abi == "none", py == "py3"+parts[1] && abi == "none":
				best = max(best, 20)
			case (py == "py3" || strings.HasPrefix(py, "py3") || cp && n <= minor) && abi == "none":
				best = max(best, 10)
			}
		}
	}
	if best == 0 {
		return 0
	}
	return best + here
}

func (e Env) markers() map[string]string {
	p := strings.SplitN(e.Python, ".", 3)
	return map[string]string{
		"python_version": strings.Join(p[:min(2, len(p))], "."), "python_full_version": e.Python, "implementation_version": e.Python,
		"os_name": "posix", "sys_platform": "linux", "platform_system": "Linux", "platform_release": "", "platform_version": "",
		"platform_machine":               map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[e.Arch],
		"implementation_name":            "cpython",
		"platform_python_implementation": "CPython", "os.name": "posix", "sys.platform": "linux",
	}
}

// pyPick is a package as it stands while versions are being worked out.
type pyPick struct {
	version string
	v       pyVersion
	file    pypiFile
}

// choose is the highest version everything allows that has a wheel for the pen, and built says there
// was a version that has only source.
func (e Env) choose(d *pypiDoc, all []pySpecs, out map[string]bool) (best *pyPick, built bool) {
	early := false
	for _, ss := range all {
		early = early || ss.early()
	}
	py, _ := parsePy(e.Python)
	for pass := range 2 { // prereleases only when one is named, or there's nothing else
		for s, files := range d.Releases {
			v, ok := parsePy(s)
			if !ok || out[s] || v.early() && !early && pass == 0 || best != nil && v.compare(best.v) <= 0 {
				continue
			}
			if slices.ContainsFunc(all, func(ss pySpecs) bool { return !ss.has(v) }) {
				continue
			}
			rank := 0
			var file pypiFile
			for _, f := range files {
				if f.Yanked {
					continue
				}
				if need, ok := parseSpecs(f.Requires); ok && !need.has(py) {
					continue
				}
				if f.Kind != "bdist_wheel" {
					built = built || f.Kind == "sdist"
					continue
				}
				if n := e.wheel(f.Name); n > rank {
					rank, file = n, f
				}
			}
			if rank > 0 {
				best = &pyPick{version: s, v: v, file: file}
			}
		}
		if best != nil {
			break
		}
	}
	return best, built
}

// choices is how many versions choose could come to, one after another.
func (e Env) choices(d *pypiDoc, all []pySpecs, out map[string]bool) (n int) {
	gone := maps.Clone(out)
	for n < 50 {
		k, _ := e.choose(d, all, gone)
		if k == nil {
			break
		}
		gone[k.version] = true
		n++
	}
	return n
}

func (r *Registry) planPyPI(ctx context.Context, name, version string, env Env) (Plan, error) {
	p := Plan{Registry: "pypi", Name: name, Fits: true}
	top, ok := parseRequirement(name)
	if !ok || top.direct || top.marker != "" || len(top.specs) > 0 {
		return p, refuse(Unsupported, "%.80q isn't a package's name", name)
	}
	if version != "" {
		if top.specs, ok = parseSpecs(version); !ok {
			if top.specs, ok = parseSpecs("==" + version); !ok {
				return p, refuse(Unsupported, "%.60q isn't a version", version)
			}
		}
	}
	vars := env.markers()
	picks := map[string]*pyPick{}
	out := map[string]map[string]bool{} // versions that led nowhere (goBack)
	type ask struct {
		by    string
		specs pySpecs
	}
	var asked map[string][]ask
	pick := func(name string) (*pyPick, bool, error) {
		d, err := r.pypiDoc(ctx, name)
		if err != nil {
			return nil, false, err
		}
		var all []pySpecs
		for _, a := range asked[name] {
			all = append(all, a.specs)
		}
		k, built := env.choose(d, all, out[name])
		return k, built, nil
	}
	// goBack is for when no version of a package suits everything that asked for it: one of those that
	// asked is taken back to an older version of its own, which may ask for less. It's the one with the most
	// other versions to go to. It's false when none has any, and then there's no way for all of them together.
	// The server itself is taken back when that's what an installer would do, and not to get round something that's
	// only published as source: pip told to build nothing gives a version of one server from years ago.
	goBack := func(name string, source bool) (bool, error) {
		best, most := "", 0
		for _, a := range asked[name] {
			if a.by == "" || a.by == top.name && (source || version != "") || len(a.specs) == 0 || picks[a.by] == nil {
				continue
			}
			d, err := r.pypiDoc(ctx, a.by)
			if err != nil {
				return false, err
			}
			var all []pySpecs
			for _, b := range asked[a.by] {
				all = append(all, b.specs)
			}
			gone := map[string]bool{picks[a.by].version: true}
			for v := range out[a.by] {
				gone[v] = true
			}
			if n := env.choices(d, all, gone); n > most || n == most && n > 0 && a.by < best {
				best, most = a.by, n
			}
		}
		if best == "" {
			return false, nil
		}
		if out[best] == nil {
			out[best] = map[string]bool{}
		}
		out[best][picks[best].version] = true
		delete(picks, best)
		return true, nil
	}
	// what each package asks for narrows what the others can be, and another version of one asks for
	// other things: so it's worked out again from the top until nothing moves
	back := 0
again:
	for round := 0; ; round++ {
		if round == 400 {
			return p, refuse(Conflict, "no set of versions suits everything %s needs", name)
		}
		// none says there's no version of a package for what's been asked, unless going back helps
		none := func(name string, built bool) error {
			ok, err := goBack(name, built)
			if back++; err != nil || ok && back < 300 {
				return err
			}
			if built {
				return refuse(NeedsBuild, "%s is published as source only", name)
			}
			if name == top.name {
				return refuse(Absent, "PyPI has no version of %s for Python %s", name, env.Python)
			}
			return refuse(Conflict, "no version of %s suits everything that needs it", name)
		}
		asked = map[string][]ask{top.name: {{"", top.specs}}}
		type visit struct{ name, extra string }
		queue := []visit{{top.name, ""}}
		for _, x := range top.extras {
			queue = append(queue, visit{top.name, x})
		}
		seen := map[visit]bool{}
		for i := 0; i < len(queue); i++ {
			at := queue[i]
			if seen[at] {
				continue
			}
			seen[at] = true
			if len(asked) > MaxPackages {
				return p, refuse(TooBig, "over %d packages", MaxPackages)
			}
			k := picks[at.name]
			if k == nil {
				var built bool
				var err error
				if k, built, err = pick(at.name); err != nil {
					return p, err
				}
				if k == nil {
					if err := none(at.name, built); err != nil {
						return p, err
					}
					continue again
				}
				picks[at.name] = k
			}
			rel, err := r.pypiRelease(ctx, at.name, k.version)
			if err != nil {
				return p, err
			}
			r.aheadPy(ctx, rel.Info.Requires, vars, at.extra)
			for _, line := range rel.Info.Requires {
				q, ok := parseRequirement(line)
				if !ok {
					return p, refuse(Unsupported, "%s needs something that can't be read: %.80q", at.name, line)
				}
				if !applies(q.marker, vars, at.extra) || at.extra != "" && applies(q.marker, vars, "") {
					continue // not here, or already counted without the extra
				}
				if q.direct {
					return p, refuse(Unsupported, "%s comes from an address and not from PyPI", q.name)
				}
				asked[q.name] = append(asked[q.name], ask{at.name, q.specs})
				queue = append(queue, visit{q.name, ""})
				for _, x := range q.extras {
					queue = append(queue, visit{q.name, x})
				}
			}
		}
		moved := false
		for _, n := range slices.Sorted(maps.Keys(picks)) {
			if asked[n] == nil { // an earlier round's, which nothing asks for now
				delete(picks, n)
				continue
			}
			k, built, err := pick(n)
			if err != nil {
				return p, err
			}
			if k == nil {
				if err := none(n, built); err != nil {
					return p, err
				}
				continue again
			}
			if k.version != picks[n].version {
				picks[n], moved = k, true
			}
		}
		if !moved {
			break
		}
	}
	names := make([]string, 0, len(picks))
	for n := range picks {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		k := picks[n]
		p.Files = append(p.Files, File{Name: fmt.Sprintf("%s@%s", n, k.version), URL: k.file.URL, Sum: "sha256:" + strings.ToLower(k.file.Digests.SHA256)})
	}
	p.Name, p.Version, p.Engine = top.name, picks[top.name].version, picks[top.name].file.Requires
	return p, nil
}

// aheadPy reads the data of what a package needs all at once, as ahead does for npm.
func (r *Registry) aheadPy(ctx context.Context, lines []string, vars map[string]string, extra string) {
	var wg sync.WaitGroup
	lane := make(chan struct{}, 12)
	for _, l := range lines {
		if q, ok := parseRequirement(l); ok && !q.direct && applies(q.marker, vars, extra) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				lane <- struct{}{}
				defer func() { <-lane }()
				r.pypiDoc(ctx, q.name)
			}()
		}
	}
	wg.Wait()
}
