package yaml

import (
	"encoding/json"
	"testing"
)

func FuzzDecode(f *testing.F) {
	for _, seed := range []string{"a: 1\nb:\n  - x\n", "a: [1, {b: c}]\n", "a: |\n  x\n", "a: &x 1\nb: *x\n", "- 'q'\n- \"q\\n\"\n"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		if v, err := Decode(src); err == nil {
			if _, err := json.Marshal(v); err != nil {
				t.Fatalf("read as something JSON can't write: %v", err)
			}
		}
	})
}
