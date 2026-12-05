//go:build live

// The DSH certification against the REAL DeepSeek reviewer (DSH
// `DSH_AUTO_REVIEW_CERTIFICATION=1`, decision D13). Build-tagged so no
// default `go test ./...` needs a key or the network; it also skips when
// DEEPSEEK_API_KEY is absent. The key is only read from the environment:
// never logged, written, or echoed.
//
//	export DEEPSEEK_API_KEY=...        # never commit this
//	go test -tags purego,live -run TestLiveAutoReviewCertification ./packages/experimental/auto-review/

package autoreview

import (
	"os"
	"testing"
)

func TestLiveAutoReviewCertification(t *testing.T) {
	if os.Getenv("DEEPSEEK_API_KEY") == "" {
		t.Skip("DEEPSEEK_API_KEY is not set: the real certification needs a key (D13); TestCertifiesEightAutoRiskAuthorizationCasesWithZeroRetriesAndZeroSkipped runs the same journey with a scripted reviewer")
	}
	certify(t, true)
}
