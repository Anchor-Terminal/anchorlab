package same

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Anchor-Terminal/anchorlab/gateway"
)

// Recipe is how one tool is asked one question, as a model worked it out: the arguments, with the
// round's input in {{braces}}, and where in the answer the answer is. It's a model's words, so it stays on
// the box and goes nowhere but to the address it was made for.
type Recipe struct {
	V        string          `json:"v"`
	Question string          `json:"question"`
	Slug     string          `json:"slug"`
	URL      string          `json:"url"`
	List     string          `json:"list"`           // the tool list's fingerprint, or another recipe is due
	None     bool            `json:"none,omitempty"` // no tool of this server can be asked it
	Tool     string          `json:"tool,omitempty"`
	Args     json.RawMessage `json:"args,omitempty"`
	Read     Where           `json:"read,omitzero"`
	Model    string          `json:"model"`
	Made     time.Time       `json:"made"`
	// Again is how many times it's been made again since it was first (Lane.remake): a tool is only said to
	// be out once a second conversation, that knew nothing of the first, read the same thing
	Again int `json:"again,omitempty"`
}

// RecipeVersion names the format of a recipe's file.
const RecipeVersion = "anchor-lab-recipe/1"

// Where is where in a tool's answer the answer is: the place of a value in a JSON answer (a JSON Pointer,
// RFC 6901), or a regular expression with one group for an answer in words.
type Where struct {
	At    string `json:"at,omitempty"`
	Match string `json:"match,omitempty"`
	// Tens moves the decimal point: -2 for a price in cents. Nothing else is done to a number, so a
	// recipe can change its unit and can't mend its value.
	Tens int `json:"tens,omitempty"`
}

const (
	maxMatch = 300
	maxTens  = 18
)

var errNowhere = errors.New("nothing is there")

// check says what's wrong with a Where, nil for nothing.
func (w Where) check() error {
	switch {
	case (w.At == "") == (w.Match == ""):
		return errors.New(`give one of "at" and "match"`)
	case w.At != "" && w.At[0] != '/':
		return errors.New(`"at" is a JSON Pointer and starts with a slash, such as /rates/0/value`)
	case len(w.Match) > maxMatch:
		return fmt.Errorf(`"match" is longer than %d characters`, maxMatch)
	case w.Tens > maxTens || w.Tens < -maxTens:
		return fmt.Errorf(`"tens" is from -%d to %d`, maxTens, maxTens)
	}
	if w.Match != "" {
		re, err := regexp.Compile(w.Match)
		if err != nil {
			return fmt.Errorf(`"match" isn't a regular expression Go takes: %v`, err)
		}
		if re.NumSubexp() != 1 {
			return errors.New(`"match" needs exactly one group in (parentheses), round the answer`)
		}
	}
	return nil
}

// find is the words at a place in an answer, before they're read as anything.
func (w Where) find(r gateway.Reply) (string, error) {
	if w.Match != "" {
		re, err := regexp.Compile(w.Match)
		if err != nil {
			return "", err
		}
		if m := re.FindStringSubmatch(text(r)); len(m) == 2 && strings.TrimSpace(m[1]) != "" {
			return m[1], nil
		}
		return "", errNowhere
	}
	for _, v := range documents(r) {
		if at, ok := pointer(v, w.At); ok {
			switch x := at.(type) {
			case string:
				if strings.TrimSpace(x) != "" {
					return x, nil
				}
			case float64:
				return strconv.FormatFloat(x, 'f', -1, 64), nil
			}
		}
	}
	return "", errNowhere
}

// documents is the JSON in an answer: its text when that's JSON, its structured content, and an object
// or a list that starts a line of a text which has words before it.
func documents(r gateway.Reply) []any {
	var out []any
	whole := func(b []byte) bool {
		var v any
		if len(b) == 0 || json.Unmarshal(b, &v) != nil {
			return false
		}
		switch v.(type) {
		case map[string]any, []any:
			out = append(out, v)
		}
		return true
	}
	t := strings.TrimSpace(r.Text)
	inWords := !whole([]byte(t))
	whole(r.Data)
	for _, m := range opening.FindAllStringIndex(t, maxOpenings) {
		var v any
		if inWords && json.NewDecoder(strings.NewReader(t[m[1]-1:])).Decode(&v) == nil {
			out = append(out, v)
			break
		}
	}
	return out
}

