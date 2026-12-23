package models

import "time"

// ExecutionMode selects which MarketFeed drives the engine.
type ExecutionMode string

const (
	ModeLiveDry ExecutionMode = "live-dry"
	ModeReplay  ExecutionMode = "replay"
	ModeStress  ExecutionMode = "stress"
)

// AIMode selects live Gemini/Claude vs zero-cost deterministic mock regime supervisor.
type AIMode string

const (
	AIModeLive AIMode = "live"
	AIModeMock AIMode = "mock"
)

// ProductType maps to Kite Connect margin products.
type ProductType string

const (
	ProductMIS  ProductType = "MIS"
	ProductNRML ProductType = "NRML"
)

// StrategyID enumerates deterministic playbook strategies.
type StrategyID string

const (
	StrategyS0 StrategyID = "S0" // Cash / Stand Aside
	StrategyS1 StrategyID = "S1" // Hedged Iron Fly
	StrategyS2 StrategyID = "S2" // Long Straddle / Volatility Breakout
	StrategyS3 StrategyID = "S3" // Directional Credit/Debit Spread
)

// SelectionMode switches between AI Auto-Regime and Manual Strategy Override.
type SelectionMode string

const (
	SelectAutoAI SelectionMode = "AUTO"
	SelectManual SelectionMode = "MANUAL"
)

// RegimeLabel represents the macro intraday regime classified by the AI supervisor.
type RegimeLabel string

const (
	RegimeRangeBound     RegimeLabel = "RANGE_BOUND"
	RegimeVolExpansion   RegimeLabel = "VOLATILITY_EXPANSION"
	RegimeTrending       RegimeLabel = "TRENDING"
	RegimeNoTradeHazard  RegimeLabel = "NO_TRADE_HAZARD"
)

// StressScenario enumerates built-in deterministic stress tests.
type StressScenario string

const (
	ScenarioFlashCrash  StressScenario = "flash_crash"
	ScenarioVIXSurge    StressScenario = "vix_surge"
	ScenarioWhipsawChop StressScenario = "whipsaw_chop"
	ScenarioAIOutage    StressScenario = "ai_outage"
)

// RegimeDecision is the strict JSON output produced asynchronously by Gemini/Claude (or mock).
type RegimeDecision struct {
	ID              string      `json:"id"`
	Timestamp       time.Time   `json:"timestamp"`
	Provider        string      `json:"provider"` // gemini, claude, mock, fallback
	Model           string      `json:"model"`
	Regime          RegimeLabel `json:"regime"`
	Strategy        StrategyID  `json:"strategy"`
	Direction       string      `json:"direction"`        // NEUTRAL, BULLISH, BEARISH
	Conviction      int         `json:"conviction"`       // 0-100
	RiskMultiplier  float64     `json:"risk_multiplier"`  // 0.0, 0.5, 1.0
	AllowNewEntries bool        `json:"allow_new_entries"`
	Reasoning       string      `json:"reasoning"`
	KeyRisks        []string    `json:"key_risks"`
	Fallback        bool        `json:"fallback"`
	RawError        string      `json:"raw_error,omitempty"`
	LatencyMs       int64       `json:"latency_ms"`
}

// Quote represents a live or simulated option/index market quote with bid/ask depth.
type Quote struct {
	Instrument  string    `json:"instrument"`    // e.g. NSE:NIFTY 50, NFO:NIFTY26DEC24000CE
	Symbol      string    `json:"symbol"`        // tradingsymbol
	Exchange    string    `json:"exchange"`      // NSE, NFO
	LTP         float64   `json:"ltp"`
	Bid         float64   `json:"bid"`
	Ask         float64   `json:"ask"`
	Open        float64   `json:"open"`
	High        float64   `json:"high"`
	Low         float64   `json:"low"`
	Close       float64   `json:"close"`
	Volume      int64     `json:"volume"`
	OI          int64     `json:"oi"`
	IV          float64   `json:"iv,omitempty"`
	Timestamp   time.Time `json:"timestamp"`
}

