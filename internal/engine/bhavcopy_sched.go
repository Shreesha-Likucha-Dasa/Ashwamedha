package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/feed"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

const (
	bhavcopySyncFlagKey   = "bhavcopy_sync_status"
	bhavcopyRetryDelay    = 60 * time.Minute
	bhavcopyMaxDailyTries = 2 // 1 initial + 1 retry later in evening
)

// ErrBhavcopySyncBusy is returned when a sync is already running (mapped to HTTP 409).
var ErrBhavcopySyncBusy = errors.New("bhavcopy sync is already in progress")

// BhavcopySchedulerState persists sync outcome and daily retry budgeting in SQLite flags.
type BhavcopySchedulerState struct {
	LastSyncAt      string `json:"last_sync_at,omitempty"`
	LatestDate      string `json:"latest_date,omitempty"`
	FileCount       int    `json:"file_count,omitempty"`
	LastResult      string `json:"last_result,omitempty"`
	SkippedCorrupt  int    `json:"skipped_corrupt,omitempty"`
	LastError       string `json:"last_error,omitempty"`
	LastAttemptDate string `json:"last_attempt_date,omitempty"`
	SyncedTodayDate string `json:"synced_today_date,omitempty"`
	AttemptCount    int    `json:"attempt_count,omitempty"`
	NextRetryAt     string `json:"next_retry_at,omitempty"`
}

// ShouldRunBhavcopyAutoSync decides deterministically whether post-market auto-sync should fire now.
// Enforces: enabled, trading day (no weekends/NSE holidays), outside 09:15-15:45 IST,
// >= bhavcopy_sync_hhmm, not already synced today, and at most 1 retry (+60m).
func ShouldRunBhavcopyAutoSync(now time.Time, cfg models.Settings, st BhavcopySchedulerState) (due bool, isRetry bool) {
	if !cfg.BhavcopyAutoSync {
		return false, false
	}
	if !risk.IsTradingDay(now) {
		return false, false
	}
	if IsWithinMarketHoursIST(now) {
		return false, false
	}
	targetMins := parseHHMM(cfg.BhavcopySyncHHMM, 19*60)
	if clock.MinutesOfDayIST(now) < targetMins {
		return false, false
	}
	today := clock.TradingDateIST(now)
	if st.SyncedTodayDate == today {
		return false, false
	}
	if st.LastAttemptDate != today {
		return true, false
	}
	if st.AttemptCount >= bhavcopyMaxDailyTries {
		return false, false
	}
	if st.NextRetryAt != "" {
		if retryAt, err := time.Parse(time.RFC3339, st.NextRetryAt); err == nil && now.Before(retryAt) {
			return false, false
		}
	}
	return true, true
}

func nextAutoSyncLabel(now time.Time, cfg models.Settings, st BhavcopySchedulerState) string {
	if !cfg.BhavcopyAutoSync {
		return "Off"
	}
	hhmm := strings.TrimSpace(cfg.BhavcopySyncHHMM)
	if hhmm == "" {
		hhmm = "19:00"
	}
	targetMins := parseHHMM(hhmm, 19*60)
	ist := now.In(clock.IST)
	today := clock.TradingDateIST(ist)
	if risk.IsTradingDay(ist) && st.SyncedTodayDate != today {
		if st.LastAttemptDate == today && st.AttemptCount < bhavcopyMaxDailyTries && st.NextRetryAt != "" {
			if retryAt, err := time.Parse(time.RFC3339, st.NextRetryAt); err == nil {
				return fmt.Sprintf("Today %s IST (retry)", retryAt.In(clock.IST).Format("15:04"))
			}
		}
		if st.LastAttemptDate != today && clock.MinutesOfDayIST(ist) <= targetMins {
			return fmt.Sprintf("Today %s IST", hhmm)
		}
		if st.LastAttemptDate != today {
			return fmt.Sprintf("Today %s IST (pending)", hhmm)
		}
	}
	next := time.Date(ist.Year(), ist.Month(), ist.Day(), 0, 0, 0, 0, clock.IST).AddDate(0, 0, 1)
	for i := 0; i < 10; i++ {
		if risk.IsTradingDay(next) {
			return fmt.Sprintf("%s %s IST", next.Format("02 Jan"), hhmm)
		}
		next = next.AddDate(0, 0, 1)
	}
	return hhmm + " IST"
}

