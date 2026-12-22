package telemetry

import (
	"fmt"
	"sync"
	"time"
)

// DiskUsage represents capacity info for a single mounted path.
type DiskUsage struct {
	Path    string  `json:"path"`
	TotalGB float64 `json:"total_gb"`
	UsedGB  float64 `json:"used_gb"`
	FreeGB  float64 `json:"free_gb"`
	Percent float64 `json:"percent"`
	OK      bool    `json:"ok"`
}

// Snapshot is a point-in-time host resource reading.
type Snapshot struct {
	Timestamp     time.Time   `json:"timestamp"`
	CPUPercent    float64     `json:"cpu_percent"`
	Load1         float64     `json:"load_1"`
	Load5         float64     `json:"load_5"`
	Load15        float64     `json:"load_15"`
	MemTotalMB    uint64      `json:"mem_total_mb"`
	MemUsedMB     uint64      `json:"mem_used_mb"`
	MemAvailMB    uint64      `json:"mem_avail_mb"`
	MemPercent    float64     `json:"mem_percent"`
	SwapTotalMB   uint64      `json:"swap_total_mb"`
	SwapUsedMB    uint64      `json:"swap_used_mb"`
	SwapPercent   float64     `json:"swap_percent"`
	UptimeSeconds uint64      `json:"uptime_seconds"`
	UptimeHuman   string      `json:"uptime_human"`
	Disks         []DiskUsage `json:"disks"`
	Supported     bool        `json:"supported"`
}

type cpuSample struct {
	idle  uint64
	total uint64
}

// Collector samples host CPU, memory, swap, load, uptime, and disk usage.
type Collector struct {
	procRoot     string
	monitorPaths []string

	mu      sync.Mutex
	lastCPU *cpuSample
}

// NewCollector creates a telemetry Collector reading from procRoot (e.g. /proc or /host/proc).
func NewCollector(procRoot string, monitorPaths []string) *Collector {
	return &Collector{
		procRoot:     procRoot,
		monitorPaths: monitorPaths,
	}
}

// FormatUptime formats seconds into a compact human-readable string like "4d 12h 31m".
func FormatUptime(seconds uint64) string {
	d := seconds / 86400
	h := (seconds % 86400) / 3600
	m := (seconds % 3600) / 60
	if d > 0 {
		return fmt.Sprintf("%dd %dh %dm", d, h, m)
	}
	if h > 0 {
		return fmt.Sprintf("%dh %dm", h, m)
	}
	return fmt.Sprintf("%dm", m)
}

func round1(v float64) float64 {
	return float64(int(v*10+0.5)) / 10
}