// Candle is a 1-minute (or other interval) OHLCV bar.
type Candle struct {
	Timestamp time.Time `json:"timestamp"`
	Open      float64   `json:"open"`
	High      float64   `json:"high"`
	Low       float64   `json:"low"`
	Close     float64   `json:"close"`
	Volume    int64     `json:"volume"`
	OI        int64     `json:"oi,omitempty"`
	VIX       float64   `json:"vix,omitempty"`
}

// OptionQuote describes one strike/type in the simulated or live option chain.
type OptionQuote struct {
	Tradingsymbol string  `json:"tradingsymbol"`
	Exchange      string  `json:"exchange"`
	Strike        int     `json:"strike"`
	OptionType    string  `json:"option_type"` // CE, PE
	Expiry        string  `json:"expiry"`      // YYYY-MM-DD
	DTE           int     `json:"dte"`
	LTP           float64 `json:"ltp"`
	Bid           float64 `json:"bid"`
	Ask           float64 `json:"ask"`
	IV            float64 `json:"iv"`
	Delta         float64 `json:"delta"`
	OI            int64   `json:"oi"`
}

// InstrumentInfo describes a supported index or NIFTY 50 F&O stock.
type InstrumentInfo struct {
	Symbol            string  `json:"symbol"`
	DisplayName       string  `json:"display_name"`
	SpotInstrument    string  `json:"spot_instrument"`
	InstrumentToken   string  `json:"instrument_token"`
	Category          string  `json:"category"` // INDEX or STOCK
	DefaultLotSize    int     `json:"default_lot_size"`
	DefaultStrikeStep int     `json:"default_strike_step"`
	FallbackSpot      float64 `json:"fallback_spot"`
}

// MarketSnapshot is a single point-in-time feed snapshot passed to strategies and risk.
type MarketSnapshot struct {
	Timestamp    time.Time                `json:"timestamp"`
	Underlying   string                   `json:"underlying"` // e.g. NIFTY
	Spot         float64                  `json:"spot"`
	SpotOpen     float64                  `json:"spot_open"`
	SpotHigh     float64                  `json:"spot_high"`
	SpotLow      float64                  `json:"spot_low"`
	PrevClose    float64                  `json:"prev_close"`
	VWAP         float64                  `json:"vwap"`
	ORBHigh      float64                  `json:"orb_high"`
	ORBLow       float64                  `json:"orb_low"`
	VIX          float64                  `json:"vix"`
	VIXOpen      float64                  `json:"vix_open"`
	ATR15        float64                  `json:"atr15"`
	Expiry           string                   `json:"expiry"`
	DTE              int                      `json:"dte"`
	LotSize          int                      `json:"lot_size"`
	StrikeStep       int                      `json:"strike_step"`
	IsStock          bool                     `json:"is_stock"`
	Quotes           map[string]OptionQuote   `json:"quotes"` // keyed by tradingsymbol
	Source       string                   `json:"source"` // live-dry, replay, stress:<name>
	StepIndex    int                      `json:"step_index"`
	TotalSteps   int                      `json:"total_steps"`
	SessionLabel     string                   `json:"session_label"`
	DataQuality      string                   `json:"data_quality"` // LIVE_KITE_OPTIONS, LIVE_SPOT_MODEL, KITE_HISTORICAL, LOCAL_FILE, SYNTHETIC_SAMPLE, SYNTHETIC_STRESS
	DataNote         string                   `json:"data_note,omitempty"`
	SimulateAIOutage bool                     `json:"simulate_ai_outage,omitempty"`
}

