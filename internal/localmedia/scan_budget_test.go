package localmedia

import (
	"io/fs"
	"strings"
	"testing"
	"time"
)

// A folder that never answers must not hang the scan: the page gets a problem a
// person can read, instead of a library that stops updating. Measured on a real
// Mac on 2026-12-01, where one blocked folder open() froze the scan and the
// hourly tidy-up behind it for eight hours (goroutine dump).
func TestScanGivesUpInsteadOfHangingOnASlowFolder(t *testing.T) {
	oldBudget, oldWalk := scanBudget, walkDir
	unblock, returned := make(chan struct{}), make(chan struct{})
	// Wait for the abandoned walk before restoring the seam, so the test never
	// writes a package variable the walk goroutine is still reading.
	defer func() { close(unblock); <-returned; scanBudget, walkDir = oldBudget, oldWalk }()
	scanBudget = 50 * time.Millisecond
	walkDir = func(string, fs.WalkDirFunc) error { <-unblock; close(returned); return nil }

	started := time.Now()
	items, problems := Scan(t.TempDir())
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("Scan waited %s instead of giving up after %s", elapsed, scanBudget)
	}
	if items != nil {
		t.Errorf("a scan that never finished returned items: %v", items)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "could not be read within") {
		t.Errorf("no readable problem for the owner: %v", problems)
	}
}
