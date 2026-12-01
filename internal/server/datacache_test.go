package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"librarystudio/internal/config"
	"librarystudio/internal/library"
)

func TestPageDataUsesTheWarmCacheFile(t *testing.T) {
	s := folderTestServer(t)
	warm := dataSnapshot{
		Items:    []library.Item{{Title: "Cached Show", App: "Sonarr", Kind: "library"}},
		Problems: []string{"one source did not answer"},
		Snapshot: &library.Snapshot{Items: []library.Item{}, Library: "not set"},
		BuiltAt:  time.Now(),
	}
	if err := writeDataCache(filepath.Join(s.Home, dataCacheFile), warm); err != nil {
		t.Fatal(err)
	}
	got := s.pageData()
	if len(got.Items) != 1 || got.Items[0].Title != "Cached Show" {
		t.Fatalf("warm cache items = %+v", got.Items)
	}
	if len(got.Problems) != 1 || got.Snapshot == nil {
		t.Fatalf("warm cache lost its problems or snapshot: %+v", got)
	}
	info, err := os.Stat(filepath.Join(s.Home, dataCacheFile))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("cache mode = %o, want 600", perm)
	}
}

func TestPageDataRebuildsWhenTheCacheIsDamaged(t *testing.T) {
	s := folderTestServer(t)
	if err := os.WriteFile(filepath.Join(s.Home, dataCacheFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := s.pageData()
	if got.Snapshot == nil {
		t.Fatal("a damaged cache produced no snapshot")
	}
	if got.BuiltAt.IsZero() {
		t.Error("a rebuilt snapshot must carry its build time")
	}
}

func TestInvalidateMakesTheNextReadRebuild(t *testing.T) {
	s := folderTestServer(t)
	first := s.pageData()
	s.invalidateData()
	second := s.pageData()
	if !second.BuiltAt.After(first.BuiltAt) && !second.BuiltAt.Equal(first.BuiltAt) {
		t.Errorf("rebuild time went backwards: %v then %v", first.BuiltAt, second.BuiltAt)
	}
	if second.Snapshot == nil {
		t.Error("invalidation produced no snapshot")
	}
}

func TestPageDataServesTheWarmCacheWithoutAskingAnApp(t *testing.T) {
	s := folderTestServer(t)
	hits := 0
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.NotFound(w, r)
	}))
	t.Cleanup(app.Close)
	c := s.Store.Get()
	c.Sonarr = config.App{URL: app.URL, APIKey: "k"}
	if err := s.Store.Save(c); err != nil {
		t.Fatal(err)
	}
	warm := dataSnapshot{
		Items:    []library.Item{{Title: "Cached Show", App: "Sonarr"}},
		Snapshot: &library.Snapshot{Items: []library.Item{}, Library: "reachable"},
		BuiltAt:  time.Now(),
	}
	if err := writeDataCache(filepath.Join(s.Home, dataCacheFile), warm); err != nil {
		t.Fatal(err)
	}
	got := s.pageData()
	if hits != 0 {
		t.Fatalf("the render path asked the app %d time(s)", hits)
	}
	if len(got.Items) != 1 || got.Items[0].Title != "Cached Show" {
		t.Fatalf("warm rows = %+v", got.Items)
	}
}

func TestSavingSettingsRebuildsThePageCache(t *testing.T) {
	s := folderTestServer(t)
	first := s.pageData()
	body := `{"appearance":"dark"}`
	r := httptest.NewRequest("POST", "http://127.0.0.1:7881/api/settings", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Library-Request", "1")
	r.Header.Set("X-Library-Token", s.Token)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("save settings: %d %s", w.Code, w.Body.String())
	}
	second := s.pageData()
	if !second.BuiltAt.After(first.BuiltAt) {
		t.Errorf("cache was not rebuilt after saving: %v then %v", first.BuiltAt, second.BuiltAt)
	}
}

