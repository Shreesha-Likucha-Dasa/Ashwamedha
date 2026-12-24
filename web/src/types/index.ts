export type ExecutionMode = 'live-dry' | 'replay' | 'stress';
export type AIMode = 'live' | 'mock';
export type ProductType = 'MIS' | 'NRML';
export type StrategyID = 'P1' | 'P2' | 'P3' | 'P4' | 'P5' | 'S0' | 'S1' | 'S2' | 'S3';
export type SelectionMode = 'AUTO' | 'MANUAL';
export type RegimeLabel = 'RANGE_BOUND' | 'VOLATILITY_EXPANSION' | 'TRENDING' | 'NO_TRADE_HAZARD';
export type StressScenario = 'flash_crash' | 'vix_surge' | 'whipsaw_chop' | 'ai_outage' | 'illiquid_exit';

export interface RegimeDecision {
  id: string;
  mode?: ExecutionMode;
  timestamp: string;
  provider: string;
  model: string;
  regime: RegimeLabel;
  strategy: StrategyID;
  direction: string;
  conviction: number;
  risk_multiplier: number;
  allow_new_entries: boolean;
  reasoning: string;
  key_risks: string[];
  fallback: boolean;
  raw_error?: string;
  latency_ms: number;
}

export interface MarketSnapshot {
  timestamp: string;
  underlying: string;
  spot: number;
  spot_open: number;
  spot_high: number;
  spot_low: number;
  prev_close: number;
  vwap: number;
  orb_high: number;
  orb_low: number;
  vix: number;
  vix_open: number;
  atr15: number;
  trend_7d_pct?: number;
  expiry: string;
  dte: number;
  trading_dte?: number;
  lot_size: number;
  strike_step?: number;
  is_stock?: boolean;
  source: string;
  step_index: number;
  total_steps: number;
  session_label: string;
  data_quality?: string;
  data_note?: string;
  simulate_ai_outage?: boolean;
  illiquid_exit?: boolean;
}

export interface ScannerCandidate {
  underlying: string;
  category: 'INDEX' | 'STOCK';
  strategy: StrategyID;
  score: number;
  spot: number;
  expiry: string;
  dte: number;
  trading_dte: number;
  e_day_label: string;
  delivery_status: string;
  spread_pct: number;
  ltp_dev_pct: number;
  cost_pct?: number;
  required_margin_inr: number;
  phoenix_rounds_planned?: number;
  eligible: boolean;
  reason: string;
  rank: number;
  trend_align_pct?: number;
  compression_ratio?: number;
}

export interface PhoenixCycle {
  cycle_id: string;
  mode: ExecutionMode;
  strategy: StrategyID;
  underlying: string;
  option_type: string;
  status: string;
  round_current: number;
  round_max_planned: number;
  round_max_original: number;
  base_lots: number;
  base_group_id: string;
  last_expiry: string;
  cumulative_loss: number;
  budgeted_max_loss: number;
  reserved_margin_inr: number;
  next_round_after?: string;
  updated_at: string;
  created_at: string;
}

export interface PositionLeg {
  id: string;
  group_id: string;
  strategy: StrategyID;
  mode: ExecutionMode;
  product: ProductType;
  underlying?: string;
  exchange: string;
  tradingsymbol: string;
  strike: number;
  option_type: string;
  expiry: string;
  side: 'BUY' | 'SELL';
  quantity: number;
  lots: number;
  entry_price: number;
  current_price: number;
  peak_price: number;
  stop_loss_price: number;
  gtt_trigger_price: number;
  charges_paid: number;
  unrealized_pnl: number;
  group_net_credit?: number;
  group_peak_mtm?: number;
  mfe_activated?: boolean;
  cycle_id?: string;
  phoenix_round?: number;
  exit_attempts?: number;
  exit_order_id?: string;
  opened_at: string;
  status: string;
  exit_reason?: string;
  dry_run: boolean;
  gtt_preview?: string;
}

