package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"kite-edge/internal/models"
)

// Paths holds all paths nested strictly inside DataDir for single-directory portability.
type Paths struct {
	DataDir      string
	DBPath       string
	KiteConfig   string
	SettingsPath string
	RegimePath   string
	KillLockPath string
	PinPath      string
	TSNetDir     string
	ReportsDir   string
	CandlesDir   string
	CACertsPath  string
}

func ResolvePaths(dataDir string) (Paths, error) {
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return Paths{}, err
	}
	p := Paths{
		DataDir:      abs,
		DBPath:       filepath.Join(abs, "trader.db"),
		KiteConfig:   filepath.Join(abs, "kite_config.json"),
		SettingsPath: filepath.Join(abs, "settings.json"),
		RegimePath:   filepath.Join(abs, "regime.json"),
		KillLockPath: filepath.Join(abs, ".kill_switch_tripped"),
		PinPath:      filepath.Join(abs, "access_pin"),
		TSNetDir:     filepath.Join(abs, "tsnet"),
		ReportsDir:   filepath.Join(abs, "reports"),
		CandlesDir:   filepath.Join(abs, "candles_cache"),
		CACertsPath:  filepath.Join(abs, "cacerts.pem"),
	}
	for _, dir := range []string{p.DataDir, p.TSNetDir, p.ReportsDir, p.CandlesDir} {
		perm := os.FileMode(0o755)
		if dir == p.TSNetDir {
			perm = 0o700
		}
		if err := os.MkdirAll(dir, perm); err != nil {
			return Paths{}, fmt.Errorf("create dir %s: %w", dir, err)
		}
	}
	return p, nil
}

// DefaultSettings returns conservative Dry-Run-first defaults for Nifty options.
func DefaultSettings() models.Settings {
	return models.Settings{
		AllowLive:         false,
		DefaultMode:       models.ModeLiveDry,
		DefaultProduct:    models.ProductMIS,
		SelectionMode:     models.SelectAutoAI,
		ManualStrategy:    models.StrategyS0,
		Underlying:         "NIFTY",
		LotSize:            65,
		BaseLots:           1,
		MaxLots:            4,
		MaxDailyLossINR:    5000,
		MaxDailyOrders:     24,
		SlippagePts:        0.5,
		ExpiryMode:         "auto_roll",
		LegStopLossPct:     0.28,
		CombinedTargetPct:  0.45,
		CombinedStopPct:    0.35,
		S2TimeStopMin:      90,
		S2TrailActivatePct: 0.20,
		S2TrailLockPct:     0.55,
		S2CombinedStopPct:  0.22,
		S1WingSteps:        4,
		S3ShortOffsetSteps: 1,
		S3HedgeOffsetSteps: 3,
		NRMLMinDTEExit:     1,
		IntradayExitHHMM:   "15:15",
		AIScanIntervalMin:  20,
		AIProvider:         "gemini",
		AIMode:             models.AIModeMock,
		GeminiModel:        "gemini-2.5-flash",
		ClaudeModel:        "claude-sonnet-4-20250514",
		FnOBanList:              []string{},
		MarginCapitalINR:        200000,
		ReentryCooldownMin:      15,
		MaxEntriesPerDay:        2,
		ReplayAutoUnlockNextDay: true,
	}
}

// Manager safely reads and persists settings.json.
type Manager struct {
	mu       sync.RWMutex
	paths    Paths
	settings models.Settings
}

func NewManager(paths Paths) (*Manager, error) {
	m := &Manager{
		paths:    paths,
		settings: DefaultSettings(),
	}
	if err := m.Load(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manager) Load() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, err := os.ReadFile(m.paths.SettingsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return m.saveLocked()
		}
		return err
	}
	s := DefaultSettings()
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	sanitize(&s)
	m.settings = s
	return nil
}

