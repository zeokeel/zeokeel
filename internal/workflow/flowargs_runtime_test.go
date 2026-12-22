package workflow

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// argsCheckingCaps 是带参数校验的能力目录：hr.leave.create 是幂等 mutation，参数必须有 days。
type argsCheckingCaps struct{}

func (argsCheckingCaps) CapabilityKind(id string) (contract.Kind, bool, bool) {
	return contract.KindMutation, true, id == "hr.leave.create"
}

func (argsCheckingCaps) ValidateArgs(_ string, raw json.RawMessage) error {
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if _, ok := m["days"]; ok {
		return nil
	}
	e := contract.Errorf(contract.CodeInvalidInput, "参数校验失败")
	e.FieldErrors = []contract.FieldError{{Field: "days", Reason: "FieldValueRequired", Message: "缺少必填参数 days"}}
	return e
}

type noInvoker struct{}

func (noInvoker) Invoke(context.Context, *contract.Principal, string, json.RawMessage) (*contract.Result, error) {
	panic("测试版跨应用 mutation 不应真正调用")
}

// ADR-505：测试版拦截跨应用 / 平台 mutation 前也按能力定义校验参数，测试版能跑的流程正式版不会因参数失败。
func TestTestEnvInterceptValidatesArgs(t *testing.T) {
	e := &Engine{d: Deps{Capabilities: argsCheckingCaps{}, Invoker: noInvoker{}}}
	p := &contract.Principal{App: "crm", Env: contract.EnvTest}
	_, err := e.invokeForFlow(context.Background(), p, "hr.leave.create", map[string]any{"reason": "x"}, "k")
	ce := contract.AsError(err)
	if err == nil || ce.Code != contract.CodeInvalidInput || len(ce.FieldErrors) != 1 {
		t.Fatalf("应在拦截前报参数错误：%v", err)
	}
}

// 流程错误保留能力返回的字段级错误，流程运行页能看到是哪个参数不对。
func TestErrorFromCallKeepsFieldErrors(t *testing.T) {
	e := contract.Errorf(contract.CodeInvalidInput, "参数校验失败")
	e.FieldErrors = []contract.FieldError{{Field: "limit", Reason: "FieldValueInvalid", Message: "500 大于最大值 200"}}
	fe := errorFromCall(e)
	if len(fe.Fields) != 1 || fe.Fields[0].Field != "limit" {
		t.Fatalf("字段错误丢失：%+v", fe)
	}
	if fe.Detail != "参数校验失败：limit：500 大于最大值 200" {
		t.Fatalf("Detail = %q", fe.Detail)
	}
}
