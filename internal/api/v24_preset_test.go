package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"kite-edge/internal/config"
	"kite-edge/internal/engine"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
	"kite-edge/internal/store"
)

func TestV24_PresetBEndpointKeepsDryRunLocked(t *testing.T) {
	dir := t.TempDir()
	paths, err := config.ResolvePaths(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfgMgr, err := config.NewManager(paths)
	if err != nil {
		t.Fatal(err)
	}
	seed := cfgMgr.Get()
	seed.GeminiAPIKey = "AIzaSecretTestKey1234"
	seed.ClaudeAPIKey = "sk-ant-SecretKey5678"
	seed.BhavcopyDir = "/opt/nse_fo_bhavcopy/2026"
	seed.AllowLive = true // Verify preset forcibly resets allow_live back to false!
	seed.MarginCapitalINR = 500000
	seed.MaxConcurrentBaskets = 2
	seed.P5CombSLPct = 35
	if _, err := cfgMgr.Update(seed); err != nil {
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

	for _, presetName := range []string{"preset_b_12_5l", "default"} {
		req := httptest.NewRequest(http.MethodPost, "/api/settings/preset", bytes.NewBufferString(`{"preset":"`+presetName+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer 123456")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("[%s] expected HTTP 200, got %d: %s", presetName, rec.Code, rec.Body.String())
		}
		var resp models.Settings
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.AllowLive {
			t.Fatalf("[%s] expected allow_live forcibly locked to false", presetName)
		}
		if resp.MarginCapitalINR != 1250000 || resp.CompoundProfitsForMargin || resp.MaxConcurrentBaskets != 4 || resp.PhoenixReservePct != 30 || resp.P5CombSLPct != 0 {
			t.Fatalf("[%s] unexpected Mix 1 + Preset B-NC values: %+v", presetName, resp)
		}
		if resp.EnabledStrategies["S1"] || resp.EnabledStrategies["S2"] || resp.EnabledStrategies["S3"] || !resp.EnabledStrategies["P5"] {
			t.Fatalf("[%s] expected P1-P5 enabled and legacy S1-S3 disabled, got %+v", presetName, resp.EnabledStrategies)
		}
		stored := cfgMgr.Get()
		if stored.GeminiAPIKey != "AIzaSecretTestKey1234" || stored.ClaudeAPIKey != "sk-ant-SecretKey5678" || stored.BhavcopyDir != "/opt/nse_fo_bhavcopy/2026" {
			t.Fatalf("[%s] expected API keys & BhavcopyDir preserved, got %q / %q / %q", presetName, stored.GeminiAPIKey, stored.ClaudeAPIKey, stored.BhavcopyDir)
		}
	}
}