// OrderIntent is emitted by deterministic strategies or the KillSwitch.
type OrderIntent struct {
	Tag             string      `json:"tag"`
	Strategy        StrategyID  `json:"strategy"`
	GroupID         string      `json:"group_id"`
	Exchange        string      `json:"exchange"`
	Tradingsymbol   string      `json:"tradingsymbol"`
	Strike          int         `json:"strike"`
	OptionType      string      `json:"option_type"` // CE, PE
	Expiry          string      `json:"expiry"`
	TransactionType string      `json:"transaction_type"` // BUY, SELL
	OrderType       string      `json:"order_type"`       // LIMIT, MARKET
	Product         ProductType `json:"product"`
	Quantity        int         `json:"quantity"`
	Lots            int         `json:"lots"`
	LimitPrice      float64     `json:"limit_price"`
	Reason          string      `json:"reason"`
	IsExit          bool        `json:"is_exit"`
	StopLossPct     float64     `json:"stop_loss_pct,omitempty"`
	GTTTriggerPrice float64     `json:"gtt_trigger_price,omitempty"`
}

// OrderRecord tracks every dry-run (or live) order validated through Kite CLI and simulated in SQLite.
type OrderRecord struct {
	ID              string      `json:"id"`
	Tag             string      `json:"tag"`
	Timestamp       time.Time   `json:"timestamp"`
	Mode            ExecutionMode `json:"mode"`
	Strategy        StrategyID  `json:"strategy"`
	GroupID         string      `json:"group_id"`
	Exchange        string      `json:"exchange"`
	Tradingsymbol   string      `json:"tradingsymbol"`
	TransactionType string      `json:"transaction_type"`
	OrderType       string      `json:"order_type"`
	Product         ProductType `json:"product"`
	Quantity        int         `json:"quantity"`
	Lots            int         `json:"lots"`
	RequestedPrice  float64     `json:"requested_price"`
	FillPrice       float64     `json:"fill_price"`
	Charges         float64     `json:"charges"`
	Slippage        float64     `json:"slippage"`
	Status          string      `json:"status"` // DRY_FILLED, REJECTED, LIVE_PLACED, KILLED
	DryRun          bool        `json:"dry_run"`
	Reason          string      `json:"reason"`
	KitePreview     string      `json:"kite_preview,omitempty"`
	GTTPreview      string      `json:"gtt_preview,omitempty"`
	Error           string      `json:"error,omitempty"`
}

// PositionLeg represents one open option leg managed by the engine.
type PositionLeg struct {
	ID              string      `json:"id"`
	GroupID         string      `json:"group_id"`
	Strategy        StrategyID  `json:"strategy"`
	Mode            ExecutionMode `json:"mode"`
	Product         ProductType `json:"product"`
	Exchange        string      `json:"exchange"`
	Tradingsymbol   string      `json:"tradingsymbol"`
	Strike          int         `json:"strike"`
	OptionType      string      `json:"option_type"` // CE, PE
	Expiry          string      `json:"expiry"`
	Side            string      `json:"side"` // BUY, SELL
	Quantity        int         `json:"quantity"`
	Lots            int         `json:"lots"`
	EntryPrice      float64     `json:"entry_price"`
	CurrentPrice    float64     `json:"current_price"`
	PeakPrice       float64     `json:"peak_price"`
	StopLossPrice   float64     `json:"stop_loss_price"`
	GTTTriggerPrice float64     `json:"gtt_trigger_price"`
	ChargesPaid     float64     `json:"charges_paid"`
	UnrealizedPnL   float64     `json:"unrealized_pnl"`
	OpenedAt        time.Time   `json:"opened_at"`
	Status          string      `json:"status"` // OPEN, CLOSED
	ClosedAt        *time.Time  `json:"closed_at,omitempty"`
	ExitPrice       float64     `json:"exit_price,omitempty"`
	RealizedPnL     float64     `json:"realized_pnl,omitempty"`
	ExitReason      string      `json:"exit_reason,omitempty"`
	DryRun          bool        `json:"dry_run"`
	GTTPreview      string      `json:"gtt_preview,omitempty"`
}

