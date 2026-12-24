package feed

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

const (
	bhavcopyUserAgent       = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/128.0.0.0 Safari/537.36"
	defaultBhavSyncDelay    = 2500 * time.Millisecond
	defaultBhavHTTPTimeout  = 20 * time.Second
	maxBhavDownloadBytes    = 32 * 1024 * 1024 // 32 MB safety cap
	maxFOBanDownloadBytes   = 2 * 1024 * 1024
)

var (
	reFOBanHeaderDate = regexp.MustCompile(`(?i)Trade Date\s+(\d{1,2}-[A-Za-z]{3}-\d{4})`)
	reFOBanSymRow     = regexp.MustCompile(`^\s*\d+\s*,\s*([A-Za-z0-9&_-]+)`)
)

// BhavcopySyncOptions configures a single manual or scheduled Bhavcopy sync run.
type BhavcopySyncOptions struct {
	TargetDir    string
	FromDate     string // YYYY-MM-DD (inclusive)
	ToDate       string // YYYY-MM-DD (inclusive)
	URLTemplate  string // supports {YYYY}, {MM}, {DD}, {YYYYMMDD}
	FOBanURL     string
	Force        bool
	SyncFOBan    bool
	InterDelay   time.Duration // polite delay between multi-day archive downloads
	HTTPClient   *http.Client
	SkipHolidays bool // skip NSE holidays/weekends via risk.IsTradingDay
}

// BhavcopySyncResult summarizes one completed Bhavcopy sync run.
type BhavcopySyncResult struct {
	TargetDir       string
	Downloaded      int
	SkippedExisting int
	Unavailable     int // 404 or stale previous-day TradDt
	Rejected        int // corrupt/HTML/wrong-header payloads
	Failed          int // network/HTTP errors
	TodayPublished  bool
	LastError       string
	FOBanDate       string
	FOBanAdded      int
	FOBanSymbols    []string
	FOBanError      string
	Summary         string
}

// BuildBhavcopyURL formats the configurable NSE UDiFF URL template for a trade date.
func BuildBhavcopyURL(tmpl string, d time.Time) string {
	t := strings.TrimSpace(tmpl)
	if t == "" {
		t = models.DefaultBhavcopySyncURLTemplate
	}
	r := strings.NewReplacer(
		"{YYYY}", d.Format("2006"),
		"{MM}", d.Format("01"),
		"{DD}", d.Format("02"),
		"{YYYYMMDD}", d.Format("20060102"),
	)
	return r.Replace(t)
}

// SyncBhavcopy downloads, validates (ZIP + UDiFF headers + exact TradDt match), and atomically saves
// daily NSE F&O Bhavcopy archives into <TargetDir>/<YYYY>/<MM>/<YYYY-MM-DD>_fo_bhavcopy.zip.
func SyncBhavcopy(ctx context.Context, opts BhavcopySyncOptions) (BhavcopySyncResult, error) {
	res := BhavcopySyncResult{TargetDir: opts.TargetDir}
	if strings.TrimSpace(opts.TargetDir) == "" {
		return res, fmt.Errorf("bhavcopy target directory is empty")
	}
	fromT, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(opts.FromDate), clock.IST)
	if err != nil {
		return res, fmt.Errorf("invalid from_date %q: %w", opts.FromDate, err)
	}
	toT, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(opts.ToDate), clock.IST)
	if err != nil {
		return res, fmt.Errorf("invalid to_date %q: %w", opts.ToDate, err)
	}
	if toT.Before(fromT) {
		return res, fmt.Errorf("to_date %s precedes from_date %s", opts.ToDate, opts.FromDate)
	}
	if err := os.MkdirAll(opts.TargetDir, 0o755); err != nil {
		return res, fmt.Errorf("create bhavcopy dir: %w", err)
	}

	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultBhavHTTPTimeout}
	}
	delay := opts.InterDelay
	if delay == 0 && opts.HTTPClient == nil {
		delay = defaultBhavSyncDelay
	}
	existing := listExistingBhavcopyDates(opts.TargetDir)
	requestedToday := toT.Format("2006-01-02")

	var days []time.Time
	for cur := fromT; !cur.After(toT); cur = cur.AddDate(0, 0, 1) {
		if opts.SkipHolidays && !risk.IsTradingDay(cur) {
			continue
		}
		if !opts.SkipHolidays && (cur.Weekday() == time.Saturday || cur.Weekday() == time.Sunday) {
			continue
		}
		days = append(days, cur)
	}

	didHTTP := false
	for _, day := range days {
		if err := ctx.Err(); err != nil {
			res.LastError = err.Error()
			break
		}
		iso := day.Format("2006-01-02")
		if !opts.Force && existing[iso] {
			res.SkippedExisting++
			if iso == requestedToday {
				res.TodayPublished = true
			}
			continue
		}
		if didHTTP && delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				res.LastError = ctx.Err().Error()
				goto finalize
			case <-timer.C:
			}
		}
		didHTTP = true

		url := BuildBhavcopyURL(opts.URLTemplate, day)
		outcome, msg := fetchAndSaveBhavcopyDay(ctx, client, url, opts.TargetDir, day)
		switch outcome {
		case "ok":
			res.Downloaded++
			existing[iso] = true
			if iso == requestedToday {
				res.TodayPublished = true
			}
		case "unavailable":
			res.Unavailable++
			if msg != "" {
				res.LastError = msg
			}
		case "rejected":
			res.Rejected++
			res.LastError = msg
		default:
			res.Failed++
			res.LastError = msg
		}
	}

