package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/agent"
	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/journal"
	"github.com/Anchor-Terminal/anchorlab/local"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

type noBrain struct{ asked int }

func (b *noBrain) Chat(context.Context, []brain.Message) (string, brain.Usage, error) {
	b.asked++
	return "", brain.Usage{}, errors.New("nobody should ask")
}

func localLaneFor(t *testing.T) (*locals, *int) {
	t.Helper()
	state := t.TempDir()
	j, err := journal.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	l := newLocals(state, filepath.Join(state, "no.sock"), agent.Options{Journal: j, UserAgent: "test", Version: "test"})
	l.free = func() int64 { return 1 << 40 }
	l.wait = func(context.Context, time.Duration) {}
	opened := 0
	l.lab.Pen = func(context.Context) (io.ReadWriteCloser, error) { opened++; return nil, errors.New("no pen here") }
	return l, &opened
}

// Nobody's package is run before the lab's own program has found no way out of a pen: not by a run of the
// harness that hasn't looked, whatever the last one found.
func TestNothingRunsBeforeTheWallsAreTried(t *testing.T) {
	l, opened := localLaneFor(t)
	x := targets.Local{Slug: "x", Name: "X", Registry: "npm", Package: "x"}
	l.store.Save(local.Result{V: local.Version, Slug: "x", Package: "x", Registry: "npm", Version: "1.0.0", Status: local.Works, Ended: time.Now()})
	l.store.SaveWalls(local.Walls{At: time.Now()}) // as an earlier run left it
	if l.recipes(context.Background(), &noBrain{}, "m", []targets.Local{x}, 1); *opened != 0 {
		t.Error("a recipe was made in a pen nobody had tried")
	}
	if l.walls(context.Background()) || *opened != 1 {
		t.Error("walls that couldn't be tried stand")
	}
	if w := l.store.LoadWalls(); w.Stand() || !strings.Contains(w.Error, "no pen here") {
		t.Errorf("%+v", w)
	}
	list := filepath.Join(l.state, "targets.json")
	os.WriteFile(list, []byte(`{"v":"`+targets.Version+`","local":[{"slug":"x","name":"X","registry":"npm","package":"x"},{"slug":"y","name":"Y","registry":"npm","package":"y"}]}`), 0o644)
	ctx, stop := context.WithCancel(context.Background())
	l.wait = func(_ context.Context, d time.Duration) {
		if d != time.Hour {
			t.Errorf("it waits %s", d)
		}
		stop()
	}
	*opened = 0
	if l.testing(ctx, list); *opened != 1 { // the walls, and no server
		t.Errorf("%d pens were opened", *opened)
	}
	l.stand.Store(true)
	l.recipes(context.Background(), &noBrain{}, "m", []targets.Local{x}, 1)
	if *opened != 2 {
		t.Error("with walls that stand, no recipe was tried")
	}
	if l.take("x") {
		t.Error("a server the lab was in the way of is tried again at once")
	}
}

func TestWhatsDue(t *testing.T) {
	l, _ := localLaneFor(t)
	now := time.Now()
	l.now = func() time.Time { return now }
	x := targets.Local{Slug: "x", Name: "X", Registry: "npm", Package: "x"}
	was := local.Result{V: local.Version, Slug: "x", Registry: "npm", Package: "x", Version: "1.0.0", Status: local.Works, Ended: now.Add(-48 * time.Hour)}
	ctx := context.Background()
	due := func(r local.Result, had bool) bool { return l.due(ctx, x, r, had) }
	l.looked["x"] = looked{now, "1.0.0"}
	if !due(local.Result{}, false) || due(was, true) {
		t.Error("never tested, or tested two days ago and the same since")
	}
	l.looked["x"] = looked{now, "1.1.0"}
	if !due(was, true) {
		t.Error("a new version isn't due")
	}
	l.looked["x"] = looked{now, ""}
	if due(was, true) {
		t.Error("a registry that didn't answer makes it due")
	}
	old, other := was, was
	old.Ended, other.Package = now.Add(-8*24*time.Hour), "y"
	if !due(old, true) || !due(other, true) {
		t.Error("a week ago, or another package")
	}

	list := []targets.Local{x}
	l.store.Save(was)
	if len(l.wanting(list)) != 1 {
		t.Error("with no recipe it wants none")
	}
	l.store.SaveRecipe(local.Recipe{V: local.RecipeVersion, Slug: "x", Package: "x", Version: "1.0.0", Made: now})
	if len(l.wanting(list)) != 0 || !due(was, true) {
		t.Error("with its recipe made it wants another, or isn't tested by it")
	}
	l.store.SaveRecipe(local.Recipe{V: local.RecipeVersion, Slug: "x", Package: "x", Version: "1.0.0", None: local.Service, Made: now.Add(-31 * 24 * time.Hour)})
	if len(l.wanting(list)) != 1 {
		t.Error("one that couldn't be started isn't looked at again in a month")
	}
	l.store.Save(local.Result{V: local.Version, Slug: "x", Package: "x", Registry: "npm", Status: local.NoPackage, Ended: now})
	if len(l.wanting(list)) != 0 {
		t.Error("a package that isn't there wants a recipe")
	}
}

func TestLocalCommand(t *testing.T) {
	l, _ := localLaneFor(t)
	os.MkdirAll(filepath.Join(l.state, "inbox"), 0o755)
	os.WriteFile(filepath.Join(l.state, "inbox", "targets.json"), []byte(`{"v":"`+targets.Version+`","local":[{"slug":"x","name":"X","registry":"npm","package":"x"}]}`), 0o644)
	l.store.Save(local.Result{V: local.Version, Slug: "x", Package: "x", Version: "1.0.0", Status: local.Works, Tools: 3, Calls: local.Calls{Made: 4, Right: 2}})
	l.store.SaveWalls(local.Walls{At: time.Now(), Wrong: []string{"it reached the internet\x1b[2J"}})
	var b bytes.Buffer
	if err := localCmd([]string{"-state", l.state}, &b); err != nil || !strings.Contains(b.String(), "NOTHING IS RUN") || !strings.Contains(b.String(), "1.0.0") || strings.Contains(b.String(), "\x1b") {
		t.Errorf("%v\n%s", err, b.String())
	}
	b.Reset()
	if err := localCmd([]string{"-state", l.state, "-slug", "x"}, &b); err != nil || !strings.Contains(b.String(), `"right": 2`) {
		t.Errorf("%v\n%s", err, b.String())
	}
	if err := localCmd([]string{"-state", l.state, "-slug", "y"}, &b); err == nil {
		t.Error("one that was never tested has a result")
	}
}
