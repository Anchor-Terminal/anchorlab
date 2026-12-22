package main

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/journal"
)

// The tests run on the box too, in every deploy, beside the lab itself. A command they run without
// naming a state gets an empty one, never the lab's. On 22 December 2026 TestDecide read the real one,
// found the lab paused until the morning, and waited for it until go test gave up.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "anchor-lab-state")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defaultState = dir
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestNoTestTakesTheRealLab(t *testing.T) {
	if defaultState == "/var/lib/anchor-lab" {
		t.Fatal("the commands take the box's own state")
	}
	if until, ok := journal.PausedUntil(defaultState, time.Now()); ok {
		t.Errorf("the tests' state is paused until %v", until)
	}
}
