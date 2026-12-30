package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// HeldBack is how many of a run's calls to one tool the gateway holds back because their arguments
// don't fit the tool's own input schema. After that a call goes as it is and the server decides, so
// a schema the lab reads wrongly, or one no arguments can fit, never keeps a tool from being asked.
// And once the server has turned a call to the tool down in its own words, none is held back: what
// a server says about a call outranks the lab's reading of its schema.
const HeldBack = 2

// maxMisfits is how many arguments one held-back call is told about.
const maxMisfits = 5

// Misfits says how args fail to fit a tool's input schema, one short sentence an argument, or
// nothing when they fit. It reads the part of JSON Schema that means the same to every server:
// type, required, properties, items, enum, const, the bounds on a number, a string's length and a
// list's, allOf, anyOf, oneOf and a $ref inside the schema. Anything else is left to the server:
// pattern and format, which every server's language reads its own way, and a schema the lab can't
// read. So is an argument the schema doesn't name, even under "additionalProperties": false. Some
// servers take more than their schema says, and every other rule here can only move a call towards
// what the server published, where telling a model to drop an argument can break a call that
// would have worked. When in doubt the arguments fit.
func Misfits(schema json.RawMessage, args map[string]json.RawMessage) []string {
	var root any
	if len(schema) == 0 || json.Unmarshal(schema, &root) != nil {
		return nil
	}
	if _, ok := root.(map[string]any); !ok {
		return nil
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil
	}
	if args == nil {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // 10 and 10.5 stay as written, for "integer"
	var v any
	if dec.Decode(&v) != nil {
		return nil
	}
	c := &fitter{root: root, steps: 200000}
	c.check(root, v, "", 0)
	if c.steps <= 0 {
		return nil // a schema too tangled to finish reading says nothing
	}
	out := c.out
	if len(out) > maxMisfits {
		out = append(out[:maxMisfits:maxMisfits], "and more")
	}
	return out
}

type fitter struct {
	root  any
	out   []string
	steps int
}

func (c *fitter) say(format string, a ...any) {
	if len(c.out) <= maxMisfits {
		c.out = append(c.out, fmt.Sprintf(format, a...))
	}
}

// fits is check with nothing said: whether v fits one branch of an anyOf, and why not.
func (c *fitter) fits(schema, v any, path string, depth int) (bool, string) {
	sub := &fitter{root: c.root, steps: c.steps}
	sub.check(schema, v, path, depth)
	c.steps = sub.steps
	if len(sub.out) == 0 {
		return true, ""
	}
	return false, sub.out[0]
}

// spend counts work against what one check may take, n things read at a time: a schema is the
// server's to write, and one can be made that points at a long list from a million places.
func (c *fitter) spend(n int) bool {
	c.steps -= n
	return c.steps > 0
}

func (c *fitter) check(schema, v any, path string, depth int) {
	c.steps--
	s, ok := schema.(map[string]any)
	if !ok || depth > 48 || c.steps <= 0 || len(c.out) > maxMisfits {
		return // true, false and anything that isn't a schema: not the lab's to judge
	}
	if ref, ok := s["$ref"].(string); ok {
		if !c.spend(len(ref) / 16) {
			return
		}
		// the schema it points at stands in for this one. One the lab can't find says nothing
		if target, found := c.resolve(ref); found {
			c.check(target, v, path, depth+1)
		}
		return
	}
	name := `"` + path + `"`
	if path == "" {
		name = "the arguments"
	}

	if v == nil {
		if nullable, _ := s["nullable"].(bool); nullable {
			return // OpenAPI's way to say null is fine
		}
	}
	// the arguments are always an object, whatever a schema's first line says they are
	if path != "" && !c.typed(s, v, name) {
		return // the wrong kind of thing: its other rules are about the right kind
	}
	if list, ok := s["enum"].([]any); ok && len(list) > 0 {
		if !c.spend(len(list) / 16) {
			return
		}
		found := false
		for _, e := range list {
			if same(e, v) {
				found = true
				break
			}
		}
		if !found {
			c.say("%s has to be one of %s, and it's %s", name, listed(list), shown(v))
			return
		}
	}
	if want, ok := s["const"]; ok && !same(want, v) {
		c.say("%s has to be %s, and it's %s", name, shown(want), shown(v))
		return
	}

	switch val := v.(type) {
	case json.Number:
		f, err := val.Float64()
		if err != nil {
			break
		}
		lo, hasLo := s["minimum"].(float64)
		hi, hasHi := s["maximum"].(float64)
		xlo, hasXlo := s["exclusiveMinimum"].(float64)
		xhi, hasXhi := s["exclusiveMaximum"].(float64)
		// the older way to write it: a minimum, and exclusiveMinimum: true beside it
		if b, _ := s["exclusiveMinimum"].(bool); b && hasLo {
			xlo, hasXlo, hasLo = lo, true, false
		}
		if b, _ := s["exclusiveMaximum"].(bool); b && hasHi {
			xhi, hasXhi, hasHi = hi, true, false
		}
		switch {
		case hasLo && f < lo:
			c.say("%s has to be %s or more, and it's %s", name, num(lo), val)
		case hasXlo && f <= xlo:
			c.say("%s has to be more than %s, and it's %s", name, num(xlo), val)
		case hasHi && f > hi:
			c.say("%s has to be %s or less, and it's %s", name, num(hi), val)
		case hasXhi && f >= xhi:
			c.say("%s has to be less than %s, and it's %s", name, num(xhi), val)
		}
	case string:
		if !c.spend(len(val) / 256) {
			return
		}
		n := utf8.RuneCountInString(val)
		if lo, ok := count(s["minLength"]); ok && n < lo {
			c.say("%s has to be at least %d characters long, and it's %d", name, lo, n)
		} else if hi, ok := count(s["maxLength"]); ok && n > hi {
			c.say("%s has to be at most %d characters long, and it's %d", name, hi, n)
		}
	case []any:
		if lo, ok := count(s["minItems"]); ok && len(val) < lo {
			c.say("%s has to have at least %d items, and it has %d", name, lo, len(val))
		} else if hi, ok := count(s["maxItems"]); ok && len(val) > hi {
			c.say("%s has to have at most %d items, and it has %d", name, hi, len(val))
		}
		if items, ok := s["items"].(map[string]any); ok {
			for i, item := range val {
				c.check(items, item, fmt.Sprintf("%s[%d]", path, i), depth+1)
			}
		}
	case map[string]any:
		props, _ := s["properties"].(map[string]any)
		if !c.spend(len(val)) {
			return
		}
		if req, ok := s["required"].([]any); ok {
			if !c.spend(len(req) / 16) {
				return
			}
			for _, r := range req {
				if key, ok := r.(string); ok {
					if _, given := val[key]; !given {
						c.say("%s is required, and it's missing", `"`+join(path, key)+`"`)
					}
				}
			}
		}
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if p, ok := props[k]; ok {
				c.check(p, val[k], join(path, k), depth+1)
			} else if extra, ok := s["additionalProperties"].(map[string]any); ok {
				// an object used as a map: what its other values have to be. A name the schema
				// rules out with false is the server's to turn down (Misfits)
				c.check(extra, val[k], join(path, k), depth+1)
			}
		}
	}

	if all, ok := s["allOf"].([]any); ok {
		for _, sub := range all {
			c.check(sub, v, path, depth+1)
		}
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		// oneOf is read as anyOf: fitting two of its forms is the server's to mind
		forms, ok := s[key].([]any)
		if !ok || len(forms) == 0 {
			continue
		}
		fit, first := false, ""
		for i, sub := range forms {
			ok, why := c.fits(sub, v, path, depth+1)
			if ok {
				fit = true
				break
			}
			if i == 0 {
				first = why
			}
		}
		if !fit && c.steps > 0 {
			if len(forms) == 1 {
				c.say("%s", first)
			} else {
				c.say("%s fits none of the %d forms its schema allows (for the first: %s)", name, len(forms), first)
			}
		}
	}
}