// ClosedTrade summarizes a completed leg or multi-leg basket in the journal.
type ClosedTrade struct {
	ID          string        `json:"id"`
	GroupID     string        `json:"group_id"`
	TradingDate string        `json:"trading_date"`
	Mode        ExecutionMode `json:"mode"`
	Strategy    StrategyID    `json:"strategy"`
	Product     ProductType   `json:"product"`
	Symbol      string        `json:"symbol"`
	Side        string        `json:"side"`
	Quantity    int           `json:"quantity"`
	EntryPrice  float64       `json:"entry_price"`
	ExitPrice   float64       `json:"exit_price"`
	GrossPnL    float64       `json:"gross_pnl"`
	Charges     float64       `json:"charges"`
	NetPnL      float64       `json:"net_pnl"`
	OpenedAt    time.Time     `json:"opened_at"`
	ClosedAt    time.Time     `json:"closed_at"`
	ExitReason  string        `json:"exit_reason"`
	AIFiltered  bool          `json:"ai_filtered"`
}

// EquityPoint records a timestamped MTM reading for sparklines and replay charts.
type EquityPoint struct {
	Timestamp     time.Time `json:"timestamp"`
	MTM           float64   `json:"mtm"`
	RealizedPnL   float64   `json:"realized_pnl"`
	UnrealizedPnL float64   `json:"unrealized_pnl"`
	Charges       float64   `json:"charges"`
	Spot          float64   `json:"spot"`
	VIX           float64   `json:"vix"`
	BaselineMTM   float64   `json:"baseline_mtm"`
}

