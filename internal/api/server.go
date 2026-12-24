package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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

const (
	pinMaxAttempts = 5
	pinLockoutDur  = 15 * time.Minute
)

type ipAttemptState struct {
	fails       int
	lockedUntil time.Time
}

// isAllowedOrigin restricts WebSocket and CORS origins strictly to same-host, loopback, or .ts.net.
func isAllowedOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	oHost := strings.ToLower(u.Hostname())
	reqHost := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(reqHost); err == nil {
		reqHost = h
	}
	if oHost == reqHost {
		return true
	}
	if oHost == "localhost" || oHost == "127.0.0.1" || oHost == "::1" {
		return true
	}
	if strings.HasSuffix(oHost, ".ts.net") {
		return true
	}
	return false
}

var wsUpgrader = websocket.Upgrader{
	CheckOrigin: isAllowedOrigin,
}

// Server mounts all REST & WebSocket endpoints plus the embedded React PWA.
type Server struct {
	mu         sync.RWMutex
	paths      config.Paths
	cfgMgr     *config.Manager
	store      *store.Store
	kiteClient *kite.Client
	engine     *engine.Engine
	pin        string
	staticFS   fs.FS

	authMu      sync.Mutex
	authAttempt map[string]*ipAttemptState
	nowFn       func() time.Time
}

func NewServer(paths config.Paths, cfgMgr *config.Manager, st *store.Store, kc *kite.Client, eng *engine.Engine, pin string, staticFS fs.FS) *Server {
	return &Server{
		paths:       paths,
		cfgMgr:      cfgMgr,
		store:       st,
		kiteClient:  kc,
		engine:      eng,
		pin:         pin,
		staticFS:    staticFS,
		authAttempt: make(map[string]*ipAttemptState),
		nowFn:       time.Now,
	}
}

func (s *Server) getPin() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.pin
}

func (s *Server) setPin(pin string) {
	s.mu.Lock()
	s.pin = strings.TrimSpace(pin)
	s.mu.Unlock()
}

func (s *Server) getStore() *store.Store {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.store
}

func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func (s *Server) checkPinLockout(ip string) (locked bool, retryAfterSec int) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	st, ok := s.authAttempt[ip]
	if !ok {
		return false, 0
	}
	now := s.nowFn()
	if !st.lockedUntil.IsZero() {
		if now.Before(st.lockedUntil) {
			return true, int(st.lockedUntil.Sub(now).Seconds()) + 1
		}
		// Lockout elapsed — reset cleanly.
		st.fails = 0
		st.lockedUntil = time.Time{}
	}
	return false, 0
}

