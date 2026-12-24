package feed

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/risk"
)

const testUDiFFHeader = "TradDt,FinInstrmTp,TckrSymb,XpryDt,StrkPric,OptnTp,FinInstrmNm,OpnPric,HghPric,LwPric,ClsPric,SttlmPric,UndrlygPric,OpnIntrst,TtlTradgVol,NewBrdLotQty\n"

func makeTestBhavZip(t *testing.T, csvName, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(csvName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBhavcopyHardeningHeaderDupCorruptAndOHLC(t *testing.T) {
	dir := t.TempDir()

	// 1. Missing required UDiFF header -> rejected cleanly (no panic).
	badHeaderZip := makeTestBhavZip(t, "legacy.csv", "INSTRUMENT,SYMBOL,CLOSE\nOPTIDX,NIFTY,100\n")
	if err := os.WriteFile(filepath.Join(dir, "2026-12-18_fo_bhavcopy.zip"), badHeaderZip, 0o644); err != nil {
		t.Fatal(err)
	}
	// 2. Corrupt non-ZIP file -> skipped cleanly.
	if err := os.WriteFile(filepath.Join(dir, "2026-12-19_fo_bhavcopy.zip"), []byte("<html>503</html>"), 0o644); err != nil {
		t.Fatal(err)
	}

	// All-corrupt directory must return an error.
	if _, err := LoadBhavcopyDir(dir, []string{"NIFTY"}); err == nil {
		t.Fatalf("expected error when all Bhavcopy archives are corrupt/missing headers")
	}

	// 3. Add valid normalized file + duplicate raw NSE file for the same date (2026-12-22)
	//    plus a Settle-only row (Open=0, High=0, Low=0, Close=0, Settle=42.5) and earlier day for warmup.
	day1CSV := testUDiFFHeader +
		"2026-12-21,IDO,NIFTY,2026-12-29,25500,CE,NIFTY26DEC25500CE,100,110,95,105,105,25000,1000,50,65\n"
	day2CSV := testUDiFFHeader +
		"2026-12-22,IDO,NIFTY,2026-12-29,25500,CE,NIFTY26DEC25500CE,0,0,0,0,42.5,25500,1200,0,65\n"
	day2DupCSV := testUDiFFHeader +
		"2026-12-22,IDO,NIFTY,2026-12-29,25500,CE,NIFTY26DEC25500CE,40,45,38,42.5,42.5,25500,1200,10,65\n"

	if err := os.WriteFile(filepath.Join(dir, "2026-12-21_fo_bhavcopy.zip"), makeTestBhavZip(t, "d1.csv", day1CSV), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "2026-12-22_fo_bhavcopy.zip"), makeTestBhavZip(t, "d2.csv", day2CSV), 0o644); err != nil {
		t.Fatal(err)
	}
	// Raw NSE format with same TradDt -> MUST deduplicate ds.Dates!
	if err := os.WriteFile(filepath.Join(dir, "BhavCopy_NSE_FO_0_0_0_20261222_F_0000.csv.zip"), makeTestBhavZip(t, "d2dup.csv", day2DupCSV), 0o644); err != nil {
		t.Fatal(err)
	}

	ds, err := LoadBhavcopyDirRange(dir, []string{"NIFTY"}, "2026-12-21", "2026-12-22")
	if err != nil {
		t.Fatalf("unexpected load error: %v", err)
	}
	if ds.SkippedCorrupt != 0 {
		t.Fatalf("expected 0 skipped in 2026-12-21..22 range, got %d", ds.SkippedCorrupt)
	}
	if len(ds.Dates) != 2 || ds.Dates[0] != "2026-12-21" || ds.Dates[1] != "2026-12-22" {
		t.Fatalf("expected deduplicated dates [2026-12-21 2026-12-22], got %v", ds.Dates)
	}

	// Verify full directory load reports the 2 skipped corrupt/invalid files.
	fullDS, err := LoadBhavcopyDir(dir, []string{"NIFTY"})
	if err != nil {
		t.Fatal(err)
	}
	if fullDS.SkippedCorrupt != 2 {
		t.Fatalf("expected SkippedCorrupt=2, got %d (%v)", fullDS.SkippedCorrupt, fullDS.SkippedFiles)
	}

	// Verify OHLC normalization on Settle-only row + SliceDates warmup Trend7DPct!
	sliced := fullDS.SliceDates("2026-12-22", "2026-12-22")
	if len(sliced.WarmupDates) != 1 || sliced.WarmupDates[0] != "2026-12-21" {
		t.Fatalf("expected warmup date 2026-12-21, got %v", sliced.WarmupDates)
	}
	rf := NewBhavcopyReplayFeed(clock.NewVirtualClock(time.Now()), sliced, "NIFTY")
	snap, ok, err := rf.Next(context.Background())
	if err != nil || !ok || snap == nil {
		t.Fatalf("expected valid snap, got ok=%v err=%v", ok, err)
	}
	q := snap.Quotes["NIFTY26DEC25500CE"]
	if q.LTP != 42.5 || q.Open != 42.5 || q.High != 42.5 || q.Low != 42.5 {
		t.Fatalf("expected Open/High/Low normalized to 42.5, got %+v", q)
	}
	// Spot jumped from 25000 (warmup 2026-12-21) to 25500 -> +2.00% Trend7DPct!
	if snap.Trend7DPct != 2.0 {
		t.Fatalf("expected Trend7DPct=2.0 from warmup date, got %.2f", snap.Trend7DPct)
	}

	// Verify raw NSE filename alone is discovered by DetectBhavcopyDir and LoadBhavcopyDirRange.
	rawOnlyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(rawOnlyDir, "BhavCopy_NSE_FO_0_0_0_20261222_F_0000.csv.zip"), makeTestBhavZip(t, "raw.csv", day2DupCSV), 0o644); err != nil {
		t.Fatal(err)
	}
	if detected := DetectBhavcopyDir(rawOnlyDir); detected == "" {
		t.Fatalf("expected DetectBhavcopyDir to recognize raw NSE filename")
	}
	rawDS, err := LoadBhavcopyDirRange(rawOnlyDir, []string{"NIFTY"}, "2026-12-22", "2026-12-22")
	if err != nil || len(rawDS.Dates) != 1 || rawDS.Dates[0] != "2026-12-22" {
		t.Fatalf("expected raw NSE zip loaded for 2026-12-22, got ds=%+v err=%v", rawDS, err)
	}
}

