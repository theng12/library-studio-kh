package stock

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// CleanupTorrent is the qBittorrent state the staged cleanup engine needs.
// It is deliberately separate from Torrent so the existing dashboard shapes
// do not grow or change.
type CleanupTorrent struct {
	Hash         string  `json:"hash"`
	Name         string  `json:"name"`
	SavePath     string  `json:"save_path"`
	State        string  `json:"state"`
	Progress     float64 `json:"progress"`
	Ratio        float64 `json:"ratio"`
	SeedingTime  int64   `json:"seeding_time"` // seconds qBittorrent reports seeding
	CompletionOn int64   `json:"completion_on"`
	AddedOn      int64   `json:"added_on"`
	Size         int64   `json:"size"`
}

// CleanupTorrents lists qBittorrent's live torrents with the fields the staged
// policy uses. A read failure is an error; callers must not guess.
func (q *QBit) CleanupTorrents() ([]CleanupTorrent, error) {
	var ts []CleanupTorrent
	return ts, q.call("/api/v2/torrents/info", nil, &ts)
}

// TorrentFile is one file qBittorrent reports for a torrent. Name is relative
// to the torrent's save path.
type TorrentFile struct {
	Name     string  `json:"name"`
	Size     int64   `json:"size"`
	Progress float64 `json:"progress"`
}

// TorrentFiles lists every file in one torrent. Progress below 1 means at least
// one file is unfinished and the torrent is not eligible.
func (q *QBit) TorrentFiles(hash string) ([]TorrentFile, error) {
	if !validHash(hash) {
		return nil, fmt.Errorf("%q isn't a torrent hash", hash)
	}
	var fs []TorrentFile
	return fs, q.call("/api/v2/torrents/files?hash="+url.QueryEscape(hash), nil, &fs)
}

// RemoveMetadata removes only qBittorrent's bookkeeping for one torrent. It can
// never ask qBittorrent to delete files: deleteFiles is always false.
func (q *QBit) RemoveMetadata(hash string) error {
	if !validHash(hash) {
		return fmt.Errorf("%q isn't a torrent hash", hash)
	}
	return q.call("/api/v2/torrents/delete", url.Values{"hashes": {hash}, "deleteFiles": {"false"}}, nil)
}

// ErrNoWholeImport means no completed whole-download import record exists.
var ErrNoWholeImport = errors.New("no completed whole-download import in the app's history")

// ImportProof is one app's evidence that a whole download reached its library.
// The engine verifies the actual files itself; this record supplies the real
// download ID, import time and library target.
type ImportProof struct {
	App          string
	DownloadID   string
	ImportedAt   time.Time
	ImportedPath string
	MediaID      int // the app's series, movie or artist ID; 0 when not reported
}

// A history row as the library apps report it.
type historyRow struct {
	EventType  string         `json:"eventType"`
	DownloadID string         `json:"downloadId"`
	Date       time.Time      `json:"date"`
	Data       map[string]any `json:"data"`
	SeriesID   int            `json:"seriesId"`
	MovieID    int            `json:"movieId"`
	ArtistID   int            `json:"artistId"`
	AlbumID    int            `json:"albumId"`
}

// mediaID is the app's own id for the imported media: a series, a film or an artist.
func (r historyRow) mediaID() int {
	for _, id := range []int{r.SeriesID, r.MovieID, r.ArtistID} {
		if id > 0 {
			return id
		}
	}
	return 0
}

// rowPath reads the library path one history row carries. Sonarr and Radarr
// spell the key importedPath, Lidarr spells it ImportedPath. A key that is
// there but empty or not a string is a broken row, never a missing path.
func rowPath(data map[string]any) (path string, broken bool) {
	for _, key := range []string{"importedPath", "ImportedPath"} {
		raw, ok := data[key]
		if !ok {
			continue
		}
		s, isString := raw.(string)
		if !isString || strings.TrimSpace(s) == "" {
			return "", true
		}
		return strings.TrimSpace(s), false
	}
	return "", false
}

// fileKey names one imported file by its download and its album.
func fileKey(r historyRow) string {
	return fmt.Sprintf("%s|%d", strings.ToUpper(strings.TrimSpace(r.DownloadID)), r.AlbumID)
}

// trackFileImported is Lidarr's per-file import: it names the file that
// reached the library, never a whole download.
const trackFileImported = "trackFileImported"