export interface OrderRecord {
  id: string;
  tag: string;
  kite_order_id?: string;
  timestamp: string;
  mode: ExecutionMode;
  strategy: StrategyID;
  group_id: string;
  exchange: string;
  tradingsymbol: string;
  transaction_type: 'BUY' | 'SELL';
  order_type: string;
  product: ProductType;
  quantity: number;
  lots: number;
  filled_qty?: number;
  modify_count?: number;
  requested_price: number;
  fill_price: number;
  charges: number;
  slippage: number;
  status: string;
  dry_run: boolean;
  reason: string;
  kite_preview?: string;
  gtt_preview?: string;
  error?: string;
}

export interface ClosedTrade {
  id: string;
  group_id: string;
  trading_date: string;
  mode: ExecutionMode;
  strategy: StrategyID;
  product: ProductType;
  symbol: string;
  side: string;
  quantity: number;
  entry_price: number;
  exit_price: number;
  gross_pnl: number;
  charges: number;
  net_pnl: number;
  opened_at: string;
  closed_at: string;
  exit_reason: string;
  ai_filtered: boolean;
}

export interface EquityPoint {
  timestamp: string;
  mtm: number;
  realized_pnl: number;
  unrealized_pnl: number;
  charges: number;
  spot: number;
  vix: number;
  baseline_mtm: number;
}

export interface EngineEvent {
  id: number;
  mode?: ExecutionMode;
  timestamp: string;
  level: string;
  category: string;
  message: string;
  data?: string;
}

export interface AuditReport {
  id: string;
  trading_date: string;
  title: string;
  provider: string;
  markdown: string;
  net_pnl: number;
  baseline_pnl: number;
  trade_count: number;
  created_at: string;
}

export interface BenchmarkSummary {
  ai_filtered_pnl: number;
  raw_baseline_pnl: number;
  alpha_inr: number;
  ai_filtered_trades: number;
  ai_win_rate_pct: number;
  max_drawdown_inr: number;
  total_charges_inr: number;
}

export interface KillSwitchStatus {
  tripped: boolean;
  reason?: string;
  tripped_at?: string;
  mtm_at_trip?: number;
  loss_limit: number;
  lock_file: string;
}

export interface KiteSessionStatus {
  connected: boolean;
  user_id: string;
  binary_found: boolean;
  binary_path: string;
  config_path: string;
  token_present: boolean;
  status_message: string;
  last_checked_at: string;
  doctor_raw?: string;
}

export interface SystemHostMetrics {
  hostname: string;
  os: string;
  arch: string;
  cpu_percent: number;
  total_ram_mb: number;
  used_ram_mb: number;
  disk_total_gb: number;
  disk_free_gb: number;
  battery_pct?: number;
  charging?: boolean;
  temp_c?: number;
  access_url: string;
  lan_url?: string;
  ts_mode: string;
}

export interface Settings {
  allow_live: boolean;
  default_mode: ExecutionMode;
  default_product: ProductType;
  selection_mode: SelectionMode;
  manual_strategy: StrategyID;
  underlying: string;
  scanner_enabled: boolean;
  scanner_interval_min: number;
  enabled_strategies: Record<string, boolean>;
  max_concurrent_baskets: number;
  phoenix_reserve_pct: number;
  bhavcopy_dir: string;
  bhavcopy_auto_sync: boolean;
  bhavcopy_sync_hhmm: string;
  bhavcopy_sync_lookback_days: number;
  bhavcopy_sync_fo_ban: boolean;
  bhavcopy_sync_url_template: string;
  min_scanner_score: number;
  max_spread_pct_index: number;
  max_spread_pct_stock: number;
  max_cheap_spread_pts: number;
  min_option_ltp: number;
  max_ltp_dev_pct: number;
  entry_timeout_sec: number;
  live_poll_interval_sec: number;
  live_cadence_mode: 'scheduled' | 'continuous';
  scheduled_checkpoints_ist: string[];
  eod_decision_hhmm: string;
  eval_sl_eod_only: boolean;
  use_market_order_liquid_exit: boolean;
  index_min_dte_exit: number;
  stock_long_exit_e_day: number;
  stock_short_exit_e_day: number;
  phoenix_min_rounds: number;
  phoenix_min_trigger_loss_inr: number;
  phoenix_max_cycle_loss_inr: number;
  p5_cost_pct_min: number;
  p5_cost_pct_max: number;
  p5_comb_sl_pct: number;
  p5_min_leg_volume: number;
  max_single_debit_pct: number;
  lot_size: number;
  base_lots: number;
  max_lots: number;
  max_daily_loss_inr: number;
  nrml_max_daily_loss_inr: number;
  max_daily_orders: number;
  slippage_pts: number;
  expiry_mode: 'auto_roll' | 'nearest' | 'next';
  leg_stop_loss_pct: number;
  combined_target_pct: number;
  combined_stop_pct: number;
  s2_time_stop_min: number;
  s2_trail_activate_pct: number;
  s2_trail_lock_pct: number;
  s2_combined_stop_pct: number;
  s1_wing_steps: number;
  s3_short_offset_steps: number;
  s3_hedge_offset_steps: number;
  nrml_min_dte_exit: number;
  entry_start_hhmm: string;
  intraday_exit_hhmm: string;
  ai_scan_interval_min: number;
  ai_provider: 'gemini' | 'claude';
  ai_mode: AIMode;
  gemini_api_key: string;
  gemini_model: string;
  claude_api_key: string;
  claude_model: string;
  fno_ban_list: string[];
  margin_capital_inr: number;
  compound_profits_for_margin: boolean;
  reentry_cooldown_min: number;
  max_entries_per_day: number;
  replay_auto_unlock_next_day: boolean;
}

