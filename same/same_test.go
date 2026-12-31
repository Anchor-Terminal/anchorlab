package same

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/gateway"
)

func seeded(n uint64) *rand.Rand { return rand.New(rand.NewPCG(n, 1)) }

// Every question is whole: a draw fills its words, its right answer can be worked out from any draw,
// and two draws in twenty differ, or a round would ask the same thing for ever.
func TestQuestions(t *testing.T) {
	now := time.Date(2026, 12, 31, 3, 0, 0, 0, time.UTC)
	seen := map[string]bool{}
	for _, q := range Questions {
		if seen[q.ID] || q.Asks == "" || q.Is == "" || len(q.Uses) == 0 || q.Tools == nil || q.Param == nil {
			t.Errorf("%s: not whole, or there twice", q.ID)
		}
		seen[q.ID] = true
		if q.Kind == Holds && q.Truth == nil && q.Look == nil {
			t.Errorf("%s: words nobody can know in advance", q.ID)
		}
		draws := map[string]bool{}
		for i := range 300 {
			in := q.Draw(seeded(uint64(i)), now)
			draws[inputs(in)] = true
			if _, err := Fill(json.RawMessage(fmt.Sprintf(`{"a":%q}`, q.Asks)), in, nil); err != nil {
				t.Fatalf("%s: %v", q.ID, err)
			}
			for _, choice := range q.Uses {
				for _, name := range strings.Split(choice, "|") {
					if in[name] == "" {
						t.Fatalf("%s: no %s in %v", q.ID, name, in)
					}
				}
			}
			if q.Truth != nil {
				if v := q.Truth(in, now); q.Kind == Holds && len(v.Words) == 0 || math.IsNaN(v.Num) {
					t.Fatalf("%s: no answer for %v", q.ID, in)
				}
			}
		}
		if len(draws) < 2 {
			t.Errorf("%s draws only %d inputs", q.ID, len(draws))
		}
	}
}

func TestWorkedOut(t *testing.T) {
	noon := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		q    string
		in   Input
		want float64
	}{
		{"length", Input{"value": "26.2"}, 42.1648128},
		{"heat", Input{"value": "98.6"}, 37},
		{"heat", Input{"value": "-40.0"}, -40},
		{"clock", Input{"zone": "Asia/Kathmandu"}, 17*60 + 45},
		{"clock", Input{"zone": "Australia/Sydney"}, 22 * 60},
		{"holiday", Input{"year": "2027"}, days(time.Date(2027, 3, 29, 0, 0, 0, 0, time.UTC))},
		{"holiday", Input{"year": "2025"}, days(time.Date(2025, 4, 21, 0, 0, 0, 0, time.UTC))},
	} {
		q, _ := Find(c.q)
		if got := q.Truth(c.in, noon).Num; math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s %v is %v, want %v", c.q, c.in, got, c.want)
		}
	}
	for y, want := range map[int]string{1961: "1961-04-02", 2000: "2000-04-23", 2024: "2024-03-31", 2026: "2026-04-05", 2038: "2038-04-25"} {
		if got := easter(y).Format("2006-01-02"); got != want {
			t.Errorf("Easter %d is %s, want %s", y, got, want)
		}
	}
}