finalize:
	if opts.SyncFOBan {
		banURL := strings.TrimSpace(opts.FOBanURL)
		if banURL == "" {
			banURL = models.DefaultFOBanURL
		}
		banDate, syms, added, berr := SyncFOBan(ctx, client, banURL, opts.TargetDir)
		if berr != nil {
			res.FOBanError = berr.Error()
			if res.LastError == "" {
				res.LastError = "F&O ban sync: " + berr.Error()
			}
		} else {
			res.FOBanDate = banDate
			res.FOBanSymbols = syms
			res.FOBanAdded = added
		}
	}

	res.Summary = fmt.Sprintf(
		"downloaded=%d skipped=%d unavailable=%d rejected=%d failed=%d",
		res.Downloaded, res.SkippedExisting, res.Unavailable, res.Rejected, res.Failed,
	)
	if opts.SyncFOBan {
		if res.FOBanError != "" {
			res.Summary += " fo_ban=error"
		} else if res.FOBanDate != "" {
			res.Summary += fmt.Sprintf(" fo_ban=%s(%d, +%d)", res.FOBanDate, len(res.FOBanSymbols), res.FOBanAdded)
		}
	}
	return res, nil
}

func listExistingBhavcopyDates(dir string) map[string]bool {
	out := make(map[string]bool)
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			if dt, ok := extractBhavcopyDate(d.Name()); ok {
				out[dt] = true
			}
		}
		return nil
	})
	return out
}

func fetchAndSaveBhavcopyDay(ctx context.Context, client *http.Client, url, targetDir string, day time.Time) (outcome, msg string) {
	iso := day.Format("2006-01-02")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "error", err.Error()
	}
	req.Header.Set("User-Agent", bhavcopyUserAgent)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Referer", "https://www.nseindia.com/all-reports-derivatives")

	resp, err := client.Do(req)
	if err != nil {
		return "error", fmt.Sprintf("%s fetch error: %v", iso, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return "unavailable", fmt.Sprintf("%s not yet published (HTTP 404)", iso)
	}
	if resp.StatusCode != http.StatusOK {
		return "error", fmt.Sprintf("%s HTTP %d", iso, resp.StatusCode)
	}

	monthDir := filepath.Join(targetDir, day.Format("2006"), day.Format("01"))
	if err := os.MkdirAll(monthDir, 0o755); err != nil {
		return "error", fmt.Sprintf("mkdir %s: %v", monthDir, err)
	}
	finalPath := filepath.Join(monthDir, iso+"_fo_bhavcopy.zip")
	tmpPath := finalPath + ".tmp"
	removeTmp := func() { _ = os.Remove(tmpPath) }

	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return "error", fmt.Sprintf("create tmp %s: %v", tmpPath, err)
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxBhavDownloadBytes+1))
	cerr := f.Close()
	if err != nil || cerr != nil || n == 0 || n > maxBhavDownloadBytes {
		removeTmp()
		return "error", fmt.Sprintf("%s invalid download size/read error", iso)
	}

	actualDate, verr := validateBhavcopyZipFile(tmpPath, iso)
	if verr != nil {
		removeTmp()
		if strings.HasPrefix(verr.Error(), "stale trade date") {
			return "unavailable", verr.Error()
		}
		return "rejected", fmt.Sprintf("%s rejected: %v (got=%q)", iso, verr, actualDate)
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		removeTmp()
		return "error", fmt.Sprintf("rename %s: %v", finalPath, err)
	}
	return "ok", ""
}

// validateBhavcopyZipFile confirms tmpPath is a valid ZIP containing a .csv with all required
// UDiFF columns AND that its inner TradDt matches expectedISO (dropping NSE stale HTTP 200 replies).
func validateBhavcopyZipFile(zipPath, expectedISO string) (string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", fmt.Errorf("not a valid ZIP archive (likely HTML error page)")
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
		return "", fmt.Errorf("ZIP contains no .csv entry")
	}
	rc, err := csvFile.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()

	r := csv.NewReader(rc)
	header, err := r.Read()
	if err != nil {
		return "", fmt.Errorf("failed reading CSV header: %w", err)
	}
	col, maxReqIdx, err := resolveUDiFFColumns(header)
	if err != nil {
		return "", err
	}
	iDt := col["TradDt"]
	actualDate := ""
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(rec) <= maxReqIdx {
			continue
		}
		dt := strings.TrimSpace(rec[iDt])
		if dt != "" {
			actualDate = dt
			break
		}
	}
	if actualDate == "" {
		return "", fmt.Errorf("CSV contains no valid TradDt data rows")
	}
	if len(actualDate) >= 10 {
		actualDate = actualDate[:10]
	}
	if actualDate != expectedISO {
		return actualDate, fmt.Errorf("stale trade date: requested %s but CSV contains %s", expectedISO, actualDate)
	}
	return actualDate, nil
}

