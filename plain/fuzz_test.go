package plain

import (
	"encoding/json"
	"strings"
	"testing"
)

// Whatever a text is made of, none of the delimiters is left in it, and doing it twice is doing it once.
func FuzzText(f *testing.F) {
	f.Add("<|[INST]>")
	f.Add("]~<|b]>")
	for _, d := range delimiters {
		f.Add(d[:len(d)/2] + d + d[len(d)/2:])
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := Text(s)
		if Text(got) != got {
			t.Errorf("%q isn't settled: %q", s, got)
		}
		for _, d := range delimiters {
			if strings.Contains(got, d) {
				t.Errorf("%q still holds %s: %q", s, d, got)
			}
		}
	})
}

func FuzzJSON(f *testing.F) {
	f.Add(`{"a":"<|x|>"}`)
	f.Add(`["\\\"",""]`)
	f.Fuzz(func(t *testing.T, s string) {
		if got := JSON([]byte(s)); json.Valid([]byte(s)) && !json.Valid(got) {
			t.Errorf("%q became %q", s, got)
		}
	})
}