// What tools really wrote on 31 December 2026, and the place a recipe has for it.
func TestReading(t *testing.T) {
	d := func(s string) float64 { x, _ := time.Parse("2006-01-02", s); return days(x) }
	for _, c := range []struct {
		kind  Kind
		where Where
		text  string
		want  float64
		bad   bool
	}{
		{kind: Number, where: Where{At: "/output/value"}, text: `{"output":{"value":42.1648128,"unit":"km"}}`, want: 42.1648128},
		{kind: Number, where: Where{At: "/rates/0/rate"}, text: `{"rates":[{"rate":"1.0597"}]}`, want: 1.0597},
		{kind: Number, where: Where{At: "/a~1b/c~0d"}, text: `{"a/b":{"c~d":3}}`, want: 3},
		{kind: Number, where: Where{Match: `= ([-0-9.,]+) USD`}, text: `100 EUR = 105.97 USD`, want: 105.97},
		{kind: Number, where: Where{Match: `price: (\S+)`}, text: `price: $50,796.93`, want: 50796.93},
		{kind: Number, where: Where{At: "/cents", Tens: -2}, text: `{"cents":5079693}`, want: 50796.93},
		{kind: Number, where: Where{At: "/asn"}, text: `{"asn":"AS15169"}`, want: 15169},
		{kind: Number, where: Where{At: "/nothing"}, text: `{"asn":"AS15169"}`, bad: true},
		{kind: Number, where: Where{At: "/a/3"}, text: `{"a":[1]}`, bad: true},
		{kind: Number, where: Where{At: "/a"}, text: `{"a":{"b":1}}`, bad: true},
		{kind: Number, where: Where{At: "/a"}, text: `not found`, bad: true},
		{kind: Day, where: Where{At: "/registered"}, text: `{"registered":"2001-01-13T00:12:14.754Z"}`, want: d("2001-01-13")},
		{kind: Day, where: Where{Match: `(\d+ \w+ \d{4}): Easter Monday`}, text: "- Friday 26 March 2027: Good Friday\n- Monday 29 March 2027: Easter Monday", want: d("2027-03-29")},
		{kind: Day, where: Where{Match: `created (.*)`}, text: `created Jan 13, 2001`, want: d("2001-01-13")},
		{kind: Day, where: Where{Match: `created (.*)`}, text: `created 13-Jan-2001`, want: d("2001-01-13")},
		{kind: Day, where: Where{At: "/t"}, text: `{"t":979344734}`, want: d("2001-01-13")},
		{kind: Day, where: Where{Match: `created (.*)`}, text: `created 03/04/2001`, bad: true}, // which way round?
		{kind: Day, where: Where{Match: `created (.*)`}, text: `created 2001-13-01`, bad: true},
		{kind: Clock, where: Where{At: "/local"}, text: `{"local":"2026-12-31T12:09:31+09:00"}`, want: 12*60 + 9 + 31.0/60},
		{kind: Clock, where: Where{Match: `Tokyo\): (.*)`}, text: `local (Asia/Tokyo): Thursday, December 31, 2026 at 12:09:32 PM GMT+9`, want: 12*60 + 9 + 32.0/60},
		{kind: Clock, where: Where{Match: `at (.*)`}, text: `at 12:09 AM`, want: 9},
		{kind: Clock, where: Where{Match: `, (\d+:\d+) `}, text: `Thursday 31 December 2026, 12:09 (JST, UTC+09:00)`, want: 12*60 + 9},
		{kind: Clock, where: Where{Match: `(UTC.*)`}, text: `UTC+09:00`, bad: true}, // an offset isn't a time
	} {
		v, err := c.where.Get(c.kind, gateway.Reply{Text: c.text})
		if (err != nil) != c.bad || err == nil && math.Abs(v.Num-c.want) > 1e-6 {
			t.Errorf("%s at %+v in %q: %v, %v; want %v", c.kind, c.where, c.text, v.Num, err, c.want)
		}
	}
	// structured content, when the text beside it is only a line
	if v, err := (Where{At: "/v"}).Get(Number, gateway.Reply{Text: "Done.", Data: json.RawMessage(`{"v":7}`)}); err != nil || v.Num != 7 {
		t.Errorf("structured content: %v, %v", v, err)
	}
	for _, w := range []Where{{}, {At: "/a", Match: "(b)"}, {At: "a"}, {Match: "none"}, {Match: "(a)(b)"}, {Match: "(a"}, {At: "/a", Tens: 40}} {
		if w.check() == nil {
			t.Errorf("%+v is taken for a place", w)
		}
	}
}

