package feed

import (
	"archive/zip"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/instruments"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

// BhavcopyOptionBar holds one daily UDiFF NSE F&O Bhavcopy OHLC row for an option contract.
type BhavcopyOptionBar struct {
	Date       string
	Symbol     string
	Expiry     string
	Strike     int
	OptionType string
	Tradingsym string
	Open       float64
	High       float64
	Low        float64
	Close      float64
	Settle     float64
	Underlying float64
	OI         int64
	Volume     int64
	LotSize    int
}

// BhavcopySymbolDay holds all option contracts for one underlying on one trading date.
type BhavcopySymbolDay struct {
	Date       string
	Symbol     string
	Underlying float64
	LotSize    int
	Expiries   []string
	ByExpiry   map[string][]BhavcopyOptionBar
}

// BhavcopyDataset stores real daily NSE F&O option prices filtered to selected symbols.
type BhavcopyDataset struct {
	Dates    []string
	ByDaySym map[string]map[string]*BhavcopySymbolDay // date -> symbol -> day
}

// LoadBhavcopyDir loads all UDiFF `*_fo_bhavcopy.zip` files under dir (recursively across month subdirs),
// keeping only IDO/STO rows for the requested symbols so memory stays compact and loads fast.
func LoadBhavcopyDir(dir string, symbols []string) (*BhavcopyDataset, error) {
	return LoadBhavcopyDirRange(dir, symbols, "", "")
}

// LoadBhavcopyDirRange loads only UDiFF `*_fo_bhavcopy.zip` files whose YYYY-MM-DD filename prefix
// falls inside [fromDate, toDate] inclusive (empty bounds mean unbounded).
func LoadBhavcopyDirRange(dir string, symbols []string, fromDate, toDate string) (*BhavcopyDataset, error) {
	want := make(map[string]bool, len(symbols))
	for _, s := range symbols {
		u := strings.ToUpper(strings.TrimSpace(s))
		if u != "" {
			want[u] = true
		}
	}

	var zips []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), "_fo_bhavcopy.zip") {
			if len(d.Name()) >= 10 {
				dt := d.Name()[:10]
				if (fromDate != "" && dt < fromDate) || (toDate != "" && dt > toDate) {
					return nil
				}
			}
			zips = append(zips, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(zips)
	if len(zips) == 0 {
		return nil, fmt.Errorf("no *_fo_bhavcopy.zip files found under %s", dir)
	}

	ds := &BhavcopyDataset{
		Dates:    make([]string, 0, len(zips)),
		ByDaySym: make(map[string]map[string]*BhavcopySymbolDay, len(zips)),
	}
	for _, zp := range zips {
		td, dayMap, perr := parseBhavcopyZip(zp, want)
		if perr != nil || td == "" {
			continue
		}
		ds.Dates = append(ds.Dates, td)
		ds.ByDaySym[td] = dayMap
	}
	sort.Strings(ds.Dates)
	return ds, nil
}

func parseBhavcopyZip(zipPath string, want map[string]bool) (string, map[string]*BhavcopySymbolDay, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", nil, err
	}
	defer zr.Close()

	var csvFile *zip.File
	for _, f := range zr.File {
		if strings.HasSuffix(strings.ToLower(f.Name), ".csv") {
			csvFile = f
			break
		}
	}
	if csvFile == nil {
		return "", nil, fmt.Errorf("no csv inside %s", zipPath)
	}
	rc, err := csvFile.Open()
	if err != nil {
		return "", nil, err
	}
	defer rc.Close()

	r := csv.NewReader(rc)
	header, err := r.Read()
	if err != nil {
		return "", nil, err
	}
	col := make(map[string]int, len(header))
	for i, h := range header {
		col[strings.TrimSpace(h)] = i
	}
	idx := func(name string) int {
		if i, ok := col[name]; ok {
			return i
		}
		return -1
	}
	iDt := idx("TradDt")
	iTp := idx("FinInstrmTp")
	iSym := idx("TckrSymb")
	iExp := idx("XpryDt")
	iStrk := idx("StrkPric")
	iOpt := idx("OptnTp")
	iNm := idx("FinInstrmNm")
	iO, iH, iL, iC := idx("OpnPric"), idx("HghPric"), idx("LwPric"), idx("ClsPric")
	iSet := idx("SttlmPric")
	iUnd := idx("UndrlygPric")
	iOI, iVol, iLot := idx("OpnIntrst"), idx("TtlTradgVol"), idx("NewBrdLotQty")

	dayMap := make(map[string]*BhavcopySymbolDay)
	tradeDate := ""
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(rec) <= iSym {
			continue
		}
		tp := strings.TrimSpace(rec[iTp])
		if tp != "IDO" && tp != "STO" {
			continue
		}
		sym := strings.ToUpper(strings.TrimSpace(rec[iSym]))
		if len(want) > 0 && !want[sym] {
			continue
		}
		opt := strings.ToUpper(strings.TrimSpace(rec[iOpt]))
		if opt != "CE" && opt != "PE" {
			continue
		}
		dt := strings.TrimSpace(rec[iDt])
		if tradeDate == "" {
			tradeDate = dt
		}
		exp := strings.TrimSpace(rec[iExp])
		strkF, _ := strconv.ParseFloat(strings.TrimSpace(rec[iStrk]), 64)
		strike := int(math.Round(strkF))
		if math.Abs(strkF-float64(strike)) > 0.01 {
			continue
		}
		o, _ := strconv.ParseFloat(strings.TrimSpace(rec[iO]), 64)
		h, _ := strconv.ParseFloat(strings.TrimSpace(rec[iH]), 64)
		l, _ := strconv.ParseFloat(strings.TrimSpace(rec[iL]), 64)
		c, _ := strconv.ParseFloat(strings.TrimSpace(rec[iC]), 64)
		settle, _ := strconv.ParseFloat(strings.TrimSpace(rec[iSet]), 64)
		und, _ := strconv.ParseFloat(strings.TrimSpace(rec[iUnd]), 64)
		oi, _ := strconv.ParseInt(strings.TrimSpace(rec[iOI]), 10, 64)
		vol, _ := strconv.ParseInt(strings.TrimSpace(rec[iVol]), 10, 64)
		lot, _ := strconv.Atoi(strings.TrimSpace(rec[iLot]))
		tsym := ""
		if iNm >= 0 && iNm < len(rec) {
			tsym = strings.TrimSpace(rec[iNm])
		}
		if tsym == "" {
			tsym = FormatZerodhaNFOSymbol(sym, exp, strike, opt)
		}

		sd := dayMap[sym]
		if sd == nil {
			sd = &BhavcopySymbolDay{
				Date:     dt,
				Symbol:   sym,
				ByExpiry: make(map[string][]BhavcopyOptionBar),
			}
			dayMap[sym] = sd
		}
		if und > 0 && sd.Underlying == 0 {
			sd.Underlying = und
		}
		if lot > 0 && sd.LotSize == 0 {
			sd.LotSize = lot
		}
		if _, exists := sd.ByExpiry[exp]; !exists {
			sd.Expiries = append(sd.Expiries, exp)
		}
		sd.ByExpiry[exp] = append(sd.ByExpiry[exp], BhavcopyOptionBar{
			Date: dt, Symbol: sym, Expiry: exp, Strike: strike, OptionType: opt,
			Tradingsym: tsym, Open: o, High: h, Low: l, Close: c, Settle: settle,
			Underlying: und, OI: oi, Volume: vol, LotSize: lot,
		})
	}
	for _, sd := range dayMap {
		sort.Strings(sd.Expiries)
	}
	return tradeDate, dayMap, nil
}