// pathlessImport reports whether this app's whole-import rows carry no library
// path. Lidarr's own history names the album and the release group but not the
// path; the path arrives with the app's per-file import row of the same
// download. Sonarr and Radarr always carry the path, so for them a missing one
// stays a hard error.
func (a *Arr) pathlessImport() bool { return a.Name == "Lidarr" }

// WholeImports reads every history page the app reports, never a single newest
// page, and returns the latest whole-download import per download ID. Missing
// pagination fields, a short page run or a matching record with no library path
// are errors, so an incomplete history can never read as a verified import.
func (a *Arr) WholeImports() (result map[string]ImportProof, err error) {
	defer func() { err = historyFailure(err, http.StatusOK, true) }()
	out := map[string]ImportProof{}
	read := 0
	now := time.Now()
	// The path the app reported for each imported file, by download and album.
	filePaths := map[string]string{}
	// The whole imports of an app whose rows carry no path, waiting for the
	// path of their own files.
	waiting := map[string]historyRow{}
	for page := 1; page <= maxQueuePages; page++ {
		var p struct {
			Page         int          `json:"page"`
			TotalRecords *int         `json:"totalRecords"`
			Records      []historyRow `json:"records"`
		}
		if err := a.do("GET", fmt.Sprintf("/history?page=%d&pageSize=1000&sortKey=date&sortDirection=descending", page), nil, &p); err != nil {
			return nil, err
		}
		if p.TotalRecords == nil || *p.TotalRecords < 0 || p.Records == nil || (p.Page != 0 && p.Page != page) {
			return nil, fmt.Errorf("%s returned a malformed history page", a.Name)
		}
		for _, r := range p.Records {
			if r.EventType == trackFileImported {
				// One file, not a whole download: it only carries the path.
				if path, broken := rowPath(r.Data); !broken && path != "" {
					filePaths[fileKey(r)] = path
				}
				continue
			}
			if !importEvents[r.EventType] {
				continue
			}
			id := strings.ToUpper(strings.TrimSpace(r.DownloadID))
			if id == "" {
				continue
			}
			path, broken := rowPath(r.Data)
			if broken {
				return nil, fmt.Errorf("%s reported an import for download %s with a broken library path", a.Name, id)
			}
			if path == "" && !a.pathlessImport() {
				return nil, fmt.Errorf("%s reported an import for download %s without its library path", a.Name, id)
			}
			// A missing/zero date would make the item immediately eligible; a
			// date beyond a small clock-skew allowance is not a real import.
			if r.Date.IsZero() || r.Date.After(now.Add(5*time.Minute)) {
				return nil, fmt.Errorf("%s reported an import for download %s without a valid import date", a.Name, id)
			}
			if path == "" {
				// Lidarr: this row carries no path. It comes with the per-file
				// import row of the same download, which can sit on a later
				// page, so the row waits for it.
				if prev, ok := waiting[id]; !ok || r.Date.After(prev.Date) {
					waiting[id] = r
				}
				continue
			}
			if prev, ok := out[id]; !ok || r.Date.After(prev.ImportedAt) {
				out[id] = ImportProof{App: a.Name, DownloadID: id, ImportedAt: r.Date, ImportedPath: path, MediaID: r.mediaID()}
			}
		}
		read += len(p.Records)
		if read >= *p.TotalRecords {
			a.resolveWaiting(out, waiting, filePaths)
			return out, nil
		}
		if len(p.Records) == 0 {
			return nil, fmt.Errorf("%s history pagination stopped early", a.Name)
		}
	}
	return nil, fmt.Errorf("%s history pagination did not finish within the %d-page safety limit", a.Name, maxQueuePages)
}

// resolveWaiting gives every Lidarr whole import the folder of the file its
// own history reported, and says how many imports carry no path at all.
func (a *Arr) resolveWaiting(out map[string]ImportProof, waiting map[string]historyRow, filePaths map[string]string) {
	skipped := 0
	for id, r := range waiting {
		path := filePaths[fileKey(r)]
		// Only a real path is used; a relative one is never resolved against
		// whatever folder the app happens to run in.
		if path == "" || !filepath.IsAbs(path) {
			skipped++
			continue
		}
		if prev, ok := out[id]; !ok || r.Date.After(prev.ImportedAt) {
			out[id] = ImportProof{App: a.Name, DownloadID: id, ImportedAt: r.Date, ImportedPath: filepath.Dir(path), MediaID: r.mediaID()}
		}
	}
	if skipped > 0 && a.Log != nil {
		a.Log("%s: %d whole import(s) carry no library path; they stay unproven and are left protected", a.Name, skipped)
	}
}
