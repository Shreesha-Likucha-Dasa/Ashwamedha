package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	db.SetMaxOpenConns(1) // Serialized writes prevent SQLITE_BUSY across goroutines.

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
	return s.db.Close()
}

func (s *Store) Checkpoint() error {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	charges_paid REAL NOT NULL,
	unrealized_pnl REAL NOT NULL,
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
`
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(schema)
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
			id, group_id, strategy, mode, product, exchange, tradingsymbol, strike, option_type, expiry,
			side, quantity, lots, entry_price, current_price, peak_price, stop_loss_price, gtt_trigger_price,
			charges_paid, unrealized_pnl, opened_at, status, closed_at, exit_price, realized_pnl, exit_reason,
			dry_run, gtt_preview
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			current_price=excluded.current_price,
			peak_price=excluded.peak_price,
			stop_loss_price=excluded.stop_loss_price,
			gtt_trigger_price=excluded.gtt_trigger_price,
			charges_paid=excluded.charges_paid,
			unrealized_pnl=excluded.unrealized_pnl,
			status=excluded.status,
			closed_at=excluded.closed_at,
			exit_price=excluded.exit_price,
			realized_pnl=excluded.realized_pnl,
			exit_reason=excluded.exit_reason,
			gtt_preview=excluded.gtt_preview
	`, p.ID, p.GroupID, string(p.Strategy), string(p.Mode), string(p.Product), p.Exchange, p.Tradingsymbol,
		p.Strike, p.OptionType, p.Expiry, p.Side, p.Quantity, p.Lots, p.EntryPrice, p.CurrentPrice, p.PeakPrice,
		p.StopLossPrice, p.GTTTriggerPrice, p.ChargesPaid, p.UnrealizedPnL, p.OpenedAt.UTC().Format(time.RFC3339Nano),
		p.Status, closedAt, p.ExitPrice, p.RealizedPnL, p.ExitReason, boolToInt(p.DryRun), p.GTTPreview)
	return err
}

