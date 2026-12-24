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

// StrategyID enumerates primary playbook strategies (P1-P5), safety cash (S0), and legacy strategies (S1-S3).
type StrategyID string

const (
	StrategyS0 StrategyID = "S0" // Cash / Stand Aside
	StrategyS1 StrategyID = "S1" // Legacy: Hedged Iron Fly
	StrategyS2 StrategyID = "S2" // Legacy: Long Straddle / Volatility Breakout
	StrategyS3 StrategyID = "S3" // Legacy: Directional Credit/Debit Spread

	// Imported proven strategies from Shreesha-Likucha-Dasa/trading-strategies:
	StrategyP1 StrategyID = "P1" // Short: 7-DTE ATM + 40% Profit Target (dte7_atm_pt40)
	StrategyP2 StrategyID = "P2" // Long v3: Phoenix-8 Stock/Index (long_phoenix_8)
	StrategyP3 StrategyID = "P3" // CE Long: 7-DTE ATM (SL 40% + Phoenix-4R) (ce_long_7d_sl40_phx4)
	StrategyP4 StrategyID = "P4" // CE Short: 7-DTE ATM (SL 40% + Phoenix-4R) (ce_short_7d_sl40_phx4)
	StrategyP5 StrategyID = "P5" // CFG_120251: Long DTE-20 Cheap [2-4%] PT +15% Exit 10-DTE
)

var PrimaryPlaybookIDs = []StrategyID{StrategyP1, StrategyP2, StrategyP3, StrategyP4, StrategyP5}
var LegacyStrategyIDs = []StrategyID{StrategyS1, StrategyS2, StrategyS3}
var AllStrategyIDs = []StrategyID{StrategyP1, StrategyP2, StrategyP3, StrategyP4, StrategyP5, StrategyS0, StrategyS1, StrategyS2, StrategyS3}

func IsValidStrategyID(id StrategyID) bool {
	for _, s := range AllStrategyIDs {
		if s == id {
			return true
		}
	}
	return false
}

func IsPhoenixStrategy(id StrategyID) bool {
	return id == StrategyP2 || id == StrategyP3 || id == StrategyP4
}

// SelectionMode switches between AI Auto-Regime and Manual Strategy Override.
type SelectionMode string

const (
	SelectAutoAI SelectionMode = "AUTO"
	SelectManual SelectionMode = "MANUAL"
)

// RegimeLabel represents the macro intraday regime classified by the AI supervisor.
type RegimeLabel string

const (
	RegimeRangeBound    RegimeLabel = "RANGE_BOUND"
	RegimeVolExpansion  RegimeLabel = "VOLATILITY_EXPANSION"
	RegimeTrending      RegimeLabel = "TRENDING"
	RegimeNoTradeHazard RegimeLabel = "NO_TRADE_HAZARD"
)

// StressScenario enumerates built-in deterministic stress tests.
type StressScenario string

const (
	ScenarioFlashCrash   StressScenario = "flash_crash"
	ScenarioVIXSurge     StressScenario = "vix_surge"
	ScenarioWhipsawChop  StressScenario = "whipsaw_chop"
	ScenarioAIOutage     StressScenario = "ai_outage"
	ScenarioIlliquidExit StressScenario = "illiquid_exit"
)

// DepthLevel represents one price level in Zerodha's 5-level order book.
type DepthLevel struct {
	Price    float64 `json:"price"`
	Quantity int     `json:"quantity"`
	Orders   int     `json:"orders"`
}