// typed says whether v is of a type the schema allows, and says so when it isn't.
func (c *fitter) typed(s map[string]any, v any, name string) bool {
	var want []string
	switch t := s["type"].(type) {
	case string:
		want = []string{t}
	case []any:
		for _, x := range t {
			one, ok := x.(string)
			if !ok {
				return true
			}
			want = append(want, one)
		}
	default:
		return true
	}
	for _, t := range want {
		switch t {
		case "object":
			if _, ok := v.(map[string]any); ok {
				return true
			}
		case "array":
			if _, ok := v.([]any); ok {
				return true
			}
		case "string":
			if _, ok := v.(string); ok {
				return true
			}
		case "boolean":
			if _, ok := v.(bool); ok {
				return true
			}
		case "null":
			if v == nil {
				return true
			}
		case "number":
			if _, ok := v.(json.Number); ok {
				return true
			}
		case "integer":
			if n, ok := v.(json.Number); ok {
				if f, err := n.Float64(); err == nil && f == math.Trunc(f) && !math.IsInf(f, 0) {
					return true
				}
			}
		default:
			return true // a type JSON Schema doesn't have: the lab can't say what fits it
		}
	}
	if len(want) == 0 {
		return true
	}
	for i, t := range want {
		want[i] = map[string]string{"object": "an object", "array": "a list", "string": "a string", "boolean": "true or false", "null": "null", "number": "a number", "integer": "an integer"}[t]
	}
	c.say("%s has to be %s, and it's %s", name, strings.Join(want, " or "), shown(v))
	return false
}

