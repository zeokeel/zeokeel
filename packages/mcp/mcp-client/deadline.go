// Port of DSH packages/mcp/mcp-client/src/deadline.ts.

package mcpclient

import (
	"context"
	"errors"
	"time"
)

// WithDeadline runs operation with at most budgetMs milliseconds; a budget
// that elapses first fails with an MCP_TIMEOUT McpLocalError carrying
// timeoutMessage. A budget of 0 or less still gets 1ms (DSH clamps to at least
// one).
func WithDeadline[T any](operation func(ctx context.Context) (T, error), budgetMs float64, timeoutMessage string) (T, error) {
	var zero T
	ms := budgetMs
	if ms < 1 {
		ms = 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(ms*float64(time.Millisecond)))
	defer cancel()
	result, err := operation(ctx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil {
			return zero, NewMcpLocalError(timeoutMessage, CodeTimeout, err)
		}
		return zero, err
	}
	return result, nil
}

// WithDeadlineContext is WithDeadline bounded additionally by an ancestor
// cancellation (a generation lifetime or a caller's signal). The ancestor's
// own cancellation is reported unchanged; only the budget produces
// MCP_TIMEOUT.
func WithDeadlineContext[T any](ancestor context.Context, operation func(ctx context.Context) (T, error), budgetMs float64, timeoutMessage string) (T, error) {
	var zero T
	ctx, cancel := context.WithTimeout(ancestor, durationFromMs(budgetMs))
	defer cancel()
	result, err := operation(ctx)
	if err != nil {
		if ancestor.Err() != nil {
			return zero, ancestor.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return zero, NewMcpLocalError(timeoutMessage, CodeTimeout, err)
		}
		return zero, err
	}
	return result, nil
}

// durationFromMs converts a millisecond budget to a Duration, clamped to at
// least 1ms.
func durationFromMs(budgetMs float64) time.Duration {
	if budgetMs < 1 {
		budgetMs = 1
	}
	return time.Duration(budgetMs * float64(time.Millisecond))
}