// ParseFOBanSecCSV parses NSE's `fo_secban.csv` format:
//   Securities in Ban For Trade Date DD-MMM-YYYY:
//   1,SAIL
func ParseFOBanSecCSV(r io.Reader) (tradeDate string, symbols []string, err error) {
	sc := bufio.NewScanner(r)
	seen := make(map[string]bool)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\uFEFF"))
		line = strings.Trim(line, "\"")
		if line == "" {
			continue
		}
		if tradeDate == "" {
			if m := reFOBanHeaderDate.FindStringSubmatch(line); len(m) == 2 {
				if parsed, perr := time.Parse("2-Jan-2006", m[1]); perr == nil {
					tradeDate = parsed.Format("2006-01-02")
				}
			}
			continue
		}
		sym := ""
		if m := reFOBanSymRow.FindStringSubmatch(line); len(m) == 2 {
			sym = strings.ToUpper(strings.TrimSpace(m[1]))
		}
		if sym != "" && !seen[sym] {
			seen[sym] = true
			symbols = append(symbols, sym)
		}
	}
	if err := sc.Err(); err != nil {
		return "", nil, err
	}
	if tradeDate == "" {
		return "", nil, fmt.Errorf("fo_secban.csv missing Trade Date header")
	}
	sort.Strings(symbols)
	return tradeDate, symbols, nil
}

// SyncFOBan fetches `fo_secban.csv` and appends deduplicated (date, symbol) entries to <targetDir>/fo_ban_history.csv.
func SyncFOBan(ctx context.Context, client *http.Client, banURL, targetDir string) (tradeDate string, symbols []string, added int, err error) {
	if client == nil {
		client = &http.Client{Timeout: defaultBhavHTTPTimeout}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, banURL, nil)
	if err != nil {
		return "", nil, 0, err
	}
	req.Header.Set("User-Agent", bhavcopyUserAgent)
	req.Header.Set("Accept", "text/csv,*/*")
	req.Header.Set("Referer", "https://www.nseindia.com/all-reports-derivatives")

	resp, err := client.Do(req)
	if err != nil {
		return "", nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, 0, fmt.Errorf("fo_secban HTTP %d", resp.StatusCode)
	}
	tradeDate, symbols, err = ParseFOBanSecCSV(io.LimitReader(resp.Body, maxFOBanDownloadBytes))
	if err != nil {
		return "", nil, 0, err
	}

	histPath := filepath.Join(targetDir, "fo_ban_history.csv")
	existing := LoadFOBanCSV(histPath)
	fileExists := false
	if _, serr := os.Stat(histPath); serr == nil {
		fileExists = true
	}

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return tradeDate, symbols, 0, err
	}
	var toAppend []string
	for _, sym := range symbols {
		if existing[tradeDate] == nil || !existing[tradeDate][sym] {
			toAppend = append(toAppend, sym)
		}
	}
	if fileExists && len(toAppend) == 0 {
		return tradeDate, symbols, 0, nil
	}

	f, err := os.OpenFile(histPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return tradeDate, symbols, 0, err
	}
	w := csv.NewWriter(f)
	if !fileExists {
		_ = w.Write([]string{"date", "symbol"})
	}
	for _, sym := range toAppend {
		if err := w.Write([]string{tradeDate, sym}); err != nil {
			_ = f.Close()
			return tradeDate, symbols, added, err
		}
		added++
	}
	w.Flush()
	if werr := w.Error(); werr != nil {
		_ = f.Close()
		return tradeDate, symbols, added, werr
	}
	return tradeDate, symbols, added, f.Close()
}

// InspectBhavcopyDir scans local archives and fo_ban_history.csv for status display.
func InspectBhavcopyDir(dir string) models.BhavcopyStatus {
	st := models.BhavcopyStatus{BhavcopyDir: dir}
	if strings.TrimSpace(dir) == "" {
		return st
	}
	dates := make(map[string]bool)
	var totalBytes int64
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		dt, ok := extractBhavcopyDate(d.Name())
		if !ok {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			totalBytes += info.Size()
		}
		dates[dt] = true
		return nil
	})
	if len(dates) > 0 {
		list := make([]string, 0, len(dates))
		for d := range dates {
			list = append(list, d)
		}
		sort.Strings(list)
		st.Available = true
		st.FileCount = len(list)
		st.EarliestDate = list[0]
		st.LatestDate = list[len(list)-1]
		st.DiskSizeMB = round2(float64(totalBytes) / (1024.0 * 1024.0))
	}

	banMap := LoadFOBanCSV(filepath.Join(dir, "fo_ban_history.csv"))
	if len(banMap) > 0 {
		var bDates []string
		for d := range banMap {
			bDates = append(bDates, d)
		}
		sort.Strings(bDates)
		latest := bDates[len(bDates)-1]
		st.FOBanLatestDate = latest
		st.FOBanCount = len(banMap[latest])
	}
	return st
}
