package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"tailscale.com/tsnet"

	"kite-edge/internal/api"
	"kite-edge/internal/config"
	"kite-edge/internal/engine"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
	"kite-edge/internal/netutil"
	"kite-edge/internal/store"
)

//go:embed all:web
var embeddedWeb embed.FS

//go:embed cacerts.pem
var embeddedCACerts []byte

func main() {
	signal.Ignore(syscall.SIGHUP)

	// Subcommands: `kite-edge export` / `kite-edge import` for single-directory portability.
	if len(os.Args) > 1 && (os.Args[1] == "export" || os.Args[1] == "import") {
		runBackupCLI(os.Args[1], os.Args[2:])
		return
	}

	dataDirFlag := flag.String("data-dir", "./data", "Self-contained directory for SQLite, Kite config, settings, reports, and tsnet state")
	localAddr := flag.String("local", ":8080", "Local HTTP bind address (e.g. :8080 or 127.0.0.1:8080). Used directly in local mode and as LAN fallback in tsnet mode")
	tailscaleFlag := flag.Bool("tailscale", false, "Serve dashboard over private Tailscale HTTPS (tsnet) with local LAN HTTP fallback")
	funnelFlag := flag.Bool("funnel", false, "Serve dashboard publicly over Tailscale Funnel HTTPS :443 with local LAN HTTP fallback")
	hostnameFlag := flag.String("hostname", "", "Tailscale device hostname (default: $KITEEDGE_HOSTNAME or kite-edge)")
	kiteBinFlag := flag.String("kite-bin", "", "Explicit path to official Zerodha kite binary")
	modeFlag := flag.String("mode", "", "Initial execution mode: live-dry, replay, or stress")
	aiFlag := flag.String("ai", "", "Initial AI supervisor mode: mock or live")
	scenarioFlag := flag.String("scenario", "", "Initial stress scenario if --mode=stress (flash_crash, vix_surge, whipsaw_chop, ai_outage, illiquid_exit)")
	replayDateFlag := flag.String("replay-date", "2026-12-22", "Historical replay date (YYYY-MM-DD) when --mode=replay")
	unsafeLiveFlag := flag.Bool("unsafe-live", false, "DANGER: First safety gate for live orders. Still requires allow_live=true in settings.json")
	setPinFlag := flag.String("set-pin", "", "Set Access PIN in <data-dir>/access_pin and exit")
	printPinFlag := flag.Bool("print-pin", false, "Print (or generate) Access PIN in <data-dir>/access_pin and exit")
	flag.Parse()

	paths, err := config.ResolvePaths(*dataDirFlag)
	if err != nil {
		log.Fatalf("resolve data-dir: %v", err)
	}

	// Install embedded Mozilla CA bundle & Android DNS fallback when running on Android (/data/local/tmp).
	if len(embeddedCACerts) > 0 {
		if err := os.WriteFile(paths.CACertsPath, embeddedCACerts, 0o644); err == nil && os.Getenv("SSL_CERT_FILE") == "" {
			_ = os.Setenv("SSL_CERT_FILE", paths.CACertsPath)
		}
	}
	if os.Getenv("SSL_CERT_DIR") == "" {
		_ = os.Setenv("SSL_CERT_DIR", "/system/etc/security/cacerts")
	}
	netutil.ConfigureAndroidDNS()

	if *setPinFlag != "" {
		if err := config.SavePin(paths, *setPinFlag); err != nil {
			log.Fatalf("save pin: %v", err)
		}
		fmt.Println(strings.TrimSpace(*setPinFlag))
		return
	}
	pin, err := config.LoadOrGeneratePin(paths)
	if err != nil {
		log.Fatalf("load pin: %v", err)
	}
	if *printPinFlag {
		fmt.Println(pin)
		return
	}

	cfgMgr, err := config.NewManager(paths)
	if err != nil {
		log.Fatalf("load settings: %v", err)
	}
	if *aiFlag == "live" || *aiFlag == "mock" {
		cfg := cfgMgr.Get()
		cfg.AIMode = models.AIMode(*aiFlag)
		_, _ = cfgMgr.Update(cfg)
	}

	st, err := store.Open(paths.DBPath)
	if err != nil {
		log.Fatalf("open sqlite: %v", err)
	}
	defer st.Close()

	kiteClient := kite.NewClient(*kiteBinFlag, paths.KiteConfig, *unsafeLiveFlag, func() bool {
		return cfgMgr.Get().AllowLive
	})

	// On Android (/etc/resolv.conf absent), musl static `kite` binary cannot resolve DNS directly.
	// Run a loopback-only CONNECT proxy powered by Go's Android DNS resolver (zero TLS interception).
	if netutil.NeedsLocalDNSProxy() || os.Getenv("KITEEDGE_FORCE_PROXY") == "1" {
		if proxy, perr := netutil.StartLocalDNSProxy(); perr == nil {
			defer proxy.Close()
			kiteClient.SetProxyURL(proxy.URL())
			log.Printf("Android DNS tunnel proxy active for kite CLI at %s", proxy.URL())
		} else {
			log.Printf("WARN: failed to start local DNS proxy for kite CLI: %v", perr)
		}
	}

	eng := engine.New(paths, cfgMgr, st, kiteClient, *unsafeLiveFlag)
	defer eng.StopLoop()

	webFS, err := fs.Sub(embeddedWeb, "web")
	if err != nil {
		log.Fatalf("embedded web fs: %v", err)
	}
	srvAPI := api.NewServer(paths, cfgMgr, st, kiteClient, eng, pin, webFS)
	httpSrv := &http.Server{
		Handler:           srvAPI.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Morning reconciliation best-effort in background.
	go func() {
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_ = eng.ReconcileMorningPositions(rctx)
	}()

	// Determine LAN URL for local fallback display.
	bindAddr := *localAddr
	if bindAddr == "" {
		bindAddr = ":8080"
	}
	port := "8080"
	if _, p, err := net.SplitHostPort(bindAddr); err == nil && p != "" {
		port = p
	}
	lanIP := netutil.LocalLANIP()
	lanURL := fmt.Sprintf("http://127.0.0.1:%s", port)
	if lanIP != "" && !strings.HasPrefix(bindAddr, "127.0.0.1") && !strings.HasPrefix(bindAddr, "localhost") {
		lanURL = fmt.Sprintf("http://%s:%s", lanIP, port)
	}

	// Start local HTTP listener (primary in local mode, fallback in tailscale/funnel mode).
	lanLn, err := net.Listen("tcp", bindAddr)
	if err != nil {
		log.Fatalf("listen %s: %v", bindAddr, err)
	}
	go func() {
		if err := httpSrv.Serve(lanLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("LAN HTTP server error: %v", err)
		}
	}()

	// Start initial execution mode.
	startMode := models.ExecutionMode(strings.TrimSpace(*modeFlag))
	if startMode == "" {
		startMode = cfgMgr.Get().DefaultMode
	}
	switch startMode {
	case models.ModeReplay:
		_ = eng.StartReplay(ctx, *replayDateFlag, *replayDateFlag, 60, cfgMgr.Get().AIMode, nil, false)
	case models.ModeStress:
		sc := models.StressScenario(*scenarioFlag)
		if sc == "" {
			sc = models.ScenarioFlashCrash
		}
		eng.StartStress(sc, 60, cfgMgr.Get().AIMode, false)
	default:
		eng.StartLiveDry()
	}

	if *tailscaleFlag || *funnelFlag {
		hostname := strings.TrimSpace(*hostnameFlag)
		if hostname == "" {
			hostname = strings.TrimSpace(os.Getenv("KITEEDGE_HOSTNAME"))
		}
		if hostname == "" {
			hostname = "kite-edge"
		}
		ts := &tsnet.Server{
			Hostname: hostname,
			Dir:      paths.TSNetDir,
			AuthKey:  os.Getenv("TS_AUTHKEY"),
		}
		defer ts.Close()

		log.Printf("Starting embedded Tailscale (tsnet) as hostname=%q ...", hostname)
		status, err := ts.Up(ctx)
		if err != nil {
			log.Printf("WARN: tsnet failed (%v) — continuing on local LAN fallback %s", err, lanURL)
			eng.SetAccessEndpoints(lanURL, lanURL, "local")
		} else {
			dnsName := strings.TrimSuffix(status.Self.DNSName, ".")
			if dnsName == "" {
				dnsName = hostname + ".ts.net"
			}
			tsURL := "https://" + dnsName
			var tsLn net.Listener
			if *funnelFlag {
				tsLn, err = ts.ListenFunnel("tcp", ":443")
				eng.SetAccessEndpoints(tsURL, lanURL, "funnel")
				if err == nil {
					log.Printf("KiteEdge listening publicly (Funnel) on %s (LAN fallback: %s)", tsURL, lanURL)
				}
			} else {
				tsLn, err = ts.ListenTLS("tcp", ":443")
				eng.SetAccessEndpoints(tsURL, lanURL, "tailscale")
				if err == nil {
					log.Printf("KiteEdge listening via tsnet on %s (LAN fallback: %s)", tsURL, lanURL)
				}
			}
			if err != nil {
				log.Printf("WARN: tsnet listener failed (%v) — LAN fallback active on %s", err, lanURL)
			} else {
				go func() {
					if err := httpSrv.Serve(tsLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
						log.Printf("tsnet server error: %v", err)
					}
				}()
			}
		}
	} else {
		eng.SetAccessEndpoints(lanURL, lanURL, "local")
		log.Printf("KiteEdge listening locally on http://127.0.0.1:%s (LAN: %s) | dry_run=%v", port, lanURL, kiteClient.EffectiveDryRun())
	}

	<-ctx.Done()
	eng.StopLoop()
	shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shCtx)
}

