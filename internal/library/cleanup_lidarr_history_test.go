package library

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"librarystudio/internal/config"
)

// A Lidarr history whose whole import names the album but no path must not
// close the cleanup lane: the app's own per-file row carries the path, and an
// import that carries none is skipped with a logged reason.
func TestLidarrHistoryNeverClosesTheCleanupLane(t *testing.T) {
	for _, tc := range []struct {
		name    string
		records string
		want    int
	}{
		{"path from the file row", `[
			{"eventType":"downloadImported","downloadId":"ABC","date":"2026-01-02T10:00:00Z","albumId":5,"artistId":2,"data":{"releaseGroup":"PSA"}},
			{"eventType":"trackFileImported","downloadId":"ABC","date":"2026-01-02T09:59:00Z","albumId":5,"artistId":2,"data":{"importedPath":"/library/Demo Artist/First Album/01 - Song.flac"}}]`, 1},
		{"no file row at all", `[
			{"eventType":"downloadImported","downloadId":"ABC","date":"2026-01-02T10:00:00Z","albumId":5,"artistId":2,"data":{"releaseGroup":"PSA"}}]`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"page":1,"totalRecords":%d,"records":%s}`, strings.Count(tc.records, "eventType"), tc.records)
			}))
			defer server.Close()
			c := config.Config{Lidarr: config.App{URL: server.URL, APIKey: "k"}}
			var lines []string
			native := liveCleanupSource{get: func() config.Config { return c }, log: func(format string, args ...any) {
				lines = append(lines, fmt.Sprintf(format, args...))
			}}
			proofs, problems, err := native.Proofs("")
			if err != nil {
				t.Fatalf("a Lidarr history read must not fail: %v", err)
			}
			if len(problems) != 0 {
				t.Fatalf("a Lidarr history must not close the lane: %v", problems)
			}
			if len(proofs) != tc.want {
				t.Fatalf("want %d proof(s), got %+v", tc.want, proofs)
			}
			if tc.want == 1 {
				p := proofs["ABC"]
				if len(p) != 1 || p[0].ImportedPath != "/library/Demo Artist/First Album" {
					t.Fatalf("the proof must carry the album folder: %+v", p)
				}
				if len(lines) != 0 {
					t.Fatalf("nothing was skipped, so nothing may be logged: %v", lines)
				}
				return
			}
			if len(lines) != 1 || !strings.Contains(lines[0], "no library path") {
				t.Fatalf("the skip must be logged once with its reason: %v", lines)
			}
		})
	}
}