func (s *Store) ListOpenPositions() ([]models.PositionLeg, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT id, group_id, strategy, mode, product, exchange, tradingsymbol, strike, option_type, expiry,
		       side, quantity, lots, entry_price, current_price, peak_price, stop_loss_price, gtt_trigger_price,
		       charges_paid, unrealized_pnl, opened_at, status, closed_at, exit_price, realized_pnl, exit_reason,
		       dry_run, gtt_preview
		FROM positions WHERE status = 'OPEN' ORDER BY opened_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]models.PositionLeg, 0)
	for rows.Next() {
		var p models.PositionLeg
		var strategy, mode, product, openedAt string
		var closedAt sql.NullString
		var dry int
		if err := rows.Scan(&p.ID, &p.GroupID, &strategy, &mode, &product, &p.Exchange, &p.Tradingsymbol,
			&p.Strike, &p.OptionType, &p.Expiry, &p.Side, &p.Quantity, &p.Lots, &p.EntryPrice, &p.CurrentPrice,
			&p.PeakPrice, &p.StopLossPrice, &p.GTTTriggerPrice, &p.ChargesPaid, &p.UnrealizedPnL, &openedAt,
			&p.Status, &closedAt, &p.ExitPrice, &p.RealizedPnL, &p.ExitReason, &dry, &p.GTTPreview); err != nil {
			return nil, err
		}
		p.Strategy = models.StrategyID(strategy)
		p.Mode = models.ExecutionMode(mode)
		p.Product = models.ProductType(product)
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

func (s *Store) InsertOrder(o models.OrderRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT OR IGNORE INTO orders(
			id, tag, timestamp, mode, strategy, group_id, exchange, tradingsymbol, transaction_type,
			order_type, product, quantity, lots, requested_price, fill_price, charges, slippage,
			status, dry_run, reason, kite_preview, gtt_preview, error
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	`, o.ID, o.Tag, o.Timestamp.UTC().Format(time.RFC3339Nano), string(o.Mode), string(o.Strategy), o.GroupID,
		o.Exchange, o.Tradingsymbol, o.TransactionType, o.OrderType, string(o.Product), o.Quantity, o.Lots,
		o.RequestedPrice, o.FillPrice, o.Charges, o.Slippage, o.Status, boolToInt(o.DryRun),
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

func (s *Store) ListOrders(limit int) ([]models.OrderRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT id, tag, timestamp, mode, strategy, group_id, exchange, tradingsymbol, transaction_type,
		       order_type, product, quantity, lots, requested_price, fill_price, charges, slippage,
		       status, dry_run, reason, kite_preview, gtt_preview, error
		FROM orders ORDER BY timestamp DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]models.OrderRecord, 0)
	for rows.Next() {
		var o models.OrderRecord
		var ts, mode, strategy, product string
		var dry int
		if err := rows.Scan(&o.ID, &o.Tag, &ts, &mode, &strategy, &o.GroupID, &o.Exchange, &o.Tradingsymbol,
			&o.TransactionType, &o.OrderType, &product, &o.Quantity, &o.Lots, &o.RequestedPrice, &o.FillPrice,
			&o.Charges, &o.Slippage, &o.Status, &dry, &o.Reason, &o.KitePreview, &o.GTTPreview, &o.Error); err != nil {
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
	if limit <= 0 {
		limit = 200
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT id, group_id, trading_date, mode, strategy, product, symbol, side, quantity,
		       entry_price, exit_price, gross_pnl, charges, net_pnl, opened_at, closed_at, exit_reason, ai_filtered
		FROM closed_trades ORDER BY closed_at DESC LIMIT ?
	`, limit)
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
	risks, _ := json.Marshal(r.KeyRisks)
	_, err := s.db.Exec(`
		INSERT INTO regimes(
			id, timestamp, provider, model, regime, strategy, direction, conviction,
			risk_multiplier, allow_new_entries, reasoning, key_risks_json, fallback, raw_error, latency_ms
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	`, r.ID, r.Timestamp.UTC().Format(time.RFC3339Nano), r.Provider, r.Model, string(r.Regime),
		string(r.Strategy), r.Direction, r.Conviction, r.RiskMultiplier, boolToInt(r.AllowNewEntries),
		r.Reasoning, string(risks), boolToInt(r.Fallback), r.RawError, r.LatencyMs)
	return err
}

func (s *Store) ListRegimes(limit int) ([]models.RegimeDecision, error) {
	if limit <= 0 {
		limit = 40
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT id, timestamp, provider, model, regime, strategy, direction, conviction,
		       risk_multiplier, allow_new_entries, reasoning, key_risks_json, fallback, raw_error, latency_ms
		FROM regimes ORDER BY timestamp DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]models.RegimeDecision, 0)
	for rows.Next() {
		var r models.RegimeDecision
		var ts, regime, strategy, risksJSON string
		var allow, fb int
		if err := rows.Scan(&r.ID, &ts, &r.Provider, &r.Model, &regime, &strategy, &r.Direction,
			&r.Conviction, &r.RiskMultiplier, &allow, &r.Reasoning, &risksJSON, &fb, &r.RawError, &r.LatencyMs); err != nil {
			return nil, err
		}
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
	if limit <= 0 {
		limit = 240
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT timestamp, mtm, realized_pnl, unrealized_pnl, charges, spot, vix, baseline_mtm
		FROM (SELECT * FROM equity_curve ORDER BY id DESC LIMIT ?) sub ORDER BY id ASC
	`, limit)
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
	res, err := s.db.Exec(`
		INSERT INTO events(timestamp, level, category, message, data) VALUES(?,?,?,?,?)
	`, e.Timestamp.UTC().Format(time.RFC3339Nano), e.Level, e.Category, e.Message, e.Data)
	if err != nil {
		return e, err
	}
	e.ID, _ = res.LastInsertId()
	return e, nil
}

func (s *Store) ListEvents(limit int) ([]models.EngineEvent, error) {
	list, _, err := s.QueryEvents(limit, 0, "", "", "")
	return list, err
}

// QueryEvents returns paginated, filtered events along with the total matching row count
// so older session logs are never lost as the log grows.
func (s *Store) QueryEvents(limit, offset int, category, level, search string) ([]models.EngineEvent, int, error) {
	if limit <= 0 {
		limit = 250
	}
	if limit > 5000 {
		limit = 5000
	}
	if offset < 0 {
		offset = 0
	}

	conds := make([]string, 0, 3)
	args := make([]any, 0, 5)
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
		where = "WHERE " + conds[0]
		for i := 1; i < len(conds); i++ {
			where += " AND " + conds[i]
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var total int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM events `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	queryArgs := append(append([]any(nil), args...), limit, offset)
	rows, err := s.db.Query(`SELECT id, timestamp, level, category, message, data FROM events `+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]models.EngineEvent, 0)
	for rows.Next() {
		var e models.EngineEvent
		var ts string
		if err := rows.Scan(&e.ID, &ts, &e.Level, &e.Category, &e.Message, &e.Data); err != nil {
			return nil, 0, err
		}
		e.Timestamp, _ = time.Parse(time.RFC3339Nano, ts)
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// ClearEvents deletes only event log rows, keeping trades, orders, positions, and settings intact.
func (s *Store) ClearEvents() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM events`)
	return err
}

func (s *Store) ListAllEventsAsc() ([]models.EngineEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id, timestamp, level, category, message, data FROM events ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]models.EngineEvent, 0)
	for rows.Next() {
		var e models.EngineEvent
		var ts string
		if err := rows.Scan(&e.ID, &ts, &e.Level, &e.Category, &e.Message, &e.Data); err != nil {
			return nil, err
		}
		e.Timestamp, _ = time.Parse(time.RFC3339Nano, ts)
		out = append(out, e)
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
	} {
		if _, err := s.db.Exec(q, mode); err != nil {
			return err
		}
	}
	_, err := s.db.Exec(`DELETE FROM meta_flags WHERE key = ?`, "kill_switch_tripped:"+mode)
	return err
}

func (s *Store) ListOpenPositionsByMode(mode models.ExecutionMode) ([]models.PositionLeg, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT id, group_id, strategy, mode, product, exchange, tradingsymbol, strike, option_type, expiry,
		       side, quantity, lots, entry_price, current_price, peak_price, stop_loss_price, gtt_trigger_price,
		       charges_paid, unrealized_pnl, opened_at, status, closed_at, exit_price, realized_pnl, exit_reason,
		       dry_run, gtt_preview
		FROM positions WHERE status = 'OPEN' AND mode = ? ORDER BY opened_at ASC
	`, string(mode))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]models.PositionLeg, 0)
	for rows.Next() {
		var p models.PositionLeg
		var strategy, m, product, openedAt string
		var closedAt sql.NullString
		var dry int
		if err := rows.Scan(&p.ID, &p.GroupID, &strategy, &m, &product, &p.Exchange, &p.Tradingsymbol,
			&p.Strike, &p.OptionType, &p.Expiry, &p.Side, &p.Quantity, &p.Lots, &p.EntryPrice, &p.CurrentPrice,
			&p.PeakPrice, &p.StopLossPrice, &p.GTTTriggerPrice, &p.ChargesPaid, &p.UnrealizedPnL, &openedAt,
			&p.Status, &closedAt, &p.ExitPrice, &p.RealizedPnL, &p.ExitReason, &dry, &p.GTTPreview); err != nil {
			return nil, err
		}
		p.Strategy = models.StrategyID(strategy)
		p.Mode = models.ExecutionMode(m)
		p.Product = models.ProductType(product)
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

func (s *Store) ListOrdersByMode(mode models.ExecutionMode, limit int) ([]models.OrderRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT id, tag, timestamp, mode, strategy, group_id, exchange, tradingsymbol, transaction_type,
		       order_type, product, quantity, lots, requested_price, fill_price, charges, slippage,
		       status, dry_run, reason, kite_preview, gtt_preview, error
		FROM orders WHERE mode = ? ORDER BY timestamp DESC LIMIT ?
	`, string(mode), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]models.OrderRecord, 0)
	for rows.Next() {
		var o models.OrderRecord
		var ts, m, strategy, product string
		var dry int
		if err := rows.Scan(&o.ID, &o.Tag, &ts, &m, &strategy, &o.GroupID, &o.Exchange, &o.Tradingsymbol,
			&o.TransactionType, &o.OrderType, &product, &o.Quantity, &o.Lots, &o.RequestedPrice, &o.FillPrice,
			&o.Charges, &o.Slippage, &o.Status, &dry, &o.Reason, &o.KitePreview, &o.GTTPreview, &o.Error); err != nil {
			return nil, err
		}
		o.Timestamp, _ = time.Parse(time.RFC3339Nano, ts)
		o.Mode = models.ExecutionMode(m)
		o.Strategy = models.StrategyID(strategy)
		o.Product = models.ProductType(product)
		o.DryRun = dry != 0
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Store) ListClosedTradesByMode(mode models.ExecutionMode, limit int) ([]models.ClosedTrade, error) {
	if limit <= 0 {
		limit = 200
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT id, group_id, trading_date, mode, strategy, product, symbol, side, quantity,
		       entry_price, exit_price, gross_pnl, charges, net_pnl, opened_at, closed_at, exit_reason, ai_filtered
		FROM closed_trades WHERE mode = ? ORDER BY closed_at DESC LIMIT ?
	`, string(mode), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]models.ClosedTrade, 0)
	for rows.Next() {
		var t models.ClosedTrade
		var m, strategy, product, openedAt, closedAt string
		var aiF int
		if err := rows.Scan(&t.ID, &t.GroupID, &t.TradingDate, &m, &strategy, &product, &t.Symbol,
			&t.Side, &t.Quantity, &t.EntryPrice, &t.ExitPrice, &t.GrossPnL, &t.Charges, &t.NetPnL,
			&openedAt, &closedAt, &t.ExitReason, &aiF); err != nil {
			return nil, err
		}
		t.Mode = models.ExecutionMode(m)
		t.Strategy = models.StrategyID(strategy)
		t.Product = models.ProductType(product)
		t.OpenedAt, _ = time.Parse(time.RFC3339Nano, openedAt)
		t.ClosedAt, _ = time.Parse(time.RFC3339Nano, closedAt)
		t.AIFiltered = aiF != 0
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) ListEquityCurveByMode(mode models.ExecutionMode, limit int) ([]models.EquityPoint, error) {
	if limit <= 0 {
		limit = 240
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT timestamp, mtm, realized_pnl, unrealized_pnl, charges, spot, vix, baseline_mtm
		FROM (SELECT * FROM equity_curve WHERE mode = ? ORDER BY id DESC LIMIT ?) sub ORDER BY id ASC
	`, string(mode), limit)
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

// ResetSessionData clears open positions and transient equity curve when starting a new replay/stress run.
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
