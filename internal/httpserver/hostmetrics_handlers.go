package httpserver

import (
	"net/http"
	"strconv"

	"github.com/buadamlaz/sambly/internal/hostmetrics"
)

// maxHostMetricsMinutes matches the sampler's own retention (see
// cmd/sambly/main.go's hostmetrics.NewSampler call) and
// httpserver.handleGetNetworkTraffic's identical cap -- the API refuses to
// promise more history than actually exists.
const maxHostMetricsMinutes = 60

// handleGetHostMetrics serves CPU/memory/disk-I/O/session-count/
// temperature history for the Monitoring screen's metric-card grid. Every
// value here is a real read (internal/hostmetrics: /proc/stat, /proc/
// meminfo, /proc/diskstats, /sys/class/hwmon) or the same live smbstatus
// session count the Sessions screen uses -- nothing here is estimated or
// invented. The sampler runs continuously in the background regardless of
// how often this is polled (see cmd/sambly/main.go).
func (s *Server) handleGetHostMetrics(w http.ResponseWriter, r *http.Request) {
	minutes := maxHostMetricsMinutes
	if v := r.URL.Query().Get("minutes"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= maxHostMetricsMinutes {
			minutes = n
		}
	}

	history, memTotalBytes := s.hostMetrics.Snapshot(minutes)

	n := len(history)
	cpuHist := make([]float64, n)
	memHist := make([]float64, n)
	diskHist := make([]float64, n)
	diskReadHist := make([]float64, n)
	diskWriteHist := make([]float64, n)
	sessHist := make([]int, n)
	for i, p := range history {
		cpuHist[i] = p.CPUPercent
		memHist[i] = p.MemPercent
		diskReadHist[i] = p.DiskReadBps
		diskWriteHist[i] = p.DiskWriteBps
		diskHist[i] = p.DiskReadBps + p.DiskWriteBps
		sessHist[i] = p.Sessions
	}

	resp := map[string]any{
		"cpu": map[string]any{
			"now_percent":  lastFloat(cpuHist),
			"peak_percent": peakFloat(cpuHist),
			"avg_percent":  avgFloat(cpuHist),
			"history":      cpuHist,
		},
		"memory": map[string]any{
			"now_percent":  lastFloat(memHist),
			"peak_percent": peakFloat(memHist),
			"avg_percent":  avgFloat(memHist),
			"history":      memHist,
			"total_bytes":  memTotalBytes,
		},
		"disk_io": map[string]any{
			"now_bps":       lastFloat(diskHist),
			"peak_bps":      peakFloat(diskHist),
			"avg_bps":       avgFloat(diskHist),
			"history":       diskHist,
			"now_read_bps":  lastFloat(diskReadHist),
			"now_write_bps": lastFloat(diskWriteHist),
		},
		"sessions": map[string]any{
			"now":     lastInt(sessHist),
			"peak":    peakInt(sessHist),
			"avg":     avgInt(sessHist),
			"history": sessHist,
		},
		"temperatures": map[string]any{
			"cpu":       tempCategorySeries(history, func(p hostmetrics.Point) *float64 { return p.CPUTempC }),
			"chipset":   tempCategorySeries(history, func(p hostmetrics.Point) *float64 { return p.ChipsetTempC }),
			"main_disk": tempCategorySeries(history, func(p hostmetrics.Point) *float64 { return p.MainDiskTempC }),
		},
	}
	writeJSON(w, http.StatusOK, resp)
}

// tempCategorySeries builds one fixed temperature category's response
// (CPU, chipset, or main disk) from the sampler's history: `available` is
// false only when this host has never reported a single reading for this
// category (no known CPU-temperature driver, no PCH driver, or the root
// disk isn't in SMART's own device list) -- ticks where a reading was
// simply momentarily missing are skipped rather than padded with a
// fabricated value, since these categories don't flap in practice.
func tempCategorySeries(history []hostmetrics.Point, get func(hostmetrics.Point) *float64) map[string]any {
	vals := make([]float64, 0, len(history))
	for _, p := range history {
		if v := get(p); v != nil {
			vals = append(vals, *v)
		}
	}
	if len(vals) == 0 {
		return map[string]any{"available": false}
	}
	return map[string]any{
		"available": true,
		"now":       vals[len(vals)-1],
		"history":   vals,
	}
}

// handleGetVolumes serves real, physical filesystem mount usage (device,
// mount point, fstype, total/free bytes) via internal/hostmetrics.
// ReadVolumes -- a live statfs read each request (cheap, no sampler
// needed; mounts don't change from one poll to the next the way
// throughput does).
func (s *Server) handleGetVolumes(w http.ResponseWriter, r *http.Request) {
	volumes, err := hostmetrics.ReadVolumes()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"volumes": []any{}, "available": false})
		return
	}
	out := make([]map[string]any, len(volumes))
	for i, v := range volumes {
		usedBytes := uint64(0)
		if v.TotalBytes > v.FreeBytes {
			usedBytes = v.TotalBytes - v.FreeBytes
		}
		usedPercent := 0
		if v.TotalBytes > 0 {
			usedPercent = int(usedBytes * 100 / v.TotalBytes)
		}
		out[i] = map[string]any{
			"mount_point":  v.MountPoint,
			"device":       v.Device,
			"fs_type":      v.FSType,
			"total_bytes":  v.TotalBytes,
			"free_bytes":   v.FreeBytes,
			"used_bytes":   usedBytes,
			"used_percent": usedPercent,
			"read_only":    v.ReadOnly,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"volumes": out, "available": true})
}

func lastFloat(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	return xs[len(xs)-1]
}

func peakFloat(xs []float64) float64 {
	peak := 0.0
	for _, x := range xs {
		if x > peak {
			peak = x
		}
	}
	return peak
}

func avgFloat(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}

func lastInt(xs []int) int {
	if len(xs) == 0 {
		return 0
	}
	return xs[len(xs)-1]
}

func peakInt(xs []int) int {
	peak := 0
	for _, x := range xs {
		if x > peak {
			peak = x
		}
	}
	return peak
}

func avgInt(xs []int) float64 {
	if len(xs) == 0 {
		return 0
	}
	sum := 0
	for _, x := range xs {
		sum += x
	}
	return float64(sum) / float64(len(xs))
}
