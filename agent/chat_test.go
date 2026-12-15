package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/journal"
)

// flaky fails its first n turns as the model's server would, or as the model would.
type flaky struct {
	n, asked int
	model    bool
}

func (f *flaky) Chat(ctx context.Context, msgs []brain.Message) (string, brain.Usage, error) {
	f.asked++
	if f.asked <= f.n {
		if f.model {
			return "", brain.Usage{}, errors.New("the model answered HTTP 400: too long")
		}
		return "", brain.Usage{PromptTokens: 5}, &brain.Down{Status: 503, Err: errors.New("the model answered HTTP 503: loading")}
	}
	return "DONE", brain.Usage{PromptTokens: 7}, nil
}

// A turn the model's server fails is asked again after each wait, so a short outage costs a wait
// and not the run; a turn the model itself failed isn't, and neither is one past the waits.
func TestChatAgain(t *testing.T) {
	dir := t.TempDir()
	j, err := journal.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	waits := []time.Duration{time.Millisecond, time.Millisecond}
	for _, c := range []struct {
		name          string
		brain         *flaky
		ok            bool
		asked, tokens int
	}{
		{"down twice", &flaky{n: 2}, true, 3, 17},
		{"down three times", &flaky{n: 3}, false, 3, 15},
		{"the model's own failing", &flaky{n: 1, model: true}, false, 1, 0},
	} {
		o := Options{Brain: c.brain, Journal: j, ModelWaits: waits}
		text, u, err := o.chat(context.Background(), "r-"+strings.ReplaceAll(c.name, " ", "-"), 1, nil)
		if (err == nil) != c.ok || c.brain.asked != c.asked || u.PromptTokens != c.tokens || (c.ok && text != "DONE") {
			t.Errorf("%s: %q, %v, asked %d times, %d tokens", c.name, text, err, c.brain.asked, u.PromptTokens)
		}
		if !c.ok && c.brain.model == false && !brain.IsDown(err) {
			t.Errorf("%s: the last failing isn't the server's: %v", c.name, err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "events", "*.ndjson"))
	var events []byte
	for _, f := range files {
		b, _ := os.ReadFile(f)
		events = append(events, b...)
	}
	if n := strings.Count(string(events), `"model.again"`); n != 4 {
		t.Errorf("%d model.again events, want 2 + 2", n)
	}

	// a stopped run doesn't wait out the outage
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	o := Options{Brain: &flaky{n: 5}, Journal: j, ModelWaits: []time.Duration{time.Hour}}
	start := time.Now()
	if _, _, err := o.chat(ctx, "r-stopped", 1, nil); err == nil || time.Since(start) > time.Second {
		t.Errorf("a stopped run: %v after %s", err, time.Since(start))
	}
}
