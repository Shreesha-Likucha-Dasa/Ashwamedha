package feed

import (
	"archive/zip"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/instruments"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

var (
	requiredUDiFFCols = []string{
		"TradDt", "FinInstrmTp", "TckrSymb", "XpryDt", "StrkPric", "OptnTp",
		"OpnPric", "HghPric", "LwPric", "ClsPric", "SttlmPric", "UndrlygPric",
		"OpnIntrst", "TtlTradgVol", "NewBrdLotQty",
	}
	reNormBhavFile   = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})_.*fo_bhavcopy\.zip$`)
	reRawUDiFFFile   = regexp.MustCompile(`^BhavCopy_NSE_FO_0_0_0_(\d{4})(\d{2})(\d{2})_F_0000\.csv\.zip$`)
	reLegacyBhavFile = regexp.MustCompile(`(?i)^fo(\d{2})([A-Za-z]{3})(\d{4})bhav\.csv\.zip$`)
	requiredLegCols  = []string{
		"INSTRUMENT", "SYMBOL", "EXPIRY_DT", "STRIKE_PR", "OPTION_TYP",
		"OPEN", "HIGH", "LOW", "CLOSE", "SETTLE_PR",
		"CONTRACTS", "VAL_INLAKH", "OPEN_INT", "CHG_IN_OI", "TIMESTAMP",
	}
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
	Dates          []string
	WarmupDates    []string // up to 10 prior trading dates retained by SliceDates for trend7D warmup
	ByDaySym       map[string]map[string]*BhavcopySymbolDay
	SkippedCorrupt int
	SkippedFiles   []string
}

// extractBhavcopyDate matches normalized `YYYY-MM-DD_*_fo_bhavcopy.zip`, raw UDiFF
// `BhavCopy_NSE_FO_0_0_0_YYYYMMDD_F_0000.csv.zip`, and legacy `foDDMONYYYYbhav.csv.zip`.
func extractBhavcopyDate(name string) (string, bool) {
	if m := reNormBhavFile.FindStringSubmatch(name); len(m) == 2 {
		if _, err := time.Parse("2006-01-02", m[1]); err == nil {
			return m[1], true
		}
	}
	if m := reRawUDiFFFile.FindStringSubmatch(name); len(m) == 4 {
		iso := m[1] + "-" + m[2] + "-" + m[3]
		if _, err := time.Parse("2006-01-02", iso); err == nil {
			return iso, true
		}
	}
	if m := reLegacyBhavFile.FindStringSubmatch(name); len(m) == 4 {
		mon := strings.ToUpper(m[2][:1]) + strings.ToLower(m[2][1:])
		if t, err := time.Parse("02-Jan-2006", m[1]+"-"+mon+"-"+m[3]); err == nil {
			return t.Format("2006-01-02"), true
		}
	}
	return "", false
}

// LoadBhavcopyDir loads all UDiFF Bhavcopy ZIP files under dir (recursively across year/month subdirs),
// keeping only IDO/STO rows for the requested symbols so memory stays compact and loads fast.
func LoadBhavcopyDir(dir string, symbols []string) (*BhavcopyDataset, error) {
	return LoadBhavcopyDirRange(dir, symbols, "", "")
}

// LoadBhavcopyDirRange loads UDiFF Bhavcopy ZIP files (normalized or raw NSE naming) whose trade date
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
		if d.IsDir() {
			return nil
		}
		dt, ok := extractBhavcopyDate(d.Name())
		if !ok {
			return nil
		}
		if (fromDate != "" && dt < fromDate) || (toDate != "" && dt > toDate) {
			return nil
		}
		zips = append(zips, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(zips)
	if len(zips) == 0 {
		return nil, fmt.Errorf("no Bhavcopy ZIP files found under %s", dir)
	}

	ds := &BhavcopyDataset{
		Dates:    make([]string, 0, len(zips)),
		ByDaySym: make(map[string]map[string]*BhavcopySymbolDay, len(zips)),
	}
	for _, zp := range zips {
		td, dayMap, perr := parseBhavcopyZip(zp, want)
		if perr != nil || td == "" {
			ds.SkippedCorrupt++
			ds.SkippedFiles = append(ds.SkippedFiles, zp)
			continue
		}
		if _, exists := ds.ByDaySym[td]; exists {
			continue // Deduplicate duplicate archives for the same trading date.
		}
		ds.Dates = append(ds.Dates, td)
		ds.ByDaySym[td] = dayMap
	}
	if ds.SkippedCorrupt > 0 {
		log.Printf("WARN: skipped %d corrupt/invalid Bhavcopy archive(s) under %s (first: %s)", ds.SkippedCorrupt, dir, ds.SkippedFiles[0])
	}
	if len(ds.Dates) == 0 {
		return nil, fmt.Errorf("all %d Bhavcopy ZIP files under %s were corrupt or missing required UDiFF headers", len(zips), dir)
	}
	sort.Strings(ds.Dates)
	return ds, nil
}

func resolveUDiFFColumns(header []string) (map[string]int, int, error) {
	col := make(map[string]int, len(header))
	for i, h := range header {
		clean := strings.TrimSpace(strings.TrimPrefix(h, "\uFEFF"))
		col[clean] = i
	}
	maxReq := -1
	var missing []string
	for _, name := range requiredUDiFFCols {
		i, ok := col[name]
		if !ok || i < 0 {
			missing = append(missing, name)
			continue
		}
		if i > maxReq {
			maxReq = i
		}
	}
	if len(missing) > 0 {
		return nil, -1, fmt.Errorf("missing required UDiFF header(s): %s", strings.Join(missing, ", "))
	}
	return col, maxReq, nil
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
	hdrMap := make(map[string]int, len(header))
	for i, h := range header {
		hdrMap[strings.TrimSpace(strings.TrimPrefix(h, "\uFEFF"))] = i
	}
	if _, isLeg := hdrMap["INSTRUMENT"]; isLeg {
		return parseLegacyBhavcopyRows(r, hdrMap, want)
	}
	col, maxReqIdx, err := resolveUDiFFColumns(header)
	if err != nil {
		return "", nil, err
	}
	iDt := col["TradDt"]
	iTp := col["FinInstrmTp"]
	iSym := col["TckrSymb"]
	iExp := col["XpryDt"]
	iStrk := col["StrkPric"]
	iOpt := col["OptnTp"]
	iNm, hasNm := col["FinInstrmNm"]
	iO, iH, iL, iC := col["OpnPric"], col["HghPric"], col["LwPric"], col["ClsPric"]
	iSet := col["SttlmPric"]
	iUnd := col["UndrlygPric"]
	iOI, iVol, iLot := col["OpnIntrst"], col["TtlTradgVol"], col["NewBrdLotQty"]

	dayMap := make(map[string]*BhavcopySymbolDay)
	tradeDate := ""
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(rec) <= maxReqIdx {
			continue
		}
		tp := strings.TrimSpace(rec[iTp])
		if tp != "IDO" && tp != "STO" {
			continue
		}
		dt := strings.TrimSpace(rec[iDt])
		if tradeDate == "" && dt != "" {
			tradeDate = dt
		}
		sym := strings.ToUpper(strings.TrimSpace(rec[iSym]))
		if len(want) > 0 && !want[sym] {
			continue
		}
		opt := strings.ToUpper(strings.TrimSpace(rec[iOpt]))
		if opt != "CE" && opt != "PE" {
			continue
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
		if hasNm && iNm >= 0 && iNm < len(rec) {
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

func gcdInt64(a, b int64) int64 {
	if a < 0 {
		a = -a
	}
	if b < 0 {
		b = -b
	}
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// resolveLegacyLot mirrors Straddle Lab's `_resolve_lot_from_gcd_and_est` for pre-July-2024
// legacy NSE F&O Bhavcopy CSVs that lack `NewBrdLotQty`.
func resolveLegacyLot(oiGCD int64, estLot float64) int {
	if oiGCD > 1 && estLot > 0 {
		if float64(oiGCD) >= estLot {
			ratio := int64(math.Round(float64(oiGCD) / estLot))
			if ratio >= 1 && oiGCD%ratio == 0 && math.Abs(float64(oiGCD/ratio)-estLot)/math.Max(estLot, 1.0) < 0.2 {
				return int(oiGCD / ratio)
			}
		} else {
			mult := int64(math.Max(1, math.Round(estLot/float64(oiGCD))))
			cand := oiGCD * mult
			if math.Abs(float64(cand)-estLot)/math.Max(estLot, 1.0) < 0.2 {
				return int(cand)
			}
		}
		return int(math.Max(1, math.Round(estLot)))
	}
	if oiGCD > 1 {
		return int(oiGCD)
	}
	if estLot > 0 {
		return int(math.Max(1, math.Round(estLot)))
	}
	return 1
}

func parseLegacyDateISO(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) == 10 && raw[4] == '-' {
		return raw
	}
	parts := strings.Split(raw, "-")
	if len(parts) == 3 && len(parts[1]) >= 3 {
		mon := strings.ToUpper(parts[1][:1]) + strings.ToLower(parts[1][1:])
		if t, err := time.Parse("02-Jan-2006", parts[0]+"-"+mon+"-"+parts[2]); err == nil {
			return t.Format("2006-01-02")
		}
	}
	for _, layout := range []string{"02-Jan-2006", "2-Jan-2006", "02-January-2006", "02/01/2006"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Format("2006-01-02")
		}
	}
	return raw
}

func parseLegacyBhavcopyRows(r *csv.Reader, col map[string]int, want map[string]bool) (string, map[string]*BhavcopySymbolDay, error) {
	maxReq := -1
	var missing []string
	for _, name := range requiredLegCols {
		i, ok := col[name]
		if !ok || i < 0 {
			missing = append(missing, name)
			continue
		}
		if i > maxReq {
			maxReq = i
		}
	}
	if len(missing) > 0 {
		return "", nil, fmt.Errorf("missing required legacy Bhavcopy header(s): %s", strings.Join(missing, ", "))
	}
	iTp, iSym, iExp, iStrk, iOpt := col["INSTRUMENT"], col["SYMBOL"], col["EXPIRY_DT"], col["STRIKE_PR"], col["OPTION_TYP"]
	iO, iH, iL, iC, iSet := col["OPEN"], col["HIGH"], col["LOW"], col["CLOSE"], col["SETTLE_PR"]
	iCts, iVal, iOI, iChg, iTs := col["CONTRACTS"], col["VAL_INLAKH"], col["OPEN_INT"], col["CHG_IN_OI"], col["TIMESTAMP"]

	type rawFut struct {
		exp string
		cts int64
		val float64
		px  float64
	}
	futs := make(map[string][]rawFut)
	oiGCD := make(map[string]int64)
	dayMap := make(map[string]*BhavcopySymbolDay)
	tradeDate := ""

	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(rec) <= maxReq {
			continue
		}
		tp := strings.TrimSpace(rec[iTp])
		if tp != "FUTIDX" && tp != "FUTSTK" && tp != "OPTIDX" && tp != "OPTSTK" {
			continue
		}
		dt := parseLegacyDateISO(rec[iTs])
		if tradeDate == "" && dt != "" {
			tradeDate = dt
		}
		sym := strings.ToUpper(strings.TrimSpace(rec[iSym]))
		if len(want) > 0 && !want[sym] {
			continue
		}
		exp := parseLegacyDateISO(rec[iExp])
		o, _ := strconv.ParseFloat(strings.TrimSpace(rec[iO]), 64)
		h, _ := strconv.ParseFloat(strings.TrimSpace(rec[iH]), 64)
		l, _ := strconv.ParseFloat(strings.TrimSpace(rec[iL]), 64)
		c, _ := strconv.ParseFloat(strings.TrimSpace(rec[iC]), 64)
		settle, _ := strconv.ParseFloat(strings.TrimSpace(rec[iSet]), 64)
		cts, _ := strconv.ParseInt(strings.TrimSpace(rec[iCts]), 10, 64)
		val, _ := strconv.ParseFloat(strings.TrimSpace(rec[iVal]), 64)
		oi, _ := strconv.ParseInt(strings.TrimSpace(rec[iOI]), 10, 64)
		chg, _ := strconv.ParseInt(strings.TrimSpace(rec[iChg]), 10, 64)
		if oi > 0 {
			oiGCD[sym] = gcdInt64(oiGCD[sym], oi)
		}
		if chg != 0 {
			oiGCD[sym] = gcdInt64(oiGCD[sym], chg)
		}
		if tp == "FUTIDX" || tp == "FUTSTK" {
			px := c
			if px <= 0 {
				px = settle
			}
			futs[sym] = append(futs[sym], rawFut{exp: exp, cts: cts, val: val, px: px})
			continue
		}
		opt := strings.ToUpper(strings.TrimSpace(rec[iOpt]))
		if opt != "CE" && opt != "PE" {
			continue
		}
		strkF, _ := strconv.ParseFloat(strings.TrimSpace(rec[iStrk]), 64)
		strike := int(math.Round(strkF))
		if math.Abs(strkF-float64(strike)) > 0.01 {
			continue
		}
		tsym := FormatZerodhaNFOSymbol(sym, exp, strike, opt)
		sd := dayMap[sym]
		if sd == nil {
			sd = &BhavcopySymbolDay{
				Date:     dt,
				Symbol:   sym,
				ByExpiry: make(map[string][]BhavcopyOptionBar),
			}
			dayMap[sym] = sd
		}
		if _, exists := sd.ByExpiry[exp]; !exists {
			sd.Expiries = append(sd.Expiries, exp)
		}
		sd.ByExpiry[exp] = append(sd.ByExpiry[exp], BhavcopyOptionBar{
			Date: dt, Symbol: sym, Expiry: exp, Strike: strike, OptionType: opt,
			Tradingsym: tsym, Open: o, High: h, Low: l, Close: c, Settle: settle,
			OI: oi, Volume: cts, // contracts, as in UDiFF TtlTradgVol
		})
	}
	for sym, sd := range dayMap {
		sort.Strings(sd.Expiries)
		var bestCts int64
		var estLot float64
		var nearExp string
		var nearPx float64
		for _, fu := range futs[sym] {
			if fu.exp >= tradeDate && (nearExp == "" || fu.exp < nearExp) && fu.px > 0 {
				nearExp = fu.exp
				nearPx = fu.px
			}
			if fu.cts > 0 && fu.val > 0 && fu.px > 0 && fu.cts > bestCts {
				bestCts = fu.cts
				estLot = (fu.val * 100000.0) / (float64(fu.cts) * fu.px)
			}
		}
		lot := resolveLegacyLot(oiGCD[sym], estLot)
		sd.Underlying = nearPx
		sd.LotSize = lot
		for exp, bars := range sd.ByExpiry {
			for i := range bars {
				bars[i].Underlying = nearPx
				bars[i].LotSize = lot
			}
			sd.ByExpiry[exp] = bars
		}
	}
	return tradeDate, dayMap, nil
}

// MonthlyExpiriesFromList returns the latest listed expiry >= tradeDate for each calendar month.
func MonthlyExpiriesFromList(tradeDate string, expiries []string) []string {
	byYM := make(map[string]string)
	for _, e := range expiries {
		if e < tradeDate || len(e) < 7 {
			continue
		}
		ym := e[:7]
		if e > byYM[ym] {
			byYM[ym] = e
		}
	}
	out := make([]string, 0, len(byYM))
	for _, e := range byYM {
		out = append(out, e)
	}
	sort.Strings(out)
	return out
}

// normalizeBarOHLC prevents false ₹0 gap-through SLs on untraded/settle-only strikes.
func normalizeBarOHLC(b BhavcopyOptionBar) (px, o, h, l float64, ok bool) {
	if b.Close <= 0 && b.Settle <= 0 {
		return 0, 0, 0, 0, false
	}
	px = b.Close
	if px <= 0 {
		px = b.Settle
	}
	o, h, l = b.Open, b.High, b.Low
	if o <= 0 {
		o = px
	}
	if h <= 0 {
		h = px
	}
	if l <= 0 {
		l = px
	}
	return px, o, h, l, true
}

// PickMonthlyExpiry mirrors Straddle Lab's `pick_monthly_expiry`:
// chooses the latest expiry >= tradeDate in the same month if >= 1 exists, else the next month's latest expiry.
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

// BhavcopyReplayFeed replays real daily EOD NSE F&O Bhavcopy option OHLC prices for one underlying
// on VirtualClock (stamped at 15:05 IST) with zero synthetic Black-Scholes pricing.
type BhavcopyReplayFeed struct {
	vclk       *clock.VirtualClock
	ds         *BhavcopyDataset
	symbol     string
	info       models.InstrumentInfo
	idx        int
	dailyClose []float64
	lastSnap   *models.MarketSnapshot
}

func NewBhavcopyReplayFeed(vclk *clock.VirtualClock, ds *BhavcopyDataset, symbol string) *BhavcopyReplayFeed {
	info := instruments.Lookup(symbol)
	f := &BhavcopyReplayFeed{
		vclk:   vclk,
		ds:     ds,
		symbol: info.Symbol,
		info:   info,
	}
	f.seedWarmup()
	return f
}

func (f *BhavcopyReplayFeed) seedWarmup() {
	f.dailyClose = nil
	if f.ds == nil {
		return
	}
	for _, dt := range f.ds.WarmupDates {
		if day := f.ds.ByDaySym[dt][f.symbol]; day != nil && day.Underlying > 0 {
			f.dailyClose = append(f.dailyClose, day.Underlying)
		}
	}
}

func (f *BhavcopyReplayFeed) Name() string               { return "Bhavcopy Daily EOD Replay" }
func (f *BhavcopyReplayFeed) Mode() models.ExecutionMode { return models.ModeReplay }
func (f *BhavcopyReplayFeed) Reset()                     { f.idx = 0; f.lastSnap = nil; f.seedWarmup() }

// The UniverseProvider methods keep RunScanner on the one loaded symbol.
func (f *BhavcopyReplayFeed) LoadedSources() map[string]string {
	return map[string]string{f.info.Symbol: "NSE_BHAVCOPY_EOD"}
}

func (f *BhavcopyReplayFeed) SnapshotFor(symbol string) *models.MarketSnapshot {
	if !strings.EqualFold(strings.TrimSpace(symbol), f.info.Symbol) {
		return nil
	}
	return f.lastSnap
}

func (f *BhavcopyReplayFeed) UniverseSpotQuotes() map[string]models.Quote {
	return bhavSpotQuotes(map[string]*models.MarketSnapshot{f.info.Symbol: f.lastSnap})
}

func (f *BhavcopyReplayFeed) Next(ctx context.Context) (*models.MarketSnapshot, bool, error) {
	if f.ds == nil {
		return nil, false, nil
	}
	for f.idx < len(f.ds.Dates) {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
		}
		dt := f.ds.Dates[f.idx]
		f.idx++
		day, ok := f.ds.ByDaySym[dt][f.symbol]
		if !ok || day == nil || day.Underlying <= 0 {
			continue
		}

		ts, _ := time.ParseInLocation("2006-01-02 15:05", dt+" 15:05", clock.IST)
		if f.vclk != nil {
			f.vclk.Set(ts)
		}
		exp := PickMonthlyExpiry(dt, day.Expiries)
		monthlyExps := MonthlyExpiriesFromList(dt, day.Expiries)
		primaryBars := day.ByExpiry[exp]
		lot := 0
		for _, b := range primaryBars {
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
		quotes := make(map[string]models.OptionQuote, len(primaryBars)*2)
		strikes := make([]int, 0, len(primaryBars)/2)
		strikeSeen := make(map[int]bool)
		dte := computeDTE(ts, exp)
		for _, mExp := range monthlyExps {
			mDTE := computeDTE(ts, mExp)
			for _, b := range day.ByExpiry[mExp] {
				px, o, h, l, valid := normalizeBarOHLC(b)
				if !valid {
					continue
				}
				buyD, sellD := BuildSyntheticDepth(px, px, lot, false)
				quotes[b.Tradingsym] = models.OptionQuote{
					Tradingsymbol: b.Tradingsym,
					Exchange:      "NFO",
					Strike:        b.Strike,
					OptionType:    b.OptionType,
					Expiry:        b.Expiry,
					DTE:           mDTE,
					LTP:           px,
					Open:          o,
					High:          h,
					Low:           l,
					Bid:           px,
					Ask:           px,
					OI:            b.OI,
					Volume:        b.Volume,
					BuyDepth:      buyD,
					SellDepth:     sellD,
				}
				if mExp == exp && !strikeSeen[b.Strike] {
					strikeSeen[b.Strike] = true
					strikes = append(strikes, b.Strike)
				}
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

		f.lastSnap = &models.MarketSnapshot{
			Timestamp:       ts,
			Underlying:      f.info.Symbol,
			Spot:            round2(day.Underlying),
			SpotOpen:        round2(day.Underlying),
			SpotHigh:        round2(day.Underlying),
			SpotLow:         round2(day.Underlying),
			PrevClose:       round2(prevClose),
			VWAP:            round2(day.Underlying),
			ORBHigh:         round2(day.Underlying),
			ORBLow:          round2(day.Underlying),
			VIX:             13.8,
			VIXOpen:         13.8,
			Trend7DPct:      trend7D,
			Expiry:          exp,
			MonthlyExpiries: monthlyExps,
			DTE:             dte,
			TradingDTE:      risk.TradingDaysToExpiry(ts, exp),
			LotSize:         lot,
			StrikeStep:      step,
			IsStock:         f.info.Category == "STOCK",
			Quotes:          quotes,
			Source:          "bhavcopy",
			StepIndex:       f.idx,
			TotalSteps:      len(f.ds.Dates),
			SessionLabel:    fmt.Sprintf("Bhavcopy %s • %s", dt, f.info.Symbol),
			DataQuality:     "NSE_BHAVCOPY_EOD",
		}
		return f.lastSnap, true, nil
	}
	return nil, false, nil
}

// bhavcopySearchCandidates returns ordered 2027-ready search paths with zero hardcoded usernames or year suffixes.
func bhavcopySearchCandidates(configured, dataDir string) []string {
	candidates := []string{}
	if s := strings.TrimSpace(configured); s != "" {
		candidates = append(candidates, s)
	}
	if env := strings.TrimSpace(os.Getenv("KITEEDGE_BHAVCOPY_DIR")); env != "" {
		candidates = append(candidates, env)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "..", "trading-strategies", "nse_fo_bhavcopy"))
	}
	if d := strings.TrimSpace(dataDir); d != "" {
		candidates = append(candidates, filepath.Join(d, "bhavcopy"))
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "data", "bhavcopy"))
	}
	candidates = append(candidates, "/data/local/tmp/kite-edge/bhavcopy")
	return candidates
}

// DetectBhavcopyDir checks configured path, KITEEDGE_BHAVCOPY_DIR, sibling repo, and default data paths,
// returning the first directory containing normalized or raw UDiFF Bhavcopy ZIP files.
func DetectBhavcopyDir(configured string) string {
	return DetectBhavcopyDirWithData(configured, "")
}

// DetectBhavcopyDirWithData works like DetectBhavcopyDir while also probing <dataDir>/bhavcopy.
func DetectBhavcopyDirWithData(configured, dataDir string) string {
	for _, dir := range bhavcopySearchCandidates(configured, dataDir) {
		found := false
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return filepath.SkipDir
			}
			if !d.IsDir() {
				if _, ok := extractBhavcopyDate(d.Name()); ok {
					found = true
					return io.EOF
				}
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

// DefaultBhavcopyTargetDir selects where new synced Bhavcopy ZIPs should be saved even on a fresh install.
func DefaultBhavcopyTargetDir(configured, dataDir string) string {
	if s := strings.TrimSpace(configured); s != "" {
		if abs, err := filepath.Abs(s); err == nil {
			return abs
		}
		return s
	}
	if env := strings.TrimSpace(os.Getenv("KITEEDGE_BHAVCOPY_DIR")); env != "" {
		if abs, err := filepath.Abs(env); err == nil {
			return abs
		}
		return env
	}
	if wd, err := os.Getwd(); err == nil {
		sib := filepath.Join(wd, "..", "trading-strategies", "nse_fo_bhavcopy")
		if info, err := os.Stat(sib); err == nil && info.IsDir() {
			if abs, err := filepath.Abs(sib); err == nil {
				return abs
			}
			return sib
		}
	}
	if d := strings.TrimSpace(dataDir); d != "" {
		target := filepath.Join(d, "bhavcopy")
		if abs, err := filepath.Abs(target); err == nil {
			return abs
		}
		return target
	}
	if wd, err := os.Getwd(); err == nil {
		return filepath.Join(wd, "data", "bhavcopy")
	}
	return filepath.Join(".", "data", "bhavcopy")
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

// LoadFOBanHistoryMerged loads `<bhavDir>/fo_ban_history.csv` and merges the parent repo's
// `<bhavDir>/../fo_ban_history.csv` (deduplicated) so pre-2026-12-24 ban history stays available.
func LoadFOBanHistoryMerged(bhavDir string) map[string]map[string]bool {
	out := make(map[string]map[string]bool)
	if strings.TrimSpace(bhavDir) == "" {
		return out
	}
	candidates := []string{
		filepath.Join(filepath.Dir(filepath.Clean(bhavDir)), "fo_ban_history.csv"),
		filepath.Join(filepath.Clean(bhavDir), "fo_ban_history.csv"),
	}
	for _, p := range candidates {
		m := LoadFOBanCSV(p)
		for dt, syms := range m {
			if out[dt] == nil {
				out[dt] = make(map[string]bool, len(syms))
			}
			for sym, v := range syms {
				if v {
					out[dt][sym] = true
				}
			}
		}
	}
	return out
}

// SliceDates returns a view of ds filtered to [fromDate, toDate] inclusive (reusing day maps without copying)
// and includes up to 10 prior trading dates in WarmupDates so Trend7DPct initializes accurately.
func (ds *BhavcopyDataset) SliceDates(fromDate, toDate string) *BhavcopyDataset {
	if ds == nil {
		return nil
	}
	var warmup []string
	dates := make([]string, 0, len(ds.Dates))
	for _, d := range ds.Dates {
		if fromDate != "" && d < fromDate {
			warmup = append(warmup, d)
			continue
		}
		if toDate != "" && d > toDate {
			continue
		}
		dates = append(dates, d)
	}
	if len(warmup) > 10 {
		warmup = warmup[len(warmup)-10:]
	}
	return &BhavcopyDataset{
		Dates:          dates,
		WarmupDates:    warmup,
		ByDaySym:       ds.ByDaySym,
		SkippedCorrupt: ds.SkippedCorrupt,
		SkippedFiles:   ds.SkippedFiles,
	}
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
	f := &UniverseBhavcopyReplayFeed{
		vclk:       vclk,
		ds:         ds,
		symbols:    list,
		primary:    p,
		dailyClose: make(map[string][]float64),
		lastSnaps:  make(map[string]*models.MarketSnapshot),
	}
	f.seedWarmup()
	return f
}

func (f *UniverseBhavcopyReplayFeed) seedWarmup() {
	f.dailyClose = make(map[string][]float64)
	if f.ds == nil {
		return
	}
	for _, dt := range f.ds.WarmupDates {
		dayMap := f.ds.ByDaySym[dt]
		for _, sym := range f.symbols {
			if day := dayMap[sym]; day != nil && day.Underlying > 0 {
				f.dailyClose[sym] = append(f.dailyClose[sym], day.Underlying)
			}
		}
	}
}

func (f *UniverseBhavcopyReplayFeed) Name() string               { return "Bhavcopy Universe Daily OHLC Replay" }
func (f *UniverseBhavcopyReplayFeed) Mode() models.ExecutionMode { return models.ModeReplay }
func (f *UniverseBhavcopyReplayFeed) Reset() {
	f.idx = 0
	f.seedWarmup()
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

// UniverseSpotQuotes implements feed.UniverseProvider so RunScanner restricts candidates
// strictly to actually loaded Bhavcopy symbols (preventing ghost Black-Scholes fallback trades).
func (f *UniverseBhavcopyReplayFeed) UniverseSpotQuotes() map[string]models.Quote {
	return bhavSpotQuotes(f.lastSnaps)
}

func bhavSpotQuotes(snaps map[string]*models.MarketSnapshot) map[string]models.Quote {
	out := make(map[string]models.Quote, len(snaps)+1)
	out["NSE:INDIA VIX"] = models.Quote{Instrument: "NSE:INDIA VIX", LTP: 13.8}
	for sym, snap := range snaps {
		if snap == nil || snap.Spot <= 0 {
			continue
		}
		info := instruments.Lookup(sym)
		out[info.SpotInstrument] = models.Quote{
			Instrument: info.SpotInstrument,
			Symbol:     sym,
			Exchange:   "NSE",
			LTP:        snap.Spot,
			Open:       snap.SpotOpen,
			High:       snap.SpotHigh,
			Low:        snap.SpotLow,
			Close:      snap.PrevClose,
			Timestamp:  snap.Timestamp,
		}
	}
	return out
}

func (f *UniverseBhavcopyReplayFeed) Next(ctx context.Context) (*models.MarketSnapshot, bool, error) {
	if f.ds == nil {
		return nil, false, nil
	}
	for f.idx < len(f.ds.Dates) {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
		}
		dt := f.ds.Dates[f.idx]
		f.idx++
		ts, _ := time.ParseInLocation("2006-01-02 15:05", dt+" 15:05", clock.IST)
		if f.vclk != nil {
			f.vclk.Set(ts)
		}
		f.lastSnaps = make(map[string]*models.MarketSnapshot, len(f.symbols))
		var primarySnap *models.MarketSnapshot
		var firstSnap *models.MarketSnapshot
		for _, sym := range f.symbols {
			day := f.ds.ByDaySym[dt][sym]
			if day == nil || day.Underlying <= 0 {
				continue
			}
			info := instruments.Lookup(sym)
			exp := PickMonthlyExpiry(dt, day.Expiries)
			monthlyExps := MonthlyExpiriesFromList(dt, day.Expiries)
			primaryBars := day.ByExpiry[exp]
			lot := 0
			for _, b := range primaryBars {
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
			quotes := make(map[string]models.OptionQuote, len(primaryBars)*2)
			var strikes []int
			seen := make(map[int]bool)
			for _, mExp := range monthlyExps {
				mDTE := computeDTE(ts, mExp)
				for _, b := range day.ByExpiry[mExp] {
					px, o, h, l, valid := normalizeBarOHLC(b)
					if !valid {
						continue
					}
					buyD, sellD := BuildSyntheticDepth(px, px, lot, false)
					quotes[b.Tradingsym] = models.OptionQuote{
						Tradingsymbol: b.Tradingsym, Exchange: "NFO", Strike: b.Strike, OptionType: b.OptionType,
						Expiry: b.Expiry, DTE: mDTE, LTP: px, Open: o, High: h, Low: l,
						Bid: px, Ask: px, OI: b.OI, Volume: b.Volume, BuyDepth: buyD, SellDepth: sellD,
					}
					if mExp == exp && !seen[b.Strike] {
						seen[b.Strike] = true
						strikes = append(strikes, b.Strike)
					}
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
				Expiry: exp, MonthlyExpiries: monthlyExps, DTE: dte, TradingDTE: risk.TradingDaysToExpiry(ts, exp),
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
			continue
		}
		return primarySnap, true, nil
	}
	return nil, false, nil
}
