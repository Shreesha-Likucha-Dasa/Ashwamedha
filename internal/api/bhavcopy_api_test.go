package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"kite-edge/internal/config"
	"kite-edge/internal/engine"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
	"kite-edge/internal/store"
)

func TestBhavcopySyncAPI409GuardAndStatus(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var reqCount atomic.Int32

	mockNSE := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mockNSE.Close()

	dir := t.TempDir()
	paths, err := config.ResolvePaths(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfgMgr, err := config.NewManager(paths)
	if err != nil {
		t.Fatal(err)
	}
	cfg := cfgMgr.Get()
	cfg.BhavcopyDir = t.TempDir()
	cfg.BhavcopySyncURLTemplate = mockNSE.URL + "/{YYYYMMDD}.zip"
	cfg.BhavcopySyncFOBan = false
	if _, err := cfgMgr.Update(cfg); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(paths.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	kc := kite.NewClient("/nonexistent/kite", paths.KiteConfig, false, func() bool { return false })
	eng := engine.New(paths, cfgMgr, st, kc, false)
	eng.SetBhavcopySyncClient(mockNSE.Client(), 0, mockNSE.URL+"/fo_secban.csv")
	defer func() {
		eng.StopLoop()
		_ = st.Close()
	}()
	webFS := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html>ok</html>")}}
	srv := NewServer(paths, cfgMgr, st, kc, eng, "123456", webFS)
	h := srv.Handler()

	// 1. First sync starts (202 Accepted) and blocks on mockNSE.
	body := `{"from_date":"2026-12-22","to_date":"2026-12-22","sync_fo_ban":false}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/bhavcopy/sync", bytes.NewBufferString(body))
	req1.Header.Set("Authorization", "Bearer 123456")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d: %s", rec1.Code, rec1.Body.String())
	}
	<-started

	// 2. Concurrent second sync MUST return 409 Conflict without spawning a second download!
	req2 := httptest.NewRequest(http.MethodPost, "/api/bhavcopy/sync", bytes.NewBufferString(body))
	req2.Header.Set("Authorization", "Bearer 123456")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict during active sync, got %d: %s", rec2.Code, rec2.Body.String())
	}
	if got := reqCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 upstream download request, got %d", got)
	}

	// Release and poll GET /api/bhavcopy/status until finished.
	close(release)
	var final models.BhavcopyStatus
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		sr := httptest.NewRequest(http.MethodGet, "/api/bhavcopy/status", nil)
		sr.Header.Set("Authorization", "Bearer 123456")
		srec := httptest.NewRecorder()
		h.ServeHTTP(srec, sr)
		if srec.Code != http.StatusOK {
			t.Fatalf("status HTTP %d: %s", srec.Code, srec.Body.String())
		}
		_ = json.Unmarshal(srec.Body.Bytes(), &final)
		if !final.InProgress && final.LastSyncAt != "" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if final.InProgress || final.LastSyncAt == "" {
		t.Fatalf("expected sync completed cleanly, got %+v", final)
	}
}
