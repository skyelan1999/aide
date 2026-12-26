package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestResourceUsageSampling(t *testing.T) {
	dir := t.TempDir()
	if s := readRuntimeResources(dir); s.AtMs <= 0 || s.CPUUsec != nil || s.ReadBytes != nil || s.MemoryUsed != nil || s.CPUCores != 0 {
		t.Fatalf("missing cgroup counters reported as real data: %+v", s)
	}
	for name, raw := range map[string]string{
		"cpu.max":        "50000 100000\n",
		"cpu.stat":       "user_usec 5\nusage_usec 70123\nsystem_usec 66\n",
		"memory.current": "0\n",
		"memory.max":     "max\n",
		"io.stat":        "8:0 rbytes=12 wbytes=34 rios=4\n8:1 wbytes=1000 dbytes=2 rbytes=9\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := readRuntimeResources(dir)
	if s.CPUUsec == nil || *s.CPUUsec != 70123 || s.CPUCores != 0.5 || s.MemoryUsed == nil || *s.MemoryUsed != 0 || s.MemoryTotal != nil {
		t.Fatalf("incorrect runtime readings: %+v", s)
	}
	if s.ReadBytes == nil || *s.ReadBytes != 21 || s.WriteBytes == nil || *s.WriteBytes != 1034 {
		t.Fatalf("incorrect IO counters: %+v", s)
	}
}

func TestResourceUsageLimitsAndPartialCounters(t *testing.T) {
	for raw, want := range map[string]float64{"max 100000": 4, "800000 100000": 4, "150000 100000": 1.5, "1 0": 0, "": 0, "bad 100": 0} {
		if got := runtimeCPUCapacity(raw, 4); got != want {
			t.Errorf("limit %q: got %v want %v", raw, got, want)
		}
	}
	for _, raw := range []string{"", "8:0 wbytes=1", "8:0 rbytes=bad wbytes=9", "8:1 rbytes=1 wbytes=3\n8:2 wbytes=5", "8:1 rbytes=18446744073709551615 wbytes=0\n8:2 rbytes=5 wbytes=0"} {
		if r, w := blockIOCounters(raw); r != nil || w != nil {
			t.Errorf("invalid IO sample accepted: %q", raw)
		}
	}
}

func TestResourceUsageRoute(t *testing.T) {
	a := testApp(t)
	resp := request(a, "GET", "/api/resource-usage", nil)
	requireStatus(t, resp, 200)
	var sample resourceSnapshot
	if json.Unmarshal(resp.Body.Bytes(), &sample) != nil || sample.AtMs <= 0 || resp.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("expected an uncached resource sample")
	}
}