// PickMonthlyExpiry mirrors Straddle Lab's `pick_monthly_expiry`:
// chooses the earliest expiry >= tradeDate in the same month if >= 1 exists, else the next month's last expiry.
func PickMonthlyExpiry(tradeDate string, expiries []string) string {
	ym := ""
	if len(tradeDate) >= 7 {
		ym = tradeDate[:7]
	}
	var sameMonth []string
	var later []string
	for _, e := range expiries {
		if e < tradeDate {
			continue
		}
		if len(e) >= 7 && e[:7] == ym {
			sameMonth = append(sameMonth, e)
		} else {
			later = append(later, e)
		}
	}
	if len(sameMonth) > 0 {
		sort.Strings(sameMonth)
		return sameMonth[len(sameMonth)-1]
	}
	if len(later) > 0 {
		sort.Strings(later)
		nextYM := later[0][:7]
		var mExps []string
		for _, e := range later {
			if len(e) >= 7 && e[:7] == nextYM {
				mExps = append(mExps, e)
			}
		}
		return mExps[len(mExps)-1]
	}
	return ""
}

// BhavcopyReplayFeed replays real daily EOD NSE F&O Bhavcopy option close prices for one underlying
// on VirtualClock (stamped at 15:05 IST) with zero synthetic Black-Scholes pricing.
type BhavcopyReplayFeed struct {
	vclk       *clock.VirtualClock
	ds         *BhavcopyDataset
	symbol     string
	info       models.InstrumentInfo
	idx        int
	dailyClose []float64
}

