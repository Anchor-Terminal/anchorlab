package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// A key we were given isn't in anything the lab keeps or shows, however a server wrote it back: whatever
// can be read out of a JSON answer afterwards hasn't got it.
func FuzzKeyIsBlanked(f *testing.F) {
	const key = "sk/live+0123456789=abcdef"
	f.Add(`{"echo":"KEY"}`, uint64(0))
	f.Add(`{"KEY":[{"a":"x KEY y"}]}`, uint64(1<<4|1))
	f.Add(`{} {"later":"KEY"}`, uint64(4))
	f.Add("event: message\ndata: {\"a\":\"KEY\"}\n\n", uint64(4))
	f.Add(`"KEY`, uint64(255))
	f.Add(`{"content":[{"type":"text","text":"{\"token\":\"KEY\"}"}]}`, uint64(0))
	f.Fuzz(func(t *testing.T, body string, escapes uint64) {
		// the key with some of its characters written as JSON escapes
		var as strings.Builder
		for i, r := range key {
			switch {
			case escapes>>(i%64)&1 == 0:
				as.WriteRune(r)
			case r == '/':
				as.WriteString(`\/`)
			default:
				fmt.Fprintf(&as, `\u%04x`, r)
			}
		}
		s := &Session{secrets: secretForms("Bearer " + key)}
		raw := []byte(strings.ReplaceAll(body, "KEY", as.String()))
		out := s.blank(s.redact(raw))
		if json.Valid(raw) && !json.Valid(out) {
			t.Fatalf("%s became %s", raw, out)
		}
		left := string(out)
		for range 3 { // JSON in a text in JSON is how most tools answer
			if left = unescaped(left); strings.Contains(left, key) {
				t.Fatalf("the key is still in %s", out)
			}
		}
	})
}

// unescaped is a text with JSON's escapes read, wherever they are in it.
func unescaped(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			var r string
			n := 2
			if s[i+1] == 'u' {
				n = 6
			}
			if i+n <= len(s) && json.Unmarshal([]byte(`"`+s[i:i+n]+`"`), &r) == nil {
				b.WriteString(r)
				i += n - 1
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// An answer is the one to this request or none, from a body and from a stream.
func FuzzFindResponse(f *testing.F) {
	f.Add([]byte(`{"jsonrpc":"2.0","id":7,"result":{}}`), true)
	f.Add([]byte("data: {\"id\":7,\ndata: \"result\":{}}\n\n"), true)
	f.Add([]byte("data:{\"id\":6,\"result\":1}\r\n\r\ndata:{\"id\":\"7\",\"error\":{}}"), true)
	f.Fuzz(func(t *testing.T, body []byte, stream bool) {
		kind := "application/json"
		if stream {
			kind = "text/event-stream; charset=utf-8"
		}
		before := bytes.Clone(body)
		m, ok := findResponse(body, kind, 7)
		if ok && (strings.Trim(string(m.ID), `"`) != "7" || m.Result == nil && m.Error == nil) {
			t.Errorf("%q answered with %+v", body, m)
		}
		if !bytes.Equal(before, body) {
			t.Errorf("reading %q changed it", before)
		}
	})
}

// The same key, the ways servers were seen or are likely to write it.
func TestKeyIsBlankedHoweverItIsEscaped(t *testing.T) {
	s := &Session{secrets: secretForms("Bearer sk/live+0123456789=abcdef")}
	for _, c := range []struct{ in, want string }{
		{`{"content":[{"type":"text","text":"{\"token\":\"sk\\/live+0123456789=abcdef\"}"}]}`, `{"content":[{"type":"text","text":"{\"token\":\"[key]\"}"}]}`},
		{`{} {"later":"sk\/live\u002b0123456789\u003Dabcdef"}`, `{} {"later":"[key]"}`},
		{`<p>sk\/live+0123456789=abcdef</p>`, `<p>[key]</p>`},
		{`"\\\u0073k/live+0123456789=abcdef\n"`, `"[key]\n"`},
		{`{"path":"C:\\sk\\live","u":"\u00e9\/"}`, `{"path":"C:\\sk\\live","u":"\u00e9\/"}`}, // no key, nothing touched
		{`a line that ends in \`, `a line that ends in \`},
		{`\u00`, `\u00`},
	} {
		if got := string(s.redact([]byte(c.in))); got != c.want {
			t.Errorf("%s\n became %s\n   want %s", c.in, got, c.want)
		}
	}
}

// Eight megabytes of the key over and over is blanked in the time it takes to read them.
func TestKeyRepeatedIsQuick(t *testing.T) {
	s := &Session{secrets: secretForms("Bearer sk/live+0123456789=abcdef")}
	body := bytes.Repeat([]byte(`sk\/live+0123456789=abcdef `), 8<<20/28)
	start := time.Now()
	if out := s.redact(body); bytes.Contains(out, []byte("abcdef")) {
		t.Error("the key is still there")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("it took %v", took)
	}
}
