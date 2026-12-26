package server

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Read only this runtime's cgroup v2 counters. A missing counter means
// unavailable, not zero. No background sampler or per-user ledger is needed.
type resourceSnapshot struct {
	AtMs        float64 `json:"atMs"`
	CPUCores    float64 `json:"cpuCores,omitempty"`
	CPUUsec     *uint64 `json:"cpuUsec,omitempty"`
	MemoryUsed  *uint64 `json:"memoryUsed,omitempty"`
	MemoryTotal *uint64 `json:"memoryTotal,omitempty"`
	ReadBytes   *uint64 `json:"readBytes,omitempty"`
	WriteBytes  *uint64 `json:"writeBytes,omitempty"`
}

func counterValue(s string) *uint64 {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

// cpu.max specifies quota and period in microseconds. A fractional core
// allocation and the process affinity both bound the available capacity.
func runtimeCPUCapacity(limit string, available int) float64 {
	fields := strings.Fields(limit)
	if len(fields) != 2 || available <= 0 {
		return 0
	}
	period := counterValue(fields[1])
	if period == nil || *period == 0 {
		return 0
	}
	if fields[0] == "max" {
		return float64(available)
	}
	quota := counterValue(fields[0])
	if quota == nil {
		return 0
	}
	return min(float64(available), float64(*quota)/float64(*period))
}

func blockIOCounters(raw string) (*uint64, *uint64) {
	var read, written uint64
	seen := false
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		var r, w *uint64
		for _, field := range fields[1:] {
			key, value, _ := strings.Cut(field, "=")
			switch key {
			case "rbytes":
				r = counterValue(value)
			case "wbytes":
				w = counterValue(value)
			}
		}
		if r == nil || w == nil || read+*r < read || written+*w < written {
			return nil, nil // don't turn a partial device list into a false rate
		}
		read += *r
		written += *w
		seen = true
	}
	if !seen {
		return nil, nil
	}
	return &read, &written
}

func readRuntimeResources(dir string) resourceSnapshot {
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(data))
	}
	var out resourceSnapshot
	out.CPUCores = runtimeCPUCapacity(read("cpu.max"), runtime.NumCPU())
	for _, line := range strings.Split(read("cpu.stat"), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "usage_usec" {
			out.CPUUsec = counterValue(f[1])
			break
		}
	}
	out.MemoryUsed = counterValue(read("memory.current"))
	out.MemoryTotal = counterValue(read("memory.max"))
	out.ReadBytes, out.WriteBytes = blockIOCounters(read("io.stat"))
	out.AtMs = float64(time.Now().UnixMilli())
	return out
}

func (a *App) resourceUsageHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	jsonOut(w, http.StatusOK, readRuntimeResources("/sys/fs/cgroup"))
}
