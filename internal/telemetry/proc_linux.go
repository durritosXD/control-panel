//go:build linux

package telemetry

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Collect reads current host telemetry from Linux /proc and statfs.
func (c *Collector) Collect() Snapshot {
	snap := Snapshot{
		Timestamp: time.Now().UTC(),
		Supported: true,
	}

	if cpu, err := readCPUSample(filepath.Join(c.procRoot, "stat")); err == nil {
		c.mu.Lock()
		if c.lastCPU != nil {
			deltaTotal := cpu.total - c.lastCPU.total
			deltaIdle := cpu.idle - c.lastCPU.idle
			if deltaTotal > 0 {
				busy := float64(deltaTotal-deltaIdle) / float64(deltaTotal) * 100
				if busy < 0 {
					busy = 0
				} else if busy > 100 {
					busy = 100
				}
				snap.CPUPercent = round1(busy)
			}
		}
		c.lastCPU = &cpu
		c.mu.Unlock()
	}

	if l1, l5, l15, err := readLoadAvg(filepath.Join(c.procRoot, "loadavg")); err == nil {
		snap.Load1, snap.Load5, snap.Load15 = l1, l5, l15
	}

	if mem, err := readMemInfo(filepath.Join(c.procRoot, "meminfo")); err == nil {
		snap.MemTotalMB = mem.totalKB / 1024
		snap.MemAvailMB = mem.availKB / 1024
		if mem.totalKB >= mem.availKB {
			usedKB := mem.totalKB - mem.availKB
			snap.MemUsedMB = usedKB / 1024
			if mem.totalKB > 0 {
				snap.MemPercent = round1(float64(usedKB) / float64(mem.totalKB) * 100)
			}
		}
		snap.SwapTotalMB = mem.swapTotalKB / 1024
		if mem.swapTotalKB >= mem.swapFreeKB {
			swapUsedKB := mem.swapTotalKB - mem.swapFreeKB
			snap.SwapUsedMB = swapUsedKB / 1024
			if mem.swapTotalKB > 0 {
				snap.SwapPercent = round1(float64(swapUsedKB) / float64(mem.swapTotalKB) * 100)
			}
		}
	}

	if up, err := readUptime(filepath.Join(c.procRoot, "uptime")); err == nil {
		snap.UptimeSeconds = up
		snap.UptimeHuman = FormatUptime(up)
	}

	for _, p := range c.monitorPaths {
		snap.Disks = append(snap.Disks, readDiskUsage(p))
	}

	return snap
}

func readCPUSample(path string) (cpuSample, error) {
	f, err := os.Open(path)
	if err != nil {
		return cpuSample{}, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	if !scanner.Scan() {
		return cpuSample{}, os.ErrInvalid
	}
	fields := strings.Fields(scanner.Text())
	if len(fields) < 5 || fields[0] != "cpu" {
		return cpuSample{}, os.ErrInvalid
	}
	var total, idle uint64
	for i := 1; i < len(fields); i++ {
		v, err := strconv.ParseUint(fields[i], 10, 64)
		if err != nil {
			continue
		}
		total += v
		// idle (4) + iowait (5)
		if i == 4 || i == 5 {
			idle += v
		}
	}
	return cpuSample{idle: idle, total: total}, nil
}

func readLoadAvg(path string) (float64, float64, float64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, 0, err
	}
	fields := strings.Fields(string(b))
	if len(fields) < 3 {
		return 0, 0, 0, os.ErrInvalid
	}
	l1, _ := strconv.ParseFloat(fields[0], 64)
	l5, _ := strconv.ParseFloat(fields[1], 64)
	l15, _ := strconv.ParseFloat(fields[2], 64)
	return l1, l5, l15, nil
}

type memInfo struct {
	totalKB     uint64
	availKB     uint64
	swapTotalKB uint64
	swapFreeKB  uint64
}

func readMemInfo(path string) (memInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return memInfo{}, err
	}
	defer f.Close()

	var info memInfo
	var freeKB, buffersKB, cachedKB uint64
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		val, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			info.totalKB = val
		case "MemAvailable:":
			info.availKB = val
		case "MemFree:":
			freeKB = val
		case "Buffers:":
			buffersKB = val
		case "Cached:":
			cachedKB = val
		case "SwapTotal:":
			info.swapTotalKB = val
		case "SwapFree:":
			info.swapFreeKB = val
		}
	}
	if info.availKB == 0 && (freeKB+buffersKB+cachedKB) > 0 {
		info.availKB = freeKB + buffersKB + cachedKB
	}
	return info, scanner.Err()
}

func readUptime(path string) (uint64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(b))
	if len(fields) < 1 {
		return 0, os.ErrInvalid
	}
	f, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, err
	}
	return uint64(f), nil
}

func readDiskUsage(path string) DiskUsage {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return DiskUsage{Path: path, OK: false}
	}
	total := float64(stat.Blocks) * float64(stat.Bsize)
	free := float64(stat.Bavail) * float64(stat.Bsize)
	used := total - free
	if used < 0 {
		used = 0
	}
	const gb = 1024 * 1024 * 1024
	pct := 0.0
	if total > 0 {
		pct = round1(used / total * 100)
	}
	return DiskUsage{
		Path:    path,
		TotalGB: round1(total / gb),
		UsedGB:  round1(used / gb),
		FreeGB:  round1(free / gb),
		Percent: pct,
		OK:      true,
	}
}
