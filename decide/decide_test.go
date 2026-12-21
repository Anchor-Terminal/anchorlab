package decide

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func sample(t *testing.T) *Set {
	t.Helper()
	s, err := Read(Sample)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A set with a mistake in it is refused before any model is asked.
func TestRead(t *testing.T) {
	sample(t)
	for what, change := range map[string][2]string{
		"another version":         {`decide-set/1`, `decide-set/2`},
		"a name that's a path":    {`"name": "sample"`, `"name": "../x"`},
		"a type there isn't":      {`"noul"`, `"score"`},
		"an answer there isn't":   {`"about": ["hours"]`, `"about": ["opening"]`},
		"neither yes nor no":      {`"urgent": ["yes"]`, `"urgent": ["maybe"]`},
		"a question there isn't":  {`"want": {"about": ["order"]}`, `"want": {"topic": ["order"]}`},
		"one id twice":            {`"id": "s2"`, `"id": "s1"`},
		"next for no such option": {"\"about\": {\n   \"repair\"", "\"about\": {\n   \"mending\""},
	} {
		b := strings.Replace(string(Sample), change[0], change[1], 1)
		if b == string(Sample) {
			t.Fatalf("%s: the sample has no %q", what, change[0])
		}
		if _, err := Read([]byte(b)); err == nil {
			t.Errorf("%s was read", what)
		}
	}
}

// standIn answers as llama.cpp's server does. It thinks everything is about a repair.
func standIn(t *testing.T, seen *[]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*seen = append(*seen, string(b))
		var req struct {
			State     string
			Questions map[string]Question
		}
		if err := json.Unmarshal(b, &req); err != nil || r.URL.Path != "/v1/systemone" || req.State == "" {
			t.Errorf("%s %s: %v", r.URL.Path, b, err)
		}
		answers := map[string]any{}
		for n, q := range req.Questions {
			if q.Type == "noul" {
				answers[n] = map[string]any{"type": "noul", "noul": 0.12345678}
				continue
			}
			p := map[string]float64{}
			for o := range q.Criteria {
				p[o] = 0.1
			}
			p["repair"] = 0.7
			answers[n] = map[string]any{"type": "choice", "choice": "repair", "probabilities": p}
		}
		json.NewEncoder(w).Encode(map[string]any{"answers": answers})
	}))
}

func TestRun(t *testing.T) {
	s := sample(t)
	var seen []string
	srv := standIn(t, &seen)
	defer srv.Close()
	done := map[string]Answer{"s1": {ID: "s1", Answers: map[string]Weights{"about": {"repair": 1}, "urgent": {"yes": 0}}}}
	var kept []string
	err := s.Run(context.Background(), Server{Base: srv.URL}.Ask, done, func(a Answer) error { kept = append(kept, a.ID); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(kept, " ") != "s2 s3 s4 s5 s6" {
		t.Errorf("kept %v: s1 was done already", kept)
	}
	if len(seen) != 10 {
		t.Errorf("%d requests, want two for each of five", len(seen))
	}
	// the options reach the model in the set's order, not the alphabet's
	if i, j := strings.Index(seen[0], `"repair"`), strings.Index(seen[0], `"hours"`); i < 0 || i > j {
		t.Errorf("the options were put in another order: %s", seen[0])
	}
	if !strings.Contains(seen[1], `"part"`) || strings.Contains(seen[1], `"urgent"`) {
		t.Errorf("the second request isn't what comes after repair: %s", seen[1])
	}
	if w := done["s2"].Answers; w["urgent"]["yes"] != 0.1235 || len(w["part"]) == 0 {
		t.Errorf("s2: %v", w)
	}
	got := s.Score(done)
	if len(got) != 2 || got[0] != (Score{"about", 3, 6}) || got[1] != (Score{"urgent", 3, 4}) {
		t.Errorf("score: %+v", got)
	}
}

func TestAskFails(t *testing.T) {
	for status, want := range map[int]string{404: "deploy.sh -llama", 500: "HTTP 500"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", status) }))
		_, err := Server{Base: srv.URL}.Ask(context.Background(), "x", json.RawMessage(`{}`))
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), want) || errors.Is(err, ErrOld) != (status == 404) {
			t.Errorf("%d: %v", status, err)
		}
	}
}

func TestBest(t *testing.T) {
	for want, w := range map[string]Weights{"yes": {"yes": 0.5}, "no": {"yes": 0.49}, "a": {"b": 0.4, "a": 0.4, "c": 0.2}, "": {}} {
		if got := w.Best(); got != want {
			t.Errorf("%v: %q, want %q", w, got, want)
		}
	}
}
