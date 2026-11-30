package stock

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// wholeImportHistoryServer serves one app's history pages, in order.
func wholeImportHistoryServer(t *testing.T, app string, pages []string) *httptest.Server {
	t.Helper()
	prefix := "/api/v3/history"
	if app == "Lidarr" {
		prefix = "/api/v1/history"
	}
	i := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != prefix {
			http.NotFound(w, r)
			return
		}
		if i >= len(pages) {
			http.Error(w, "extra page", http.StatusInternalServerError)
			return
		}
		w.Write([]byte(pages[i]))
		i++
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Lidarr reports a whole import without a path and names the imported file in
// its own per-file row. The path must come from there, and the read must not
// fail.
func TestWholeImportsReadsLidarrPathFromItsFileRow(t *testing.T) {
	page1 := `{"page":1,"totalRecords":2,"records":[
		{"eventType":"downloadImported","downloadId":"` + strings.ToLower(hashA) + `","date":"2026-01-02T10:00:00Z","albumId":5,"artistId":2,"data":{"releaseGroup":"PSA"}}]}`
	page2 := `{"page":2,"totalRecords":2,"records":[
		{"eventType":"trackFileImported","downloadId":"` + strings.ToLower(hashA) + `","date":"2026-01-02T09:59:00Z","albumId":5,"artistId":2,"data":{"importedPath":"/library/Demo Artist/First Album/01 - Song.flac"}}]}`
	srv := wholeImportHistoryServer(t, "Lidarr", []string{page1, page2})
	var lines []string
	a := NewArr("Lidarr", srv.URL, "k")
	a.Log = func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	got, err := a.WholeImports()
	if err != nil {
		t.Fatalf("a Lidarr history read must not fail: %v", err)
	}
	p, ok := got[strings.ToUpper(hashA)]
	if !ok {
		t.Fatalf("the Lidarr import was dropped: %+v", got)
	}
	if p.ImportedPath != "/library/Demo Artist/First Album" {
		t.Fatalf("the proof must carry the album folder the app reported: %+v", p)
	}
	if p.ImportedAt != time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC) || p.MediaID != 2 {
		t.Fatalf("the proof lost the row's own facts: %+v", p)
	}
	if len(lines) != 0 {
		t.Fatalf("nothing was skipped, so nothing may be logged: %v", lines)
	}
}

