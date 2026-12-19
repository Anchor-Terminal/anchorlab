package gateway

import "encoding/json"

// SchemaShown is the most of a tool's input schema a model is shown, in bytes: in a tool list as
// text (explore, and the evaluation's code mode) and as a native tool's parameters (the
// evaluation's either mode). It was 3,000 until 19 December 2026, which cut Anchor Terminal's own
// search_tools (3,214 bytes) and offered it to every model in either mode with no parameters at
// all. Vlad: "it can be more than 3k bytes".
const SchemaShown = 16000

// Slim is a schema without the words in it (description, title, examples, default and
// $comment, at every level): what's left is its shape, which is what a call must fit. It's what's
// offered in place of a schema too long to offer whole. Not JSON, or not an object: as it was.
func Slim(schema json.RawMessage) json.RawMessage {
	var v any
	if err := json.Unmarshal(schema, &v); err != nil {
		return schema
	}
	if _, ok := v.(map[string]any); !ok {
		return schema
	}
	b, err := json.Marshal(slim(v, false))
	if err != nil {
		return schema
	}
	return b
}

// slim drops the words from v. names is true inside "properties" (and the like), where every key
// is an argument's name, never a keyword, so none is dropped.
func slim(v any, names bool) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			if !names {
				switch k {
				case "description", "title", "examples", "default", "$comment":
					continue
				}
			}
			out[k] = slim(e, !names && (k == "properties" || k == "patternProperties" || k == "$defs" || k == "definitions" || k == "dependentSchemas"))
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = slim(e, false)
		}
		return out
	}
	return v
}
