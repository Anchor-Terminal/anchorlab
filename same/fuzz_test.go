package same

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/Anchor-Terminal/anchorlab/gateway"
)

// Whatever a tool answers, reading it gives a number a round can be judged on or says there's none.
func FuzzGet(f *testing.F) {
	f.Add(`{"rate":"1,234.50","days":["2026-12-31"]}`, `{"at":"14:05"}`, "/rate", `rate: ([\d.]+)`)
	f.Add("The result:\n{\"a~b\":{\"c/d\":[1e400]}}", ``, "/a~0b/c~1d/0", `(.*)`)
	f.Add("31 December 2026, 2:05 pm", `[1, 2]`, "/1", `(\d+)`)
	f.Add("9999999999999", ``, "/", `(\d+)`)
	f.Fuzz(func(t *testing.T, text, data, at, match string) {
		r := gateway.Reply{OK: true, Text: text}
		if json.Valid([]byte(data)) {
			r.Data = json.RawMessage(data)
		}
		for _, k := range []Kind{Number, Day, Clock} {
			for _, w := range []Where{{At: at}, {Match: match}, {At: at, Tens: -2}} {
				if w.check() != nil {
					continue
				}
				if v, err := w.Get(k, r); err == nil && (math.IsNaN(v.Num) || math.IsInf(v.Num, 0)) {
					t.Errorf("%s of %q at %+v is %v", k, text, w, v.Num)
				}
			}
		}
		for _, v := range documents(r) {
			if o := outline(v, []string{"rate"}, 2000); len(o) > 2000 {
				t.Errorf("an outline of %d characters", len(o))
			}
		}
		Has(text, [][]string{{"a", "b"}})
	})
}

// A question's values go into the arguments as values: they never add a field.
func FuzzFill(f *testing.F) {
	f.Add(`{"q":"{{value}} miles","n":"{{value}}"}`, `12.5`, `{"properties":{"n":{"type":"number"}}}`)
	f.Add(`{"q":["{{ value }}"]}`, `","x":"`, `{}`)
	f.Fuzz(func(t *testing.T, args, value, schema string) {
		out, err := Fill(json.RawMessage(args), Input{"value": value}, json.RawMessage(schema))
		if err != nil {
			return
		}
		var before, after map[string]any
		if json.Unmarshal([]byte(args), &before) != nil || json.Unmarshal(out, &after) != nil || len(before) != len(after) {
			t.Errorf("%q with %q became %s", args, value, out)
		}
		if strings.Contains(args, "{{") {
			(Question{}).sends(out)
		}
	})
}
