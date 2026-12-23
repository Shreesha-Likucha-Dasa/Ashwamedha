package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"kite-edge/internal/clock"
	"kite-edge/internal/config"
	"kite-edge/internal/engine"
	"kite-edge/internal/feed"
	"kite-edge/internal/instruments"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
	"kite-edge/internal/store"
)

var wsUpgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

// Server mounts all REST & WebSocket endpoints plus the embedded React PWA.
type Server struct {
	paths      config.Paths
	cfgMgr     *config.Manager
	store      *store.Store
	kiteClient *kite.Client
	engine     *engine.Engine
	pin        string
	staticFS   fs.FS
}

func NewServer(paths config.Paths, cfgMgr *config.Manager, st *store.Store, kc *kite.Client, eng *engine.Engine, pin string, staticFS fs.FS) *Server {
	return &Server{
		paths:      paths,
		cfgMgr:     cfgMgr,
		store:      st,
		kiteClient: kc,
		engine:     eng,
		pin:        pin,
		staticFS:   staticFS,
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"service": "kite-edge",
			"dry_run": s.kiteClient.EffectiveDryRun(),
		})
	})

	mux.HandleFunc("POST /api/auth/verify", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Pin string `json:"pin"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
		candidate := strings.TrimSpace(body.Pin)
		if candidate == "" {
			candidate = extractToken(r)
		}
		if s.verifyToken(candidate) {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		writeJSONError(w, http.StatusUnauthorized, "Invalid Access PIN / Bearer token.")
	})

	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !s.verifyToken(extractToken(r)) {
				writeJSONError(w, http.StatusUnauthorized, "Unauthorized — enter your KiteEdge Access PIN.")
				return
			}
			next(w, r)
		}
	}

	mux.HandleFunc("GET /api/state", auth(func(w http.ResponseWriter, r *http.Request) {
		runDoctor := r.URL.Query().Get("doctor") == "1"
		writeJSON(w, http.StatusOK, s.engine.State(r.Context(), runDoctor))
	}))

	mux.HandleFunc("GET /api/instruments", auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, instruments.All)
	}))

	mux.HandleFunc("POST /api/underlying", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Symbol string `json:"symbol"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil || strings.TrimSpace(body.Symbol) == "" {
			writeJSONError(w, http.StatusBadRequest, "Missing underlying symbol.")
			return
		}
		if _, err := s.engine.SetUnderlying(body.Symbol); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, s.engine.State(r.Context(), false))
	}))

	mux.HandleFunc("GET /api/settings", auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.cfgMgr.Redacted())
	}))

	mux.HandleFunc("PUT /api/settings", auth(func(w http.ResponseWriter, r *http.Request) {
		var next models.Settings
		if err := json.NewDecoder(io.LimitReader(r.Body, 256*1024)).Decode(&next); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid settings JSON.")
			return
		}
		prev := s.cfgMgr.Get()
		if next.Underlying != "" && next.Underlying != prev.Underlying {
			info := instruments.Lookup(next.Underlying)
			next.Underlying = info.Symbol
			next.LotSize = info.DefaultLotSize
		}
		updated, err := s.cfgMgr.Update(next)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if updated.Underlying != prev.Underlying {
			_, _ = s.engine.SetUnderlying(updated.Underlying)
		}
		_ = s.engine.SetControl(updated.SelectionMode, updated.ManualStrategy, updated.DefaultProduct)
		writeJSON(w, http.StatusOK, s.cfgMgr.Redacted())
	}))

	mux.HandleFunc("POST /api/mode", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Mode            models.ExecutionMode  `json:"mode"`
			Date            string                `json:"date"`
			FromDate        string                `json:"from_date"`
			ToDate          string                `json:"to_date"`
			Speed           int                   `json:"speed"`
			AIMode          models.AIMode         `json:"ai_mode"`
			Scenario        models.StressScenario `json:"scenario"`
			ResetKillSwitch bool                  `json:"reset_kill_switch"`
			CSVPath         string                `json:"csv_path"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid mode payload.")
			return
		}
		switch body.Mode {
		case models.ModeLiveDry:
			s.engine.StartLiveDry()
		case models.ModeReplay:
			fromDate := body.FromDate
			if fromDate == "" {
				fromDate = body.Date
			}
			toDate := body.ToDate
			if toDate == "" {
				toDate = fromDate
			}
			var candles []models.Candle
			if body.CSVPath != "" {
				c, err := feed.LoadCandlesFile(filepath.Join(s.paths.CandlesDir, filepath.Base(body.CSVPath)))
				if err != nil {
					writeJSONError(w, http.StatusBadRequest, err.Error())
					return
				}
				candles = c
			}
			if err := s.engine.StartReplay(r.Context(), fromDate, toDate, body.Speed, body.AIMode, candles, body.ResetKillSwitch); err != nil {
				writeJSONError(w, http.StatusInternalServerError, err.Error())
				return
			}
		case models.ModeStress:
			s.engine.StartStress(body.Scenario, body.Speed, body.AIMode, body.ResetKillSwitch)
		default:
			writeJSONError(w, http.StatusBadRequest, "Mode must be live-dry, replay, or stress.")
			return
		}
		writeJSON(w, http.StatusOK, s.engine.State(r.Context(), false))
	}))

	mux.HandleFunc("POST /api/system/clear", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Scope string `json:"scope"` // live-dry, replay, stress, all
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
		scope := strings.TrimSpace(body.Scope)
		if scope != "live-dry" && scope != "replay" && scope != "stress" && scope != "all" {
			writeJSONError(w, http.StatusBadRequest, "Scope must be live-dry, replay, stress, or all.")
			return
		}
		if err := s.engine.ClearModeData(scope); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, s.engine.State(r.Context(), false))
	}))

	mux.HandleFunc("POST /api/sim/control", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Action string `json:"action"` // pause, resume, step, stop, speed
			Speed  int    `json:"speed"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid control payload.")
			return
		}
		switch body.Action {
		case "pause":
			s.engine.SetPaused(true)
		case "resume":
			s.engine.SetPaused(false)
		case "step":
			s.engine.StepOnce(r.Context())
		case "stop":
			s.engine.StopLoop()
		case "speed":
			s.engine.SetReplaySpeed(body.Speed)
		default:
			writeJSONError(w, http.StatusBadRequest, "Unknown action.")
			return
		}
		writeJSON(w, http.StatusOK, s.engine.State(r.Context(), false))
	}))

	mux.HandleFunc("POST /api/strategy/control", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			SelectionMode  models.SelectionMode `json:"selection_mode"`
			ManualStrategy models.StrategyID    `json:"manual_strategy"`
			Product        models.ProductType   `json:"product"`
			ExpiryMode     string               `json:"expiry_mode"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid strategy payload.")
			return
		}
		if body.ExpiryMode == "auto_roll" || body.ExpiryMode == "nearest" || body.ExpiryMode == "next" {
			cfg := s.cfgMgr.Get()
			cfg.ExpiryMode = body.ExpiryMode
			_, _ = s.cfgMgr.Update(cfg)
		}
		if err := s.engine.SetControl(body.SelectionMode, body.ManualStrategy, body.Product); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, s.engine.State(r.Context(), false))
	}))

	mux.HandleFunc("POST /api/kill-switch/trip", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Reason string `json:"reason"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body)
		ks := s.engine.EmergencyKill(r.Context(), body.Reason)
		writeJSON(w, http.StatusOK, ks)
	}))

	mux.HandleFunc("POST /api/kill-switch/reset", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Acknowledged bool `json:"acknowledged"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body)
		if err := s.engine.ResetKillSwitch(body.Acknowledged); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, s.engine.State(r.Context(), false).KillSwitch)
	}))

	mux.HandleFunc("GET /api/ai/regimes", auth(func(w http.ResponseWriter, r *http.Request) {
		list, err := s.store.ListRegimes(50)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, list)
	}))

	mux.HandleFunc("POST /api/ai/check", auth(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		dec := s.engine.RunRegimeCheck(ctx)
		writeJSON(w, http.StatusOK, dec)
	}))

	mux.HandleFunc("POST /api/ai/report", auth(func(w http.ResponseWriter, r *http.Request) {
		rep := s.engine.GenerateDailyReport()
		writeJSON(w, http.StatusOK, rep)
	}))

	mux.HandleFunc("GET /api/journal", auth(func(w http.ResponseWriter, r *http.Request) {
		modeFilter := strings.TrimSpace(r.URL.Query().Get("mode"))
		var trades []models.ClosedTrade
		var orders []models.OrderRecord
		if modeFilter == "live-dry" || modeFilter == "replay" || modeFilter == "stress" {
			m := models.ExecutionMode(modeFilter)
			trades, _ = s.store.ListClosedTradesByMode(m, 300)
			orders, _ = s.store.ListOrdersByMode(m, 200)
		} else {
			trades, _ = s.store.ListClosedTrades(300)
			orders, _ = s.store.ListOrders(200)
		}
		reports, _ := s.store.ListReports(30)
		st := s.engine.State(r.Context(), false)
		writeJSON(w, http.StatusOK, map[string]any{
			"trades":    trades,
			"reports":   reports,
			"orders":    orders,
			"benchmark": st.Benchmark,
		})
	}))

	mux.HandleFunc("GET /api/events", auth(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit <= 0 {
			limit = 250
		}
		offset, _ := strconv.Atoi(q.Get("offset"))
		if offset < 0 {
			offset = 0
		}
		category := strings.ToUpper(strings.TrimSpace(q.Get("category")))
		level := strings.ToUpper(strings.TrimSpace(q.Get("level")))
		search := strings.TrimSpace(q.Get("q"))
		events, total, err := s.store.QueryEvents(limit, offset, category, level, search)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"events":   events,
			"total":    total,
			"offset":   offset,
			"limit":    limit,
			"has_more": offset+len(events) < total,
		})
	}))

	mux.HandleFunc("POST /api/events/clear", auth(func(w http.ResponseWriter, r *http.Request) {
		if err := s.store.ClearEvents(); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))

	mux.HandleFunc("DELETE /api/events", auth(func(w http.ResponseWriter, r *http.Request) {
		if err := s.store.ClearEvents(); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))

	mux.HandleFunc("GET /api/events/export", auth(func(w http.ResponseWriter, r *http.Request) {
		events, err := s.store.ListAllEventsAsc()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		filename := fmt.Sprintf("kite-edge-events-%s.log", time.Now().Format("20060102-150405"))
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		for _, ev := range events {
			line := fmt.Sprintf("%s  [%-5s] [%-11s] %s", clock.FormatIST(ev.Timestamp), ev.Level, ev.Category, ev.Message)
			if ev.Data != "" {
				line += " | " + ev.Data
			}
			_, _ = io.WriteString(w, line+"\n")
		}
	}))

	mux.HandleFunc("GET /api/kite/status", auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.kiteClient.SessionStatus(r.Context(), time.Now(), false))
	}))

	mux.HandleFunc("POST /api/kite/doctor", auth(func(w http.ResponseWriter, r *http.Request) {
		parsed, raw, err := s.kiteClient.Doctor(r.Context())
		st := s.kiteClient.SessionStatus(r.Context(), time.Now(), false)
		st.DoctorRaw = raw
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":      false,
				"error":   err.Error(),
				"raw":     raw,
				"parsed":  parsed,
				"session": st,
			})
			return
		}
		st.Connected = true
		st.StatusMessage = "Doctor passed"
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"raw":     raw,
			"parsed":  parsed,
			"session": st,
		})
	}))

	mux.HandleFunc("POST /api/kite/logout", auth(func(w http.ResponseWriter, r *http.Request) {
		if err := s.kiteClient.Logout(r.Context()); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))

	mux.HandleFunc("POST /api/kite/reconcile", auth(func(w http.ResponseWriter, r *http.Request) {
		msg := s.engine.ReconcileMorningPositions(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"message": msg})
	}))

	// WebSocket-to-PTY bridge for `kite auth login`.
	mux.HandleFunc("GET /api/kite/login-ws", func(w http.ResponseWriter, r *http.Request) {
		if !s.verifyToken(extractToken(r)) {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		userID := strings.TrimSpace(r.URL.Query().Get("user_id"))
		s.kiteClient.ServeAuthLoginPTY(conn, userID, func() {
			s.engine.ReconcileMorningPositions(context.Background())
		})
	})

	// Real-time dashboard update notifications WebSocket.
	mux.HandleFunc("GET /api/ws", func(w http.ResponseWriter, r *http.Request) {
		if !s.verifyToken(extractToken(r)) {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		ch, unsub := s.engine.Subscribe()
		defer unsub()

		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		}()

		for {
			select {
			case <-done:
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
					return
				}
			}
		}
	})

	// Full backup export (.tar.gz).
	mux.HandleFunc("GET /api/system/export", auth(func(w http.ResponseWriter, r *http.Request) {
		_ = s.store.Checkpoint()
		filename := fmt.Sprintf("kite-edge-backup-%s.tar.gz", time.Now().Format("20060102-150405"))
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		if err := store.ExportDataDir(s.paths.DataDir, w); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))

	// Full backup import/restore (.tar.gz).
	mux.HandleFunc("POST /api/system/import", auth(func(w http.ResponseWriter, r *http.Request) {
		s.engine.StopLoop()
		var reader io.Reader
		ct := strings.ToLower(r.Header.Get("Content-Type"))
		if strings.HasPrefix(ct, "multipart/form-data") {
			if err := r.ParseMultipartForm(200 * 1024 * 1024); err != nil {
				writeJSONError(w, http.StatusBadRequest, "Failed to parse backup upload.")
				return
			}
			f, _, err := r.FormFile("backup")
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "Missing 'backup' .tar.gz file field.")
				return
			}
			defer f.Close()
			reader = f
		} else {
			reader = io.LimitReader(r.Body, 200*1024*1024)
		}
		tmpFile, err := os.CreateTemp(s.paths.DataDir, "restore-*.tar.gz")
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		tmpPath := tmpFile.Name()
		defer os.Remove(tmpPath)
		if _, err := io.Copy(tmpFile, reader); err != nil {
			_ = tmpFile.Close()
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		_ = tmpFile.Close()

		rf, err := os.Open(tmpPath)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer rf.Close()
		if err := store.ImportDataDir(s.paths.DataDir, rf); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		_ = s.cfgMgr.Load()
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"message": "Backup restored into data directory. Refresh or restart kite-edge to reload all SQLite tables.",
		})
	}))

	// Embedded React PWA SPA catch-all.
	spa := spaHandler(s.staticFS)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSONError(w, http.StatusNotFound, "API endpoint not found")
			return
		}
		spa.ServeHTTP(w, r)
	})

	return corsMiddleware(mux)
}

func (s *Server) verifyToken(token string) bool {
	if s.pin == "" {
		return true
	}
	return token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.pin)) == 1
}

func extractToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	if q := strings.TrimSpace(r.URL.Query().Get("token")); q != "" {
		return q
	}
	return ""
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func spaHandler(staticFS fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(staticFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleanPath := strings.TrimPrefix(filepath.ToSlash(filepath.Clean("/"+r.URL.Path)), "/")
		if cleanPath == "" {
			cleanPath = "index.html"
		}
		if info, err := fs.Stat(staticFS, cleanPath); err == nil && !info.IsDir() {
			if strings.HasPrefix(cleanPath, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			fileServer.ServeHTTP(w, r)
			return
		}
		raw, err := fs.ReadFile(staticFS, "index.html")
		if err != nil {
			http.Error(w, "embedded web UI missing", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(raw)
	})
}
