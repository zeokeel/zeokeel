// Port of DSH packages/account/deepseek-account/src/logout.ts.
//
// Bounded, memory-only revocation of a token already removed from local
// credentials.

package deepseekaccount

import (
	"context"
	"math"
	"time"
)

// LogoutRetryPolicy is the resolved logout retry settings owned by the
// account provider.
type LogoutRetryPolicy struct {
	MaxRetries       int
	DelayMs          float64
	RequestTimeoutMs float64
}

// revokeAccount revokes one captured grant without changing local account
// state. It returns after success, exhaustion, or cancellation (ctx is the
// provider lifetime); remote failures stay in the background.
func revokeAccount(ctx context.Context, origin, token string, policy LogoutRetryPolicy, headers map[string]string) {
	for attempt := 0; attempt <= policy.MaxRetries; attempt++ {
		if ctx.Err() != nil {
			return
		}
		if attempt > 0 {
			timer := time.NewTimer(msDuration(policy.DelayMs * math.Pow(2, float64(attempt-1))))
			select {
			case <-timer.C:
			case <-ctx.Done():
				// The validated delay rejects only when the provider lifetime ends.
				timer.Stop()
				return
			}
		}
		request, cancel := withTimeout(ctx, policy.RequestTimeoutMs)
		err := logoutAccount(request, origin, token, headers)
		cancel()
		if err != nil {
			// HTTP, business, and transport failures consume one attempt
			// without restoring credentials.
			continue
		}
		return
	}
}
