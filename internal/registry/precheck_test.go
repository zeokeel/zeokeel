package registry

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type fakePrechecks map[string]PrecheckFunc

func (f fakePrechecks) Precheck(id string) PrecheckFunc { return f[id] }

// 确认前校验（第 10.5 节）：能力可声明 Precheck，在 Schema 校验之后、确认闸门之前执行。
func TestPrecheckRejectsBeforeConfirmation(t *testing.T) {
	spec := platformSpec("platform.settings.update", contract.KindMutation, contract.RiskHigh)
	e := newEnv(t, []contract.CapabilitySpec{spec})
	var seen []string
	e.reg.deps.Prechecks = fakePrechecks{"platform.settings.update": func(_ context.Context, c *contract.Call) error {
		seen = append(seen, string(c.Args))
		var in struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(c.Args, &in)
		if in.Name == "bad" {
			return validation("name", "FieldValueInvalid", "name 不合法")
		}
		return nil
	}}
	if err := e.reg.SetPlatform([]contract.CapabilitySpec{spec}); err != nil {
		t.Fatal(err)
	}
	if c, _ := e.reg.Snapshot().Capability("platform.settings.update"); c == nil || c.Precheck == nil {
		t.Fatal("Capability.Precheck 未设置")
	}

	// 拒绝：直接返回校验错误，不产生确认记录，不执行
	ce := wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "platform.settings.update", json.RawMessage(`{"name":"bad"}`))), contract.CodeValidationFailed)
	if len(ce.FieldErrors) != 1 || ce.FieldErrors[0].Field != "name" {
		t.Fatalf("fieldErrors: %+v", ce.FieldErrors)
	}
	if len(e.store.confs) != 0 || len(e.handled) != 0 {
		t.Fatalf("钩子拒绝时不应创建确认或执行：confs=%d handled=%d", len(e.store.confs), len(e.handled))
	}

	// 通过：照常进入确认；确认执行时不再调用钩子
	ce = wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "platform.settings.update", json.RawMessage(`{"name":"ok"}`))), contract.CodeConfirmationRequired)
	id := confirmID(t, ce)
	if len(e.store.confs) != 1 {
		t.Fatal("应创建确认记录")
	}
	n := len(seen)
	e.store.setConfStatus(id, ConfirmationApproved, "")
	if _, err := e.reg.InvokeConfirmed(ctx, uiP(), "platform.settings.update", json.RawMessage(`{"name":"ok"}`), id); err != nil {
		t.Fatal(err)
	}
	if len(seen) != n {
		t.Fatal("确认执行时不重复运行确认前校验")
	}
}

// 没有声明 Precheck 的能力行为不变。
func TestPrecheckNilUnchanged(t *testing.T) {
	spec := platformSpec("platform.x.update", contract.KindMutation, contract.RiskHigh)
	e := newEnv(t, []contract.CapabilitySpec{spec})
	e.reg.deps.Prechecks = fakePrechecks{}
	if err := e.reg.SetPlatform([]contract.CapabilitySpec{spec}); err != nil {
		t.Fatal(err)
	}
	wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "platform.x.update", json.RawMessage(`{"name":"bad"}`))), contract.CodeConfirmationRequired)
}

func validation(field, reason, msg string) *contract.Error {
	e := contract.Errorf(contract.CodeValidationFailed, "%s", msg)
	e.FieldErrors = []contract.FieldError{{Field: field, Reason: reason, Message: msg}}
	return e
}