export interface DashboardState {
  now: string;
  now_ist: string;
  is_virtual_clock: boolean;
  mode: ExecutionMode;
  ai_mode: AIMode;
  running: boolean;
  paused: boolean;
  replay_speed: number;
  scenario?: StressScenario;
  unsafe_live_flag: boolean;
  allow_live_config: boolean;
  effective_dry_run: boolean;
  selection_mode: SelectionMode;
  manual_strategy: StrategyID;
  active_strategy: StrategyID;
  scanner_enabled: boolean;
  scanner_candidates: ScannerCandidate[];
  active_phoenix?: PhoenixCycle;
  phoenix_cycles: PhoenixCycle[];
  exit_pending_manual_count: number;
  session_expired_alert?: string;
  live_paused_expired?: boolean;
  next_checkpoint_ist?: string;
  last_checkpoint_ist?: string;
  universe_sources?: Record<string, string>;
  bhavcopy_dir_detected?: string;
  bhavcopy_available?: boolean;
  replay_source?: 'bhavcopy' | 'candles';
  product: ProductType;
  expiry_mode: 'auto_roll' | 'nearest' | 'next';
  mtm: number;
  realized_pnl: number;
  unrealized_pnl: number;
  total_charges: number;
  capital_allocated_inr: number;
  margin_used_inr: number;
  available_funds_inr: number;
  current_equity_inr: number;
  return_pct: number;
  entries_today: number;
  max_entries_per_day: number;
  reentry_cooldown_min: number;
  ai_scan_interval_min: number;
  next_ai_check_in_sec: number;
  daily_order_count: number;
  snapshot?: MarketSnapshot;
  positions: PositionLeg[];
  recent_orders: OrderRecord[];
  regime?: RegimeDecision;
  kill_switch: KillSwitchStatus;
  kite_session: KiteSessionStatus;
  equity_curve: EquityPoint[];
  benchmark: BenchmarkSummary;
  host: SystemHostMetrics;
  last_reconcile_msg: string;
  data_dir: string;
}

export interface InstrumentInfo {
  symbol: string;
  display_name: string;
  spot_instrument: string;
  instrument_token: string;
  category: 'INDEX' | 'STOCK';
  default_lot_size: number;
  default_strike_step: number;
  fallback_spot: number;
}

export interface BhavcopyStatus {
  bhavcopy_dir: string;
  available: boolean;
  earliest_date?: string;
  latest_date?: string;
  file_count: number;
  disk_size_mb: number;
  skipped_corrupt: number;
  in_progress: boolean;
  auto_sync_enabled: boolean;
  auto_sync_hhmm: string;
  next_auto_sync_ist?: string;
  last_sync_at?: string;
  last_result?: string;
  last_error?: string;
  fo_ban_latest_date?: string;
  fo_ban_count: number;
}

export interface JournalPayload {
  trades: ClosedTrade[];
  reports: AuditReport[];
  orders: OrderRecord[];
  benchmark: BenchmarkSummary;
}