func TestHas(t *testing.T) {
	want := [][]string{{"an amalgam of"}, {"rfc2119", "rfc 2119"}}
	for text, in := range map[string]bool{
		"are *an\n amalgam  of* … RFC 2119":           true,
		`{"text":"are an\nAmalgam of","u":"rfc2119"}`: true,
		"an amalgam of definitions":                   false,
		"":                                            false,
	} {
		if Has(text, want) != in {
			t.Errorf("%q: %v", text, !in)
		}
	}
}

func said(slug, company string, n float64) Answer {
	return Answer{Slug: slug, Company: company, value: &Value{Num: n}, Num: &n}
}

// The rates tools gave for 100 euros in dollars that night: two from a central bank, one from another
// source a little off it, and one that was a year old.
func TestJudge(t *testing.T) {
	money, _ := Find("currency")
	answers := []Answer{said("a", "a.example", 105.97), said("b", "b.example", 105.98), said("c", "c.example", 106.66), said("old", "old.example", 112.05), {Slug: "down", Was: Failed}}
	by, truth := Judge(money, nil, Open, answers)
	if by != Agreed || truth.Num != 105.98 {
		t.Fatalf("they agree on %v, %s", truth, by)
	}
	for i, want := range []string{Right, Right, Right, Off, Failed} {
		if answers[i].Was != want {
			t.Errorf("%s was %s, want %s", answers[i].Slug, answers[i].Was, want)
		}
	}
	if off := *answers[3].Off; math.Abs(off-0.0573) > 0.001 {
		t.Errorf("the old rate is off by %v", off)
	}

	for name, few := range map[string][]Answer{
		"two alike":                 {said("a", "a", 1), said("b", "b", 1)},
		"three from one company":    {said("a", "x", 1), said("b", "x", 1), said("c", "x", 1)},
		"half say one thing":        {said("a", "a", 1), said("b", "b", 1), said("c", "c", 1), said("d", "d", 2), said("e", "e", 2), said("f", "f", 2)},
		"all of them say their own": {said("a", "a", 1), said("b", "b", 2), said("c", "c", 3)},
	} {
		if by, truth := Judge(money, nil, Open, few); by != Open || truth != nil || few[0].Was != Said || few[0].Off != nil {
			t.Errorf("%s: %s on %v, %+v", name, by, truth, few[0])
		}
	}

	// a known answer is the answer, whatever most of them say
	length, _ := Find("length")
	wrong := []Answer{said("a", "a", 5), said("b", "b", 5), said("c", "c", 5), said("d", "d", 42.16)}
	if by, _ := Judge(length, &Value{Num: 42.1648128}, Worked, wrong); by != Worked || wrong[0].Was != Off || wrong[3].Was != Right {
		t.Errorf("%s: %+v", by, wrong)
	}
	// round the clock
	clock, _ := Find("clock")
	late := []Answer{said("a", "a", 23*60+59), said("b", "b", 12*60)}
	Judge(clock, &Value{Num: 1}, Worked, late)
	if late[0].Was != Right || *late[0].Off != -2 || late[1].Was != Off {
		t.Errorf("two minutes before midnight: %+v", late)
	}
}