// EngineEvent is streamed to the dashboard and persisted for auditability.
type EngineEvent struct {
	ID        int64     `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	Level     string    `json:"level"`    // INFO, WARN, CRITICAL, AI, ORDER
	Category  string    `json:"category"` // ENGINE, RISK, KILL_SWITCH, AI, ORDER, KITE
	Message   string    `json:"message"`
	Data      string    `json:"data,omitempty"`
}

// AuditReport stores a daily post-market Markdown report.
type AuditReport struct {
	ID          string    `json:"id"`
	TradingDate string    `json:"trading_date"`
	Title       string    `json:"title"`
	Provider    string    `json:"provider"`
	Markdown    string    `json:"markdown"`
	NetPnL      float64   `json:"net_pnl"`
	BaselinePnL float64   `json:"baseline_pnl"`
	TradeCount  int       `json:"trade_count"`
	CreatedAt   time.Time `json:"created_at"`
}

// ChargesBreakdown mirrors Zerodha contract note charges.
type ChargesBreakdown struct {
	Brokerage          float64 `json:"brokerage"`
	STT                float64 `json:"stt"`
	ExchangeTxn        float64 `json:"exchange_txn"`
	SEBI               float64 `json:"sebi"`
	StampDuty          float64 `json:"stamp_duty"`
	GST                float64 `json:"gst"`
	Total              float64 `json:"total"`
	Source             string  `json:"source"` // kite-cli or local-formula
}

// Settings holds user-configurable local parameters persisted in data/settings.json.
type Settings struct {
	AllowLive          bool          `json:"allow_live"`           // Second gate; requires --unsafe-live flag too
	DefaultMode        ExecutionMode `json:"default_mode"`
	DefaultProduct     ProductType   `json:"default_product"`
	SelectionMode      SelectionMode `json:"selection_mode"`
	ManualStrategy     StrategyID    `json:"manual_strategy"`
	Underlying         string        `json:"underlying"`           // NIFTY or BANKNIFTY
	LotSize            int           `json:"lot_size"`
	BaseLots           int           `json:"base_lots"`
	MaxLots            int           `json:"max_lots"`
	MaxDailyLossINR    float64       `json:"max_daily_loss_inr"`
	MaxDailyOrders     int           `json:"max_daily_orders"`
	SlippagePts        float64       `json:"slippage_pts"`
	ExpiryMode         string        `json:"expiry_mode"`          // "auto_roll", "nearest", "next"
	LegStopLossPct     float64       `json:"leg_stop_loss_pct"`    // e.g. 0.28 (28%)
	CombinedTargetPct  float64       `json:"combined_target_pct"`  // e.g. 0.45 (45% of credit)
	CombinedStopPct    float64       `json:"combined_stop_pct"`    // e.g. 0.35 (35% of credit)
	S2TimeStopMin      int           `json:"s2_time_stop_min"`     // e.g. 90
	S2TrailActivatePct float64       `json:"s2_trail_activate_pct"`// e.g. 0.20 (20% gain activates trail)
	S2TrailLockPct     float64       `json:"s2_trail_lock_pct"`    // e.g. 0.55 (protect 55% of peak gain)
	S2CombinedStopPct  float64       `json:"s2_combined_stop_pct"` // e.g. 0.22 (22% of debit)
	S1WingSteps        int           `json:"s1_wing_steps"`        // e.g. 4 steps from ATM
	S3ShortOffsetSteps int           `json:"s3_short_offset_steps"`// e.g. 1 step from ATM
	S3HedgeOffsetSteps int           `json:"s3_hedge_offset_steps"`// e.g. 3 steps from ATM
	NRMLMinDTEExit     int           `json:"nrml_min_dte_exit"`    // exit NRML legs when DTE <= this
	IntradayExitHHMM   string        `json:"intraday_exit_hhmm"`   // default "15:15"
	AIScanIntervalMin  int           `json:"ai_scan_interval_min"` // 15-30
	AIProvider         string        `json:"ai_provider"`          // "gemini" or "claude"
	AIMode             AIMode        `json:"ai_mode"`              // "live" or "mock"
	GeminiAPIKey       string        `json:"gemini_api_key"`
	GeminiModel        string        `json:"gemini_model"`
	ClaudeAPIKey       string        `json:"claude_api_key"`
	ClaudeModel        string        `json:"claude_model"`
	FnOBanList              []string      `json:"fno_ban_list"`
	MarginCapitalINR        float64       `json:"margin_capital_inr"`
	ReentryCooldownMin      int           `json:"reentry_cooldown_min"`
	MaxEntriesPerDay        int           `json:"max_entries_per_day"`
	ReplayAutoUnlockNextDay bool          `json:"replay_auto_unlock_next_day"`
}

// KiteSessionStatus reports session connectivity without leaking secrets.
type KiteSessionStatus struct {
	Connected       bool   `json:"connected"`
	UserID          string `json:"user_id"`
	UserName        string `json:"user_name,omitempty"`
	BinaryFound     bool   `json:"binary_found"`
	BinaryPath      string `json:"binary_path"`
	ConfigPath      string `json:"config_path"`
	TokenPresent    bool   `json:"token_present"`
	StatusMessage   string `json:"status_message"`
	LastCheckedAt   string `json:"last_checked_at"`
	DoctorRaw       string `json:"doctor_raw,omitempty"`
}

// KillSwitchStatus describes the hard daily MTM circuit breaker.
type KillSwitchStatus struct {
	Tripped     bool      `json:"tripped"`
	Reason      string    `json:"reason,omitempty"`
	TrippedAt   time.Time `json:"tripped_at,omitempty"`
	MTMAtTrip   float64   `json:"mtm_at_trip,omitempty"`
	LossLimit   float64   `json:"loss_limit"`
	LockFile    string    `json:"lock_file"`
}

// BenchmarkSummary compares AI-filtered engine vs raw unfiltered S1 baseline.
type BenchmarkSummary struct {
	AIFilteredPnL    float64 `json:"ai_filtered_pnl"`
	RawBaselinePnL   float64 `json:"raw_baseline_pnl"`
	AlphaINR         float64 `json:"alpha_inr"`
	AIFilteredTrades int     `json:"ai_filtered_trades"`
	AIWinRatePct     float64 `json:"ai_win_rate_pct"`
	MaxDrawdownINR   float64 `json:"max_drawdown_inr"`
	TotalChargesINR  float64 `json:"total_charges_inr"`
}

// SystemHostMetrics reports phone/laptop host health (EdgeDeck convention).
type SystemHostMetrics struct {
	Hostname    string   `json:"hostname"`
	OS          string   `json:"os"`
	Arch        string   `json:"arch"`
	CPUPercent  float64  `json:"cpu_percent"`
	TotalRAMMB  int      `json:"total_ram_mb"`
	UsedRAMMB   int      `json:"used_ram_mb"`
	DiskTotalGB float64  `json:"disk_total_gb"`
	DiskFreeGB  float64  `json:"disk_free_gb"`
	BatteryPct  *int     `json:"battery_pct,omitempty"`
	Charging    bool     `json:"charging,omitempty"`
	TempC       *float64 `json:"temp_c,omitempty"`
	AccessURL   string   `json:"access_url"`
	LANURL      string   `json:"lan_url,omitempty"`
	TSMode      string   `json:"ts_mode"`
}

// DashboardState is the consolidated snapshot returned by GET /api/state.
type DashboardState struct {
	Now                 time.Time           `json:"now"`
	NowIST              string              `json:"now_ist"`
	IsVirtualClock      bool                `json:"is_virtual_clock"`
	Mode                ExecutionMode       `json:"mode"`
	AIMode              AIMode              `json:"ai_mode"`
	Running             bool                `json:"running"`
	Paused              bool                `json:"paused"`
	ReplaySpeed         int                 `json:"replay_speed"` // 1, 10, 60, 0 (=Max)
	Scenario            StressScenario      `json:"scenario,omitempty"`
	UnsafeLiveFlag      bool                `json:"unsafe_live_flag"`
	AllowLiveConfig     bool                `json:"allow_live_config"`
	EffectiveDryRun     bool                `json:"effective_dry_run"`
	SelectionMode       SelectionMode       `json:"selection_mode"`
	ManualStrategy      StrategyID          `json:"manual_strategy"`
	ActiveStrategy      StrategyID          `json:"active_strategy"`
	Product             ProductType         `json:"product"`
	ExpiryMode          string              `json:"expiry_mode"`
	MTM                 float64             `json:"mtm"`
	RealizedPnL         float64             `json:"realized_pnl"`
	UnrealizedPnL       float64             `json:"unrealized_pnl"`
	TotalCharges        float64             `json:"total_charges"`
	CapitalAllocatedINR float64             `json:"capital_allocated_inr"`
	MarginUsedINR       float64             `json:"margin_used_inr"`
	AvailableFundsINR   float64             `json:"available_funds_inr"`
	CurrentEquityINR    float64             `json:"current_equity_inr"`
	ReturnPct           float64             `json:"return_pct"`
	EntriesToday        int                 `json:"entries_today"`
	MaxEntriesPerDay    int                 `json:"max_entries_per_day"`
	ReentryCooldownMin  int                 `json:"reentry_cooldown_min"`
	AIScanIntervalMin   int                 `json:"ai_scan_interval_min"`
	NextAICheckInSec    int                 `json:"next_ai_check_in_sec"`
	DailyOrderCount     int                 `json:"daily_order_count"`
	Snapshot            *MarketSnapshot     `json:"snapshot,omitempty"`
	Positions           []PositionLeg       `json:"positions"`
	RecentOrders        []OrderRecord       `json:"recent_orders"`
	Regime              *RegimeDecision     `json:"regime,omitempty"`
	KillSwitch          KillSwitchStatus    `json:"kill_switch"`
	KiteSession         KiteSessionStatus   `json:"kite_session"`
	EquityCurve         []EquityPoint       `json:"equity_curve"`
	Benchmark           BenchmarkSummary    `json:"benchmark"`
	Host                SystemHostMetrics   `json:"host"`
	LastReconcileMsg    string              `json:"last_reconcile_msg"`
	DataDir             string              `json:"data_dir"`
}
