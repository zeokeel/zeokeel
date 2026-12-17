package platform

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 停用自己与修改 system 用户在确认前就被拒绝（第 10.5 节确认前校验、ADR-044）。
func TestUserDisablePrecheck(t *testing.T) {
	s := &Service{}
	me := uuid.Must(uuid.NewV7())
	call := func(capID string, id uuid.UUID) error {
		pre := s.Precheck(capID)
		if pre == nil {
			t.Fatalf("%s 应有确认前校验", capID)
		}
		args, _ := json.Marshal(map[string]any{"id": id})
		return pre(context.Background(), &contract.Call{CapabilityID: capID, Principal: &contract.Principal{UserID: me}, Args: args})
	}
	code := func(err error) contract.Code {
		var ce *contract.Error
		if errors.As(err, &ce) {
			return ce.Code
		}
		return ""
	}
	if err := call("platform.user.disable", me); code(err) != contract.CodeInvalidInput {
		t.Fatalf("停用自己: %v", err)
	}
	for _, capID := range []string{"platform.user.disable", "platform.user.revoke_sessions", "platform.user.reset_password"} {
		if err := call(capID, contract.SystemUserID); code(err) != contract.CodeInvalidInput {
			t.Fatalf("%s system 用户: %v", capID, err)
		}
	}
	if err := call("platform.user.disable", uuid.Must(uuid.NewV7())); err != nil {
		t.Fatalf("停用他人应通过确认前校验: %v", err)
	}
}