// SetBhavcopySyncClient overrides HTTP client, polite inter-day delay, and F&O ban URL (used in offline tests).
func (e *Engine) SetBhavcopySyncClient(client *http.Client, delay time.Duration, banURL string) {
	e.bhavMu.Lock()
	e.bhavHTTPClient = client
	e.bhavSyncDelay = delay
	e.bhavSyncDelaySet = true
	e.bhavBanURL = banURL
	e.bhavMu.Unlock()
}

func (e *Engine) loadBhavcopyState() {
	e.mu.RLock()
	st := e.store
	e.mu.RUnlock()
	if st == nil {
		return
	}
	raw, ok, err := st.GetFlag(bhavcopySyncFlagKey)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return
	}
	var parsed BhavcopySchedulerState
	if json.Unmarshal([]byte(raw), &parsed) == nil {
		e.bhavMu.Lock()
		e.bhavState = parsed
		e.bhavMu.Unlock()
	}
}

func (e *Engine) saveBhavcopyStateLocked(bs BhavcopySchedulerState) {
	e.bhavState = bs
	if raw, err := json.Marshal(bs); err == nil {
		e.mu.RLock()
		st := e.store
		e.mu.RUnlock()
		if st != nil {
			_ = st.SetFlag(bhavcopySyncFlagKey, string(raw), e.realClk.Now())
		}
	}
}

// BhavcopyStatus returns current local archive health plus persisted auto/manual sync status.
func (e *Engine) BhavcopyStatus() models.BhavcopyStatus {
	cfg := e.cfgMgr.Get()
	dir := feed.DetectBhavcopyDirWithData(cfg.BhavcopyDir, e.paths.DataDir)
	if dir == "" {
		dir = feed.DefaultBhavcopyTargetDir(cfg.BhavcopyDir, e.paths.DataDir)
	}
	info := feed.InspectBhavcopyDir(dir)

	e.bhavMu.Lock()
	inProg := e.bhavSyncInProgress
	bs := e.bhavState
	e.bhavMu.Unlock()

	info.InProgress = inProg
	info.AutoSyncEnabled = cfg.BhavcopyAutoSync
	info.AutoSyncHHMM = cfg.BhavcopySyncHHMM
	info.NextAutoSyncIST = nextAutoSyncLabel(e.realClk.Now(), cfg, bs)
	info.LastSyncAt = bs.LastSyncAt
	info.LastResult = bs.LastResult
	info.LastError = bs.LastError
	if info.SkippedCorrupt == 0 && bs.SkippedCorrupt > 0 {
		info.SkippedCorrupt = bs.SkippedCorrupt
	}
	return info
}

