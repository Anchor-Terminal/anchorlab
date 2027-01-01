package local

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Anchor-Terminal/anchorlab/journal"
)

// What's kept, under the state's local/:
//
//	results.ndjson         a line a test (Result): numbers and fixed words, which may leave the box
//	recipes/<slug>.json    how each server is started and what's asked of it (Recipe), which don't
//	notes/<slug>.json      its latest test in its own words, for a person on the box (Note), nor do they
//	walls.json             when the pens' walls were last tried, and what was wrong (Walls)
//	files/                 the packages' files, by their hash

// Store is that folder.
type Store struct{ Dir string }

// In is the store under a lab's state.
func In(state string) Store { return Store{filepath.Join(state, "local")} }

// Files is where fetched packages are kept.
func (s Store) Files() string { return filepath.Join(s.Dir, "files") }

func (s Store) recipe(slug string) string { return filepath.Join(s.Dir, "recipes", slug+".json") }

// SaveRecipe keeps a recipe, in place of the one before.
func (s Store) SaveRecipe(r Recipe) error { return write(s.recipe(r.Slug), r) }

// LoadRecipe reads one, nil for none.
func (s Store) LoadRecipe(slug string) *Recipe {
	var r Recipe
	if !read(s.recipe(slug), &r) || r.V != RecipeVersion {
		return nil
	}
	return &r
}

// Note is what a test's result leaves out: how each start went, in the server's own words, and the names it
// looked up. It's for whoever asks the lab why.
type Note struct {
	At    time.Time `json:"at"`
	Tried []try     `json:"tried,omitempty"`
	Names []string  `json:"names,omitempty"`
}

// Save appends a result, and keeps what it doesn't say in its note.
func (s Store) Save(r Result) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o750); err != nil {
		return err
	}
	path := filepath.Join(s.Dir, "results.ndjson")
	if err := journal.MendTail(path); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return write(filepath.Join(s.Dir, "notes", r.Slug+".json"), Note{At: r.Ended, Tried: r.tried, Names: r.names})
}

// LoadNote reads the note of a server's latest test.
func (s Store) LoadNote(slug string) (n Note, ok bool) {
	return n, read(filepath.Join(s.Dir, "notes", slug+".json"), &n)
}

// Latest is every server's latest result.
func (s Store) Latest() map[string]Result {
	out := map[string]Result{}
	f, err := os.Open(filepath.Join(s.Dir, "results.ndjson"))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var r Result
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.V == Version && r.Slug != "" {
			out[r.Slug] = r
		}
	}
	return out
}

// Walls is the last time the lab's own program went round a pen looking for a way out.
type Walls struct {
	At    time.Time `json:"at"`
	Wrong []string  `json:"wrong,omitempty"` // what it could do and shouldn't: nobody's package is run until it's none
	Error string    `json:"error,omitempty"` // it couldn't be tried
}

// Stand says whether packages may be run.
func (w Walls) Stand() bool { return !w.At.IsZero() && len(w.Wrong) == 0 && w.Error == "" }

// SaveWalls and LoadWalls keep that.
func (s Store) SaveWalls(w Walls) error { return write(filepath.Join(s.Dir, "walls.json"), w) }

// LoadWalls is the last one, zero for none.
func (s Store) LoadWalls() (w Walls) {
	read(filepath.Join(s.Dir, "walls.json"), &w)
	return w
}

func read(path string, v any) bool {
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
