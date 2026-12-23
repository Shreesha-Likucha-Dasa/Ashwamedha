package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"kite-edge/internal/config"
	"kite-edge/internal/engine"
	"kite-edge/internal/kite"
	"kite-edge/internal/store"
)

func TestAPIPINLockoutAndSafeBackupRestore(t *testing.T) {
	dir := t.TempDir()
	paths, err := config.ResolvePaths(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfgMgr, err := config.NewManager(paths)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(paths.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	kc := kite.NewClient("/nonexistent/kite", paths.KiteConfig, false, func() bool { return false })
	eng := engine.New(paths, cfgMgr, st, kc, false)
	defer func() {
		eng.StopLoop()
		_ = st.Close()
	}()

	webFS := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html>ok</html>")}}
	srv := NewServer(paths, cfgMgr, st, kc, eng, "123456", webFS)
	h := srv.Handler()

	// 1. 5 failed attempts -> 6th returns HTTP 429 lockout!
	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/verify", strings.NewReader(`{"pin":"000000"}`))
		req.RemoteAddr = "10.0.0.5:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i+1, rec.Code)
		}
	}
	reqLock := httptest.NewRequest(http.MethodPost, "/api/auth/verify", strings.NewReader(`{"pin":"123456"}`))
	reqLock.RemoteAddr = "10.0.0.5:1234"
	recLock := httptest.NewRecorder()
	h.ServeHTTP(recLock, reqLock)
	if recLock.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 lockout after 5 failures, got %d", recLock.Code)
	}

	// 2. Origin restriction blocks untrusted third-party origins while allowing .ts.net & loopback.
	badCors := httptest.NewRequest(http.MethodOptions, "/api/healthz", nil)
	badCors.Host = "kite-edge.local:8080"
	badCors.Header.Set("Origin", "https://evil.example.com")
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badCors)
	if badRec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("expected CORS header withheld for untrusted origin")
	}
	okCors := httptest.NewRequest(http.MethodOptions, "/api/healthz", nil)
	okCors.Host = "kite-edge.local:8080"
	okCors.Header.Set("Origin", "https://myphone.tail1234.ts.net")
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okCors)
	if okRec.Header().Get("Access-Control-Allow-Origin") != "https://myphone.tail1234.ts.net" {
		t.Fatalf("expected .ts.net origin permitted")
	}

	// 3. Safe SQLite backup restore + PIN reload!
	backupSrc := t.TempDir()
	_ = os.WriteFile(filepath.Join(backupSrc, "access_pin"), []byte("999888\n"), 0o600)
	_ = os.WriteFile(filepath.Join(backupSrc, "settings.json"), []byte(`{"allow_live":false}`), 0o600)
	tmpDB, err := store.Open(filepath.Join(backupSrc, "trader.db"))
	if err != nil {
		t.Fatal(err)
	}
	_ = tmpDB.SetFlag("restored_marker", "yes", time.Now())
	_ = tmpDB.Checkpoint()
	_ = tmpDB.Close()

	var buf bytes.Buffer
	if err := store.ExportDataDir(backupSrc, &buf); err != nil {
		t.Fatal(err)
	}
	impReq := httptest.NewRequest(http.MethodPost, "/api/system/import", &buf)
	impReq.Header.Set("Authorization", "Bearer 123456")
	impReq.Header.Set("Content-Type", "application/gzip")
	impRec := httptest.NewRecorder()
	h.ServeHTTP(impRec, impReq)
	if impRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on safe backup import, got %d: %s", impRec.Code, impRec.Body.String())
	}

	oldReq := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	oldReq.Header.Set("Authorization", "Bearer 123456")
	oldRec := httptest.NewRecorder()
	h.ServeHTTP(oldRec, oldReq)
	if oldRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected old PIN rejected after restore, got %d", oldRec.Code)
	}

	newReq := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	newReq.Header.Set("Authorization", "Bearer 999888")
	newRec := httptest.NewRecorder()
	h.ServeHTTP(newRec, newReq)
	if newRec.Code != http.StatusOK {
		t.Fatalf("expected restored PIN 999888 accepted immediately, got %d", newRec.Code)
	}
	// Cleanly close the reopened store.
	_ = srv.getStore().Close()
}