// StartBhavcopySync validates options, guards against concurrent runs (ErrBhavcopySyncBusy),
// and launches an atomic background sync with bounded timeout.
func (e *Engine) StartBhavcopySync(req models.BhavcopySyncRequest) (models.BhavcopyStatus, error) {
	cfg := e.cfgMgr.Get()
	now := e.realClk.Now().In(clock.IST)
	today := now.Format("2006-01-02")

	fromDate := strings.TrimSpace(req.FromDate)
	toDate := strings.TrimSpace(req.ToDate)
	if fromDate == "" && toDate == "" {
		lb := req.LookbackDays
		if lb <= 0 {
			lb = cfg.BhavcopySyncLookbackDays
		}
		if lb < 1 || lb > 365 {
			return models.BhavcopyStatus{}, fmt.Errorf("lookback_days must be between 1 and 365")
		}
		toDate = today
		fromDate = now.AddDate(0, 0, -(lb - 1)).Format("2006-01-02")
	} else {
		if fromDate == "" {
			fromDate = toDate
		}
		if toDate == "" {
			toDate = today
		}
		fT, err := time.Parse("2006-01-02", fromDate)
		if err != nil {
			return models.BhavcopyStatus{}, fmt.Errorf("invalid from_date %q (expected YYYY-MM-DD)", fromDate)
		}
		tT, err := time.Parse("2006-01-02", toDate)
		if err != nil {
			return models.BhavcopyStatus{}, fmt.Errorf("invalid to_date %q (expected YYYY-MM-DD)", toDate)
		}
		if tT.Before(fT) {
			return models.BhavcopyStatus{}, fmt.Errorf("to_date %s precedes from_date %s", toDate, fromDate)
		}
	}

	syncBan := cfg.BhavcopySyncFOBan
	if req.SyncFOBan != nil {
		syncBan = *req.SyncFOBan
	}

	targetDir := feed.DefaultBhavcopyTargetDir(cfg.BhavcopyDir, e.paths.DataDir)
	return e.launchBhavcopySync(targetDir, fromDate, toDate, req.Force, syncBan, cfg.BhavcopySyncURLTemplate, false, now)
}

func (e *Engine) launchBhavcopySync(targetDir, fromDate, toDate string, force, syncBan bool, urlTmpl string, isAuto bool, triggeredAt time.Time) (models.BhavcopyStatus, error) {
	e.bhavMu.Lock()
	if e.bhavSyncInProgress {
		e.bhavMu.Unlock()
		return e.BhavcopyStatus(), ErrBhavcopySyncBusy
	}
	e.bhavSyncInProgress = true
	client := e.bhavHTTPClient
	delay := e.bhavSyncDelay
	delaySet := e.bhavSyncDelaySet
	banURL := e.bhavBanURL
	if isAuto {
		today := clock.TradingDateIST(triggeredAt)
		if e.bhavState.LastAttemptDate != today {
			e.bhavState.LastAttemptDate = today
			e.bhavState.AttemptCount = 1
		} else {
			e.bhavState.AttemptCount++
		}
		e.bhavState.NextRetryAt = ""
		e.saveBhavcopyStateLocked(e.bhavState)
	}
	e.bhavMu.Unlock()

	if !delaySet {
		delay = 2500 * time.Millisecond
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()

		res, err := feed.SyncBhavcopy(ctx, feed.BhavcopySyncOptions{
			TargetDir:    targetDir,
			FromDate:     fromDate,
			ToDate:       toDate,
			URLTemplate:  urlTmpl,
			FOBanURL:     banURL,
			Force:        force,
			SyncFOBan:    syncBan,
			InterDelay:   delay,
			HTTPClient:   client,
			SkipHolidays: true,
		})
		insp := feed.InspectBhavcopyDir(targetDir)
		doneAt := e.realClk.Now().In(clock.IST)
		today := clock.TradingDateIST(triggeredAt)

		e.bhavMu.Lock()
		bs := e.bhavState
		bs.LastSyncAt = doneAt.Format(time.RFC3339)
		bs.LatestDate = insp.LatestDate
		bs.FileCount = insp.FileCount
		bs.SkippedCorrupt = res.Rejected
		if err != nil {
			bs.LastError = err.Error()
			bs.LastResult = "error"
		} else {
			bs.LastResult = res.Summary
			bs.LastError = res.LastError
			if toDate >= today && res.TodayPublished {
				bs.SyncedTodayDate = today
				bs.NextRetryAt = ""
			} else if isAuto && toDate >= today && !res.TodayPublished && bs.AttemptCount < bhavcopyMaxDailyTries {
				bs.NextRetryAt = doneAt.Add(bhavcopyRetryDelay).Format(time.RFC3339)
			}
		}
		e.saveBhavcopyStateLocked(bs)
		e.bhavSyncInProgress = false
		e.bhavMu.Unlock()

		level := "INFO"
		msg := fmt.Sprintf("Bhavcopy sync complete (%s → %s): %s", fromDate, toDate, res.Summary)
		if err != nil {
			level = "WARN"
			msg = fmt.Sprintf("Bhavcopy sync failed (%s → %s): %v", fromDate, toDate, err)
		} else if res.Rejected > 0 || res.Failed > 0 || res.FOBanError != "" {
			level = "WARN"
		}
		e.mu.Lock()
		e.emitEventLocked(level, "DATA", msg, targetDir)
		e.mu.Unlock()
		e.broadcastState()
	}()

	return e.BhavcopyStatus(), nil
}