func NewBhavcopyReplayFeed(vclk *clock.VirtualClock, ds *BhavcopyDataset, symbol string) *BhavcopyReplayFeed {
	info := instruments.Lookup(symbol)
	return &BhavcopyReplayFeed{
		vclk:   vclk,
		ds:     ds,
		symbol: info.Symbol,
		info:   info,
	}
}

func (f *BhavcopyReplayFeed) Name() string               { return "Bhavcopy Daily EOD Replay" }
func (f *BhavcopyReplayFeed) Mode() models.ExecutionMode { return models.ModeReplay }
func (f *BhavcopyReplayFeed) Reset()                     { f.idx = 0; f.dailyClose = nil }

func (f *BhavcopyReplayFeed) Next(_ context.Context) (*models.MarketSnapshot, bool, error) {
	if f.ds == nil || f.idx >= len(f.ds.Dates) {
		return nil, false, nil
	}
	dt := f.ds.Dates[f.idx]
	f.idx++
	day, ok := f.ds.ByDaySym[dt][f.symbol]
	if !ok || day == nil || day.Underlying <= 0 {
		// Skip date for this symbol cleanly by advancing to next date.
		return f.Next(context.Background())
	}

	ts, _ := time.ParseInLocation("2006-01-02 15:05", dt+" 15:05", clock.IST)
	if f.vclk != nil {
		f.vclk.Set(ts)
	}
	exp := PickMonthlyExpiry(dt, day.Expiries)
	bars := day.ByExpiry[exp]
	quotes := make(map[string]models.OptionQuote, len(bars))
	lot := 0
	for _, b := range bars {
		if b.LotSize > 0 {
			lot = b.LotSize
			break
		}
	}
	if lot <= 0 {
		lot = day.LotSize
	}
	if lot <= 0 {
		lot = f.info.DefaultLotSize
	}
	strikes := make([]int, 0, len(bars)/2)
	strikeSeen := make(map[int]bool)
	dte := computeDTE(ts, exp)
	for _, b := range bars {
		if b.Close <= 0 && b.Settle <= 0 {
			continue
		}
		px := b.Close
		if px <= 0 {
			px = b.Settle
		}
		buyD, sellD := BuildSyntheticDepth(px, px, lot, false)
		quotes[b.Tradingsym] = models.OptionQuote{
			Tradingsymbol: b.Tradingsym,
			Exchange:      "NFO",
			Strike:        b.Strike,
			OptionType:    b.OptionType,
			Expiry:        b.Expiry,
			DTE:           dte,
			LTP:           px,
			Open:          b.Open,
			High:          b.High,
			Low:           b.Low,
			Bid:           px,
			Ask:           px,
			OI:            b.OI,
			Volume:        b.Volume,
			BuyDepth:      buyD,
			SellDepth:     sellD,
		}
		if !strikeSeen[b.Strike] {
			strikeSeen[b.Strike] = true
			strikes = append(strikes, b.Strike)
		}
	}
	sort.Ints(strikes)
	step := instruments.InferStepFromStrikes(strikes, f.info.DefaultStrikeStep)

	prevClose := day.Underlying
	trend7D := 0.0
	if len(f.dailyClose) > 0 {
		prevClose = f.dailyClose[len(f.dailyClose)-1]
		lb := max(0, len(f.dailyClose)-7)
		if base := f.dailyClose[lb]; base > 0 {
			trend7D = round2((day.Underlying - base) / base * 100.0)
		}
	}
	f.dailyClose = append(f.dailyClose, day.Underlying)

	return &models.MarketSnapshot{
		Timestamp:    ts,
		Underlying:   f.info.Symbol,
		Spot:         round2(day.Underlying),
		SpotOpen:     round2(day.Underlying),
		SpotHigh:     round2(day.Underlying),
		SpotLow:      round2(day.Underlying),
		PrevClose:    round2(prevClose),
		VWAP:         round2(day.Underlying),
		ORBHigh:      round2(day.Underlying),
		ORBLow:       round2(day.Underlying),
		VIX:          13.8,
		VIXOpen:      13.8,
		Trend7DPct:   trend7D,
		Expiry:       exp,
		DTE:          dte,
		TradingDTE:   risk.TradingDaysToExpiry(ts, exp),
		LotSize:      lot,
		StrikeStep:   step,
		IsStock:      f.info.Category == "STOCK",
		Quotes:       quotes,
		Source:       "bhavcopy",
		StepIndex:    f.idx,
		TotalSteps:   len(f.ds.Dates),
		SessionLabel: fmt.Sprintf("Bhavcopy %s • %s", dt, f.info.Symbol),
		DataQuality:  "NSE_BHAVCOPY_EOD",
	}, true, nil
}

