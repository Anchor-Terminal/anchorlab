package main

import (
	"strings"
	"testing"
)

// One harness to a state directory: a second is turned away and told who holds it, and once the
// first lets go the next one may start.
func TestLockState(t *testing.T) {
	state := t.TempDir() + "/state"
	unlock, err := lockState(state, "run")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockState(state, "eval"); err == nil || !strings.Contains(err.Error(), "anchor-lab run, pid") {
		t.Fatalf("a second harness: %v", err)
	}
	unlock()
	again, err := lockState(state, "eval")
	if err != nil {
		t.Fatalf("after the first let go: %v", err)
	}
	again()
}