func (s *Server) recordPinResult(ip string, ok bool) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if ok {
		delete(s.authAttempt, ip)
		return
	}
	st := s.authAttempt[ip]
	if st == nil {
		st = &ipAttemptState{}
		s.authAttempt[ip] = st
	}
	st.fails++
	if st.fails >= pinMaxAttempts {
		st.lockedUntil = s.nowFn().Add(pinLockoutDur)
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
		ip := s.clientIP(r)
		if locked, retrySec := s.checkPinLockout(ip); locked {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeJSONError(w, http.StatusTooManyRequests, fmt.Sprintf("Too many failed PIN attempts. Locked out for %d minutes.", max(1, retrySec/60)))
			return
		}
		var body struct {
			Pin string `json:"pin"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
		candidate := strings.TrimSpace(body.Pin)
		if candidate == "" {
			candidate = extractToken(r)
		}
		if s.verifyToken(candidate) {
			s.recordPinResult(ip, true)
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		s.recordPinResult(ip, false)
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

	mux.HandleFunc("GET /api/scanner", auth(func(w http.ResponseWriter, r *http.Request) {
		st := s.engine.State(r.Context(), false)
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled":    st.ScannerEnabled,
			"candidates": st.ScannerCandidates,
		})
	}))

	mux.HandleFunc("POST /api/scanner/run", auth(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		cands := s.engine.RunScanner(ctx)
		writeJSON(w, http.StatusOK, map[string]any{
			"candidates": cands,
		})
	}))

	mux.HandleFunc("GET /api/phoenix", auth(func(w http.ResponseWriter, r *http.Request) {
		mode := models.ExecutionMode(strings.TrimSpace(r.URL.Query().Get("mode")))
		if mode == "" {
			mode = s.engine.State(r.Context(), false).Mode
		}
		list, err := s.getStore().ListPhoenixCyclesByMode(mode)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, list)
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

	mux.HandleFunc("GET /api/bhavcopy/status", auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.engine.BhavcopyStatus())
	}))

	mux.HandleFunc("POST /api/bhavcopy/sync", auth(func(w http.ResponseWriter, r *http.Request) {
		var req models.BhavcopySyncRequest
		if r.Body != nil {
			if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil && err != io.EOF {
				writeJSONError(w, http.StatusBadRequest, "Invalid sync request JSON.")
				return
			}
		}
		st, err := s.engine.StartBhavcopySync(req)
		if err != nil {
			if err == engine.ErrBhavcopySyncBusy {
				writeJSON(w, http.StatusConflict, map[string]any{
					"error":  err.Error(),
					"status": st,
				})
				return
			}
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"ok":      true,
			"started": true,
			"status":  st,
		})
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

	mux.HandleFunc("POST /api/settings/preset", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Preset string `json:"preset"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid preset JSON.")
			return
		}
		prev := s.cfgMgr.Get()
		var next models.Settings
		switch strings.TrimSpace(body.Preset) {
		case "default", "preset_b_12_5l":
			next = config.ApplyPresetB(prev)
		default:
			writeJSONError(w, http.StatusBadRequest, "Unknown preset. Supported: default, preset_b_12_5l.")
			return
		}
		updated, err := s.cfgMgr.Update(next)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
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
			ReplayScope     string                `json:"replay_scope"`
			ReplaySource    string                `json:"replay_source"`
			Symbols         []string              `json:"symbols"`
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
			scope := strings.TrimSpace(body.ReplayScope)
			if scope == "" {
				if body.CSVPath != "" {
					scope = "single"
				} else {
					scope = "universe"
				}
			}
			if err := s.engine.StartReplayWithSource(r.Context(), fromDate, toDate, body.Speed, body.AIMode, candles, body.ResetKillSwitch, scope, body.Symbols, body.ReplaySource); err != nil {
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
			Scope string `json:"scope"`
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
			Action string `json:"action"`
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

	mux.HandleFunc("POST /api/live/check", auth(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		err := s.engine.CheckNow(ctx)
		st := s.engine.State(r.Context(), false)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":    false,
				"error": err.Error(),
				"state": st,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"state": st,
		})
	}))

	mux.HandleFunc("POST /api/strategy/control", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			SelectionMode  models.SelectionMode `json:"selection_mode"`
			ManualStrategy models.StrategyID    `json:"manual_strategy"`
			Product        models.ProductType   `json:"product"`
			ExpiryMode     string               `json:"expiry_mode"`
			ScannerEnabled *bool                `json:"scanner_enabled"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid strategy payload.")
			return
		}
		cfg := s.cfgMgr.Get()
		changed := false
		if body.ExpiryMode == "auto_roll" || body.ExpiryMode == "nearest" || body.ExpiryMode == "next" {
			cfg.ExpiryMode = body.ExpiryMode
			changed = true
		}
		if body.ScannerEnabled != nil {
			cfg.ScannerEnabled = *body.ScannerEnabled
			changed = true
		}
		if changed {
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
		modeStr := strings.TrimSpace(r.URL.Query().Get("mode"))
		var list []models.RegimeDecision
		var err error
		if modeStr == "live-dry" || modeStr == "replay" || modeStr == "stress" {
			list, err = s.getStore().ListRegimesByMode(models.ExecutionMode(modeStr), 50)
		} else {
			list, err = s.getStore().ListRegimes(50)
		}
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
		stStore := s.getStore()
		var trades []models.ClosedTrade
		var orders []models.OrderRecord
		if modeFilter == "live-dry" || modeFilter == "replay" || modeFilter == "stress" {
			m := models.ExecutionMode(modeFilter)
			trades, _ = stStore.ListClosedTradesByMode(m, 300)
			orders, _ = stStore.ListOrdersByMode(m, 200)
		} else {
			trades, _ = stStore.ListClosedTrades(300)
			orders, _ = stStore.ListOrders(200)
		}
		reports, _ := stStore.ListReports(30)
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
		mode := strings.TrimSpace(q.Get("mode"))
		category := strings.ToUpper(strings.TrimSpace(q.Get("category")))
		level := strings.ToUpper(strings.TrimSpace(q.Get("level")))
		search := strings.TrimSpace(q.Get("q"))
		events, total, err := s.getStore().QueryEventsByMode(mode, limit, offset, category, level, search)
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
		mode := strings.TrimSpace(r.URL.Query().Get("mode"))
		if err := s.getStore().ClearEventsByMode(mode); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))

	mux.HandleFunc("DELETE /api/events", auth(func(w http.ResponseWriter, r *http.Request) {
		mode := strings.TrimSpace(r.URL.Query().Get("mode"))
		if err := s.getStore().ClearEventsByMode(mode); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))

	mux.HandleFunc("GET /api/events/export", auth(func(w http.ResponseWriter, r *http.Request) {
		events, err := s.getStore().ListAllEventsAsc()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		filename := fmt.Sprintf("kite-edge-events-%s.log", time.Now().Format("20060102-150405"))
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		for _, ev := range events {
			line := fmt.Sprintf("%s  [%-8s] [%-5s] [%-11s] %s", clock.FormatIST(ev.Timestamp), ev.Mode, ev.Level, ev.Category, ev.Message)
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
				"ok": false, "error": err.Error(), "raw": raw, "parsed": parsed, "session": st,
			})
			return
		}
		st.Connected = true
		st.StatusMessage = "Doctor passed"
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "raw": raw, "parsed": parsed, "session": st,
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

	mux.HandleFunc("GET /api/system/export", auth(func(w http.ResponseWriter, r *http.Request) {
		_ = s.getStore().Checkpoint()
		filename := fmt.Sprintf("kite-edge-backup-%s.tar.gz", time.Now().Format("20060102-150405"))
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		if err := store.ExportDataDir(s.paths.DataDir, w); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))

	// Safe SQLite backup restore (v2 fix 1D.1):
	// Stop engine -> close store -> remove -wal/-shm -> extract to staging dir -> atomic swap -> reopen -> reload cfg & PIN.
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

		tmpFile, err := os.CreateTemp(filepath.Dir(s.paths.DataDir), "restore-*.tar.gz")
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

		// Extract into staging directory first so a bad archive never corrupts live data.
		stageDir, err := os.MkdirTemp(filepath.Dir(s.paths.DataDir), "kiteedge-stage-*")
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer os.RemoveAll(stageDir)

		rf, err := os.Open(tmpPath)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := store.ImportDataDir(stageDir, rf); err != nil {
			_ = rf.Close()
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		_ = rf.Close()

		// Close SQLite cleanly and purge stale WAL/SHM before swapping files.
		s.mu.Lock()
		oldStore := s.store
		_ = oldStore.Checkpoint()
		_ = oldStore.Close()
		_ = os.Remove(s.paths.DBPath + "-wal")
		_ = os.Remove(s.paths.DBPath + "-shm")

		if err := copyStageToDataDir(stageDir, s.paths.DataDir); err != nil {
			// Attempt recovery reopen of existing store before returning error.
			if reopened, rerr := store.Open(s.paths.DBPath); rerr == nil {
				s.store = reopened
				s.engine.ReplaceStore(reopened)
			}
			s.mu.Unlock()
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to swap restored files: %v", err))
			return
		}
		reopened, err := store.Open(s.paths.DBPath)
		if err != nil {
			s.mu.Unlock()
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Restored files, but failed to reopen SQLite: %v", err))
			return
		}
		s.store = reopened
		s.mu.Unlock()

		_ = s.cfgMgr.Load()
		s.engine.ReplaceStore(reopened)
		// Reload PIN atomically from restored <data-dir>/access_pin!
		if newPin, perr := config.LoadOrGeneratePin(s.paths); perr == nil && newPin != "" {
			s.setPin(newPin)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"message": "Backup restored safely (SQLite closed/reopened, settings & Access PIN reloaded).",
		})
	}))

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

func copyStageToDataDir(stageDir, dataDir string) error {
	return filepath.Walk(stageDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(stageDir, path)
		if err != nil || rel == "." {
			return err
		}
		target := filepath.Join(dataDir, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		tmp := target + ".restore_tmp"
		src, err := os.Open(path)
		if err != nil {
			return err
		}
		defer src.Close()
		perm := info.Mode().Perm()
		if perm == 0 {
			perm = 0o600
		}
		dst, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
		if err != nil {
			return err
		}
		if _, err := io.Copy(dst, src); err != nil {
			_ = dst.Close()
			_ = os.Remove(tmp)
			return err
		}
		if err := dst.Close(); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		return os.Rename(tmp, target)
	})
}

func (s *Server) verifyToken(token string) bool {
	pin := s.getPin()
	if pin == "" {
		return true
	}
	return token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(pin)) == 1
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
		if origin != "" && isAllowedOrigin(r) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		}
		if r.Method == http.MethodOptions {
			if origin != "" && !isAllowedOrigin(r) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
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