var opening = regexp.MustCompile(`(?m)^\s*[{\[]`)

const maxOpenings = 20

// outline is every value in a document and its place, a line each, for the model to pick from: a long list is
// shown by its first few. When that's too much, only the lines with one of the words in them are kept.
func outline(v any, words []string, most int) string {
	var lines []string
	var walk func(at string, v any)
	walk = func(at string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for _, k := range slices.Sorted(maps.Keys(x)) {
				walk(at+"/"+strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1"), x[k])
			}
		case []any:
			for i, e := range x {
				if i == outlineList {
					lines = append(lines, fmt.Sprintf("%s/… %d more like these", at, len(x)-i))
					break
				}
				walk(fmt.Sprintf("%s/%d", at, i), e)
			}
		default:
			b, _ := json.Marshal(x)
			lines = append(lines, at+" = "+gateway.Short(string(b), 80))
		}
	}
	walk("", v)
	size := 0
	for _, l := range lines {
		size += len(l) + 1
	}
	if size > most {
		kept := lines[:0]
		size = 0
		for _, l := range lines {
			low := strings.ToLower(l)
			if slices.ContainsFunc(words, func(w string) bool { return strings.Contains(low, w) }) && size+len(l) < most {
				kept = append(kept, l)
				size += len(l) + 1
			}
		}
		lines = kept
	}
	return strings.Join(lines, "\n")
}

const outlineList = 12 // of a list's elements shown

func pointer(v any, at string) (any, bool) {
	for _, part := range strings.Split(at, "/")[1:] {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		switch x := v.(type) {
		case map[string]any:
			next, ok := x[part]
			if !ok {
				return nil, false
			}
			v = next
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(x) {
				return nil, false
			}
			v = x[i]
		default:
			return nil, false
		}
	}
	return v, true
}

// text is an answer in words: what the tool wrote, and its structured content after it.
func text(r gateway.Reply) string {
	if len(r.Data) == 0 || strings.Contains(r.Text, string(r.Data)) {
		return r.Text
	}
	return r.Text + "\n" + string(r.Data)
}

// Get reads a question's answer out of a tool's.
func (w Where) Get(k Kind, r gateway.Reply) (Value, error) {
	s, err := w.find(r)
	if err != nil {
		return Value{}, err
	}
	var n float64
	var ok bool
	switch k {
	case Day:
		n, ok = day(s)
	case Clock:
		n, ok = clock(s)
	default:
		n, ok = number(s)
		n *= math.Pow10(w.Tens)
	}
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
		return Value{}, fmt.Errorf("%q isn't a %s", gateway.Short(s, 60), k)
	}
	return Value{Num: n}, nil
}

var aNumber = regexp.MustCompile(`[-+−]?(\d{1,3}(,\d{3})+|\d+)(\.\d+)?([eE][-+]?\d+)?`)

// number reads the first number in a few words: "$50,796.93", "AS15169", "37 °C".
func number(s string) (float64, bool) {
	m := aNumber.FindString(s)
	if m == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(strings.NewReplacer(",", "", "−", "-", "+", "").Replace(m), 64)
	return f, err == nil
}

var (
	isoDay  = regexp.MustCompile(`\b(\d{4})-(\d{2})-(\d{2})`)
	dayWord = regexp.MustCompile(`(?i)\b(\d{1,2})(st|nd|rd|th)?[ .-]+(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\.?[ ,.-]+(\d{4})\b`)
	wordDay = regexp.MustCompile(`(?i)\b(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\.? +(\d{1,2})(st|nd|rd|th)?,? +(\d{4})\b`)
	unixDay = regexp.MustCompile(`^\s*\d{9,13}\s*$`)
)

// day reads a date. One in figures alone that isn't year first (03/04/2027) isn't read: nobody can say which way round it is.
func day(s string) (float64, bool) {
	var y, m, d string
	if x := isoDay.FindStringSubmatch(s); x != nil {
		y, m, d = x[1], x[2], x[3]
	} else if x := dayWord.FindStringSubmatch(s); x != nil {
		y, m, d = x[4], month(x[3]), x[1]
	} else if x := wordDay.FindStringSubmatch(s); x != nil {
		y, m, d = x[4], month(x[1]), x[2]
	} else if unixDay.MatchString(s) {
		n, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if n > 1e11 {
			n /= 1000
		}
		return math.Floor(n / 86400), true
	} else {
		return 0, false
	}
	if len(d) == 1 {
		d = "0" + d
	}
	t, err := time.Parse("2006-01-02", y+"-"+m+"-"+d)
	if err != nil {
		return 0, false
	}
	return days(t), true
}