func (e *Engine) maybeAutoSyncBhavcopy(now time.Time) {
	cfg := e.cfgMgr.Get()
	e.bhavMu.Lock()
	if e.bhavSyncInProgress {
		e.bhavMu.Unlock()
		return
	}
	bs := e.bhavState
	e.bhavMu.Unlock()

	due, _ := ShouldRunBhavcopyAutoSync(now, cfg, bs)
	if !due {
		return
	}
	ist := now.In(clock.IST)
	lb := max(1, cfg.BhavcopySyncLookbackDays)
	toDate := ist.Format("2006-01-02")
	fromDate := ist.AddDate(0, 0, -(lb - 1)).Format("2006-01-02")
	targetDir := feed.DefaultBhavcopyTargetDir(cfg.BhavcopyDir, e.paths.DataDir)
	_, _ = e.launchBhavcopySync(targetDir, fromDate, toDate, false, cfg.BhavcopySyncFOBan, cfg.BhavcopySyncURLTemplate, true, ist)
}

// mergeRuntimeFOBan merges today's synced/historical fo_ban_history.csv symbols into a copy of cfg.FnOBanList
// (checks both <bhavcopy_dir>/fo_ban_history.csv and parent repo's fo_ban_history.csv without mutating settings.json).
func (e *Engine) mergeRuntimeFOBan(cfg models.Settings, now time.Time) models.Settings {
	dir := feed.DetectBhavcopyDirWithData(cfg.BhavcopyDir, e.paths.DataDir)
	if dir == "" {
		dir = feed.DefaultBhavcopyTargetDir(cfg.BhavcopyDir, e.paths.DataDir)
	}
	histPath := filepath.Join(dir, "fo_ban_history.csv")
	parentPath := filepath.Join(filepath.Dir(filepath.Clean(dir)), "fo_ban_history.csv")
	var latestMod time.Time
	found := false
	for _, p := range []string{histPath, parentPath} {
		if info, err := os.Stat(p); err == nil {
			found = true
			if info.ModTime().After(latestMod) {
				latestMod = info.ModTime()
			}
		}
	}
	if !found {
		return cfg
	}

	e.bhavMu.Lock()
	if e.banCachePath != dir || !e.banCacheMod.Equal(latestMod) {
		e.banCacheMap = feed.LoadFOBanHistoryMerged(dir)
		e.banCachePath = dir
		e.banCacheMod = latestMod
	}
	dayBans := e.banCacheMap[clock.TradingDateIST(now)]
	e.bhavMu.Unlock()

	if len(dayBans) == 0 {
		return cfg
	}
	merged := make(map[string]bool, len(cfg.FnOBanList)+len(dayBans))
	for _, s := range cfg.FnOBanList {
		if u := strings.ToUpper(strings.TrimSpace(s)); u != "" {
			merged[u] = true
		}
	}
	for s := range dayBans {
		merged[s] = true
	}
	list := make([]string, 0, len(merged))
	for s := range merged {
		list = append(list, s)
	}
	sort.Strings(list)
	cfg.FnOBanList = list
	return cfg
}