func sanitize(s *models.Settings) {
	if s.LotSize <= 0 {
		s.LotSize = 65
	}
	if s.ReentryCooldownMin < 0 {
		s.ReentryCooldownMin = 0
	}
	if s.MaxEntriesPerDay <= 0 {
		s.MaxEntriesPerDay = 2
	}
	if s.MaxEntriesPerDay > 20 {
		s.MaxEntriesPerDay = 20
	}
	if s.BaseLots <= 0 {
		s.BaseLots = 1
	}
	if s.MaxLots < s.BaseLots {
		s.MaxLots = s.BaseLots
	}
	if s.MaxLots > 50 {
		s.MaxLots = 50
	}
	if s.MaxDailyLossINR <= 0 {
		s.MaxDailyLossINR = 5000
	}
	if s.MaxDailyOrders <= 0 {
		s.MaxDailyOrders = 24
	}
	if s.SlippagePts < 0 {
		s.SlippagePts = 0
	}
	if s.LegStopLossPct <= 0 || s.LegStopLossPct > 2 {
		s.LegStopLossPct = 0.28
	}
	if s.CombinedTargetPct <= 0 || s.CombinedTargetPct > 2 {
		s.CombinedTargetPct = 0.45
	}
	if s.CombinedStopPct <= 0 || s.CombinedStopPct > 2 {
		s.CombinedStopPct = 0.35
	}
	if s.ExpiryMode != "auto_roll" && s.ExpiryMode != "nearest" && s.ExpiryMode != "next" {
		s.ExpiryMode = "auto_roll"
	}
	if s.S2TimeStopMin < 5 || s.S2TimeStopMin > 360 {
		s.S2TimeStopMin = 90
	}
	if s.S2TrailActivatePct <= 0 || s.S2TrailActivatePct > 5 {
		s.S2TrailActivatePct = 0.20
	}
	if s.S2TrailLockPct <= 0 || s.S2TrailLockPct > 1 {
		s.S2TrailLockPct = 0.55
	}
	if s.S2CombinedStopPct <= 0 || s.S2CombinedStopPct > 1 {
		s.S2CombinedStopPct = 0.22
	}
	if s.S1WingSteps < 1 || s.S1WingSteps > 12 {
		s.S1WingSteps = 4
	}
	if s.S3ShortOffsetSteps < 0 || s.S3ShortOffsetSteps > 8 {
		s.S3ShortOffsetSteps = 1
	}
	if s.S3HedgeOffsetSteps <= s.S3ShortOffsetSteps || s.S3HedgeOffsetSteps > 12 {
		s.S3HedgeOffsetSteps = s.S3ShortOffsetSteps + 2
	}
	if s.AIScanIntervalMin < 5 {
		s.AIScanIntervalMin = 15
	}
	if s.IntradayExitHHMM == "" {
		s.IntradayExitHHMM = "15:15"
	}
	if s.AIProvider != "gemini" && s.AIProvider != "claude" {
		s.AIProvider = "gemini"
	}
	if s.AIMode != models.AIModeLive && s.AIMode != models.AIModeMock {
		s.AIMode = models.AIModeMock
	}
	if s.GeminiModel == "" {
		s.GeminiModel = "gemini-2.5-flash"
	}
	if s.ClaudeModel == "" {
		s.ClaudeModel = "claude-sonnet-4-20250514"
	}
	if s.Underlying == "" {
		s.Underlying = "NIFTY"
	}
	if s.SelectionMode != models.SelectAutoAI && s.SelectionMode != models.SelectManual {
		s.SelectionMode = models.SelectAutoAI
	}
	if s.DefaultProduct != models.ProductMIS && s.DefaultProduct != models.ProductNRML {
		s.DefaultProduct = models.ProductMIS
	}
	if s.DefaultMode != models.ModeLiveDry && s.DefaultMode != models.ModeReplay && s.DefaultMode != models.ModeStress {
		s.DefaultMode = models.ModeLiveDry
	}
	if s.ManualStrategy != models.StrategyS0 && s.ManualStrategy != models.StrategyS1 && s.ManualStrategy != models.StrategyS2 && s.ManualStrategy != models.StrategyS3 {
		s.ManualStrategy = models.StrategyS0
	}
	if s.MarginCapitalINR <= 0 {
		s.MarginCapitalINR = 200000
	}
}

func (m *Manager) Get() models.Settings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cp := m.settings
	if m.settings.FnOBanList != nil {
		cp.FnOBanList = append([]string(nil), m.settings.FnOBanList...)
	}
	return cp
}

// Redacted returns settings with API keys masked for safe browser display.
func (m *Manager) Redacted() models.Settings {
	s := m.Get()
	s.GeminiAPIKey = maskKey(s.GeminiAPIKey)
	s.ClaudeAPIKey = maskKey(s.ClaudeAPIKey)
	return s
}

func maskKey(k string) string {
	k = strings.TrimSpace(k)
	if k == "" {
		return ""
	}
	if len(k) <= 8 {
		return "••••"
	}
	return k[:4] + "••••" + k[len(k)-4:]
}

func (m *Manager) Update(next models.Settings) (models.Settings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Preserve existing secrets if frontend sends masked placeholders.
	if strings.Contains(next.GeminiAPIKey, "••••") {
		next.GeminiAPIKey = m.settings.GeminiAPIKey
	}
	if strings.Contains(next.ClaudeAPIKey, "••••") {
		next.ClaudeAPIKey = m.settings.ClaudeAPIKey
	}
	sanitize(&next)
	m.settings = next
	if err := m.saveLocked(); err != nil {
		return m.settings, err
	}
	return m.settings, nil
}

func (m *Manager) saveLocked() error {
	raw, err := json.MarshalIndent(m.settings, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.paths.SettingsPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.paths.SettingsPath)
}

// LoadOrGeneratePin loads access PIN/token from env KITEEDGE_PIN, <data_dir>/access_pin, or creates a 6-digit PIN + token.
func LoadOrGeneratePin(paths Paths) (string, error) {
	if envPin := strings.TrimSpace(os.Getenv("KITEEDGE_PIN")); envPin != "" {
		return envPin, nil
	}
	if raw, err := os.ReadFile(paths.PinPath); err == nil {
		if v := strings.TrimSpace(string(raw)); v != "" {
			return v, nil
		}
	}
	// Generate a memorable 6-digit numeric PIN for easy phone entry.
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		buf := make([]byte, 8)
		_, _ = rand.Read(buf)
		return hex.EncodeToString(buf), nil
	}
	pin := fmt.Sprintf("%06d", 100000+n.Int64())
	if err := os.WriteFile(paths.PinPath, []byte(pin+"\n"), 0o600); err != nil {
		return "", err
	}
	return pin, nil
}

func SavePin(paths Paths, pin string) error {
	pin = strings.TrimSpace(pin)
	if len(pin) < 4 {
		return fmt.Errorf("access PIN must be at least 4 characters")
	}
	return os.WriteFile(paths.PinPath, []byte(pin+"\n"), 0o600)
}
