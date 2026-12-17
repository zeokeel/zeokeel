package contract

import (
	"errors"
	"fmt"
	"testing"
)

func TestCodeHTTPStatus(t *testing.T) {
	cases := map[Code]int{
		CodeInvalidInput: 400, CodeUnauthenticated: 401, CodeInsufficientScope: 403,
		CodeForbidden: 403, CodeConfirmationUnavailable: 403, CodeNotFound: 404,
		CodeConflict: 409, CodeConfirmationRequired: 428, CodeConfirmationPending: 428,
		CodeValidationFailed: 422, CodeRuleViolated: 422, CodeRecordLocked: 422,
		CodeRateLimited: 429, CodeUnavailable: 503, CodeInternal: 500,
	}
	for c, want := range cases {
		if got := c.HTTPStatus(); got != want {
			t.Errorf("%s: got %d want %d", c, got, want)
		}
	}
}

func TestAsErrorHidesInternalCause(t *testing.T) {
	e := AsError(errors.New("pq: secret detail"))
	if e.Code != CodeInternal || e.Message != "内部错误" {
		t.Fatalf("unexpected %+v", e)
	}
	wrapped := fmt.Errorf("ctx: %w", Errorf(CodeNotFound, "记录不存在"))
	if AsError(wrapped).Code != CodeNotFound {
		t.Fatal("wrapped contract error not unwrapped")
	}
	if AsError(nil) != nil {
		t.Fatal("nil")
	}
}

func TestRiskOrdering(t *testing.T) {
	if !(RiskLow < RiskMedium && RiskMedium < RiskHigh && RiskHigh < RiskCritical) {
		t.Fatal("risk must be ordered")
	}
}