// DetectBhavcopyDir checks configured path then common local archive locations, returning the
// first directory that contains UDiFF `*_fo_bhavcopy.zip` files (empty string if none found).
func DetectBhavcopyDir(configured string) string {
	candidates := []string{}
	if s := strings.TrimSpace(configured); s != "" {
		candidates = append(candidates, s)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(wd, "..", "trading-strategies", "nse_fo_bhavcopy", "2026"),
			filepath.Join(wd, "data", "bhavcopy"),
		)
	}
	candidates = append(candidates,
		"/home/shreesha/Downloads/projects/trading-strategies/nse_fo_bhavcopy/2026",
		"/data/local/tmp/kite-edge/bhavcopy",
	)
	for _, dir := range candidates {
		found := false
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return filepath.SkipDir
			}
			if !d.IsDir() && strings.HasSuffix(d.Name(), "_fo_bhavcopy.zip") {
				found = true
				return io.EOF
			}
			return nil
		})
		if found {
			if abs, err := filepath.Abs(dir); err == nil {
				return abs
			}
			return dir
		}
	}
	return ""
}

// LoadFOBanCSV reads `fo_ban_history.csv` (`date,symbol`) into date -> set(SYMBOL) without external deps.
func LoadFOBanCSV(csvPath string) map[string]map[string]bool {
	out := make(map[string]map[string]bool)
	f, err := os.Open(csvPath)
	if err != nil {
		return out
	}
	defer f.Close()
	r := csv.NewReader(f)
	header, err := r.Read()
	if err != nil {
		return out
	}
	dIdx, sIdx := 0, 1
	for i, h := range header {
		switch strings.ToLower(strings.TrimSpace(h)) {
		case "date":
			dIdx = i
		case "symbol":
			sIdx = i
		}
	}
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(rec) <= max(dIdx, sIdx) {
			continue
		}
		dt := strings.TrimSpace(rec[dIdx])
		sym := strings.ToUpper(strings.TrimSpace(rec[sIdx]))
		if len(dt) >= 10 {
			dt = dt[:10]
		}
		if dt == "" || sym == "" {
			continue
		}
		if out[dt] == nil {
			out[dt] = make(map[string]bool)
		}
		out[dt][sym] = true
	}
	return out
}