// resolve finds the schema a $ref inside the document points at: #/$defs/Name, #/definitions/Name
// or any other path from the top.
func (c *fitter) resolve(ref string) (any, bool) {
	if ref == "#" {
		return c.root, true
	}
	if !strings.HasPrefix(ref, "#/") {
		return nil, false
	}
	at := c.root
	for _, part := range strings.Split(ref[2:], "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		switch node := at.(type) {
		case map[string]any:
			next, ok := node[part]
			if !ok {
				return nil, false
			}
			at = next
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(node) {
				return nil, false
			}
			at = node[i]
		default:
			return nil, false
		}
	}
	return at, true
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// count is a schema's whole number that isn't negative: a length or a number of items.
func count(v any) (int, bool) {
	f, ok := v.(float64)
	if !ok || f < 0 || f != math.Trunc(f) || f > 1<<30 {
		return 0, false
	}
	return int(f), true
}

func num(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// same says whether a schema's value and an argument are the same JSON value. A number is compared
// as a number, so 1 and 1.0 are the same.
func same(want, got any) bool {
	switch w := want.(type) {
	case nil:
		return got == nil
	case bool:
		g, ok := got.(bool)
		return ok && g == w
	case string:
		g, ok := got.(string)
		return ok && g == w
	case float64:
		return sameNumber(w, got)
	case json.Number:
		f, err := w.Float64()
		return err == nil && sameNumber(f, got)
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for i := range w {
			if !same(w[i], g[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for k, x := range w {
			y, ok := g[k]
			if !ok || !same(x, y) {
				return false
			}
		}
		return true
	}
	return false
}

func sameNumber(w float64, got any) bool {
	switch g := got.(type) {
	case json.Number:
		f, err := g.Float64()
		return err == nil && f == w
	case float64:
		return g == w
	}
	return false
}

// shown is a value as a sentence can hold it: a string in quotes, a number as written, and only
// what kind of thing a list or an object is.
func shown(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(x)
	case string:
		return strconv.Quote(clip(x, 60))
	case json.Number:
		return clip(x.String(), 40)
	case float64:
		return num(x)
	case []any:
		return "a list"
	case map[string]any:
		return "an object"
	}
	return "something else"
}

// listed is an enum's values for a sentence, the first twelve of them.
func listed(list []any) string {
	parts := make([]string, 0, len(list))
	for i, e := range list {
		if i == 12 {
			parts = append(parts, fmt.Sprintf("and %d more", len(list)-i))
			break
		}
		parts = append(parts, shown(e))
	}
	return strings.Join(parts, ", ")
}
