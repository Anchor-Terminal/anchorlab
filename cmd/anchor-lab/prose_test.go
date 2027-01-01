package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/prose"
)

// writer is a model that takes a moment over a paragraph, and counts how many are being written at once.
type writer struct {
	mu        sync.Mutex
	now, most int
	asked     int
	down      bool
}

func (w *writer) Chat(context.Context, []brain.Message) (string, brain.Usage, error) {
	w.mu.Lock()
	w.now++
	w.asked++
	w.most = max(w.most, w.now)
	down := w.down
	w.mu.Unlock()
	time.Sleep(30 * time.Millisecond)
	w.mu.Lock()
	w.now--
	w.mu.Unlock()
	if down {
		return "", brain.Usage{}, errors.New("the model's server is away")
	}
	return "[1] It does nothing.", brain.Usage{OutputTokens: 5}, nil
}

// With nothing to test the paragraphs are written side by side, each once and none lost, and a model that's
// away stops it.
func TestParagraphsSideBySide(t *testing.T) {
	state := inbox(t)
	var items []prose.Item
	for i := range 20 {
		items = append(items, prose.Item{ID: fmt.Sprintf("made-up-%d/does", i), Hash: "0011223344556677", Name: "Made Up", Head: "What it does", Facts: []prose.Fact{{ID: "aaaaaaaa", Text: "It does nothing."}}})
	}
	b, _ := json.Marshal(prose.Request{V: prose.RequestVersion, Items: items})
	if err := os.WriteFile(filepath.Join(state, "inbox", prose.InboxFile), b, 0o640); err != nil {
		t.Fatal(err)
	}
	m := &writer{}
	quiet := func(string, map[string]any) {}
	four := []prose.Brain{m, m, m, m}
	if n := writeAsked(context.Background(), four, "m", state, 12, quiet); n != 12 || m.asked != 12 || m.most != 4 {
		t.Errorf("%d written, asked %d times, %d at once", n, m.asked, m.most)
	}
	if left := prose.Waiting(state); len(left) != 8 || len(prose.Load(state)) != 12 {
		t.Errorf("%d are left and %d kept", len(left), len(prose.Load(state)))
	}
	m.most = 0
	if n := writeAsked(context.Background(), four[:1], "m", state, 2, quiet); n != 2 || m.most != 1 {
		t.Errorf("between two tests: %d written, %d at once", n, m.most)
	}
	m.down, m.asked = true, 0
	if n := writeAsked(context.Background(), four, "m", state, 6, quiet); n != 0 || m.asked > 4 || len(prose.Waiting(state)) != 6 {
		t.Errorf("a model that's away: %d written, asked %d times", n, m.asked)
	}
	if n := writeAsked(context.Background(), nil, "m", state, 6, quiet); n != 0 {
		t.Error("written with no model")
	}
}
