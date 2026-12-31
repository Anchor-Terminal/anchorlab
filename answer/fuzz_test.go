package answer

import (
	"encoding/json"
	"testing"
)

// An answer of any shape is one of the kinds there are, and the same one each time.
func FuzzRead(f *testing.F) {
	f.Add("Payment required", `{"error":{"code":402}}`)
	f.Add(`{"success":false,"message":"API key required"}`, ``)
	f.Add(`[[[{"status":"error"}]]]`, `{"data":null}`)
	f.Fuzz(func(t *testing.T, text, data string) {
		k := Read(text, json.RawMessage(data))
		switch k {
		case "", "pay", "key", "failed":
		default:
			t.Errorf("%q is a %q", text, k)
		}
		if Read(text, json.RawMessage(data)) != k {
			t.Errorf("%q is read two ways", text)
		}
	})
}