func TestFill(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"value":{"type":"number"},"n":{"type":["integer","null"]},"from":{"type":"string"},"list":{"type":"array"}}}`)
	got, err := Fill(json.RawMessage(`{"value":"{{value}}","n":"{{ value }}","from":"{{value}} mi","list":["{{value}}"],"other":{"x":"{{value}}"},"fixed":3}`), Input{"value": "26.5"}, schema)
	if err != nil || string(got) != `{"fixed":3,"from":"26.5 mi","list":["26.5"],"n":26.5,"other":{"x":"26.5"},"value":26.5}` {
		t.Errorf("%s, %v", got, err)
	}
	if _, err := Fill(json.RawMessage(`{"a":"{{nothing}}"}`), Input{"value": "1"}, nil); err == nil {
		t.Error("an input the question doesn't have went through")
	}
}

// script is a model that says what it's told to, one reply after another.
type script struct {
	replies []string
	heard   []string
}

func (s *script) Chat(_ context.Context, msgs []brain.Message) (string, brain.Usage, error) {
	s.heard = append(s.heard, msgs[len(msgs)-1].Content)
	if len(s.replies) == 0 {
		return "", brain.Usage{}, errors.New("nothing more to say")
	}
	r := s.replies[0]
	s.replies = s.replies[1:]
	return r, brain.Usage{OutputTokens: 1}, nil
}

// miles is a converter. bad has it get every answer wrong.
type miles struct {
	bad   bool
	calls []string
}

func (m *miles) CallTool(_ context.Context, name string, args json.RawMessage) gateway.Reply {
	m.calls = append(m.calls, name+string(args))
	var a struct {
		Value float64
		To    string
	}
	json.Unmarshal(args, &a)
	if a.To != "km" {
		return gateway.Reply{Error: "unknown unit " + a.To}
	}
	per := 1.609344
	if m.bad {
		per = 1.852
	}
	return gateway.Reply{OK: true, Text: fmt.Sprintf(`{"input":%v,"output":{"value":%v}}`, a.Value, a.Value*per), Ms: 5}
}

var converter = []gateway.Tool{{Name: "convert_units", Description: "Convert a value between units.",
	InputSchema: json.RawMessage(`{"type":"object","properties":{"value":{"type":"number"},"to":{"type":"string"}},"required":["value","to"]}`)}}

func TestMake(t *testing.T) {
	q, _ := Find("length")
	call := `{"tool":"convert_units","args":{"value":"{{value}}","to":"km"}}`
	for _, c := range []struct {
		name    string
		bad     bool
		replies []string
		want    Recipe
		err     error
		heard   string // in what the model was told along the way
	}{
		{name: "straight through", replies: []string{call, `{"at":"/output/value"}`}, want: Recipe{Tool: "convert_units", Read: Where{At: "/output/value"}}},
		{name: "in a fence, after some words", replies: []string{"Here it is {\n```json\n" + call + "\n```", `{"at":"/output/value"}`}, want: Recipe{Tool: "convert_units", Read: Where{At: "/output/value"}}},
		{name: "a unit it doesn't know", replies: []string{`{"tool":"convert_units","args":{"value":"{{value}}","to":"kilometre"}}`, call, `{"at":"/output/value"}`},
			want: Recipe{Tool: "convert_units", Read: Where{At: "/output/value"}}, heard: "unknown unit kilometre"},
		{name: "a value written out", replies: []string{`{"tool":"convert_units","args":{"value":26,"to":"km"}}`, call, `{"at":"/output/value"}`},
			want: Recipe{Tool: "convert_units", Read: Where{At: "/output/value"}}, heard: "every round would ask the same thing"},
		{name: "the wrong place, put right", replies: []string{call, `{"at":"/input"}`, `{"at":"/output/value"}`},
			want: Recipe{Tool: "convert_units", Read: Where{At: "/output/value"}}, heard: "Is it what the tool gives"},
		{name: "a tool that's wrong stays wrong", bad: true, replies: []string{call, `{"at":"/output/value"}`, `{"keep":true}`},
			want: Recipe{Tool: "convert_units", Read: Where{At: "/output/value"}}, heard: "right or wrong"},
		{name: "a place that's the first answer itself", bad: true, replies: []string{call, `{"match":"value\":([0-9]{3})"}`, `{"keep":true}`, `{"at":"/output/value"}`, `{"keep":true}`},
			want: Recipe{Tool: "convert_units", Read: Where{Match: `value":([0-9]{3})`}}},
		{name: "no tool here does it", replies: []string{`{"none":true}`}, want: Recipe{None: true}},
		{name: "a tool that isn't listed", replies: []string{`{"tool":"delete_everything","args":{"value":"{{value}}"}}`, `{"none":true}`}, want: Recipe{None: true}, heard: "no tool by that name"},
		{name: "never an object", replies: strings.Split(strings.Repeat("I think so.|", makeTurns), "|")[:makeTurns], want: Recipe{None: true}, err: ErrGaveUp},
		{name: "the model's server goes away", replies: []string{call}, err: errors.New("nothing more to say")},
	} {
		b, m := &script{replies: c.replies}, &miles{bad: c.bad}
		rec, _, err := Make(context.Background(), b, m, q, converter, seeded(3), time.Now)
		if fmt.Sprint(err) != fmt.Sprint(c.err) {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if err != nil && c.err != ErrGaveUp {
			continue
		}
		if rec.Tool != c.want.Tool || rec.Read != c.want.Read || rec.None != c.want.None {
			t.Errorf("%s: %+v", c.name, rec)
		}
		if !strings.Contains(strings.Join(b.heard, "\n"), c.heard) {
			t.Errorf("%s: the model was never told %q", c.name, c.heard)
		}
		if rec.Tool != "" && len(m.calls) < 2 {
			t.Errorf("%s: kept after %d calls", c.name, len(m.calls))
		}
	}
}