// A Lidarr import whose history carries no file row cannot be proven. It is
// skipped, the skip is logged once with its reason, and the read still works.
func TestWholeImportsSkipsLidarrImportWithoutAFileRow(t *testing.T) {
	page := `{"page":1,"totalRecords":1,"records":[
		{"eventType":"downloadImported","downloadId":"` + strings.ToLower(hashA) + `","date":"2026-01-02T10:00:00Z","albumId":5,"artistId":2,"data":{"releaseGroup":"PSA"}}]}`
	srv := wholeImportHistoryServer(t, "Lidarr", []string{page})
	var lines []string
	a := NewArr("Lidarr", srv.URL, "k")
	a.Log = func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	got, err := a.WholeImports()
	if err != nil {
		t.Fatalf("a Lidarr history read must not fail: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("an unprovable import must not be reported as a proof: %+v", got)
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "no library path") {
		t.Fatalf("the skip must be logged once with its reason: %v", lines)
	}
}

// A row that carries no path where its app always carries one, and a row that
// carries a broken path, must both fail loudly as an invalid history.
func TestWholeImportsKeepsBrokenRowsLoud(t *testing.T) {
	cases := []struct {
		name string
		row  string
	}{
		{"no path at all", `{"eventType":"downloadFolderImported","downloadId":"` + hashA + `","date":"2026-01-01T10:00:00Z","seriesId":1,"data":{}}`},
		{"empty path", `{"eventType":"downloadFolderImported","downloadId":"` + hashA + `","date":"2026-01-01T10:00:00Z","seriesId":1,"data":{"importedPath":""}}`},
		{"path of the wrong type", `{"eventType":"downloadFolderImported","downloadId":"` + hashA + `","date":"2026-01-01T10:00:00Z","seriesId":1,"data":{"importedPath":42}}`},
		{"null path", `{"eventType":"downloadFolderImported","downloadId":"` + hashA + `","date":"2026-01-01T10:00:00Z","seriesId":1,"data":{"importedPath":null}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page := `{"page":1,"totalRecords":1,"records":[` + tc.row + `]}`
			srv := wholeImportHistoryServer(t, "Sonarr", []string{page})
			a := NewArr("Sonarr", srv.URL, "k")
			got, err := a.WholeImports()
			if err == nil {
				t.Fatalf("a broken row must fail: %+v", got)
			}
			if failure := HistoryReadFailure(err); failure != "invalid_history; HTTP 200" {
				t.Fatalf("want an invalid history, got %q", failure)
			}
		})
	}
}

// A Lidarr row that carries a broken path is broken too: it must fail loudly
// rather than be read around.
func TestWholeImportsKeepsBrokenLidarrRowLoud(t *testing.T) {
	page := `{"page":1,"totalRecords":1,"records":[
		{"eventType":"downloadImported","downloadId":"` + strings.ToLower(hashA) + `","date":"2026-01-02T10:00:00Z","albumId":5,"artistId":2,"data":{"importedPath":""}}]}`
	srv := wholeImportHistoryServer(t, "Lidarr", []string{page})
	a := NewArr("Lidarr", srv.URL, "k")
	if _, err := a.WholeImports(); err == nil {
		t.Fatal("a broken row must fail")
	} else if failure := HistoryReadFailure(err); failure != "invalid_history; HTTP 200" {
		t.Fatalf("want an invalid history, got %q", failure)
	}
}

// Sonarr and Radarr use the same downloadImported event as Lidarr, and they
// always carry the path. A row of theirs without one is malformed and must
// fail loudly, never be read around as Lidarr's pathless row.
func TestWholeImportsKeepsAPathlessSonarrRowLoud(t *testing.T) {
	cases := []struct {
		app string
		row string
	}{
		{"Sonarr", `{"eventType":"downloadImported","downloadId":"` + hashA + `","date":"2026-01-01T10:00:00Z","seriesId":1,"data":{"releaseGroup":"PSA"}}`},
		{"Radarr", `{"eventType":"downloadImported","downloadId":"` + hashA + `","date":"2026-01-01T10:00:00Z","movieId":1,"data":{"releaseGroup":"PSA"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.app, func(t *testing.T) {
			page := `{"page":1,"totalRecords":1,"records":[` + tc.row + `]}`
			srv := wholeImportHistoryServer(t, tc.app, []string{page})
			a := NewArr(tc.app, srv.URL, "k")
			got, err := a.WholeImports()
			if err == nil {
				t.Fatalf("a pathless row of %s must fail: %+v", tc.app, got)
			}
			if failure := HistoryReadFailure(err); failure != "invalid_history; HTTP 200" {
				t.Fatalf("want an invalid history, got %q", failure)
			}
		})
	}
}

// A row that carries its path is read as it always was.
func TestWholeImportsKeepsThePathOfTheRow(t *testing.T) {
	page := `{"page":1,"totalRecords":1,"records":[
		{"eventType":"downloadFolderImported","downloadId":"` + strings.ToLower(hashA) + `","date":"2026-01-01T10:00:00Z","seriesId":1,"data":{"importedPath":"/library/Sample Series/Season 02/Sample Series S02E03 1080p.mkv"}}]}`
	srv := wholeImportHistoryServer(t, "Sonarr", []string{page})
	got, err := NewArr("Sonarr", srv.URL, "k").WholeImports()
	if err != nil {
		t.Fatalf("a row with its path must be read: %v", err)
	}
	p, ok := got[strings.ToUpper(hashA)]
	if !ok || p.ImportedPath != "/library/Sample Series/Season 02/Sample Series S02E03 1080p.mkv" {
		t.Fatalf("the proof lost the path the app reported: %+v", got)
	}
}
