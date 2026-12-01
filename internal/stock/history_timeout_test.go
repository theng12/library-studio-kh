package stock

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// The history read is the one heavy call: 1,000 records and about 1.6 MB, while
// the app is importing. It gets its own ceiling, and the small calls keep the
// short one, so a busy machine cannot block the whole cleanup lane every hour.
// Measured on a Mac at load 7.5 on 2026-12-01: one history page took 6.78 s
// against a 15 s shared ceiling (two releases, every hour, blocked).
func TestHistoryReadGetsItsOwnCeiling(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	defer slow.Close()

	oldTimeout, oldHistory := timeout, historyTimeout
	defer func() { timeout, historyTimeout = oldTimeout, oldHistory }()
	timeout = 50 * time.Millisecond
	historyTimeout = 2 * time.Second

	a := NewArr("Sonarr", slow.URL, "key")

	var out map[string]any
	if err := a.do("GET", "/history?page=1&pageSize=1000", nil, &out); err != nil {
		t.Fatalf("the history read was cut at the shared ceiling: %v", err)
	}
	if err := a.do("GET", "/series", nil, &out); err == nil {
		t.Fatal("a small call outlived the short ceiling: it should keep 50ms here")
	}
}