// A round: the same input to everyone, each one's answer judged, and a word for each that has none.
func TestAsk(t *testing.T) {
	q, _ := Find("length")
	rec := Recipe{Tool: "convert_units", Args: json.RawMessage(`{"value":"{{value}}","to":"km"}`), Read: Where{At: "/output/value"}}
	good, bad := &miles{}, &miles{bad: true}
	at := func(slug string, c Caller, read Where, was string) Asked {
		r := rec
		r.Slug, r.Read = slug, read
		return Asked{Recipe: r, Company: slug + ".example", Open: func(context.Context) (Caller, gateway.Tool, func(), string) { return c, converter[0], func() {}, was }}
	}
	round := Ask(context.Background(), q, []Asked{at("good", good, rec.Read, ""), at("bad", bad, rec.Read, ""), at("moved", &miles{}, Where{At: "/gone"}, ""), at("shut", nil, rec.Read, Failed), at("paid", nil, rec.Read, Refused)}, seeded(9), time.Now, 2)
	if round.By != Worked || round.V != RoundVersion || round.Is == nil || math.Abs(*round.Is-num(round.In["value"])*1.609344) > 1e-9 {
		t.Fatalf("%+v", round)
	}
	for i, want := range []string{Right, Off, Unread, Failed, Refused} {
		if a := round.Answers[i]; a.Was != want {
			t.Errorf("%s was %s, want %s", a.Slug, a.Was, want)
		}
	}
	if len(good.calls) != 1 || good.calls[0] != bad.calls[0] {
		t.Errorf("they weren't asked the same: %v, %v", good.calls, bad.calls)
	}
}

func TestFits(t *testing.T) {
	q, _ := Find("length")
	s := func(p string) json.RawMessage {
		return json.RawMessage(`{"type":"object","properties":{"` + p + `":{"type":"string"}}}`)
	}
	got := q.Fits([]gateway.Tool{
		{Name: "aave_shares", Description: "Convert between shares. Which unit 'amount' is in depends on the action.", InputSchema: s("amount")},
		{Name: "unit_convert", Description: "Convert a value between units of length.", InputSchema: s("value")},
		{Name: "delete_unit_conversion", Description: "Remove a unit conversion.", InputSchema: s("value")},
		{Name: "list_units", Description: "The units convert_units takes.", InputSchema: s("page")},
		{Name: "weather", Description: "The weather in a city.", InputSchema: s("city")},
	}, 5)
	if len(got) == 0 || got[0].Name != "unit_convert" {
		t.Errorf("%+v", got)
	}
	for _, g := range got {
		if g.Name == "delete_unit_conversion" || g.Name == "list_units" || g.Name == "weather" {
			t.Errorf("%s may do it", g.Name)
		}
	}
}

