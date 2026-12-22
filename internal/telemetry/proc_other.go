//go:build !linux

package telemetry

import "time"

// Collect returns a stub snapshot on non-Linux dev machines so the UI runs cleanly.
func (c *Collector) Collect() Snapshot {
	disks := make([]DiskUsage, 0, len(c.monitorPaths))
	for _, p := range c.monitorPaths {
		disks = append(disks, DiskUsage{Path: p, OK: false})
	}
	return Snapshot{
		Timestamp:   time.Now().UTC(),
		UptimeHuman: "n/a (non-Linux)",
		Disks:       disks,
		Supported:   false,
	}
}
