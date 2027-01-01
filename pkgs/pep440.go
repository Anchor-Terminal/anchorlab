package pkgs

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Python's versions and specifiers (PEP 440), and the markers that say when a requirement counts (PEP 508).

type pyVersion struct {
	epoch   int
	release []int
	pre     [2]int // a=1 b=2 rc=3, and its number; 0 for none
	post    int    // -1 for none
	dev     int    // -1 for none
	local   string
}

var pyOK = regexp.MustCompile(`^v?(?:(\d{1,6})!)?(\d{1,9}(?:\.\d{1,9})*)(?:[-_.]?(a|b|c|rc|alpha|beta|pre|preview)[-_.]?(\d{0,9}))?(?:-(\d{1,9})|[-_.]?(post|rev|r)[-_.]?(\d{0,9}))?(?:[-_.]?(dev)[-_.]?(\d{0,9}))?(?:\+([a-z0-9]+(?:[-_.][a-z0-9]+)*))?$`)

func parsePy(s string) (v pyVersion, ok bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	m := pyOK.FindStringSubmatch(s)
	if m == nil || len(s) > 128 {
		return v, false
	}
	num := func(s string) int { n, _ := strconv.Atoi(s); return n }
	v.epoch, v.post, v.dev = num(m[1]), -1, -1
	for _, p := range strings.Split(m[2], ".") {
		v.release = append(v.release, num(p))
	}
	if m[3] != "" {
		v.pre = [2]int{map[string]int{"a": 1, "alpha": 1, "b": 2, "beta": 2, "c": 3, "rc": 3, "pre": 3, "preview": 3}[m[3]], num(m[4])}
	}
	if m[5] != "" {
		v.post = num(m[5])
	} else if m[6] != "" {
		v.post = num(m[7])
	}
	if m[8] != "" {
		v.dev = num(m[9])
	}
	v.local = m[10]
	return v, true
}

func part(r []int, i int) int {
	if i < len(r) {
		return r[i]
	}
	return 0
}

func compareRelease(a, b []int) int {
	for i := range max(len(a), len(b)) {
		if c := cmp.Compare(part(a, i), part(b, i)); c != 0 {
			return c
		}
	}
	return 0
}

// early says a version is a prerelease, which is only installed when it's asked for.
func (v pyVersion) early() bool { return v.pre[0] > 0 || v.dev >= 0 }

func (v pyVersion) compare(w pyVersion) int {
	// a dev release comes before its prereleases, those before the release, and that before its posts
	stage := func(v pyVersion) [2]int {
		switch {
		case v.pre[0] > 0:
			return v.pre
		case v.post < 0 && v.dev >= 0:
			return [2]int{0, 0}
		}
		return [2]int{9, 0}
	}
	dev := func(v pyVersion) int {
		if v.dev < 0 {
			return 1 << 30
		}
		return v.dev
	}
	a, b := stage(v), stage(w)
	return cmp.Or(cmp.Compare(v.epoch, w.epoch), compareRelease(v.release, w.release), cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1]),
		cmp.Compare(v.post, w.post), cmp.Compare(dev(v), dev(w)), strings.Compare(v.local, w.local))
}

type pySpec struct {
	op  string
	v   pyVersion
	raw string
	any bool // ==1.2.*
}

type pySpecs []pySpec

var pySpecOK = regexp.MustCompile(`^\s*(~=|===|==|!=|<=|>=|<|>)\s*([^\s,]+)\s*$`)

func parseSpecs(s string) (pySpecs, bool) {
	var out pySpecs
	s = strings.Trim(strings.TrimSpace(s), "()")
	if strings.TrimSpace(s) == "" {
		return nil, true
	}
	for _, one := range strings.Split(s, ",") {
		if strings.TrimSpace(one) == "" {
			continue
		}
		m := pySpecOK.FindStringSubmatch(one)
		if m == nil {
			return nil, false
		}
		x := pySpec{op: m[1], raw: m[2]}
		at, star := strings.CutSuffix(m[2], ".*")
		if x.any = star; star && x.op != "==" && x.op != "!=" {
			return nil, false
		}
		v, ok := parsePy(at)
		if !ok && x.op != "===" {
			return nil, false
		}
		x.v = v
		out = append(out, x)
	}
	return out, true
}

func (ss pySpecs) has(v pyVersion) bool {
	for _, s := range ss {
		if !s.has(v) {
			return false
		}
	}
	return true
}

// early says the specifiers name a prerelease, which lets one in.
func (ss pySpecs) early() bool {
	return slices.ContainsFunc(ss, func(s pySpec) bool { return s.v.early() && s.op != "!=" && s.op != "<" })
}

