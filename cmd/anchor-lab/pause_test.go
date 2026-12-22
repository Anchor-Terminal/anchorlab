package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/journal"
)

// A deploy's pause (deploy.sh): it leaves one that holds already, and lifts its own and no other.
func TestDeployPause(t *testing.T) {
	state, _ := skipState(t)
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := pauseCmd(append(args, "-state", state), &out); err != nil {
			t.Fatalf("pause %q: %v", args, err)
		}
		return strings.TrimSpace(out.String())
	}
	paused := func() string {
		until, ok := journal.PausedUntil(state, time.Now())
		if !ok {
			return ""
		}
		return until.Format(time.RFC3339)
	}
	// nothing holds: the deploy sets one and lifts it
	set, ok := strings.CutPrefix(run("-unless-paused", "-for", "30m"), "set ")
	if !ok || paused() != set {
		t.Fatalf("set %q, holds %q", set, paused())
	}
	if out := run("-off", "-only", set); out != "" || paused() != "" {
		t.Errorf("lifting its own: %q, holds %q", out, paused())
	}
	// somebody's night: kept to the second
	night := time.Now().Add(8 * time.Hour)
	journal.Pause(state, night)
	want := paused()
	if out := run("-unless-paused", "-for", "30m"); out != "kept "+want || paused() != want {
		t.Errorf("a pause already there: %q, holds %q, want %q", out, paused(), want)
	}
	// and one set while the deploy ran
	journal.Resume(state)
	set, _ = strings.CutPrefix(run("-unless-paused", "-for", "30m"), "set ")
	journal.Pause(state, night)
	if out := run("-off", "-only", set); out != "kept "+want || paused() != want {
		t.Errorf("a pause set during the deploy: %q, holds %q", out, paused())
	}
	if err := pauseCmd([]string{"-only", set, "-state", state}, &bytes.Buffer{}); err == nil {
		t.Error("-only without -off was taken")
	}
}
