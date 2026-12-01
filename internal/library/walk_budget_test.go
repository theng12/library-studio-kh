package library

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A verification walk that never answers must fail closed, with a reason, so a
// blocked folder costs one skipped item per hour and never the whole lane.
// Measured on a real Mac on 2026-12-01 (goroutine dump: open() blocked 468 min).
func TestObservedTreeGivesUpWhenItStopsMakingProgress(t *testing.T) {
	oldBudget, oldWalk := treeStall, walkTree
	unblock, returned := make(chan struct{}), make(chan struct{})
	// Wait for the abandoned walk before restoring the seam, so the test never
	// writes a package variable the walk goroutine is still reading.
	defer func() { close(unblock); <-returned; treeStall, walkTree = oldBudget, oldWalk }()
	treeStall = 50 * time.Millisecond
	walkTree = func(string, fs.WalkDirFunc) error { <-unblock; close(returned); return nil }

	started := time.Now()
	_, err := observedTree(t.TempDir())
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("observedTree waited %s instead of giving up after %s", elapsed, treeStall)
	}
	if err == nil || !strings.Contains(err.Error(), "stopped answering for") {
		t.Fatalf("no reason for the owner: %v", err)
	}
}

// The measure is progress, not elapsed time: a folder that takes longer than the
// stall window but keeps producing files is a big folder, not a blocked one, and
// refusing it would leave a real import unproven (measured on 1301, 2026-12-01).
func TestObservedTreeKeepsWalkingWhileItMakesProgress(t *testing.T) {
	oldStall, oldWalk := treeStall, walkTree
	defer func() { treeStall, walkTree = oldStall, oldWalk }()
	treeStall = 50 * time.Millisecond
	walkTree = func(root string, fn fs.WalkDirFunc) error {
		return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if !d.IsDir() {
				time.Sleep(40 * time.Millisecond) // three files: 120ms, well past the window
			}
			return fn(p, d, err)
		})
	}

	root := t.TempDir()
	for _, name := range []string{"a.mkv", "b.mkv", "c.mkv"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	seen, err := observedTree(root)
	if err != nil {
		t.Fatalf("a slow but progressing walk was abandoned: %v", err)
	}
	if len(seen) != 3 {
		t.Fatalf("the walk lost files: got %d, want 3", len(seen))
	}
}

// A folder holding one huge file cannot "complete" a file inside the stall
// window, so progress is counted in bytes: a 70.8 GB remux took the lane down
// as "stopped answering" on 1301 on 2026-12-01 while it was reading perfectly.
func TestHashReportsProgressWhileItReads(t *testing.T) {
	oldEvery := progressEvery
	defer func() { progressEvery = oldEvery }()
	progressEvery = 1 // every byte counts, so the count is deterministic

	path := filepath.Join(t.TempDir(), "big.mkv")
	if err := os.WriteFile(path, make([]byte, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	if _, err := hashFileProgress(path, func() { calls++ }); err != nil {
		t.Fatal(err)
	}
	if calls == 0 {
		t.Fatal("hashing a file reported no progress at all")
	}
}
