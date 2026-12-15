package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// lockState holds <state>/lab.lock for as long as this process runs, so two harnesses never write
// one journal and one set of results at once: the lab's own service, and an eval or a bench a
// person runs by hand as the lab's user (DESIGN.md, "One harness to a state directory"). The kernel
// lets go of it when the process ends, however it ends. A second one says who holds it and stops.
func lockState(state, what string) (func(), error) {
	if err := os.MkdirAll(state, 0o750); err != nil {
		return nil, err
	}
	path := filepath.Join(state, "lab.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o660)
	if err != nil {
		return nil, fmt.Errorf("the lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		held, _ := os.ReadFile(path)
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			who := strings.TrimSpace(string(held))
			if who == "" {
				who = "another harness"
			}
			return nil, fmt.Errorf("%s is using %s: stop it first, or ask it with the inbox (run this as yourself, not the lab's user)", who, state)
		}
		return nil, fmt.Errorf("the lock: %w", err)
	}
	f.Truncate(0)
	f.WriteAt([]byte(fmt.Sprintf("anchor-lab %s, pid %d, since %s\n", what, os.Getpid(), time.Now().UTC().Format(time.RFC3339))), 0)
	return func() { f.Close() }, nil
}