func TestSyncBhavcopyValidationAtomicSaveAndFOBan(t *testing.T) {
	hits := make(map[string]int)
	valid21 := makeTestBhavZip(t, "Bhav21.csv", testUDiFFHeader+
		"2026-12-21,IDO,NIFTY,2026-12-29,25500,CE,NIFTY26DEC25500CE,100,110,95,105,105,25000,1000,50,65\n")
	stale22 := makeTestBhavZip(t, "Bhav22Stale.csv", testUDiFFHeader+
		"2026-12-21,IDO,NIFTY,2026-12-29,25500,CE,NIFTY26DEC25500CE,100,110,95,105,105,25000,1000,50,65\n")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits[r.URL.Path]++
		switch r.URL.Path {
		case "/20261221.zip":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(valid21)
		case "/20261222.zip":
			// Simulates NSE returning HTTP 200 with previous day's CSV!
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(stale22)
		case "/20261223.zip":
			// Simulates HTML WAF/503 error page disguised as HTTP 200!
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<!doctype html><html><body>Access Denied</body></html>"))
		case "/fo_secban.csv":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("Securities in Ban For Trade Date 21-Dec-2026:\n1,SAIL\n2,ZEEL\n3,SAIL\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	target := t.TempDir()
	res, err := SyncBhavcopy(context.Background(), BhavcopySyncOptions{
		TargetDir:    target,
		FromDate:     "2026-12-21",
		ToDate:       "2026-12-23",
		URLTemplate:  srv.URL + "/{YYYYMMDD}.zip",
		FOBanURL:     srv.URL + "/fo_secban.csv",
		SyncFOBan:    true,
		InterDelay:   0,
		HTTPClient:   srv.Client(),
		SkipHolidays: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Downloaded != 1 || res.Unavailable != 1 || res.Rejected != 1 {
		t.Fatalf("unexpected sync counts: %+v", res)
	}
	saved21 := filepath.Join(target, "2026", "12", "2026-12-21_fo_bhavcopy.zip")
	if _, err := os.Stat(saved21); err != nil {
		t.Fatalf("expected valid 2026-12-21 archive saved atomically at %s", saved21)
	}
	if _, err := os.Stat(filepath.Join(target, "2026", "12", "2026-12-22_fo_bhavcopy.zip")); err == nil {
		t.Fatalf("stale wrong-date TradDt archive must NOT be saved")
	}
	if _, err := os.Stat(filepath.Join(target, "2026", "12", "2026-12-23_fo_bhavcopy.zip")); err == nil {
		t.Fatalf("HTML error page must NOT be saved")
	}

	// Verify fo_ban_history.csv parsed & deduplicated properly.
	banMap := LoadFOBanCSV(filepath.Join(target, "fo_ban_history.csv"))
	if len(banMap["2026-12-21"]) != 2 || !banMap["2026-12-21"]["SAIL"] || !banMap["2026-12-21"]["ZEEL"] {
		t.Fatalf("unexpected fo_ban_history.csv contents: %+v", banMap)
	}

	// Second run with force=false MUST skip 2026-12-21 (no re-download) and add 0 duplicate ban rows.
	prevHit := hits["/20261221.zip"]
	res2, err := SyncBhavcopy(context.Background(), BhavcopySyncOptions{
		TargetDir:   target,
		FromDate:    "2026-12-21",
		ToDate:      "2026-12-21",
		URLTemplate: srv.URL + "/{YYYYMMDD}.zip",
		FOBanURL:    srv.URL + "/fo_secban.csv",
		Force:       false,
		SyncFOBan:   true,
		InterDelay:  0,
		HTTPClient:  srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.SkippedExisting != 1 || res2.Downloaded != 0 || hits["/20261221.zip"] != prevHit || res2.FOBanAdded != 0 {
		t.Fatalf("expected existing 2026-12-21 skipped & 0 dup ban rows, got res2=%+v hits=%v", res2, hits)
	}
	rawBan, _ := os.ReadFile(filepath.Join(target, "fo_ban_history.csv"))
	if gotLines := strings.Count(strings.TrimSpace(string(rawBan)), "\n"); gotLines != 2 {
		t.Fatalf("expected header + 2 deduped ban rows, got:\n%s", rawBan)
	}
}

func TestLegacyBhavcopyParserMultiExpiryAndMergedBan(t *testing.T) {
	// 1. Verify legacy filename extraction (foDDMONYYYYbhav.csv.zip)
	if dt, ok := extractBhavcopyDate("fo01JAN2021bhav.csv.zip"); !ok || dt != "2021-01-01" {
		t.Fatalf("expected legacy filename date 2021-01-01, got %q ok=%v", dt, ok)
	}

	// 2. Verify legacy CSV parsing with FUTIDX spot, GCD lot size (75), volume=contracts*lot, and 2 monthly expiries!
	parent := t.TempDir()
	bhavDir := filepath.Join(parent, "nse_fo_bhavcopy")
	if err := os.MkdirAll(bhavDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacyCSV := "INSTRUMENT,SYMBOL,EXPIRY_DT,STRIKE_PR,OPTION_TYP,OPEN,HIGH,LOW,CLOSE,SETTLE_PR,CONTRACTS,VAL_INLAKH,OPEN_INT,CHG_IN_OI,TIMESTAMP,\n" +
		"FUTIDX,NIFTY,28-Jan-2021,0,XX,14000,14050,13950,14000,14000,1000,10500,750000,1500,01-JAN-2021,\n" +
		"OPTIDX,NIFTY,28-Jan-2021,14000,CE,180,210,170,195,195,200,210,15000,750,01-JAN-2021,\n" +
		"OPTIDX,NIFTY,28-Jan-2021,14000,PE,175,190,160,180,180,180,190,15075,300,01-JAN-2021,\n" +
		"OPTIDX,NIFTY,25-Feb-2021,14000,CE,320,340,310,330,330,50,55,7500,150,01-JAN-2021,\n" +
		"OPTIDX,NIFTY,25-Feb-2021,14000,PE,310,325,300,315,315,40,44,7500,150,01-JAN-2021,\n"
	if err := os.WriteFile(filepath.Join(bhavDir, "fo01JAN2021bhav.csv.zip"), makeTestBhavZip(t, "fo01JAN2021bhav.csv", legacyCSV), 0o644); err != nil {
		t.Fatal(err)
	}
	ds, err := LoadBhavcopyDir(bhavDir, []string{"NIFTY"})
	if err != nil {
		t.Fatalf("expected legacy CSV loaded cleanly: %v", err)
	}
	day := ds.ByDaySym["2021-01-01"]["NIFTY"]
	if day == nil || day.LotSize != 75 || day.Underlying != 14000 {
		t.Fatalf("expected NIFTY legacy lot=75 spot=14000, got %+v", day)
	}
	if len(day.ByExpiry["2021-01-28"]) != 2 || day.ByExpiry["2021-01-28"][0].Volume != 200 {
		t.Fatalf("expected volume in contracts=200, got %+v", day.ByExpiry["2021-01-28"])
	}

	// 3. Verify UniverseBhavcopyReplayFeed implements UniverseProvider, restricts spot quotes to loaded symbols,
	//    and exposes both monthly expiries (2021-01-28 and 2021-02-25) for cross-month P5 visibility!
	uf := NewUniverseBhavcopyReplayFeed(clock.NewVirtualClock(time.Now()), ds, "NIFTY", []string{"NIFTY"})
	var _ UniverseProvider = uf
	snap, ok, err := uf.Next(context.Background())
	if err != nil || !ok || snap == nil {
		t.Fatalf("expected valid snap, got ok=%v err=%v", ok, err)
	}
	if len(snap.MonthlyExpiries) != 2 || snap.MonthlyExpiries[0] != "2021-01-28" || snap.MonthlyExpiries[1] != "2021-02-25" {
		t.Fatalf("expected both monthly expiries exposed, got %v", snap.MonthlyExpiries)
	}
	spots := uf.UniverseSpotQuotes()
	if len(spots) != 2 || spots["NSE:NIFTY 50"].LTP != 14000 || spots["NSE:INDIA VIX"].LTP <= 0 {
		t.Fatalf("expected ONLY NIFTY + INDIA VIX in UniverseSpotQuotes, got %+v", spots)
	}

	// 4. Verify LoadFOBanHistoryMerged merges parent repo history + local archive file without duplicates.
	_ = os.WriteFile(filepath.Join(parent, "fo_ban_history.csv"), []byte("date,symbol\n2021-01-06,SAIL\n2026-12-22,ZEEL\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bhavDir, "fo_ban_history.csv"), []byte("date,symbol\n2026-12-22,ZEEL\n2026-12-24,SAIL\n"), 0o644)
	merged := LoadFOBanHistoryMerged(bhavDir)
	if !merged["2021-01-06"]["SAIL"] || !merged["2026-12-22"]["ZEEL"] || !merged["2026-12-24"]["SAIL"] {
		t.Fatalf("expected merged parent + local F&O ban history, got %+v", merged)
	}

	// 5. Verify official 2021-2025 NSE holidays added (and 2021-03-30 NOT treated as a holiday).
	for _, h := range []string{"2021-11-05", "2022-10-26", "2023-11-14", "2024-01-22", "2024-05-20", "2025-10-22"} {
		dt, _ := time.ParseInLocation("2006-01-02", h, clock.IST)
		if risk.IsTradingDay(dt) {
			t.Fatalf("expected official NSE holiday %s excluded from trading days", h)
		}
	}
	t210330, _ := time.ParseInLocation("2006-01-02", "2021-03-30", clock.IST)
	if !risk.IsTradingDay(t210330) {
		t.Fatalf("expected 2021-03-30 (missing archive file, not official holiday) to remain a trading day")
	}
}
