package server

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"librarystudio/internal/library"
)

// Pages read the last snapshot at once, while one background rebuild talks to
// the library apps. The snapshot is also written to disk, so a warm launch can
// paint the library before any app answers. A short age keeps live changes
// visible without hammering the apps on every poll.
const (
	dataCacheFile   = "library-cache.json"
	dataCacheMaxAge = 20 * time.Second
)

type dataSnapshot struct {
	Items    []library.Item    `json:"items"`
	Problems []string          `json:"problems"`
	Snapshot *library.Snapshot `json:"snapshot,omitempty"`
	BuiltAt  time.Time         `json:"builtAt"`
}

// dataCache is the last snapshot and the state of the rebuild that refreshes
// it. One rebuild runs at a time. want counts the changes the owner made and
// got counts the ones the snapshot answers, so a page owes the owner a fresh
// answer after a change it just made. Every wait is on a rebuild that always
// ends: the building flag is cleared on every exit path, a panic included.
type dataCache struct {
	mu       sync.Mutex
	cond     *sync.Cond
	data     dataSnapshot
	ready    bool   // a snapshot is in hand
	loaded   bool   // the file on disk has been read
	building bool   // a rebuild is running
	want     int    // changes the owner made
	got      int    // changes the snapshot answers
	failure  string // why the last rebuild did not finish
}

func (s *Server) dataCachePath() string { return filepath.Join(s.Home, dataCacheFile) }

// loadLocked reads the disk snapshot once, so a warm launch paints the page
// before any app answers. A snapshot from disk answers no owner change made
// in this process, so a change already waiting still forces a rebuild.
func (c *dataCache) loadLocked(path string) {
	if c.loaded {
		return
	}
	c.loaded = true
	if data, ok := readDataCache(path); ok {
		c.data, c.ready = data, true
	}
}

// pageData returns the cached library and activity snapshot. A cache that
// only went stale by age is served as-is, with the time it was taken, while
// one rebuild refreshes it behind the page. A page that owes the owner a
// fresh answer waits for the rebuild that gives it one — and that rebuild
// always ends, so the wait can never hang.
func (s *Server) pageData() dataSnapshot {
	c := &s.data
	c.mu.Lock()
	c.loadLocked(s.dataCachePath())
	for {
		current := c.ready && c.got == c.want
		if current && time.Since(c.data.BuiltAt) <= dataCacheMaxAge {
			out := c.snapshotLocked()
			c.mu.Unlock()
			return out
		}
		if c.building {
			if current {
				// Only the age is stale and a rebuild is already running:
				// serve what we have with its as-of time instead of waiting.
				out := c.snapshotLocked()
				c.mu.Unlock()
				return out
			}
			// The owner changed something, or nothing is cached yet, so this
			// page must wait for the rebuild in flight. It always ends.
			c.cond.Wait()
			continue
		}
		if current {
			// Only the age is stale: serve now, refresh behind this page.
			out := c.snapshotLocked()
			c.building = true
			c.mu.Unlock()
			go s.rebuild()
			return out
		}
		// This page owes the owner a fresh answer: the owner changed
		// something, or nothing has ever been collected.
		c.building = true
		c.mu.Unlock()
		return s.rebuild()
	}
}

// snapshotLocked is the snapshot to serve: the last good one, plus the reason
// the last rebuild did not finish when it did not.
func (c *dataCache) snapshotLocked() dataSnapshot {
	out := c.data
	if c.failure != "" {
		out.Problems = append(append([]string{}, out.Problems...), c.failure)
	}
	return out
}

// invalidateData makes the next read rebuild, for a change the owner just made
// (settings, cleanup, a new download).
func (s *Server) invalidateData() {
	c := &s.data
	c.mu.Lock()
	c.want++
	c.mu.Unlock()
}

// RefreshData rebuilds the page cache. The hourly job calls it, so the
// library stays fresh with no dashboard open. A fresh cache is left alone,
// which keeps the tick to one rebuild an hour rather than a busy loop.
func (s *Server) RefreshData() {
	c := &s.data
	c.mu.Lock()
	c.loadLocked(s.dataCachePath())
	if c.building || (c.ready && c.got == c.want && time.Since(c.data.BuiltAt) <= dataCacheMaxAge) {
		c.mu.Unlock()
		return
	}
	c.building = true
	c.mu.Unlock()
	s.rebuild()
}

// rebuild collects the library rows and publishes them as the snapshot. The
// building flag is cleared on every exit path, a panic included, so a broken
// rebuild can never freeze the cache; the panic becomes a problem the owner
// can see instead of a hang or a silent pass.
func (s *Server) rebuild() (out dataSnapshot) {
	c := &s.data
	defer func() {
		r := recover()
		c.mu.Lock()
		if r != nil {
			log.Printf("cache: rebuild panicked: %v", r)
			// The last good snapshot stays in hand with its own as-of time.
			// Counting the attempt as an answer keeps a broken collect from
			// blocking every later read on a rebuild that cannot succeed; the
			// age still brings it back on the next tick.
			c.failure = fmt.Sprintf("The library check didn't finish, so this list may be out of date: %v", r)
			c.got = c.want
		}
		c.building = false
		c.cond.Broadcast()
		out = c.snapshotLocked()
		c.mu.Unlock()
	}()

	started := time.Now()
	c.mu.Lock()
	want := c.want
	c.mu.Unlock()

	data := s.collectStep()
	c.mu.Lock()
	c.data, c.ready, c.got, c.failure = data, true, want, ""
	c.mu.Unlock()

	if err := writeDataCache(s.dataCachePath(), data); err != nil {
		log.Printf("cache: snapshot not saved: %v", err)
	}
	log.Printf("cache: rebuilt in %s (items=%d problems=%d)", time.Since(started).Round(time.Millisecond), len(data.Items), len(data.Problems))
	return
}

// collectStep asks the library apps what they hold. The collect is a field so
// a test can make a rebuild fail on purpose.
func (s *Server) collectStep() dataSnapshot {
	collect := s.collect
	if collect == nil {
		collect = s.collectPageData
	}
	return collect()
}

// collectPageData gathers the library rows and the activity snapshot.
func (s *Server) collectPageData() dataSnapshot {
	cfg := s.Store.Get()
	items, problems := library.Inventory(cfg, s.Home, s.Meta)
	local, localProblems := s.localMediaItems()
	items = append(items, unmanagedLocal(local, items)...)
	problems = append(problems, localProblems...)
	snapshot := library.Gather(cfg, s.Home, s.Now(), s.Meta)
	return dataSnapshot{Items: items, Problems: problems, Snapshot: &snapshot, BuiltAt: s.Now()}
}

func readDataCache(path string) (dataSnapshot, bool) {
	var data dataSnapshot
	b, err := os.ReadFile(path)
	if err != nil {
		return data, false
	}
	if err := json.Unmarshal(b, &data); err != nil || data.BuiltAt.IsZero() || data.Snapshot == nil {
		return dataSnapshot{}, false
	}
	return data, true
}

func writeDataCache(path string, data dataSnapshot) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