// A rebuild that panics must leave the page answering: the building flag is
// cleared on every exit path, and the failure shows up as a problem.
func TestAPanickingRebuildDoesNotHangThePage(t *testing.T) {
	s := folderTestServer(t)
	s.collect = func() dataSnapshot { panic("the app said something impossible") }

	done := make(chan dataSnapshot, 1)
	go func() { done <- s.pageData() }()
	select {
	case got := <-done:
		problems := strings.Join(got.Problems, " ")
		if !strings.Contains(problems, "didn't finish") {
			t.Errorf("a failed rebuild must show as a problem, got %q", got.Problems)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("pageData hung after a panicking rebuild")
	}
	// The next read must answer too, not queue behind a stuck flag.
	select {
	case <-done:
		t.Fatal("pageData was called twice by one read")
	case <-time.After(50 * time.Millisecond):
	}
}

// A rebuild that fails keeps the last good snapshot servable, with its own
// as-of time, and says why the check did not finish.
func TestAFailedRebuildKeepsTheLastGoodSnapshot(t *testing.T) {
	s := folderTestServer(t)
	good := s.pageData()
	if good.BuiltAt.IsZero() {
		t.Fatal("the first build produced no snapshot")
	}

	s.collect = func() dataSnapshot { panic("the app went away") }
	s.invalidateData() // the owner changed something, so this read must rebuild
	got := s.pageData()

	if !got.BuiltAt.Equal(good.BuiltAt) {
		t.Errorf("a failed rebuild changed the as-of time: %v then %v", good.BuiltAt, got.BuiltAt)
	}
	if len(got.Items) != len(good.Items) {
		t.Errorf("a failed rebuild dropped rows: %d then %d", len(good.Items), len(got.Items))
	}
	if !strings.Contains(strings.Join(got.Problems, " "), "didn't finish") {
		t.Errorf("a failed rebuild must say so, got %q", got.Problems)
	}
}

// The hourly cache tick rebuilds with no page ever opened, so freshness does
// not depend on someone opening the dashboard.
func TestTheHourlyPathRebuildsTheCacheWithoutAPage(t *testing.T) {
	s := folderTestServer(t)
	path := filepath.Join(s.Home, dataCacheFile)
	stale := dataSnapshot{
		Items:    []library.Item{{Title: "Old Show", App: "Sonarr"}},
		Snapshot: &library.Snapshot{Items: []library.Item{}, Library: "not set"},
		BuiltAt:  time.Now().Add(-2 * time.Hour),
	}
	if err := writeDataCache(path, stale); err != nil {
		t.Fatal(err)
	}

	s.RefreshData() // the hourly cache tick; pageData is never called

	got, ok := readDataCache(path)
	if !ok {
		t.Fatal("the hourly job left no cache file")
	}
	if !got.BuiltAt.After(stale.BuiltAt) {
		t.Errorf("the hourly job did not rebuild the cache: %v", got.BuiltAt)
	}
}

// A cache that only went stale by age is served as-is, with the time it was
// taken, so the page can show when the list was checked.
func TestAStaleSnapshotIsServedWithItsAsOfTime(t *testing.T) {
	s := folderTestServer(t)
	path := filepath.Join(s.Home, dataCacheFile)
	stale := dataSnapshot{
		Items:    []library.Item{{Title: "Cached Show", App: "Sonarr"}},
		Problems: []string{"one source did not answer"},
		Snapshot: &library.Snapshot{Items: []library.Item{}, Library: "not set"},
		BuiltAt:  time.Now().Add(-2 * time.Hour),
	}
	if err := writeDataCache(path, stale); err != nil {
		t.Fatal(err)
	}
	s.collect = func() dataSnapshot {
		return dataSnapshot{
			Items:    []library.Item{{Title: "Fresh Show", App: "Sonarr"}},
			Snapshot: &library.Snapshot{Items: []library.Item{}, Library: "not set"},
			BuiltAt:  time.Now(),
		}
	}

	got := s.pageData()
	if !got.BuiltAt.Equal(stale.BuiltAt) {
		t.Errorf("a stale snapshot must keep its as-of time, got %v want %v", got.BuiltAt, stale.BuiltAt)
	}
	if len(got.Items) != 1 || got.Items[0].Title != "Cached Show" {
		t.Errorf("a stale snapshot lost its rows: %+v", got.Items)
	}
	waitForBuild(t, s)
}

// waitForBuild waits for the background rebuild a stale read starts, so the
// test's temp home is not removed under it.
func waitForBuild(t *testing.T, s *Server) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		s.data.mu.Lock()
		building := s.data.building
		s.data.mu.Unlock()
		if !building {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the background rebuild never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A cleanup run that never returns must not freeze the dashboard: the cache
// has its own hour since 2026-12-01, when one blocked folder held the lane and
// the refresh behind it for eight hours on a real Mac (goroutine dump).
func TestTheCacheRefreshesWhileACleanupRunIsWedged(t *testing.T) {
	s := folderTestServer(t)
	path := filepath.Join(s.Home, dataCacheFile)
	stale := dataSnapshot{
		Items:    []library.Item{{Title: "Old Show", App: "Sonarr"}},
		Snapshot: &library.Snapshot{Items: []library.Item{}, Library: "not set"},
		BuiltAt:  time.Now().Add(-2 * time.Hour),
	}
	if err := writeDataCache(path, stale); err != nil {
		t.Fatal(err)
	}
	s.cleanupRunning.Store(true) // a pass that started and has not returned

	s.RefreshData()

	got, ok := readDataCache(path)
	if !ok {
		t.Fatal("the cache was not written while a cleanup run was wedged")
	}
	if !got.BuiltAt.After(stale.BuiltAt) {
		t.Errorf("the dashboard stayed on the old cache: %v", got.BuiltAt)
	}
}

// The hourly tick never waits for a run that is still going: it returns at
// once and says in the log that this hour was skipped.
func TestRunHourlySkipsWhileAPreviousRunIsStillGoing(t *testing.T) {
	s := folderTestServer(t)
	s.cleanupRunning.Store(true)
	done := make(chan struct{})
	go func() { s.RunHourly(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunHourly waited for the stuck run instead of skipping the hour")
	}
	if !s.cleanupRunning.Load() {
		t.Error("the skip released the guard the stuck run still owns")
	}
}

// A run that does return gives the guard back, so the next hour runs.
func TestRunHourlyReleasesTheGuardWhenTheRunEnds(t *testing.T) {
	s := folderTestServer(t)
	s.RunHourly()
	for i := 0; i < 300; i++ {
		if !s.cleanupRunning.Load() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the guard was never released after the run ended")
}