func (s pySpec) has(v pyVersion) bool {
	starts := func(n int) bool {
		if v.epoch != s.v.epoch {
			return false
		}
		for i := range n {
			if part(v.release, i) != part(s.v.release, i) {
				return false
			}
		}
		return true
	}
	bare := v
	if s.v.local == "" {
		bare.local = ""
	}
	c := bare.compare(s.v)
	switch s.op {
	case "==":
		if s.any {
			return starts(len(s.v.release))
		}
		return c == 0
	case "!=":
		if s.any {
			return !starts(len(s.v.release))
		}
		return c != 0
	case "<=":
		return c <= 0
	case ">=":
		return c >= 0
	case "<":
		return c < 0 && !(v.early() && !s.v.early() && compareRelease(v.release, s.v.release) == 0)
	case ">":
		return c > 0 && !(v.post >= 0 && s.v.post < 0 && compareRelease(v.release, s.v.release) == 0)
	case "~=":
		return len(s.v.release) > 1 && c >= 0 && starts(len(s.v.release)-1)
	case "===":
		return strings.EqualFold(v.text(), s.raw)
	}
	return false
}

func (v pyVersion) text() string {
	p := make([]string, len(v.release))
	for i, n := range v.release {
		p[i] = strconv.Itoa(n)
	}
	return strings.Join(p, ".")
}

// requirement is one line of a package's Requires-Dist.
type requirement struct {
	name   string
	extras []string
	specs  pySpecs
	marker string
	direct bool // name @ address
}

var reqOK = regexp.MustCompile(`^\s*([A-Za-z0-9](?:[A-Za-z0-9._-]{0,200}[A-Za-z0-9])?)\s*(?:\[([^\]]*)\])?\s*(.*)$`)

func parseRequirement(s string) (r requirement, ok bool) {
	if len(s) > 4096 {
		return r, false
	}
	main, marker, _ := strings.Cut(s, ";")
	m := reqOK.FindStringSubmatch(main)
	if m == nil {
		return r, false
	}
	r.name, r.marker = pyName(m[1]), strings.TrimSpace(marker)
	for _, x := range strings.Split(m[2], ",") {
		if x = pyName(strings.TrimSpace(x)); x != "" {
			r.extras = append(r.extras, x)
		}
	}
	if strings.HasPrefix(strings.TrimSpace(m[3]), "@") {
		r.direct = true
		return r, true
	}
	r.specs, ok = parseSpecs(m[3])
	return r, ok
}

var pySeps = regexp.MustCompile(`[-_.]+`)

// pyName is a name as PyPI compares them.
func pyName(s string) string { return strings.ToLower(pySeps.ReplaceAllString(s, "-")) }

// applies evaluates a marker. One that can't be read counts as true: a package too many is better
// than one missing.
func applies(marker string, env map[string]string, extra string) bool {
	if marker == "" {
		return true
	}
	p := &markers{env: env, extra: extra, toks: markerTok.FindAllString(marker, -1)}
	v := p.or()
	if p.bad || len(p.toks) > 0 {
		return true
	}
	return v
}

var markerTok = regexp.MustCompile(`'[^']*'|"[^"]*"|\(|\)|===|~=|==|!=|<=|>=|<|>|[A-Za-z_.]+|\S`)

type markers struct {
	env   map[string]string
	extra string
	toks  []string
	bad   bool
	deep  int
}

func (p *markers) peek() string {
	if len(p.toks) == 0 {
		return ""
	}
	return p.toks[0]
}

func (p *markers) take() string {
	t := p.peek()
	if t == "" {
		p.bad = true
		return ""
	}
	p.toks = p.toks[1:]
	return t
}

func (p *markers) or() bool {
	v := p.and()
	for p.peek() == "or" {
		p.take()
		w := p.and()
		v = v || w
	}
	return v
}

func (p *markers) and() bool {
	v := p.one()
	for p.peek() == "and" {
		p.take()
		w := p.one()
		v = v && w
	}
	return v
}

func (p *markers) one() bool {
	if p.peek() == "(" {
		if p.deep++; p.deep > 50 {
			p.bad, p.toks = true, nil
			return true
		}
		p.take()
		v := p.or()
		if p.take() != ")" {
			p.bad = true
		}
		return v
	}
	value := func() (s string, name string) {
		t := p.take()
		if len(t) > 1 && (t[0] == '\'' || t[0] == '"') {
			return t[1 : len(t)-1], ""
		}
		if t == "extra" {
			return p.extra, t
		}
		v, ok := p.env[t]
		p.bad = p.bad || !ok
		return v, t
	}
	a, an := value()
	op := p.take()
	if op == "not" {
		op += p.take()
	}
	b, bn := value()
	if an == "extra" || bn == "extra" {
		a, b = pyName(a), pyName(b)
	}
	switch op {
	case "in":
		return strings.Contains(b, a)
	case "notin":
		return !strings.Contains(b, a)
	}
	version := func(n string) bool { return strings.Contains(n, "version") && n != "platform_version" }
	if version(an) || version(bn) {
		flip := map[string]string{"<": ">", ">": "<", "<=": ">=", ">=": "<="}
		if version(bn) {
			if a, b = b, a; flip[op] != "" {
				op = flip[op]
			}
		}
		ss, ok := parseSpecs(op + b)
		v, ok2 := parsePy(a)
		if ok && ok2 {
			return ss.has(v)
		}
	}
	switch op {
	case "==", "===":
		return a == b
	case "!=":
		return a != b
	case "<":
		return a < b
	case ">":
		return a > b
	case "<=":
		return a <= b
	case ">=":
		return a >= b
	}
	p.bad = true
	return true
}
