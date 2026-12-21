package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Anchor-Terminal/anchorlab/decide"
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

// The built-in set of questions put to Anchor Terminal, against a stand-in that reads every one as a
// task: every case is answered, use cases are asked after the category, and each model's answers go
// in a file of their own.
func TestDecideAsk(t *testing.T) {
	cases, usecases := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Questions map[string]struct {
				Type     string
				Criteria map[string]string
			}
		}
		json.NewDecoder(r.Body).Decode(&req)
		if _, ok := req.Questions["kind"]; ok {
			cases++
		}
		if _, ok := req.Questions["usecase"]; ok {
			usecases++
		}
		answers := map[string]any{}
		for n, q := range req.Questions {
			if q.Type == "noul" {
				answers[n] = map[string]any{"noul": 0.3}
				continue
			}
			p := map[string]float64{}
			for o := range q.Criteria {
				p[o] = 0.01
			}
			if n == "kind" {
				p["task"] = 0.9
			}
			answers[n] = map[string]any{"probabilities": p}
		}
		json.NewEncoder(w).Encode(map[string]any{"answers": answers})
	}))
	defer srv.Close()
	out, state := t.TempDir(), t.TempDir()
	for _, m := range []string{"kev-0.8b", "d3-nano"} {
		if err := decideCmd([]string{"-set", "ask", "-model", m, "-url", srv.URL, "-out", out, "-state", state}); err != nil {
			t.Fatal(err)
		}
	}
	// the copy for the admin page: the stats service reads it (stats.decideCards)
	cb, err := os.ReadFile(filepath.Join(state, "decide", "ask", "d3-nano.json"))
	var card decide.Card
	if err != nil || json.Unmarshal(cb, &card) != nil || card.V != decide.CardVersion || card.Model != "d3-nano" || card.Cases < 150 || len(card.Test) != 15 {
		t.Errorf("the card: %v %s", err, cb)
	}
	if fi, err := os.Stat(filepath.Join(state, "decide", "ask")); err != nil || fi.Mode().Perm()&0o070 != 0o070 {
		t.Errorf("the cards' folder isn't the group's to write: %v %v", fi.Mode(), err)
	}
	// with nowhere to keep the copy (a file where its folder would go), the run still ends well
	if err := decideCmd([]string{"-set", "ask", "-model", "d3-nano", "-url", srv.URL, "-out", out, "-state", filepath.Join(out, "ask", "d3-nano.ndjson")}); err != nil {
		t.Errorf("no state: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(out, "ask", "d3-nano.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(b), "\n"); cases != 2*(lines-1) || lines < 150 || usecases == 0 {
		t.Errorf("%d cases asked, %d use cases, %d lines", cases, usecases, lines)
	}
}
