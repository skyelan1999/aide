package server

import (
	"context"
	"fmt"
	"log"
	"math"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"

	"aide/internal/execsandbox"
)

type shellMemoryBudgetKey struct{}
type shellTimeoutOverrideKey struct{}

const (
	maxShellCommandTimeoutSec         = 7200
	maxTerminalBenchCommandTimeoutSec = 300
)

func terminalBenchShellTimeoutError(ctx context.Context) error {
	if timeout, ok := shellTimeoutOverride(ctx); ok && timeout > maxTerminalBenchCommandTimeoutSec {
		return fmt.Errorf("Terminal-Bench 单条 run_shell 命令最多运行 %d 秒；请优化或拆分计算后重试", maxTerminalBenchCommandTimeoutSec)
	}
	return nil
}

func shellTimeoutContext(ctx context.Context, value any) (context.Context, error) {
	if value == nil {
		return ctx, nil
	}
	n, ok := value.(float64)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) || n < 1 || n > maxShellCommandTimeoutSec {
		return nil, fmt.Errorf("timeoutSec must be an integer from 1 to %d", maxShellCommandTimeoutSec)
	}
	return context.WithValue(ctx, shellTimeoutOverrideKey{}, int(n)), nil
}

func shellTimeoutOverride(ctx context.Context) (int, bool) {
	timeout, ok := ctx.Value(shellTimeoutOverrideKey{}).(int)
	return timeout, ok && timeout >= 1 && timeout <= maxShellCommandTimeoutSec
}

func shellMemoryBudgetContext(ctx context.Context, value any) (context.Context, error) {
	budget := 768
	if value != nil {
		n, ok := value.(float64)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) || n < 128 || n > execsandbox.MaxCommandMemoryMiB {
			return nil, fmt.Errorf("memoryMiB must be an integer from 128 to %d", execsandbox.MaxCommandMemoryMiB)
		}
		budget = int(n)
	}
	return context.WithValue(ctx, shellMemoryBudgetKey{}, budget), nil
}

func shellMemoryBudget(ctx context.Context) int {
	budget, ok := ctx.Value(shellMemoryBudgetKey{}).(int)
	if !ok || budget < 128 || budget > execsandbox.MaxCommandMemoryMiB {
		return 768
	}
	return budget
}

// reclaimAppMemoryBeforeShell returns unused Go heap pages to the OS before a
// potentially memory-heavy child starts. It does not alter the child budget or
// any container resource limit; on non-cgroup hosts it is a no-op.
func reclaimAppMemoryBeforeShell() {
	currentBytes, currentErr := cgroupMemoryValue("/sys/fs/cgroup/memory.current")
	limitBytes, limitErr := cgroupMemoryValue("/sys/fs/cgroup/memory.max")
	if currentErr != nil || limitErr != nil || limitBytes == 0 || currentBytes < limitBytes*7/10 {
		return
	}
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	debug.FreeOSMemory()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	currentAfter, err := cgroupMemoryValue("/sys/fs/cgroup/memory.current")
	if err != nil {
		currentAfter = currentBytes
	}
	log.Printf("run_shell memory reclaim: cgroup=%d->%d heap_alloc=%d->%d heap_released=%d", currentBytes, currentAfter, before.HeapAlloc, after.HeapAlloc, after.HeapReleased)
}

func cgroupMemoryValue(path string) (uint64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	value := strings.TrimSpace(string(b))
	if value == "" || value == "max" {
		return 0, fmt.Errorf("cgroup memory limit unavailable")
	}
	return strconv.ParseUint(value, 10, 64)
}
