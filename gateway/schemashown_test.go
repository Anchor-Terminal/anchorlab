package gateway

import (
	"encoding/json"
	"strings"
	"testing"
)

// A schema's shape outlives its words: descriptions, titles, examples and defaults go at every
// level, and an argument named like one of them stays.
func TestSlim(t *testing.T) {
	in := json.RawMessage(`{"type":"object","title":"Search","description":"` + strings.Repeat("w", 500) + `",
	 "properties":{"description":{"type":"string","description":"an argument named description"},
	  "q":{"type":"string","minLength":1,"examples":["x"],"default":"y"},
	  "filters":{"type":"array","items":{"type":"object","properties":{"title":{"type":"string","description":"z"}},"required":["title"]}},
	  "kind":{"anyOf":[{"const":"a","description":"one"},{"const":"b"}]}},
	 "required":["q"],"$defs":{"default":{"type":"integer","description":"named default"}}}`)
	got := string(Slim(in))
	want := `{"$defs":{"default":{"type":"integer"}},"properties":{"description":{"type":"string"},"filters":{"items":{"properties":{"title":{"type":"string"}},"required":["title"],"type":"object"},"type":"array"},"kind":{"anyOf":[{"const":"a"},{"const":"b"}]},"q":{"minLength":1,"type":"string"}},"required":["q"],"type":"object"}`
	if got != want {
		t.Fatalf("slim:\n%s\nwant\n%s", got, want)
	}
	if len(Misfits(Slim(in), map[string]json.RawMessage{})) == 0 || len(Misfits(Slim(in), map[string]json.RawMessage{"q": json.RawMessage(`"x"`)})) != 0 {
		t.Error("the slim schema doesn't check a call the way the whole one does")
	}
	for _, s := range []string{`not json`, `[1,2]`, `"text"`} {
		if string(Slim(json.RawMessage(s))) != s {
			t.Errorf("%s changed", s)
		}
	}
}