// RegimeDecision is the strict JSON output produced asynchronously by Gemini/Claude (or mock).
type RegimeDecision struct {
	ID              string        `json:"id"`
	Mode            ExecutionMode `json:"mode,omitempty"`
	Timestamp       time.Time     `json:"timestamp"`
	Provider        string        `json:"provider"` // gemini, claude, mock, fallback
	Model           string        `json:"model"`
	Regime          RegimeLabel   `json:"regime"`
	Strategy        StrategyID    `json:"strategy"`
	Direction       string        `json:"direction"`       // NEUTRAL, BULLISH, BEARISH
	Conviction      int           `json:"conviction"`      // 0-100
	RiskMultiplier  float64       `json:"risk_multiplier"` // 0.0, 0.5, 1.0
	AllowNewEntries bool          `json:"allow_new_entries"`
	Reasoning       string        `json:"reasoning"`
	KeyRisks        []string      `json:"key_risks"`
	Fallback        bool          `json:"fallback"`
	RawError        string        `json:"raw_error,omitempty"`
	LatencyMs       int64         `json:"latency_ms"`
}

// Quote represents a live or simulated option/index market quote with full 5-level bid/ask depth.
type Quote struct {
	Instrument string       `json:"instrument"` // e.g. NSE:NIFTY 50, NFO:NIFTY26DEC24000CE
	Symbol     string       `json:"symbol"`     // tradingsymbol
	Exchange   string       `json:"exchange"`   // NSE, NFO
	LTP        float64      `json:"ltp"`
	Bid        float64      `json:"bid"`
	Ask        float64      `json:"ask"`
	Open       float64      `json:"open"`
	High       float64      `json:"high"`
	Low        float64      `json:"low"`
	Close      float64      `json:"close"`
	Volume     int64        `json:"volume"`
	OI         int64        `json:"oi"`
	IV         float64      `json:"iv,omitempty"`
	BuyDepth   []DepthLevel `json:"buy_depth,omitempty"`
	SellDepth  []DepthLevel `json:"sell_depth,omitempty"`
	Timestamp  time.Time    `json:"timestamp"`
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

// OptionQuote describes one strike/type in the simulated or live option chain with 5-level depth.
type OptionQuote struct {
	Tradingsymbol string       `json:"tradingsymbol"`
	Exchange      string       `json:"exchange"`
	Strike        int          `json:"strike"`
	OptionType    string       `json:"option_type"` // CE, PE
	Expiry        string       `json:"expiry"`      // YYYY-MM-DD
	DTE           int          `json:"dte"`
	LTP           float64      `json:"ltp"`
	Open          float64      `json:"open,omitempty"`
	High          float64      `json:"high,omitempty"`
	Low           float64      `json:"low,omitempty"`
	Bid           float64      `json:"bid"`
	Ask           float64      `json:"ask"`
	IV            float64      `json:"iv"`
	Delta         float64      `json:"delta"`
	OI            int64        `json:"oi"`
	Volume        int64        `json:"volume,omitempty"`
	BuyDepth      []DepthLevel `json:"buy_depth,omitempty"`
	SellDepth     []DepthLevel `json:"sell_depth,omitempty"`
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
	Timestamp        time.Time              `json:"timestamp"`
	Underlying       string                 `json:"underlying"` // e.g. NIFTY
	Spot             float64                `json:"spot"`
	SpotOpen         float64                `json:"spot_open"`
	SpotHigh         float64                `json:"spot_high"`
	SpotLow          float64                `json:"spot_low"`
	PrevClose        float64                `json:"prev_close"`
	VWAP             float64                `json:"vwap"`
	ORBHigh          float64                `json:"orb_high"`
	ORBLow           float64                `json:"orb_low"`
	VIX              float64                `json:"vix"`
	VIXOpen          float64                `json:"vix_open"`
	ATR15            float64                `json:"atr15"`
	Trend7DPct       float64                `json:"trend_7d_pct,omitempty"`
	Expiry           string                 `json:"expiry"`
	MonthlyExpiries  []string               `json:"monthly_expiries,omitempty"`
	DTE              int                    `json:"dte"`
	TradingDTE       int                    `json:"trading_dte,omitempty"`
	LotSize          int                    `json:"lot_size"`
	StrikeStep       int                    `json:"strike_step"`
	IsStock          bool                   `json:"is_stock"`
	Quotes           map[string]OptionQuote `json:"quotes"` // keyed by tradingsymbol
	Source           string                 `json:"source"` // live-dry, replay, stress:<name>
	StepIndex        int                    `json:"step_index"`
	TotalSteps       int                    `json:"total_steps"`
	SessionLabel     string                 `json:"session_label"`
	DataQuality      string                 `json:"data_quality"` // LIVE_KITE_OPTIONS, LIVE_SPOT_MODEL, KITE_HISTORICAL, LOCAL_FILE, SYNTHETIC_SAMPLE, SYNTHETIC_STRESS
	DataNote         string                 `json:"data_note,omitempty"`
	SimulateAIOutage bool                   `json:"simulate_ai_outage,omitempty"`
	IlliquidExit     bool                   `json:"illiquid_exit,omitempty"`
}

// ScannerCandidate describes a ranked (Underlying, Strategy) opportunity from the 2-Stage Scanner.
type ScannerCandidate struct {
	Underlying           string     `json:"underlying"`
	Category             string     `json:"category"` // INDEX or STOCK
	Strategy             StrategyID `json:"strategy"`
	Score                int        `json:"score"` // 0-100 composite
	Spot                 float64    `json:"spot"`
	Expiry               string     `json:"expiry"`
	DTE                  int        `json:"dte"`
	TradingDTE           int        `json:"trading_dte"`
	EDayLabel            string     `json:"e_day_label"` // e.g. "E-7"
	DeliveryStatus       string     `json:"delivery_status"`
	SpreadPct            float64    `json:"spread_pct"`
	LTPDevPct            float64    `json:"ltp_dev_pct"`
	CostPct              float64    `json:"cost_pct,omitempty"`
	RequiredMarginINR    float64    `json:"required_margin_inr"`
	PhoenixRoundsPlanned int        `json:"phoenix_rounds_planned,omitempty"`
	Eligible             bool       `json:"eligible"`
	Reason               string     `json:"reason"`
	Rank                 int        `json:"rank"`
	TrendAlignPct        float64    `json:"trend_align_pct,omitempty"`
	CompressionRatio     float64    `json:"compression_ratio,omitempty"`
}

// PhoenixCycle tracks persistent multi-round Phoenix recovery state across restarts.
type PhoenixCycle struct {
	CycleID           string        `json:"cycle_id"`
	Mode              ExecutionMode `json:"mode"`
	Strategy          StrategyID    `json:"strategy"` // P2, P3, P4
	Underlying        string        `json:"underlying"`
	OptionType        string        `json:"option_type"` // BOTH, CE, PE
	Status            string        `json:"status"`      // BASE_OPEN, WAITING_NEXT_DTE, RECOVERY_OPEN, RECOVERED, EXHAUSTED, CLOSED_PROFIT
	RoundCurrent      int           `json:"round_current"`
	RoundMaxPlanned   int           `json:"round_max_planned"`
	RoundMaxOriginal  int           `json:"round_max_original"`
	BaseLots          int           `json:"base_lots"`
	BaseGroupID       string        `json:"base_group_id"`
	LastExpiry        string        `json:"last_expiry"`
	CumulativeLoss    float64       `json:"cumulative_loss"`
	BudgetedMaxLoss   float64       `json:"budgeted_max_loss"`
	ReservedMarginINR float64       `json:"reserved_margin_inr"`
	NextRoundAfter    string        `json:"next_round_after,omitempty"`
	UpdatedAt         time.Time     `json:"updated_at"`
	CreatedAt         time.Time     `json:"created_at"`
}

// OrderIntent is emitted by deterministic strategies, the exit manager, or the KillSwitch.
type OrderIntent struct {
	Tag             string      `json:"tag"`
	Strategy        StrategyID  `json:"strategy"`
	GroupID         string      `json:"group_id"`
	Underlying      string      `json:"underlying,omitempty"`
	CycleID         string      `json:"cycle_id,omitempty"`
	PhoenixRound    int         `json:"phoenix_round,omitempty"`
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
	StopLossPrice     float64       `json:"stop_loss_price,omitempty"` // Explicit absolute SL (e.g. exact 0.75*Y or 0.50*Y)
	GroupNetCredit    float64       `json:"group_net_credit,omitempty"`
	GroupInitialDebit float64       `json:"group_initial_debit,omitempty"`
	GTTTriggerPrice   float64       `json:"gtt_trigger_price,omitempty"`
	PendingPhoenix    *PhoenixCycle `json:"pending_phoenix,omitempty"`
}

// OrderRecord tracks every dry-run (or live) order validated through Kite CLI and simulated in SQLite.
type OrderRecord struct {
	ID              string        `json:"id"`
	Tag             string        `json:"tag"`
	KiteOrderID     string        `json:"kite_order_id,omitempty"`
	Timestamp       time.Time     `json:"timestamp"`
	Mode            ExecutionMode `json:"mode"`
	Strategy        StrategyID    `json:"strategy"`
	GroupID         string        `json:"group_id"`
	Exchange        string        `json:"exchange"`
	Tradingsymbol   string        `json:"tradingsymbol"`
	TransactionType string        `json:"transaction_type"`
	OrderType       string        `json:"order_type"`
	Product         ProductType   `json:"product"`
	Quantity        int           `json:"quantity"`
	Lots            int           `json:"lots"`
	FilledQty       int           `json:"filled_qty,omitempty"`
	ModifyCount     int           `json:"modify_count,omitempty"`
	RequestedPrice  float64       `json:"requested_price"`
	FillPrice       float64       `json:"fill_price"`
	Charges         float64       `json:"charges"`
	Slippage        float64       `json:"slippage"`
	Status          string        `json:"status"` // DRY_FILLED, REJECTED, CANCELLED, LIVE_PLACED, COMPLETE, KILLED
	DryRun          bool          `json:"dry_run"`
	Reason          string        `json:"reason"`
	KitePreview     string        `json:"kite_preview,omitempty"`
	GTTPreview      string        `json:"gtt_preview,omitempty"`
	Error           string        `json:"error,omitempty"`
}

// PositionLeg represents one open option leg managed by the engine.
type PositionLeg struct {
	ID              string        `json:"id"`
	GroupID         string        `json:"group_id"`
	Strategy        StrategyID    `json:"strategy"`
	Mode            ExecutionMode `json:"mode"`
	Product         ProductType   `json:"product"`
	Underlying      string        `json:"underlying,omitempty"`
	Exchange        string        `json:"exchange"`
	Tradingsymbol   string        `json:"tradingsymbol"`
	Strike          int           `json:"strike"`
	OptionType      string        `json:"option_type"` // CE, PE
	Expiry          string        `json:"expiry"`
	Side            string        `json:"side"` // BUY, SELL
	Quantity        int           `json:"quantity"`
	Lots            int           `json:"lots"`
	EntryPrice      float64       `json:"entry_price"`
	CurrentPrice    float64       `json:"current_price"`
	PeakPrice       float64       `json:"peak_price"`
	StopLossPrice   float64       `json:"stop_loss_price"`
	GTTTriggerPrice float64       `json:"gtt_trigger_price"`
	GTTTriggerID    string        `json:"gtt_trigger_id,omitempty"`
	ChargesPaid       float64       `json:"charges_paid"`
	UnrealizedPnL     float64       `json:"unrealized_pnl"`
	GroupNetCredit    float64       `json:"group_net_credit,omitempty"`
	GroupInitialDebit float64       `json:"group_initial_debit,omitempty"`
	GroupRealizedPnL  float64       `json:"group_realized_pnl,omitempty"`
	GroupPeakMTM      float64       `json:"group_peak_mtm,omitempty"`
	MFEActivated    bool          `json:"mfe_activated,omitempty"`
	CycleID         string        `json:"cycle_id,omitempty"`
	PhoenixRound    int           `json:"phoenix_round,omitempty"`
	ExitAttempts    int           `json:"exit_attempts,omitempty"`
	ExitOrderID     string        `json:"exit_order_id,omitempty"`
	OpenedAt        time.Time     `json:"opened_at"`
	Status          string        `json:"status"` // OPEN, CLOSED, EXIT_PENDING_MANUAL
	ClosedAt        *time.Time    `json:"closed_at,omitempty"`
	ExitPrice       float64       `json:"exit_price,omitempty"`
	RealizedPnL     float64       `json:"realized_pnl,omitempty"`
	ExitReason      string        `json:"exit_reason,omitempty"`
	DryRun          bool          `json:"dry_run"`
	GTTPreview      string        `json:"gtt_preview,omitempty"`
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
	ID        int64         `json:"id"`
	Mode      ExecutionMode `json:"mode,omitempty"`
	Timestamp time.Time     `json:"timestamp"`
	Level     string        `json:"level"`    // INFO, WARN, CRITICAL, AI, ORDER
	Category  string        `json:"category"` // ENGINE, RISK, KILL_SWITCH, AI, ORDER, KITE, SCANNER, DELIVERY, PHOENIX, EXIT
	Message   string        `json:"message"`
	Data      string        `json:"data,omitempty"`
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
	Brokerage   float64 `json:"brokerage"`
	STT         float64 `json:"stt"`
	ExchangeTxn float64 `json:"exchange_txn"`
	IPFT        float64 `json:"ipft,omitempty"`
	SEBI        float64 `json:"sebi"`
	StampDuty   float64 `json:"stamp_duty"`
	GST         float64 `json:"gst"`
	Total       float64 `json:"total"`
	Source      string  `json:"source"` // kite-cli or local-formula
}

// Bhavcopy archive defaults shared across config, feed, and API.
const (
	DefaultBhavcopySyncURLTemplate = "https://nsearchives.nseindia.com/content/fo/BhavCopy_NSE_FO_0_0_0_{YYYYMMDD}_F_0000.csv.zip"
	DefaultFOBanURL                = "https://nsearchives.nseindia.com/content/fo/fo_secban.csv"
)

// BhavcopyStatus describes local archive health and automatic/manual sync state.
type BhavcopyStatus struct {
	BhavcopyDir     string `json:"bhavcopy_dir"`
	Available       bool   `json:"available"`
	EarliestDate    string `json:"earliest_date,omitempty"`
	LatestDate      string `json:"latest_date,omitempty"`
	FileCount       int    `json:"file_count"`
	DiskSizeMB      float64 `json:"disk_size_mb"`
	SkippedCorrupt  int    `json:"skipped_corrupt"`
	InProgress      bool   `json:"in_progress"`
	AutoSyncEnabled bool   `json:"auto_sync_enabled"`
	AutoSyncHHMM    string `json:"auto_sync_hhmm"`
	NextAutoSyncIST string `json:"next_auto_sync_ist,omitempty"`
	LastSyncAt      string `json:"last_sync_at,omitempty"`
	LastResult      string `json:"last_result,omitempty"`
	LastError       string `json:"last_error,omitempty"`
	FOBanLatestDate string `json:"fo_ban_latest_date,omitempty"`
	FOBanCount      int    `json:"fo_ban_count"`
}

// BhavcopySyncRequest represents the payload accepted by POST /api/bhavcopy/sync.
type BhavcopySyncRequest struct {
	LookbackDays int    `json:"lookback_days,omitempty"`
	FromDate     string `json:"from_date,omitempty"`
	ToDate       string `json:"to_date,omitempty"`
	Force        bool   `json:"force,omitempty"`
	SyncFOBan    *bool  `json:"sync_fo_ban,omitempty"`
}

// Settings holds user-configurable local parameters persisted in data/settings.json.
type Settings struct {
	AllowLive                bool            `json:"allow_live"` // Second gate; requires --unsafe-live flag too
	DefaultMode              ExecutionMode   `json:"default_mode"`
	DefaultProduct           ProductType     `json:"default_product"`
	SelectionMode            SelectionMode   `json:"selection_mode"`
	ManualStrategy           StrategyID      `json:"manual_strategy"`
	Underlying               string          `json:"underlying"` // NIFTY, BANKNIFTY, or NIFTY 50 stock
	ScannerEnabled           bool            `json:"scanner_enabled"`
	EnabledStrategies        map[string]bool `json:"enabled_strategies"`
	MaxConcurrentBaskets     int             `json:"max_concurrent_baskets"` // default 4 (1-6)
	PhoenixReservePct        float64         `json:"phoenix_reserve_pct"`    // default 30.0 (0-60)
	BhavcopyDir              string          `json:"bhavcopy_dir"`           // optional local UDiFF Bhavcopy ZIP directory
	BhavcopyAutoSync         bool            `json:"bhavcopy_auto_sync"`     // default true (post-market daily sync)
	BhavcopySyncHHMM         string          `json:"bhavcopy_sync_hhmm"`     // default "19:00" IST
	BhavcopySyncLookbackDays int             `json:"bhavcopy_sync_lookback_days"` // default 7 (1-365)
	BhavcopySyncFOBan        bool            `json:"bhavcopy_sync_fo_ban"`   // default true (sync fo_secban.csv)
	BhavcopySyncURLTemplate  string          `json:"bhavcopy_sync_url_template"` // supports {YYYY},{MM},{DD},{YYYYMMDD}
	ScannerIntervalMin       int             `json:"scanner_interval_min"`   // default 5 (live-dry)
	MinScannerScore          int             `json:"min_scanner_score"`      // default 68
	MaxSpreadPctIndex        float64         `json:"max_spread_pct_index"`   // default 1.5
	MaxSpreadPctStock        float64         `json:"max_spread_pct_stock"`   // default 2.5
	MaxCheapSpreadPts        float64         `json:"max_cheap_spread_pts"`   // default 0.25 (when LTP < ₹15)
	MinOptionLTP             float64         `json:"min_option_ltp"`         // default 1.50
	MaxLTPDevPct             float64         `json:"max_ltp_dev_pct"`        // default 2.0
	EntryTimeoutSec          int             `json:"entry_timeout_sec"`         // default 20
	LivePollIntervalSec      int             `json:"live_poll_interval_sec"`    // default 5 (3-30, continuous mode)
	LiveCadenceMode          string          `json:"live_cadence_mode"`         // "scheduled" (default) or "continuous"
	ScheduledCheckpointsIST  []string        `json:"scheduled_checkpoints_ist"` // default ["09:25","12:30","15:05"]
	EODDecisionHHMM          string          `json:"eod_decision_hhmm"`         // default "15:05"
	EvalSLEODOnly            bool            `json:"eval_sl_eod_only"`          // default true for positional NRML
	UseMarketOrderLiquidExit bool            `json:"use_market_order_liquid_exit"`
	UseMonthlyExpiryForP1P4  bool            `json:"use_monthly_expiry_for_p1_p4"` // default true (exact Straddle Lab parity)
	DeliveryCutoffsEnabled   bool            `json:"delivery_cutoffs_enabled"`     // default true (live safety; false in Pure Parity)
	IndexMinDTEExit          int             `json:"index_min_dte_exit"`           // default 1 (0-2)
	StockLongExitEDay        int             `json:"stock_long_exit_e_day"`      // default 4
	StockShortExitEDay       int             `json:"stock_short_exit_e_day"`     // default 1
	PhoenixMinRounds         int             `json:"phoenix_min_rounds"`           // default 2
	PhoenixMinTriggerLossINR float64         `json:"phoenix_min_trigger_loss_inr"` // default 500
	PhoenixMaxCycleLossINR   float64         `json:"phoenix_max_cycle_loss_inr"`   // default 100000
	P5CostPctMin             float64         `json:"p5_cost_pct_min"`              // default 2.0
	P5CostPctMax             float64         `json:"p5_cost_pct_max"`              // default 4.0
	P5CombSLPct              float64         `json:"p5_comb_sl_pct"`               // default 0.0 (CFG_120251 parity; >0 enables catastrophe SL)
	P5MinLegVolume           int             `json:"p5_min_leg_volume"`            // default 20
	MaxSingleDebitPct        float64         `json:"max_single_debit_pct"`         // default 20.0
	LotSize                  int             `json:"lot_size"`
	BaseLots                 int             `json:"base_lots"`
	MaxLots                  int             `json:"max_lots"`
	MaxDailyLossINR          float64         `json:"max_daily_loss_inr"`      // MIS default 15000
	NRMLMaxDailyLossINR      float64         `json:"nrml_max_daily_loss_inr"` // NRML default 45000
	MaxDailyOrders           int             `json:"max_daily_orders"`
	SlippagePts              float64         `json:"slippage_pts"`
	ExpiryMode               string          `json:"expiry_mode"`           // "auto_roll", "nearest", "next"
	LegStopLossPct           float64         `json:"leg_stop_loss_pct"`     // e.g. 0.28 (28%)
	CombinedTargetPct        float64         `json:"combined_target_pct"`   // e.g. 0.45 (45% of credit)
	CombinedStopPct          float64         `json:"combined_stop_pct"`     // e.g. 0.35 (35% of credit)
	S2TimeStopMin            int             `json:"s2_time_stop_min"`      // e.g. 90
	S2TrailActivatePct       float64         `json:"s2_trail_activate_pct"` // e.g. 0.20
	S2TrailLockPct           float64         `json:"s2_trail_lock_pct"`     // e.g. 0.55
	S2CombinedStopPct        float64         `json:"s2_combined_stop_pct"`  // e.g. 0.22
	S1WingSteps              int             `json:"s1_wing_steps"`         // e.g. 4
	S3ShortOffsetSteps       int             `json:"s3_short_offset_steps"` // e.g. 1
	S3HedgeOffsetSteps       int             `json:"s3_hedge_offset_steps"` // e.g. 3
	NRMLMinDTEExit           int             `json:"nrml_min_dte_exit"`     // exit NRML legs when DTE <= this
	EntryStartHHMM           string          `json:"entry_start_hhmm"`      // default "09:20"
	IntradayExitHHMM         string          `json:"intraday_exit_hhmm"`    // default "15:15"
	AIScanIntervalMin        int             `json:"ai_scan_interval_min"` // 15-30
	AIProvider               string          `json:"ai_provider"`          // "gemini" or "claude"
	AIMode                   AIMode          `json:"ai_mode"`              // "live" or "mock"
	GeminiAPIKey             string          `json:"gemini_api_key"`
	GeminiModel              string          `json:"gemini_model"`
	ClaudeAPIKey             string          `json:"claude_api_key"`
	ClaudeModel              string          `json:"claude_model"`
	FnOBanList               []string        `json:"fno_ban_list"`
	MarginCapitalINR         float64         `json:"margin_capital_inr"`
	CompoundProfitsForMargin bool            `json:"compound_profits_for_margin"` // default false (withdrawal-safe cap)
	ReentryCooldownMin       int             `json:"reentry_cooldown_min"`
	MaxEntriesPerDay         int             `json:"max_entries_per_day"`
	ReplayAutoUnlockNextDay  bool            `json:"replay_auto_unlock_next_day"`
}

// KiteSessionStatus reports session connectivity without leaking secrets.
type KiteSessionStatus struct {
	Connected     bool   `json:"connected"`
	UserID        string `json:"user_id"`
	UserName      string `json:"user_name,omitempty"`
	BinaryFound   bool   `json:"binary_found"`
	BinaryPath    string `json:"binary_path"`
	ConfigPath    string `json:"config_path"`
	TokenPresent  bool   `json:"token_present"`
	StatusMessage string `json:"status_message"`
	LastCheckedAt string `json:"last_checked_at"`
	DoctorRaw     string `json:"doctor_raw,omitempty"`
}

// KillSwitchStatus describes the hard daily MTM circuit breaker.
type KillSwitchStatus struct {
	Tripped   bool      `json:"tripped"`
	Reason    string    `json:"reason,omitempty"`
	TrippedAt time.Time `json:"tripped_at,omitempty"`
	MTMAtTrip float64   `json:"mtm_at_trip,omitempty"`
	LossLimit float64   `json:"loss_limit"`
	LockFile  string    `json:"lock_file"`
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
	Now                    time.Time          `json:"now"`
	NowIST                 string             `json:"now_ist"`
	IsVirtualClock         bool               `json:"is_virtual_clock"`
	Mode                   ExecutionMode      `json:"mode"`
	AIMode                 AIMode             `json:"ai_mode"`
	Running                bool               `json:"running"`
	Paused                 bool               `json:"paused"`
	ReplaySpeed            int                `json:"replay_speed"` // 1, 10, 60, 0 (=Max)
	Scenario               StressScenario     `json:"scenario,omitempty"`
	UnsafeLiveFlag         bool               `json:"unsafe_live_flag"`
	AllowLiveConfig        bool               `json:"allow_live_config"`
	EffectiveDryRun        bool               `json:"effective_dry_run"`
	SelectionMode          SelectionMode      `json:"selection_mode"`
	ManualStrategy         StrategyID         `json:"manual_strategy"`
	ActiveStrategy         StrategyID         `json:"active_strategy"`
	ScannerEnabled         bool               `json:"scanner_enabled"`
	ScannerCandidates      []ScannerCandidate `json:"scanner_candidates"`
	ActivePhoenix          *PhoenixCycle      `json:"active_phoenix,omitempty"`
	PhoenixCycles          []PhoenixCycle     `json:"phoenix_cycles"`
	ExitPendingManualCount int                `json:"exit_pending_manual_count"`
	SessionExpiredAlert    string             `json:"session_expired_alert,omitempty"`
	LivePausedExpired      bool               `json:"live_paused_expired,omitempty"`
	NextCheckpointIST      string             `json:"next_checkpoint_ist,omitempty"`
	LastCheckpointIST      string             `json:"last_checkpoint_ist,omitempty"`
	UniverseSources        map[string]string  `json:"universe_sources,omitempty"`
	BhavcopyDirDetected    string             `json:"bhavcopy_dir_detected,omitempty"`
	BhavcopyAvailable      bool               `json:"bhavcopy_available,omitempty"`
	ReplaySource           string             `json:"replay_source,omitempty"`
	Product                ProductType        `json:"product"`
	ExpiryMode             string             `json:"expiry_mode"`
	MTM                    float64            `json:"mtm"`
	RealizedPnL            float64            `json:"realized_pnl"`
	UnrealizedPnL          float64            `json:"unrealized_pnl"`
	TotalCharges           float64            `json:"total_charges"`
	CapitalAllocatedINR    float64            `json:"capital_allocated_inr"`
	MarginUsedINR          float64            `json:"margin_used_inr"`
	AvailableFundsINR      float64            `json:"available_funds_inr"`
	CurrentEquityINR       float64            `json:"current_equity_inr"`
	ReturnPct              float64            `json:"return_pct"`
	EntriesToday           int                `json:"entries_today"`
	MaxEntriesPerDay       int                `json:"max_entries_per_day"`
	ReentryCooldownMin     int                `json:"reentry_cooldown_min"`
	AIScanIntervalMin      int                `json:"ai_scan_interval_min"`
	NextAICheckInSec       int                `json:"next_ai_check_in_sec"`
	DailyOrderCount        int                `json:"daily_order_count"`
	Snapshot               *MarketSnapshot    `json:"snapshot,omitempty"`
	Positions              []PositionLeg      `json:"positions"`
	RecentOrders           []OrderRecord      `json:"recent_orders"`
	Regime                 *RegimeDecision    `json:"regime,omitempty"`
	KillSwitch             KillSwitchStatus   `json:"kill_switch"`
	KiteSession            KiteSessionStatus  `json:"kite_session"`
	EquityCurve            []EquityPoint      `json:"equity_curve"`
	Benchmark              BenchmarkSummary   `json:"benchmark"`
	Host                   SystemHostMetrics  `json:"host"`
	LastReconcileMsg       string             `json:"last_reconcile_msg"`
	DataDir                string             `json:"data_dir"`
}