// SliceDates returns a view of ds filtered to [fromDate, toDate] inclusive (reusing day maps without copying).
func (ds *BhavcopyDataset) SliceDates(fromDate, toDate string) *BhavcopyDataset {
	if ds == nil {
		return nil
	}
	dates := make([]string, 0, len(ds.Dates))
	for _, d := range ds.Dates {
		if (fromDate == "" || d >= fromDate) && (toDate == "" || d <= toDate) {
			dates = append(dates, d)
		}
	}
	return &BhavcopyDataset{Dates: dates, ByDaySym: ds.ByDaySym}
}

// UniverseBhavcopyReplayFeed steps multiple symbols synchronously across real daily NSE Bhavcopy OHLC bars
// on VirtualClock (stamped at 15:05 IST) so Dashboard Lab replays match Straddle Lab option pricing.
type UniverseBhavcopyReplayFeed struct {
	vclk       *clock.VirtualClock
	ds         *BhavcopyDataset
	symbols    []string
	primary    string
	idx        int
	dailyClose map[string][]float64
	lastSnaps  map[string]*models.MarketSnapshot
}

func NewUniverseBhavcopyReplayFeed(vclk *clock.VirtualClock, ds *BhavcopyDataset, primary string, symbols []string) *UniverseBhavcopyReplayFeed {
	seen := make(map[string]bool)
	list := make([]string, 0, len(symbols))
	for _, s := range symbols {
		u := strings.ToUpper(strings.TrimSpace(s))
		if u != "" && !seen[u] {
			seen[u] = true
			list = append(list, u)
		}
	}
	p := strings.ToUpper(strings.TrimSpace(primary))
	if p == "" && len(list) > 0 {
		p = list[0]
	}
	if len(list) == 0 && p != "" {
		list = []string{p}
	}
	return &UniverseBhavcopyReplayFeed{
		vclk:       vclk,
		ds:         ds,
		symbols:    list,
		primary:    p,
		dailyClose: make(map[string][]float64),
		lastSnaps:  make(map[string]*models.MarketSnapshot),
	}
}

func (f *UniverseBhavcopyReplayFeed) Name() string               { return "Bhavcopy Universe Daily OHLC Replay" }
func (f *UniverseBhavcopyReplayFeed) Mode() models.ExecutionMode { return models.ModeReplay }
func (f *UniverseBhavcopyReplayFeed) Reset() {
	f.idx = 0
	f.dailyClose = make(map[string][]float64)
	f.lastSnaps = make(map[string]*models.MarketSnapshot)
}

func (f *UniverseBhavcopyReplayFeed) LoadedSources() map[string]string {
	out := make(map[string]string, len(f.symbols))
	for _, s := range f.symbols {
		out[s] = "NSE_BHAVCOPY_EOD"
	}
	return out
}

func (f *UniverseBhavcopyReplayFeed) SnapshotFor(symbol string) *models.MarketSnapshot {
	return f.lastSnaps[strings.ToUpper(strings.TrimSpace(symbol))]
}