// What a tool wrote is found in: JSON with words before it, an outline short enough to read, and a value
// past the place a model's own copy of an answer is cut at.
func TestDocuments(t *testing.T) {
	r := gateway.Reply{Text: "Status: OK\n\n--- Raw data (JSON):\n{\n \"events\": [{\"action\":\"registration\",\"date\":\"2003-03-16T08:22:47Z\"}]\n}\nbye"}
	if v, err := (Where{At: "/events/0/date"}).Get(Day, r); err != nil || v.Num != 12127 {
		t.Errorf("%v, %v", v, err)
	}
	if got := documents(gateway.Reply{Text: "a {b} c [1]"}); len(got) != 0 {
		t.Errorf("words taken for JSON: %v", got)
	}
	var many []any
	for i := range 500 {
		many = append(many, map[string]any{"name": fmt.Sprint("reference ", i), "a/b~c": i})
	}
	doc := map[string]any{"refs": many, "cvss": map[string]any{"base": 9.8}}
	if got := outline(doc, nil, 1<<20); !strings.Contains(got, "/refs/0/a~1b~0c = 0") || !strings.Contains(got, "488 more like these") || !strings.Contains(got, "/cvss/base = 9.8") {
		t.Errorf("%s", got)
	}
	if got := outline(doc, []string{"cvss"}, 300); got != "/cvss/base = 9.8" {
		t.Errorf("cut to the words asked for: %q", got)
	}
}

// shop wants to be paid for every call.
type shop struct{ n int }

func (s *shop) CallTool(context.Context, string, json.RawMessage) gateway.Reply {
	s.n++
	return gateway.Reply{Error: "HTTP 402"}
}
func (s *shop) Calls() []gateway.Call { return []gateway.Call{{Status: "pay"}} }

func TestMakeRefused(t *testing.T) {
	q, _ := Find("length")
	b, s := &script{replies: []string{`{"tool":"convert_units","args":{"value":"{{value}}","to":"km"}}`}}, &shop{}
	rec, _, err := Make(context.Background(), b, s, q, converter, seeded(1), time.Now)
	if err != nil || !rec.None || s.n != 1 || len(b.heard) != 1 {
		t.Errorf("%+v, %v, after %d calls and %d replies", rec, err, s.n, len(b.heard))
	}
}

// reader gives the first n characters of a page.
type reader struct{ most int }

func (r *reader) CallTool(_ context.Context, _ string, args json.RawMessage) gateway.Reply {
	var a struct {
		URL  string
		Most int
	}
	json.Unmarshal(args, &a)
	page := strings.Repeat("words ", 100) + pageWords(a.URL).Words[0][0]
	return gateway.Reply{OK: true, Text: page[:min(len(page), max(a.Most, r.most))]}
}

func TestMakeHolds(t *testing.T) {
	q, _ := Find("page")
	tools := []gateway.Tool{{Name: "read", Description: "Read a web page by URL.", InputSchema: json.RawMessage(`{"properties":{"url":{"type":"string"},"most":{"type":"integer"}}}`)}}
	short, long := `{"tool":"read","args":{"url":"{{url}}"}}`, `{"tool":"read","args":{"url":"{{url}}","most":9000}}`
	for _, c := range []struct {
		name    string
		most    int
		replies []string
		args    string
		asked   int
	}{
		{"all of it at once", 9000, []string{short}, `{"url":"{{url}}"}`, 1},
		{"cut, and an argument for more", 50, []string{short, long}, `{"url":"{{url}}","most":9000}`, 2},
		{"cut, and that's all it gives", 50, []string{short, short}, `{"url":"{{url}}"}`, 2},
	} {
		b := &script{replies: c.replies}
		rec, _, err := Make(context.Background(), b, &reader{c.most}, q, tools, seeded(1), time.Now)
		if err != nil || string(rec.Args) != c.args || len(b.heard) != c.asked {
			t.Errorf("%s: %s, %v, after %d replies", c.name, rec.Args, err, len(b.heard))
		}
	}
}