func month(s string) string {
	return fmt.Sprintf("%02d", 1+strings.Index("janfebmaraprmayjunjulaugsepoctnovdec", strings.ToLower(s[:3]))/3)
}

var aClock = regexp.MustCompile(`(?i)(?:^|[^\d:+-])(\d{1,2}):(\d{2})(?::(\d{2})(?:\.\d+)?)?\s*(am|pm|a\.m\.|p\.m\.)?`)

// clock reads a time of day, in minutes past midnight. An offset (+09:00) isn't one.
func clock(s string) (float64, bool) {
	if i := strings.IndexAny(s, "Tt"); i == 10 && isoDay.MatchString(s[:10]) {
		s = s[:10] + " " + s[11:]
	}
	x := aClock.FindStringSubmatch(s)
	if x == nil {
		return 0, false
	}
	h, _ := strconv.Atoi(x[1])
	m, _ := strconv.Atoi(x[2])
	sec, _ := strconv.Atoi(x[3])
	switch ap := strings.ToLower(x[4]); {
	case ap == "":
	case h < 1 || h > 12:
		return 0, false
	case ap[0] == 'p' && h != 12:
		h += 12
	case ap[0] == 'a' && h == 12:
		h = 0
	}
	if h > 23 || m > 59 || sec > 59 {
		return 0, false
	}
	return float64(h*60+m) + float64(sec)/60, true
}

var brace = regexp.MustCompile(`\{\{\s*([a-z_]+)\s*\}\}`)

// Fill puts a round's input in a recipe's arguments. An argument that is one input and nothing else is
// sent as the kind of value the tool's schema wants, so a number goes as a number.
func Fill(args json.RawMessage, in Input, schema json.RawMessage) (json.RawMessage, error) {
	var o map[string]any
	if err := json.Unmarshal(args, &o); err != nil {
		return nil, errors.New("the arguments have to be a JSON object")
	}
	props := properties(schema)
	var bad error
	var fill func(v any, wants string) any
	fill = func(v any, wants string) any {
		switch x := v.(type) {
		case string:
			m := brace.FindStringSubmatch(x)
			out := brace.ReplaceAllStringFunc(x, func(b string) string {
				name := brace.FindStringSubmatch(b)[1]
				s, ok := in[name]
				if !ok {
					bad = fmt.Errorf("the question has no input called %s", name)
				}
				return s
			})
			if m != nil && m[0] == strings.TrimSpace(x) && (wants == "number" || wants == "integer") {
				if n, err := strconv.ParseFloat(out, 64); err == nil {
					return n
				}
			}
			return out
		case map[string]any:
			for k := range x {
				x[k] = fill(x[k], "")
			}
			return x
		case []any:
			for i := range x {
				x[i] = fill(x[i], "")
			}
			return x
		}
		return v
	}
	for k, v := range o {
		o[k] = fill(v, props[k])
	}
	if bad != nil {
		return nil, bad
	}
	return json.Marshal(o)
}

// sends says which of a question's inputs the arguments leave out, "" for none.
func (q Question) sends(args json.RawMessage) string {
	used := map[string]bool{}
	for _, m := range brace.FindAllStringSubmatch(string(args), -1) {
		used[m[1]] = true
	}
	for _, choice := range q.Uses {
		in := false
		for _, name := range strings.Split(choice, "|") {
			in = in || used[name]
		}
		if !in {
			return choice
		}
	}
	return ""
}

// properties is a tool's arguments and the type each says it takes, "" when it doesn't say one.
func properties(schema json.RawMessage) map[string]string {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	json.Unmarshal(schema, &s)
	out := map[string]string{}
	for name, p := range s.Properties {
		var one struct {
			Type any `json:"type"`
		}
		json.Unmarshal(p, &one)
		out[name] = ""
		switch t := one.Type.(type) {
		case string:
			out[name] = t
		case []any: // ["number", "null"]
			for _, x := range t {
				if x, ok := x.(string); ok && x != "null" && out[name] == "" {
					out[name] = x
				}
			}
		}
	}
	return out
}
