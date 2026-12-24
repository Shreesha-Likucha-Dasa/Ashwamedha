package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kite-edge/internal/models"

	_ "modernc.org/sqlite"
)

// Store wraps pure-Go modernc.org/sqlite in WAL mode.
type Store struct {
	mu     sync.Mutex
	db     *sql.DB
	dbPath string
}

func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)

	s := &Store{db: db, dbPath: dbPath}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

func (s *Store) Checkpoint() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	_, err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
	return err
}

func (s *Store) DBPath() string { return s.dbPath }

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS meta_flags (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS positions (
	id TEXT PRIMARY KEY,
	group_id TEXT NOT NULL,
	strategy TEXT NOT NULL,
	mode TEXT NOT NULL,
	product TEXT NOT NULL,
	underlying TEXT DEFAULT '',
	exchange TEXT NOT NULL,
	tradingsymbol TEXT NOT NULL,
	strike INTEGER NOT NULL,
	option_type TEXT NOT NULL,
	expiry TEXT NOT NULL,
	side TEXT NOT NULL,
	quantity INTEGER NOT NULL,
	lots INTEGER NOT NULL,
	entry_price REAL NOT NULL,
	current_price REAL NOT NULL,
	peak_price REAL NOT NULL,
	stop_loss_price REAL NOT NULL,
	gtt_trigger_price REAL NOT NULL,
	gtt_trigger_id TEXT DEFAULT '',
	charges_paid REAL NOT NULL,
	unrealized_pnl REAL NOT NULL,
	group_net_credit REAL DEFAULT 0,
	group_peak_mtm REAL DEFAULT 0,
	mfe_activated INTEGER DEFAULT 0,
	cycle_id TEXT DEFAULT '',
	phoenix_round INTEGER DEFAULT 0,
	exit_attempts INTEGER DEFAULT 0,
	exit_order_id TEXT DEFAULT '',
	opened_at TEXT NOT NULL,
	status TEXT NOT NULL,
	closed_at TEXT,
	exit_price REAL DEFAULT 0,
	realized_pnl REAL DEFAULT 0,
	exit_reason TEXT DEFAULT '',
	dry_run INTEGER NOT NULL DEFAULT 1,
	gtt_preview TEXT DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_positions_status ON positions(status);

CREATE TABLE IF NOT EXISTS orders (
	id TEXT PRIMARY KEY,
	tag TEXT NOT NULL UNIQUE,
	kite_order_id TEXT DEFAULT '',
	timestamp TEXT NOT NULL,
	mode TEXT NOT NULL,
	strategy TEXT NOT NULL,
	group_id TEXT NOT NULL,
	exchange TEXT NOT NULL,
	tradingsymbol TEXT NOT NULL,
	transaction_type TEXT NOT NULL,
	order_type TEXT NOT NULL,
	product TEXT NOT NULL,
	quantity INTEGER NOT NULL,
	lots INTEGER NOT NULL,
	filled_qty INTEGER DEFAULT 0,
	modify_count INTEGER DEFAULT 0,
	requested_price REAL NOT NULL,
	fill_price REAL NOT NULL,
	charges REAL NOT NULL,
	slippage REAL NOT NULL,
	status TEXT NOT NULL,
	dry_run INTEGER NOT NULL DEFAULT 1,
	reason TEXT DEFAULT '',
	kite_preview TEXT DEFAULT '',
	gtt_preview TEXT DEFAULT '',
	error TEXT DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_orders_ts ON orders(timestamp DESC);

CREATE TABLE IF NOT EXISTS closed_trades (
	id TEXT PRIMARY KEY,
	group_id TEXT NOT NULL,
	trading_date TEXT NOT NULL,
	mode TEXT NOT NULL,
	strategy TEXT NOT NULL,
	product TEXT NOT NULL,
	symbol TEXT NOT NULL,
	side TEXT NOT NULL,
	quantity INTEGER NOT NULL,
	entry_price REAL NOT NULL,
	exit_price REAL NOT NULL,
	gross_pnl REAL NOT NULL,
	charges REAL NOT NULL,
	net_pnl REAL NOT NULL,
	opened_at TEXT NOT NULL,
	closed_at TEXT NOT NULL,
	exit_reason TEXT NOT NULL,
	ai_filtered INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS idx_closed_trades_dt ON closed_trades(closed_at DESC);

CREATE TABLE IF NOT EXISTS regimes (
	id TEXT PRIMARY KEY,
	mode TEXT DEFAULT 'live-dry',
	timestamp TEXT NOT NULL,
	provider TEXT NOT NULL,
	model TEXT NOT NULL,
	regime TEXT NOT NULL,
	strategy TEXT NOT NULL,
	direction TEXT NOT NULL,
	conviction INTEGER NOT NULL,
	risk_multiplier REAL NOT NULL,
	allow_new_entries INTEGER NOT NULL,
	reasoning TEXT NOT NULL,
	key_risks_json TEXT NOT NULL,
	fallback INTEGER NOT NULL DEFAULT 0,
	raw_error TEXT DEFAULT '',
	latency_ms INTEGER DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_regimes_ts ON regimes(timestamp DESC);

CREATE TABLE IF NOT EXISTS equity_curve (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	timestamp TEXT NOT NULL,
	mode TEXT NOT NULL,
	mtm REAL NOT NULL,
	realized_pnl REAL NOT NULL,
	unrealized_pnl REAL NOT NULL,
	charges REAL NOT NULL,
	spot REAL NOT NULL,
	vix REAL NOT NULL,
	baseline_mtm REAL NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_equity_ts ON equity_curve(id DESC);

CREATE TABLE IF NOT EXISTS events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	mode TEXT DEFAULT 'live-dry',
	timestamp TEXT NOT NULL,
	level TEXT NOT NULL,
	category TEXT NOT NULL,
	message TEXT NOT NULL,
	data TEXT DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_events_id ON events(id DESC);

CREATE TABLE IF NOT EXISTS audit_reports (
	id TEXT PRIMARY KEY,
	trading_date TEXT NOT NULL,
	title TEXT NOT NULL,
	provider TEXT NOT NULL,
	markdown TEXT NOT NULL,
	net_pnl REAL NOT NULL,
	baseline_pnl REAL NOT NULL,
	trade_count INTEGER NOT NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_reports_dt ON audit_reports(created_at DESC);

CREATE TABLE IF NOT EXISTS phoenix_cycles (
	cycle_id TEXT PRIMARY KEY,
	mode TEXT NOT NULL,
	strategy TEXT NOT NULL,
	underlying TEXT NOT NULL,
	option_type TEXT NOT NULL,
	status TEXT NOT NULL,
	round_current INTEGER NOT NULL,
	round_max_planned INTEGER NOT NULL,
	round_max_original INTEGER NOT NULL,
	base_lots INTEGER NOT NULL,
	base_group_id TEXT DEFAULT '',
	last_expiry TEXT DEFAULT '',
	cumulative_loss REAL NOT NULL DEFAULT 0,
	budgeted_max_loss REAL NOT NULL DEFAULT 0,
	reserved_margin_inr REAL NOT NULL DEFAULT 0,
	next_round_after TEXT DEFAULT '',
	updated_at TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_phoenix_mode ON phoenix_cycles(mode, status);
`
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}

	// Safe idempotent ALTER TABLE migrations for existing v1 trader.db files.
	alterCols := []struct {
		table string
		col   string
		def   string
	}{
		{"positions", "underlying", "TEXT DEFAULT ''"},
		{"positions", "group_net_credit", "REAL DEFAULT 0"},
		{"positions", "group_initial_debit", "REAL DEFAULT 0"},
		{"positions", "group_realized_pnl", "REAL DEFAULT 0"},
		{"positions", "gtt_trigger_id", "TEXT DEFAULT ''"},
		{"positions", "group_peak_mtm", "REAL DEFAULT 0"},
		{"positions", "mfe_activated", "INTEGER DEFAULT 0"},
		{"positions", "cycle_id", "TEXT DEFAULT ''"},
		{"positions", "phoenix_round", "INTEGER DEFAULT 0"},
		{"positions", "exit_attempts", "INTEGER DEFAULT 0"},
		{"positions", "exit_order_id", "TEXT DEFAULT ''"},
		{"orders", "kite_order_id", "TEXT DEFAULT ''"},
		{"orders", "filled_qty", "INTEGER DEFAULT 0"},
		{"orders", "modify_count", "INTEGER DEFAULT 0"},
		{"regimes", "mode", "TEXT DEFAULT 'live-dry'"},
		{"events", "mode", "TEXT DEFAULT 'live-dry'"},
	}
	for _, ac := range alterCols {
		if err := s.addColumnIfMissingLocked(ac.table, ac.col, ac.def); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) addColumnIfMissingLocked(table, col, colDef string) error {
	rows, err := s.db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil {
			if strings.EqualFold(name, col) {
				return nil
			}
		}
	}
	_, err = s.db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, col, colDef))
	return err
}

func (s *Store) SetFlag(key, value string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO meta_flags(key, value, updated_at) VALUES(?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at
	`, key, value, now.UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Store) GetFlag(key string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var val string
	err := s.db.QueryRow(`SELECT value FROM meta_flags WHERE key = ?`, key).Scan(&val)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func (s *Store) DeleteFlag(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM meta_flags WHERE key = ?`, key)
	return err
}

func (s *Store) UpsertPosition(p models.PositionLeg) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var closedAt sql.NullString
	if p.ClosedAt != nil {
		closedAt = sql.NullString{String: p.ClosedAt.UTC().Format(time.RFC3339Nano), Valid: true}
	}
	_, err := s.db.Exec(`
		INSERT INTO positions(
			id, group_id, strategy, mode, product, underlying, exchange, tradingsymbol, strike, option_type, expiry,
			side, quantity, lots, entry_price, current_price, peak_price, stop_loss_price, gtt_trigger_price, gtt_trigger_id,
			charges_paid, unrealized_pnl, group_net_credit, group_initial_debit, group_realized_pnl, group_peak_mtm, mfe_activated, cycle_id, phoenix_round,
			exit_attempts, exit_order_id, opened_at, status, closed_at, exit_price, realized_pnl, exit_reason,
			dry_run, gtt_preview
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			current_price=excluded.current_price,
			peak_price=excluded.peak_price,
			stop_loss_price=excluded.stop_loss_price,
			gtt_trigger_price=excluded.gtt_trigger_price,
			gtt_trigger_id=excluded.gtt_trigger_id,
			charges_paid=excluded.charges_paid,
			unrealized_pnl=excluded.unrealized_pnl,
			group_net_credit=excluded.group_net_credit,
			group_initial_debit=excluded.group_initial_debit,
			group_realized_pnl=excluded.group_realized_pnl,
			group_peak_mtm=excluded.group_peak_mtm,
			mfe_activated=excluded.mfe_activated,
			exit_attempts=excluded.exit_attempts,
			exit_order_id=excluded.exit_order_id,
			status=excluded.status,
			closed_at=excluded.closed_at,
			exit_price=excluded.exit_price,
			realized_pnl=excluded.realized_pnl,
			exit_reason=excluded.exit_reason,
			gtt_preview=excluded.gtt_preview
	`, p.ID, p.GroupID, string(p.Strategy), string(p.Mode), string(p.Product), p.Underlying, p.Exchange, p.Tradingsymbol,
		p.Strike, p.OptionType, p.Expiry, p.Side, p.Quantity, p.Lots, p.EntryPrice, p.CurrentPrice, p.PeakPrice,
		p.StopLossPrice, p.GTTTriggerPrice, p.GTTTriggerID, p.ChargesPaid, p.UnrealizedPnL, p.GroupNetCredit, p.GroupInitialDebit, p.GroupRealizedPnL, p.GroupPeakMTM,
		boolToInt(p.MFEActivated), p.CycleID, p.PhoenixRound, p.ExitAttempts, p.ExitOrderID,
		p.OpenedAt.UTC().Format(time.RFC3339Nano), p.Status, closedAt, p.ExitPrice, p.RealizedPnL, p.ExitReason,
		boolToInt(p.DryRun), p.GTTPreview)
	return err
}

func scanPositions(rows *sql.Rows) ([]models.PositionLeg, error) {
	out := make([]models.PositionLeg, 0)
	for rows.Next() {
		var p models.PositionLeg
		var strategy, mode, product, openedAt string
		var closedAt sql.NullString
		var dry, mfe int
		if err := rows.Scan(&p.ID, &p.GroupID, &strategy, &mode, &product, &p.Underlying, &p.Exchange, &p.Tradingsymbol,
			&p.Strike, &p.OptionType, &p.Expiry, &p.Side, &p.Quantity, &p.Lots, &p.EntryPrice, &p.CurrentPrice,
			&p.PeakPrice, &p.StopLossPrice, &p.GTTTriggerPrice, &p.GTTTriggerID, &p.ChargesPaid, &p.UnrealizedPnL,
			&p.GroupNetCredit, &p.GroupInitialDebit, &p.GroupRealizedPnL, &p.GroupPeakMTM, &mfe, &p.CycleID, &p.PhoenixRound, &p.ExitAttempts, &p.ExitOrderID,
			&openedAt, &p.Status, &closedAt, &p.ExitPrice, &p.RealizedPnL, &p.ExitReason, &dry, &p.GTTPreview); err != nil {
			return nil, err
		}
		p.Strategy = models.StrategyID(strategy)
		p.Mode = models.ExecutionMode(mode)
		p.Product = models.ProductType(product)
		p.MFEActivated = mfe != 0
		p.OpenedAt, _ = time.Parse(time.RFC3339Nano, openedAt)
		if closedAt.Valid {
			t, _ := time.Parse(time.RFC3339Nano, closedAt.String)
			p.ClosedAt = &t
		}
		p.DryRun = dry != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

const positionCols = `id, group_id, strategy, mode, product, COALESCE(underlying,''), exchange, tradingsymbol, strike, option_type, expiry,
	side, quantity, lots, entry_price, current_price, peak_price, stop_loss_price, gtt_trigger_price, COALESCE(gtt_trigger_id,''),
	charges_paid, unrealized_pnl, COALESCE(group_net_credit,0), COALESCE(group_initial_debit,0), COALESCE(group_realized_pnl,0), COALESCE(group_peak_mtm,0), COALESCE(mfe_activated,0),
	COALESCE(cycle_id,''), COALESCE(phoenix_round,0), COALESCE(exit_attempts,0), COALESCE(exit_order_id,''),
	opened_at, status, closed_at, exit_price, realized_pnl, exit_reason, dry_run, gtt_preview`

func (s *Store) ListOpenPositions() ([]models.PositionLeg, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT ` + positionCols + ` FROM positions WHERE status IN ('OPEN','EXIT_PENDING_MANUAL') ORDER BY opened_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPositions(rows)
}

func (s *Store) ListOpenPositionsByMode(mode models.ExecutionMode) ([]models.PositionLeg, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT `+positionCols+` FROM positions WHERE status IN ('OPEN','EXIT_PENDING_MANUAL') AND mode = ? ORDER BY opened_at ASC`, string(mode))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPositions(rows)
}

func (s *Store) InsertOrder(o models.OrderRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT OR IGNORE INTO orders(
			id, tag, kite_order_id, timestamp, mode, strategy, group_id, exchange, tradingsymbol, transaction_type,
			order_type, product, quantity, lots, filled_qty, modify_count, requested_price, fill_price, charges, slippage,
			status, dry_run, reason, kite_preview, gtt_preview, error
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	`, o.ID, o.Tag, o.KiteOrderID, o.Timestamp.UTC().Format(time.RFC3339Nano), string(o.Mode), string(o.Strategy), o.GroupID,
		o.Exchange, o.Tradingsymbol, o.TransactionType, o.OrderType, string(o.Product), o.Quantity, o.Lots,
		o.FilledQty, o.ModifyCount, o.RequestedPrice, o.FillPrice, o.Charges, o.Slippage, o.Status, boolToInt(o.DryRun),
		o.Reason, o.KitePreview, o.GTTPreview, o.Error)
	return err
}

func (s *Store) HasOrderTag(tag string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int
	err := s.db.QueryRow(`SELECT COUNT(1) FROM orders WHERE tag = ?`, tag).Scan(&n)
	return n > 0, err
}

func (s *Store) HasRejectedOrderTag(tag string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int
	err := s.db.QueryRow(`SELECT COUNT(1) FROM orders WHERE tag = ? AND status = 'REJECTED'`, tag).Scan(&n)
	return n > 0, err
}

const orderCols = `id, tag, COALESCE(kite_order_id,''), timestamp, mode, strategy, group_id, exchange, tradingsymbol, transaction_type,
	order_type, product, quantity, lots, COALESCE(filled_qty,0), COALESCE(modify_count,0), requested_price, fill_price, charges, slippage,
	status, dry_run, reason, kite_preview, gtt_preview, error`

func scanOrders(rows *sql.Rows) ([]models.OrderRecord, error) {
	out := make([]models.OrderRecord, 0)
	for rows.Next() {
		var o models.OrderRecord
		var ts, mode, strategy, product string
		var dry int
		if err := rows.Scan(&o.ID, &o.Tag, &o.KiteOrderID, &ts, &mode, &strategy, &o.GroupID, &o.Exchange, &o.Tradingsymbol,
			&o.TransactionType, &o.OrderType, &product, &o.Quantity, &o.Lots, &o.FilledQty, &o.ModifyCount,
			&o.RequestedPrice, &o.FillPrice, &o.Charges, &o.Slippage, &o.Status, &dry, &o.Reason,
			&o.KitePreview, &o.GTTPreview, &o.Error); err != nil {
			return nil, err
		}
		o.Timestamp, _ = time.Parse(time.RFC3339Nano, ts)
		o.Mode = models.ExecutionMode(mode)
		o.Strategy = models.StrategyID(strategy)
		o.Product = models.ProductType(product)
		o.DryRun = dry != 0
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Store) ListOrders(limit int) ([]models.OrderRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT `+orderCols+` FROM orders ORDER BY timestamp DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanOrders(rows)
}

func (s *Store) ListOrdersByMode(mode models.ExecutionMode, limit int) ([]models.OrderRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT `+orderCols+` FROM orders WHERE mode = ? ORDER BY timestamp DESC LIMIT ?`, string(mode), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanOrders(rows)
}

func (s *Store) InsertClosedTrade(t models.ClosedTrade) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO closed_trades(
			id, group_id, trading_date, mode, strategy, product, symbol, side, quantity,
			entry_price, exit_price, gross_pnl, charges, net_pnl, opened_at, closed_at, exit_reason, ai_filtered
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	`, t.ID, t.GroupID, t.TradingDate, string(t.Mode), string(t.Strategy), string(t.Product), t.Symbol,
		t.Side, t.Quantity, t.EntryPrice, t.ExitPrice, t.GrossPnL, t.Charges, t.NetPnL,
		t.OpenedAt.UTC().Format(time.RFC3339Nano), t.ClosedAt.UTC().Format(time.RFC3339Nano),
		t.ExitReason, boolToInt(t.AIFiltered))
	return err
}

func (s *Store) ListClosedTrades(limit int) ([]models.ClosedTrade, error) {
	return s.listClosedTradesQuery(`SELECT id, group_id, trading_date, mode, strategy, product, symbol, side, quantity, entry_price, exit_price, gross_pnl, charges, net_pnl, opened_at, closed_at, exit_reason, ai_filtered FROM closed_trades ORDER BY closed_at DESC LIMIT ?`, limit)
}

func (s *Store) ListClosedTradesByMode(mode models.ExecutionMode, limit int) ([]models.ClosedTrade, error) {
	return s.listClosedTradesQuery(`SELECT id, group_id, trading_date, mode, strategy, product, symbol, side, quantity, entry_price, exit_price, gross_pnl, charges, net_pnl, opened_at, closed_at, exit_reason, ai_filtered FROM closed_trades WHERE mode = ? ORDER BY closed_at DESC LIMIT ?`, limit, string(mode))
}

func (s *Store) listClosedTradesQuery(query string, limit int, extraArgs ...any) ([]models.ClosedTrade, error) {
	if limit <= 0 {
		limit = 200
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	args := append(extraArgs, limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]models.ClosedTrade, 0)
	for rows.Next() {
		var t models.ClosedTrade
		var mode, strategy, product, openedAt, closedAt string
		var aiF int
		if err := rows.Scan(&t.ID, &t.GroupID, &t.TradingDate, &mode, &strategy, &product, &t.Symbol,
			&t.Side, &t.Quantity, &t.EntryPrice, &t.ExitPrice, &t.GrossPnL, &t.Charges, &t.NetPnL,
			&openedAt, &closedAt, &t.ExitReason, &aiF); err != nil {
			return nil, err
		}
		t.Mode = models.ExecutionMode(mode)
		t.Strategy = models.StrategyID(strategy)
		t.Product = models.ProductType(product)
		t.OpenedAt, _ = time.Parse(time.RFC3339Nano, openedAt)
		t.ClosedAt, _ = time.Parse(time.RFC3339Nano, closedAt)
		t.AIFiltered = aiF != 0
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) InsertRegime(r models.RegimeDecision) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	mode := r.Mode
	if mode == "" {
		mode = models.ModeLiveDry
	}
	risks, _ := json.Marshal(r.KeyRisks)
	_, err := s.db.Exec(`
		INSERT INTO regimes(
			id, mode, timestamp, provider, model, regime, strategy, direction, conviction,
			risk_multiplier, allow_new_entries, reasoning, key_risks_json, fallback, raw_error, latency_ms
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	`, r.ID, string(mode), r.Timestamp.UTC().Format(time.RFC3339Nano), r.Provider, r.Model, string(r.Regime),
		string(r.Strategy), r.Direction, r.Conviction, r.RiskMultiplier, boolToInt(r.AllowNewEntries),
		r.Reasoning, string(risks), boolToInt(r.Fallback), r.RawError, r.LatencyMs)
	return err
}

func scanRegimes(rows *sql.Rows) ([]models.RegimeDecision, error) {
	out := make([]models.RegimeDecision, 0)
	for rows.Next() {
		var r models.RegimeDecision
		var mode, ts, regime, strategy, risksJSON string
		var allow, fb int
		if err := rows.Scan(&r.ID, &mode, &ts, &r.Provider, &r.Model, &regime, &strategy, &r.Direction,
			&r.Conviction, &r.RiskMultiplier, &allow, &r.Reasoning, &risksJSON, &fb, &r.RawError, &r.LatencyMs); err != nil {
			return nil, err
		}
		r.Mode = models.ExecutionMode(mode)
		r.Timestamp, _ = time.Parse(time.RFC3339Nano, ts)
		r.Regime = models.RegimeLabel(regime)
		r.Strategy = models.StrategyID(strategy)
		r.AllowNewEntries = allow != 0
		r.Fallback = fb != 0
		_ = json.Unmarshal([]byte(risksJSON), &r.KeyRisks)
		if r.KeyRisks == nil {
			r.KeyRisks = []string{}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) ListRegimes(limit int) ([]models.RegimeDecision, error) {
	return s.ListRegimesByMode("", limit)
}

func (s *Store) ListRegimesByMode(mode models.ExecutionMode, limit int) ([]models.RegimeDecision, error) {
	if limit <= 0 {
		limit = 40
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var rows *sql.Rows
	var err error
	if mode != "" {
		rows, err = s.db.Query(`
			SELECT id, COALESCE(mode,'live-dry'), timestamp, provider, model, regime, strategy, direction, conviction,
			       risk_multiplier, allow_new_entries, reasoning, key_risks_json, fallback, raw_error, latency_ms
			FROM regimes WHERE mode = ? ORDER BY timestamp DESC LIMIT ?
		`, string(mode), limit)
	} else {
		rows, err = s.db.Query(`
			SELECT id, COALESCE(mode,'live-dry'), timestamp, provider, model, regime, strategy, direction, conviction,
			       risk_multiplier, allow_new_entries, reasoning, key_risks_json, fallback, raw_error, latency_ms
			FROM regimes ORDER BY timestamp DESC LIMIT ?
		`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRegimes(rows)
}

func (s *Store) InsertEquityPoint(mode models.ExecutionMode, p models.EquityPoint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO equity_curve(timestamp, mode, mtm, realized_pnl, unrealized_pnl, charges, spot, vix, baseline_mtm)
		VALUES(?,?,?,?,?,?,?,?,?)
	`, p.Timestamp.UTC().Format(time.RFC3339Nano), string(mode), p.MTM, p.RealizedPnL, p.UnrealizedPnL,
		p.Charges, p.Spot, p.VIX, p.BaselineMTM)
	return err
}

func (s *Store) ListEquityCurve(limit int) ([]models.EquityPoint, error) {
	return s.ListEquityCurveByMode("", limit)
}

func (s *Store) ListEquityCurveByMode(mode models.ExecutionMode, limit int) ([]models.EquityPoint, error) {
	if limit <= 0 {
		limit = 240
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var rows *sql.Rows
	var err error
	if mode != "" {
		rows, err = s.db.Query(`
			SELECT timestamp, mtm, realized_pnl, unrealized_pnl, charges, spot, vix, baseline_mtm
			FROM (SELECT * FROM equity_curve WHERE mode = ? ORDER BY id DESC LIMIT ?) sub ORDER BY id ASC
		`, string(mode), limit)
	} else {
		rows, err = s.db.Query(`
			SELECT timestamp, mtm, realized_pnl, unrealized_pnl, charges, spot, vix, baseline_mtm
			FROM (SELECT * FROM equity_curve ORDER BY id DESC LIMIT ?) sub ORDER BY id ASC
		`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]models.EquityPoint, 0)
	for rows.Next() {
		var p models.EquityPoint
		var ts string
		if err := rows.Scan(&ts, &p.MTM, &p.RealizedPnL, &p.UnrealizedPnL, &p.Charges, &p.Spot, &p.VIX, &p.BaselineMTM); err != nil {
			return nil, err
		}
		p.Timestamp, _ = time.Parse(time.RFC3339Nano, ts)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) InsertEvent(e models.EngineEvent) (models.EngineEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mode := e.Mode
	if mode == "" {
		mode = models.ModeLiveDry
	}
	e.Mode = mode
	res, err := s.db.Exec(`
		INSERT INTO events(mode, timestamp, level, category, message, data) VALUES(?,?,?,?,?,?)
	`, string(mode), e.Timestamp.UTC().Format(time.RFC3339Nano), e.Level, e.Category, e.Message, e.Data)
	if err != nil {
		return e, err
	}
	e.ID, _ = res.LastInsertId()
	return e, nil
}

func (s *Store) ListEvents(limit int) ([]models.EngineEvent, error) {
	list, _, err := s.QueryEventsByMode("", limit, 0, "", "", "")
	return list, err
}

func (s *Store) QueryEvents(limit, offset int, category, level, search string) ([]models.EngineEvent, int, error) {
	return s.QueryEventsByMode("", limit, offset, category, level, search)
}

// QueryEventsByMode returns paginated, room-filtered events with total count.
func (s *Store) QueryEventsByMode(mode string, limit, offset int, category, level, search string) ([]models.EngineEvent, int, error) {
	if limit <= 0 {
		limit = 250
	}
	if limit > 5000 {
		limit = 5000
	}
	if offset < 0 {
		offset = 0
	}

	conds := make([]string, 0, 4)
	args := make([]any, 0, 6)
	if mode != "" && mode != "all" {
		conds = append(conds, "mode = ?")
		args = append(args, mode)
	}
	if category != "" && category != "ALL" {
		conds = append(conds, "category = ?")
		args = append(args, category)
	}
	if level != "" && level != "ALL" {
		conds = append(conds, "level = ?")
		args = append(args, level)
	}
	if search != "" {
		conds = append(conds, "(message LIKE ? OR data LIKE ?)")
		pat := "%" + search + "%"
		args = append(args, pat, pat)
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var total int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM events `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	queryArgs := append(append([]any(nil), args...), limit, offset)
	rows, err := s.db.Query(`SELECT id, COALESCE(mode,'live-dry'), timestamp, level, category, message, data FROM events `+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]models.EngineEvent, 0)
	for rows.Next() {
		var e models.EngineEvent
		var m, ts string
		if err := rows.Scan(&e.ID, &m, &ts, &e.Level, &e.Category, &e.Message, &e.Data); err != nil {
			return nil, 0, err
		}
		e.Mode = models.ExecutionMode(m)
		e.Timestamp, _ = time.Parse(time.RFC3339Nano, ts)
		out = append(out, e)
	}
	return out, total, rows.Err()
}

func (s *Store) ClearEvents() error {
	return s.ClearEventsByMode("")
}

func (s *Store) ClearEventsByMode(mode string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mode == "" || mode == "all" {
		_, err := s.db.Exec(`DELETE FROM events`)
		return err
	}
	_, err := s.db.Exec(`DELETE FROM events WHERE mode = ?`, mode)
	return err
}

func (s *Store) ListAllEventsAsc() ([]models.EngineEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id, COALESCE(mode,'live-dry'), timestamp, level, category, message, data FROM events ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]models.EngineEvent, 0)
	for rows.Next() {
		var e models.EngineEvent
		var m, ts string
		if err := rows.Scan(&e.ID, &m, &ts, &e.Level, &e.Category, &e.Message, &e.Data); err != nil {
			return nil, err
		}
		e.Mode = models.ExecutionMode(m)
		e.Timestamp, _ = time.Parse(time.RFC3339Nano, ts)
		out = append(out, e)
	}
	return out, rows.Err()
}

// UpsertPhoenixCycle persists multi-round Phoenix recovery state across phone/server restarts.
func (s *Store) UpsertPhoenixCycle(c models.PhoenixCycle) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO phoenix_cycles(
			cycle_id, mode, strategy, underlying, option_type, status,
			round_current, round_max_planned, round_max_original, base_lots,
			base_group_id, last_expiry, cumulative_loss, budgeted_max_loss,
			reserved_margin_inr, next_round_after, updated_at, created_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(cycle_id) DO UPDATE SET
			status=excluded.status,
			round_current=excluded.round_current,
			round_max_planned=excluded.round_max_planned,
			last_expiry=excluded.last_expiry,
			cumulative_loss=excluded.cumulative_loss,
			budgeted_max_loss=excluded.budgeted_max_loss,
			reserved_margin_inr=excluded.reserved_margin_inr,
			next_round_after=excluded.next_round_after,
			updated_at=excluded.updated_at
	`, c.CycleID, string(c.Mode), string(c.Strategy), c.Underlying, c.OptionType, c.Status,
		c.RoundCurrent, c.RoundMaxPlanned, c.RoundMaxOriginal, c.BaseLots,
		c.BaseGroupID, c.LastExpiry, c.CumulativeLoss, c.BudgetedMaxLoss,
		c.ReservedMarginINR, c.NextRoundAfter, c.UpdatedAt.UTC().Format(time.RFC3339Nano),
		c.CreatedAt.UTC().Format(time.RFC3339Nano))
	return err
}

// DeletePhoenixCycle removes an uncompleted Round-0 Phoenix cycle after partial entry rollback.
func (s *Store) DeletePhoenixCycle(cycleID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM phoenix_cycles WHERE cycle_id = ?`, cycleID)
	return err
}

func (s *Store) ListPhoenixCyclesByMode(mode models.ExecutionMode) ([]models.PhoenixCycle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT cycle_id, mode, strategy, underlying, option_type, status,
		       round_current, round_max_planned, round_max_original, base_lots,
		       COALESCE(base_group_id,''), COALESCE(last_expiry,''), cumulative_loss, budgeted_max_loss,
		       reserved_margin_inr, COALESCE(next_round_after,''), updated_at, created_at
		FROM phoenix_cycles WHERE mode = ? ORDER BY updated_at DESC LIMIT 50
	`, string(mode))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]models.PhoenixCycle, 0)
	for rows.Next() {
		var c models.PhoenixCycle
		var m, strat, ua, ca string
		if err := rows.Scan(&c.CycleID, &m, &strat, &c.Underlying, &c.OptionType, &c.Status,
			&c.RoundCurrent, &c.RoundMaxPlanned, &c.RoundMaxOriginal, &c.BaseLots,
			&c.BaseGroupID, &c.LastExpiry, &c.CumulativeLoss, &c.BudgetedMaxLoss,
			&c.ReservedMarginINR, &c.NextRoundAfter, &ua, &ca); err != nil {
			return nil, err
		}
		c.Mode = models.ExecutionMode(m)
		c.Strategy = models.StrategyID(strat)
		c.UpdatedAt, _ = time.Parse(time.RFC3339Nano, ua)
		c.CreatedAt, _ = time.Parse(time.RFC3339Nano, ca)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) InsertReport(r models.AuditReport) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO audit_reports(id, trading_date, title, provider, markdown, net_pnl, baseline_pnl, trade_count, created_at)
		VALUES(?,?,?,?,?,?,?,?,?)
	`, r.ID, r.TradingDate, r.Title, r.Provider, r.Markdown, r.NetPnL, r.BaselinePnL, r.TradeCount,
		r.CreatedAt.UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Store) ListReports(limit int) ([]models.AuditReport, error) {
	if limit <= 0 {
		limit = 30
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT id, trading_date, title, provider, markdown, net_pnl, baseline_pnl, trade_count, created_at
		FROM audit_reports ORDER BY created_at DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]models.AuditReport, 0)
	for rows.Next() {
		var r models.AuditReport
		var ts string
		if err := rows.Scan(&r.ID, &r.TradingDate, &r.Title, &r.Provider, &r.Markdown, &r.NetPnL, &r.BaselinePnL, &r.TradeCount, &ts); err != nil {
			return nil, err
		}
		r.CreatedAt, _ = time.Parse(time.RFC3339Nano, ts)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ClearModeData wipes persisted rows for one execution mode ("live-dry", "replay", "stress") or "all".
func (s *Store) ClearModeData(mode string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mode == "" || mode == "all" {
		for _, q := range []string{
			`DELETE FROM positions`,
			`DELETE FROM orders`,
			`DELETE FROM closed_trades`,
			`DELETE FROM equity_curve`,
			`DELETE FROM regimes`,
			`DELETE FROM events`,
			`DELETE FROM audit_reports`,
			`DELETE FROM phoenix_cycles`,
			`DELETE FROM meta_flags WHERE key LIKE 'kill_switch%'`,
		} {
			if _, err := s.db.Exec(q); err != nil {
				return err
			}
		}
		return nil
	}
	for _, q := range []string{
		`DELETE FROM positions WHERE mode = ?`,
		`DELETE FROM orders WHERE mode = ?`,
		`DELETE FROM closed_trades WHERE mode = ?`,
		`DELETE FROM equity_curve WHERE mode = ?`,
		`DELETE FROM regimes WHERE mode = ?`,
		`DELETE FROM events WHERE mode = ?`,
		`DELETE FROM phoenix_cycles WHERE mode = ?`,
	} {
		if _, err := s.db.Exec(q, mode); err != nil {
			return err
		}
	}
	_, err := s.db.Exec(`DELETE FROM meta_flags WHERE key = ?`, "kill_switch_tripped:"+mode)
	return err
}

func (s *Store) ClearOpenPositionsAndCurve() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`DELETE FROM positions WHERE status = 'OPEN'`); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM equity_curve`)
	return err
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
