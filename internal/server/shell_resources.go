package server

import (
	"context"
	"fmt"
	"math"

	"aide/internal/execsandbox"
)

type shellMemoryBudgetKey struct{}
type shellTimeoutOverrideKey struct{}

const maxShellCommandTimeoutSec = 7200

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
