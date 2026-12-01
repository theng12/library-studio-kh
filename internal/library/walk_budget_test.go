package library

import (
	"io/fs"
	"strings"
	"testing"
	"time"
)

// A verification walk that never answers must fail closed, with a reason, so a
// blocked folder costs one skipped item per hour and never the whole lane.
// Measured on a real Mac on 2026-12-01 (goroutine dump: open() blocked 468 min).
func TestObservedTreeGivesUpInsteadOfHanging(t *testing.T) {
	oldBudget, oldWalk := treeBudget, walkTree
	unblock, returned := make(chan struct{}), make(chan struct{})
	// Wait for the abandoned walk before restoring the seam, so the test never
	// writes a package variable the walk goroutine is still reading.
	defer func() { close(unblock); <-returned; treeBudget, walkTree = oldBudget, oldWalk }()
	treeBudget = 50 * time.Millisecond
	walkTree = func(string, fs.WalkDirFunc) error { <-unblock; close(returned); return nil }

	started := time.Now()
	_, err := observedTree(t.TempDir())
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("observedTree waited %s instead of giving up after %s", elapsed, treeBudget)
	}
	if err == nil || !strings.Contains(err.Error(), "could not be read within") {
		t.Fatalf("no reason for the owner: %v", err)
	}
}
