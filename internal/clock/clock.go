package clock

import (
	"sync"
	"time"
)

// IST is Indian Standard Time (UTC+05:30), fixed without requiring tzdata on Android.
var IST = time.FixedZone("IST", 5*60*60+30*60)

// Clock abstracts time so Live, Replay, and Stress modes share identical deterministic logic.
// No strategy or risk package may call time.Now() directly.
type Clock interface {
	Now() time.Time
	NowIST() time.Time
	IsVirtual() bool
}

// RealClock returns actual wall-clock time.
type RealClock struct{}

func NewRealClock() RealClock { return RealClock{} }

func (RealClock) Now() time.Time    { return time.Now() }
func (RealClock) NowIST() time.Time { return time.Now().In(IST) }
func (RealClock) IsVirtual() bool   { return false }

// VirtualClock provides a deterministic, thread-safe controllable clock for Replay and Stress modes.
type VirtualClock struct {
	mu  sync.RWMutex
	now time.Time
}

func NewVirtualClock(start time.Time) *VirtualClock {
	return &VirtualClock{now: start.UTC()}
}

func (c *VirtualClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}

func (c *VirtualClock) NowIST() time.Time {
	return c.Now().In(IST)
}

func (c *VirtualClock) IsVirtual() bool { return true }

func (c *VirtualClock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t.UTC()
	c.mu.Unlock()
}

func (c *VirtualClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	c.now = c.now.Add(d)
	res := c.now
	c.mu.Unlock()
	return res
}

// FormatIST returns a compact IST timestamp string.
func FormatIST(t time.Time) string {
	return t.In(IST).Format("2006-01-02 15:04:05 IST")
}

// MinutesOfDayIST returns minutes elapsed since 00:00 IST.
func MinutesOfDayIST(t time.Time) int {
	ist := t.In(IST)
	return ist.Hour()*60 + ist.Minute()
}

// TradingDateIST returns YYYY-MM-DD in IST.
func TradingDateIST(t time.Time) string {
	return t.In(IST).Format("2006-01-02")
}
