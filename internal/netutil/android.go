package netutil

import (
	"context"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"kite-edge/internal/models"
)

type cpuSnap struct {
	idle  uint64
	total uint64
}

var (
	cpuMu   sync.Mutex
	prevCPU cpuSnap
)

// ConfigureAndroidDNS installs a pure-Go DNS fallback for Android devices where /etc/resolv.conf does not exist.
// Mirrors EdgeDeck's proven Android networking convention.
func ConfigureAndroidDNS() {
	if _, err := os.Stat("/etc/resolv.conf"); err == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	candidates := []string{}
	for _, prop := range []string{"net.dns1", "net.dns2"} {
		if ip := net.ParseIP(readAndroidProp(ctx, prop)); ip != nil {
			candidates = append(candidates, ip.String())
		}
	}
	candidates = append(candidates, "8.8.8.8", "1.1.1.1")
	seen := make(map[string]bool)
	servers := make([]string, 0, len(candidates))
	for _, ip := range candidates {
		if seen[ip] {
			continue
		}
		seen[ip] = true
		servers = append(servers, net.JoinHostPort(ip, "53"))
	}
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 3 * time.Second}
			var lastErr error
			for _, srv := range servers {
				conn, err := d.DialContext(ctx, network, srv)
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
	}
}

func readAndroidProp(ctx context.Context, prop string) string {
	cmd := exec.CommandContext(ctx, "getprop", prop)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func osStatResolv() (os.FileInfo, error) {
	return os.Stat("/etc/resolv.conf")
}

// LocalLANIP returns the best non-loopback IPv4 address for LAN fallback display.
func LocalLANIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && !ipnet.IP.IsLoopback() {
				if ip4 := ipnet.IP.To4(); ip4 != nil {
					return ip4.String()
				}
			}
		}
	}
	return ""
}

// CollectHostMetrics reads lightweight host stats (CPU, RAM, disk, Android battery) for the dashboard.
func CollectHostMetrics(dataDir, accessURL, lanURL, tsMode string) models.SystemHostMetrics {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	hostname, _ := os.Hostname()
	osLabel := runtime.GOOS
	if model := readAndroidProp(ctx, "ro.product.model"); model != "" {
		hostname = model
	}
	if rel := readAndroidProp(ctx, "ro.build.version.release"); rel != "" {
		osLabel = fmt.Sprintf("Android %s", rel)
	}
	totalRAM, usedRAM := readMemInfo()
	diskTotal, diskFree := readDiskStats(dataDir)
	battPct, charging, tempC := readBattery(ctx)

	return models.SystemHostMetrics{
		Hostname:    hostname,
		OS:          osLabel,
		Arch:        fmt.Sprintf("%s · %d vCPU", runtime.GOARCH, runtime.NumCPU()),
		CPUPercent:  sampleCPU(),
		TotalRAMMB:  totalRAM,
		UsedRAMMB:   usedRAM,
		DiskTotalGB: diskTotal,
		DiskFreeGB:  diskFree,
		BatteryPct:  battPct,
		Charging:    charging,
		TempC:       tempC,
		AccessURL:   accessURL,
		LANURL:      lanURL,
		TSMode:      tsMode,
	}
}

func readMemInfo() (totalMB, usedMB int) {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	vals := map[string]int64{}
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if n, err := strconv.ParseInt(f[1], 10, 64); err == nil {
			vals[strings.TrimSuffix(f[0], ":")] = n
		}
	}
	memTotal := vals["MemTotal"]
	memAvail, ok := vals["MemAvailable"]
	if !ok {
		memAvail = vals["MemFree"] + vals["Buffers"] + vals["Cached"]
	}
	return int(math.Round(float64(memTotal) / 1024)), max(0, int(math.Round(float64(memTotal-memAvail)/1024)))
}

func sampleCPU() float64 {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			return 0
		}
		var total, idle uint64
		for i, f := range fields[1:] {
			v, err := strconv.ParseUint(f, 10, 64)
			if err != nil {
				continue
			}
			total += v
			if i == 3 || i == 4 {
				idle += v
			}
		}
		cpuMu.Lock()
		prev := prevCPU
		prevCPU = cpuSnap{idle: idle, total: total}
		cpuMu.Unlock()
		if prev.total == 0 || total <= prev.total {
			return 0
		}
		pct := (1.0 - float64(idle-prev.idle)/float64(total-prev.total)) * 100.0
		return math.Round(math.Max(0, math.Min(100, pct))*10) / 10
	}
	return 0
}

func readDiskStats(path string) (totalGB, freeGB float64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0
	}
	gb := float64(1024 * 1024 * 1024)
	return math.Round(float64(st.Blocks*uint64(st.Bsize))/gb*10) / 10,
		math.Round(float64(st.Bavail*uint64(st.Bsize))/gb*10) / 10
}

func readBattery(ctx context.Context) (*int, bool, *float64) {
	out, err := exec.CommandContext(ctx, "dumpsys", "battery").Output()
	if err == nil {
		level := -1
		scale := 100
		status := 0
		var temp *float64
		for _, line := range strings.Split(string(out), "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
			if !ok {
				continue
			}
			val := strings.TrimSpace(v)
			switch strings.TrimSpace(k) {
			case "level":
				level, _ = strconv.Atoi(val)
			case "scale":
				if n, e := strconv.Atoi(val); e == nil && n > 0 {
					scale = n
				}
			case "status":
				status, _ = strconv.Atoi(val)
			case "temperature":
				if n, e := strconv.Atoi(val); e == nil && n > 0 {
					c := math.Round(float64(n)) / 10.0
					temp = &c
				}
			}
		}
		if level >= 0 {
			pct := min(100, max(0, (level*100)/scale))
			return &pct, status == 2 || status == 5, temp
		}
	}
	if raw, err := os.ReadFile("/sys/class/power_supply/battery/capacity"); err == nil {
		if pct, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil {
			p := min(100, max(0, pct))
			stRaw, _ := os.ReadFile("/sys/class/power_supply/battery/status")
			return &p, strings.TrimSpace(string(stRaw)) == "Charging", nil
		}
	}
	return nil, false, nil
}
