package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The command over the public sample, against a stand-in for llama.cpp's server: a run that stopped
// part way goes on from there, a finished one asks nothing, and answers to another set stay as they are.
func TestDecide(t *testing.T) {
	asked, failAt := 0, 5
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked++; asked == failAt {
			http.Error(w, "out of memory", http.StatusInternalServerError)
			return
		}
		var req struct {
			Questions map[string]struct {
				Type     string
				Criteria map[string]string
			}
		}
		json.NewDecoder(r.Body).Decode(&req)
		answers := map[string]any{}
		for n, q := range req.Questions {
			p := map[string]float64{}
			for o := range q.Criteria {
				p[o] = 0.1
			}
			if answers[n] = map[string]any{"probabilities": p}; q.Type == "noul" {
				answers[n] = map[string]any{"noul": 0.2}
			} else if _, ok := p["order"]; ok {
				p["order"] = 0.7
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"answers": answers})
	}))
	defer srv.Close()
	out := t.TempDir()
	args := []string{"-model", "kev-0.8b", "-url", srv.URL, "-out", out}
	if err := decideCmd(args); err == nil || !strings.Contains(err.Error(), "4 of 6 are kept") {
		t.Fatalf("a server that failed on the fifth case: %v", err)
	}
	path := filepath.Join(out, "sample", "kev-0.8b.ndjson")
	// what a killed run leaves
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, `{"id":"s5","ms":1`...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := decideCmd(args); err != nil {
		t.Fatal(err)
	}
	if b, _ = os.ReadFile(path); strings.Count(string(b), "\n") != 7 || strings.Count(string(b), `"id":"s5"`) != 1 {
		t.Errorf("want a first line and six answers:\n%s", b)
	}
	was := asked
	if err := decideCmd(args); err != nil || asked != was {
		t.Errorf("a finished run asked %d more: %v", asked-was, err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(b), `"setSha256":"`, `"setSha256":"0`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := decideCmd(args); err == nil || !strings.Contains(err.Error(), "another version of the set") {
		t.Errorf("answers to another set: %v", err)
	}
	for what, bad := range map[string][]string{
		"no model":                {"-url", srv.URL},
		"a model there isn't":     {"-model", "gpt-oss-120b", "-url", srv.URL},
		"a server somewhere else": {"-model", "kev-0.8b", "-url", "http://example.com:8082"},
		"a model that isn't here": {"-model", "kev-0.8b", "-models", out},
	} {
		if err := decideCmd(append(bad, "-out", t.TempDir())); err == nil {
			t.Errorf("%s was taken", what)
		}
	}
}
