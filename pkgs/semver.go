package pkgs

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"
)

// npm's versions and ranges (the semver package's rules), as much of them as published packages use.

type semver struct {
	n   [3]int
	pre []string
}

var semverOK = regexp.MustCompile(`^[v=\s]*(\d{1,9})\.(\d{1,9})\.(\d{1,9})(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)

func parseSemver(s string) (v semver, ok bool) {
	m := semverOK.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil || len(s) > 128 {
		return v, false
	}
	for i := range v.n {
		v.n[i], _ = strconv.Atoi(m[i+1])
	}
	if m[4] != "" {
		v.pre = strings.Split(m[4], ".")
	}
	return v, true
}

func (v semver) compare(w semver) int {
	for i := range v.n {
		if c := cmp.Compare(v.n[i], w.n[i]); c != 0 {
			return c
		}
	}
	switch {
	case len(v.pre) == 0 && len(w.pre) == 0:
		return 0
	case len(v.pre) == 0:
		return 1
	case len(w.pre) == 0:
		return -1
	}
	for i := 0; i < len(v.pre) && i < len(w.pre); i++ {
		a, aerr := strconv.Atoi(v.pre[i])
		b, berr := strconv.Atoi(w.pre[i])
		var c int
		switch {
		case aerr == nil && berr == nil:
			c = cmp.Compare(a, b)
		case aerr == nil:
			c = -1
		case berr == nil:
			c = 1
		default:
			c = strings.Compare(v.pre[i], w.pre[i])
		}
		if c != 0 {
			return c
		}
	}
	return cmp.Compare(len(v.pre), len(w.pre))
}

type bound struct {
	op string // >= > < <= =
	v  semver
}

// semRange is alternatives, each a list of bounds that all have to hold.
type semRange [][]bound

// partial is a version with parts left out or written x: 1, 1.2, 1.x, *.
var partial = regexp.MustCompile(`^[v=\s]*(\d{1,9}|[xX*])(?:\.(\d{1,9}|[xX*]))?(?:\.(\d{1,9}|[xX*]))?(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)

func readPartial(s string) (v semver, parts int, ok bool) {
	if s == "" {
		return v, 0, true
	}
	m := partial.FindStringSubmatch(s)
	if m == nil {
		return v, 0, false
	}
	for i := range v.n {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return v, parts, true
		}
		v.n[i] = n
		parts++
	}
	if m[4] != "" {
		v.pre = strings.Split(m[4], ".")
	}
	return v, parts, true
}

// up is the first version after everything that starts with v's first n parts.
func up(v semver, n int) semver {
	var w semver
	for i := 0; i < n; i++ {
		w.n[i] = v.n[i]
	}
	w.n[n-1]++
	w.pre = []string{"0"} // before any prerelease of it, as semver does
	return w
}

var (
	opSpace = regexp.MustCompile(`(>=|<=|>|<|=|\^|~>?)\s+`)
	hyphens = regexp.MustCompile(`^\s*(\S+)\s+-\s+(\S+)\s*$`)
	opsOK   = regexp.MustCompile(`^(>=|<=|>|<|=|\^|~>|~)?(.*)$`)
)

func parseRange(s string) (semRange, bool) {
	if len(s) > 1024 {
		return nil, false
	}
	var out semRange
	for _, alt := range strings.Split(s, "||") {
		if m := hyphens.FindStringSubmatch(alt); m != nil {
			lo, _, ok1 := readPartial(m[1])
			hi, n, ok2 := readPartial(m[2])
			if !ok1 || !ok2 {
				return nil, false
			}
			set := []bound{{">=", lo}}
			switch {
			case n == 3:
				set = append(set, bound{"<=", hi})
			case n > 0:
				set = append(set, bound{"<", up(hi, n)})
			}
			out = append(out, set)
			continue
		}
		set := []bound{}
		for _, one := range strings.Fields(opSpace.ReplaceAllString(alt, "$1")) {
			m := opsOK.FindStringSubmatch(one)
			v, n, ok := readPartial(m[2])
			if !ok {
				return nil, false
			}
			switch op := m[1]; {
			case n == 0: // * and friends, and >=*; > * is nothing
				if op == ">" || op == "<" {
					set = append(set, bound{"<", semver{pre: []string{"0"}}})
				}
			case op == "" || op == "=":
				if n == 3 {
					set = append(set, bound{"=", v})
				} else {
					set = append(set, bound{">=", v}, bound{"<", up(v, n)})
				}
			case op == "~" || op == "~>":
				set = append(set, bound{">=", v}, bound{"<", up(v, min(n, 2))})
			case op == "^":
				at := 1 // the first part that isn't 0 is the one that can't change
				for at < n && v.n[at-1] == 0 {
					at++
				}
				set = append(set, bound{">=", v}, bound{"<", up(v, at)})
			case op == ">" && n < 3:
				w := up(v, n)
				w.pre = nil
				set = append(set, bound{">=", w})
			case op == "<=" && n < 3:
				set = append(set, bound{"<", up(v, n)})
			case op == "<" && n < 3:
				v.pre = []string{"0"}
				set = append(set, bound{"<", v})
			default:
				set = append(set, bound{op, v})
			}
		}
		out = append(out, set)
	}
	return out, true
}

// has says whether a version is in the range. A prerelease is only when the range names one of the same
// version, as npm has it.
func (r semRange) has(v semver) bool {
	for _, set := range r {
		ok, named := true, len(v.pre) == 0
		for _, b := range set {
			c := v.compare(b.v)
			switch b.op {
			case ">=":
				ok = ok && c >= 0
			case ">":
				ok = ok && c > 0
			case "<=":
				ok = ok && c <= 0
			case "<":
				ok = ok && c < 0
			case "=":
				ok = ok && c == 0
			}
			if len(b.v.pre) > 0 && !(len(b.v.pre) == 1 && b.v.pre[0] == "0" && b.op == "<") && b.v.n == v.n {
				named = true
			}
		}
		if ok && named {
			return true
		}
	}
	return false
}