func runBackupCLI(cmd string, args []string) {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	dataDir := fs.String("data-dir", "./data", "Data directory to export or restore into")
	outPath := fs.String("out", "kite-edge-backup.tar.gz", "Output .tar.gz path (export)")
	inPath := fs.String("in", "", "Input .tar.gz path (import)")
	_ = fs.Parse(args)

	paths, err := config.ResolvePaths(*dataDir)
	if err != nil {
		log.Fatalf("%s: %v", cmd, err)
	}
	if cmd == "export" {
		if st, err := store.Open(paths.DBPath); err == nil {
			_ = st.Checkpoint()
			_ = st.Close()
		}
		f, err := os.Create(*outPath)
		if err != nil {
			log.Fatalf("create backup: %v", err)
		}
		defer f.Close()
		if err := store.ExportDataDir(paths.DataDir, f); err != nil {
			log.Fatalf("export backup: %v", err)
		}
		fmt.Printf("Exported %s -> %s\n", paths.DataDir, *outPath)
		return
	}
	if *inPath == "" {
		log.Fatalf("import requires --in <backup.tar.gz>")
	}
	f, err := os.Open(*inPath)
	if err != nil {
		log.Fatalf("open backup: %v", err)
	}
	defer f.Close()
	if err := store.ImportDataDir(paths.DataDir, f); err != nil {
		log.Fatalf("import backup: %v", err)
	}
	fmt.Printf("Restored %s -> %s\n", *inPath, paths.DataDir)
}