func (f *UniverseBhavcopyReplayFeed) Next(_ context.Context) (*models.MarketSnapshot, bool, error) {
	if f.ds == nil || f.idx >= len(f.ds.Dates) {
		return nil, false, nil
	}
	dt := f.ds.Dates[f.idx]
	f.idx++
	ts, _ := time.ParseInLocation("2006-01-02 15:05", dt+" 15:05", clock.IST)
	if f.vclk != nil {
		f.vclk.Set(ts)
	}
	var primarySnap *models.MarketSnapshot
	var firstSnap *models.MarketSnapshot
	for _, sym := range f.symbols {
		day := f.ds.ByDaySym[dt][sym]
		if day == nil || day.Underlying <= 0 {
			continue
		}
		info := instruments.Lookup(sym)
		exp := PickMonthlyExpiry(dt, day.Expiries)
		bars := day.ByExpiry[exp]
		lot := 0
		for _, b := range bars {
			if b.LotSize > 0 {
				lot = b.LotSize
				break
			}
		}
		if lot <= 0 {
			lot = day.LotSize
		}
		if lot <= 0 {
			lot = info.DefaultLotSize
		}
		dte := computeDTE(ts, exp)
		quotes := make(map[string]models.OptionQuote, len(bars))
		var strikes []int
		seen := make(map[int]bool)
		for _, b := range bars {
			if b.Close <= 0 && b.Settle <= 0 {
				continue
			}
			px := b.Close
			if px <= 0 {
				px = b.Settle
			}
			buyD, sellD := BuildSyntheticDepth(px, px, lot, false)
			quotes[b.Tradingsym] = models.OptionQuote{
				Tradingsymbol: b.Tradingsym, Exchange: "NFO", Strike: b.Strike, OptionType: b.OptionType,
				Expiry: b.Expiry, DTE: dte, LTP: px, Open: b.Open, High: b.High, Low: b.Low,
				Bid: px, Ask: px, OI: b.OI, Volume: b.Volume, BuyDepth: buyD, SellDepth: sellD,
			}
			if !seen[b.Strike] {
				seen[b.Strike] = true
				strikes = append(strikes, b.Strike)
			}
		}
		sort.Ints(strikes)
		step := instruments.InferStepFromStrikes(strikes, info.DefaultStrikeStep)
		hist := f.dailyClose[sym]
		prevClose := day.Underlying
		trend7D := 0.0
		if len(hist) > 0 {
			prevClose = hist[len(hist)-1]
			lb := max(0, len(hist)-7)
			if base := hist[lb]; base > 0 {
				trend7D = round2((day.Underlying - base) / base * 100.0)
			}
		}
		f.dailyClose[sym] = append(hist, day.Underlying)
		snap := &models.MarketSnapshot{
			Timestamp: ts, Underlying: sym, Spot: round2(day.Underlying),
			SpotOpen: round2(day.Underlying), SpotHigh: round2(day.Underlying), SpotLow: round2(day.Underlying),
			PrevClose: round2(prevClose), VWAP: round2(day.Underlying),
			ORBHigh: round2(day.Underlying), ORBLow: round2(day.Underlying),
			VIX: 13.8, VIXOpen: 13.8, Trend7DPct: trend7D,
			Expiry: exp, DTE: dte, TradingDTE: risk.TradingDaysToExpiry(ts, exp),
			LotSize: lot, StrikeStep: step, IsStock: info.Category == "STOCK",
			Quotes: quotes, Source: "bhavcopy", StepIndex: f.idx, TotalSteps: len(f.ds.Dates),
			SessionLabel: fmt.Sprintf("Bhavcopy %s (%d symbols)", dt, len(f.symbols)),
			DataQuality:  "NSE_BHAVCOPY_EOD",
		}
		f.lastSnaps[sym] = snap
		if firstSnap == nil {
			firstSnap = snap
		}
		if sym == f.primary {
			primarySnap = snap
		}
	}
	if primarySnap == nil {
		primarySnap = firstSnap
	}
	if primarySnap == nil {
		return f.Next(context.Background())
	}
	return primarySnap, true, nil
}
