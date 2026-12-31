package same

import (
	"bufio"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/journal"
)

// What's kept, under the state's same/:
//
//	lists/<slug>.json              the tools a server listed at its latest check that the lab may call
//	recipes/<question>/<slug>.json how that server is asked it (Recipe), or that it can't be
//	rounds.ndjson                  a line a round (Round): numbers and fixed words
//
// Lists and recipes are strangers' words and a model's, and stay on the box. Rounds may leave it.

// Store is that folder.
type Store struct{ Dir string }

// In is the store under a lab's state.
func In(state string) Store { return Store{filepath.Join(state, "same")} }

// Listed is the tools a server lists, as they were at its latest check.
type Listed struct {
	URL   string         `json:"url"`
	List  string         `json:"list"` // the list's fingerprint
	Tools []gateway.Tool `json:"tools"`
}

func (s Store) list(slug string) string { return filepath.Join(s.Dir, "lists", slug+".json") }
func (s Store) recipe(q, slug string) string {
	return filepath.Join(s.Dir, "recipes", q, slug+".json")
}

// SaveList keeps a server's list when it isn't the one that's kept.
func (s Store) SaveList(slug string, l Listed) error {
	if had, ok := s.LoadList(slug); ok && had.List == l.List && had.URL == l.URL {
		return nil
	}
	return write(s.list(slug), l)
}

// LoadList reads one, and false for none.
func (s Store) LoadList(slug string) (l Listed, ok bool) { return l, read1(s.list(slug), &l) }

// SaveRecipe keeps a recipe, in place of the one before.
func (s Store) SaveRecipe(r Recipe) error { return write(s.recipe(r.Question, r.Slug), r) }

// LoadRecipe reads one, and false for none.
func (s Store) LoadRecipe(q, slug string) (r Recipe, ok bool) {
	ok = read1(s.recipe(q, slug), &r) && r.V == RecipeVersion
	return r, ok
}

// SaveRound appends a round.
func (s Store) SaveRound(r Round) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	path := filepath.Join(s.Dir, "rounds.ndjson")
	if err := os.MkdirAll(s.Dir, 0o750); err != nil {
		return err
	}
	if err := journal.MendTail(path); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Sync(), f.Close())
}

// Rounds is every round since a moment, oldest first.
func (s Store) Rounds(since time.Time) []Round {
	f, err := os.Open(filepath.Join(s.Dir, "rounds.ndjson"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Round
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		var r Round
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.V == RoundVersion && r.Ended.After(since) {
			out = append(out, r)
		}
	}
	return out
}

func read1(path string, v any) bool {
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}

// write writes a file beside its place and moves it in, so a reader never sees half of one.
func write(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	err = errors.Join(err, f.Chmod(0o640), f.Close())
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// Standing is how one tool has done at one question.
type Standing struct {
	Q       string    `json:"q"`
	Slug    string    `json:"slug"`
	Tool    string    `json:"tool"`
	Asked   int       `json:"asked"`
	Judged  int       `json:"judged"` // it answered, and the right answer was known
	Right   int       `json:"right"`
	Unread  int       `json:"unread,omitempty"`
	Refused int       `json:"refused,omitempty"`
	Failed  int       `json:"failed,omitempty"`
	Days    int       `json:"days"`          // it was judged on
	Off     float64   `json:"off,omitempty"` // the middle one of its wrong answers, how far out (Answer.Off)
	Ms      int       `json:"ms,omitempty"`  // the middle one of its answers' times
	Last    string    `json:"last"`          // what its latest was
	At      time.Time `json:"at"`            // and when
}

// Window is how far back a standing looks: as far as the site's scores do.
const Window = 30 * 24 * time.Hour

// Standings is every tool's, by question in the order they're listed here, the ones most often right first.
func Standings(rounds []Round) []Standing {
	type key struct{ q, slug string }
	by := map[key]*Standing{}
	offs, times := map[key][]float64{}, map[key][]float64{}
	days := map[key]map[string]bool{}
	for _, r := range rounds {
		for _, a := range r.Answers {
			k := key{r.Q, a.Slug}
			s := by[k]
			if s == nil {
				s = &Standing{Q: r.Q, Slug: a.Slug}
				by[k], days[k] = s, map[string]bool{}
			}
			s.Tool, s.Last, s.At = a.Tool, a.Was, r.Ended
			s.Asked++
			switch a.Was {
			case Right, Off:
				s.Judged++
				days[k][r.Ended.UTC().Format("2006-01-02")] = true
				if a.Was == Right {
					s.Right++
				} else if a.Off != nil {
					offs[k] = append(offs[k], *a.Off)
				}
			case Unread:
				s.Unread++
			case Refused:
				s.Refused++
			case Failed:
				s.Failed++
			}
			if a.Ms > 0 && a.Was != Failed && a.Was != Refused {
				times[k] = append(times[k], float64(a.Ms))
			}
		}
	}
	order := map[string]int{}
	for i, q := range Questions {
		order[q.ID] = i
	}
	out := make([]Standing, 0, len(by))
	for k, s := range by {
		s.Days, s.Off, s.Ms = len(days[k]), middle(offs[k]), int(middle(times[k]))
		out = append(out, *s)
	}
	share := func(s Standing) float64 { return float64(s.Right) / math.Max(float64(s.Judged), 1) }
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Q != b.Q:
			return order[a.Q] < order[b.Q]
		case share(a) != share(b):
			return share(a) > share(b)
		case a.Judged != b.Judged:
			return a.Judged > b.Judged
		}
		return a.Slug < b.Slug
	})
	return out
}

func middle(n []float64) float64 {
	if len(n) == 0 {
		return 0
	}
	n = slices.Sorted(slices.Values(n))
	return n[len(n)/2]
}
