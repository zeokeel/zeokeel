package platform

// 本文件是平台契约测试的薄封装：静态检查、Schema 编译、示例执行与参数归一化统一在
// internal/contract/contracttest；platform 是第 3 层，archcheck 不能 import registry（第 2 层）及其子包。
// 这里只保留本包特有的 fixture 辅助（invoke / mustInvoke）与既有调用签名适配。

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
)

func checkExamples(t *testing.T, s contract.CapabilitySpec, p *contract.Principal) {
	t.Helper()
	contracttest.CheckExamples(t, s, contracttest.WithPrincipal(p))
}

// invoke 模拟调用管道中与 handler 相关的部分：输入校验、Authorize、handler、输出校验。
func (e *testEnv) invoke(t *testing.T, p *contract.Principal, id string, args any) (*contract.Result, error) {
	t.Helper()
	spec, ok := e.svc.Spec(id)
	if !ok {
		t.Fatalf("能力 %s 不存在", id)
	}
	return e.invokeWith(t, spec, p, args)
}

// invokeWith 对给定的能力描述执行 invoke 的步骤。
func (e *testEnv) invokeWith(t *testing.T, spec contract.CapabilitySpec, p *contract.Principal, args any) (*contract.Result, error) {
	t.Helper()
	id := spec.ID
	raw, _ := json.Marshal(args)
	if args == nil {
		raw = []byte(`{}`)
	}
	in, err := contracttest.CompileSchema(id+"/in", spec.Input)
	if err != nil {
		t.Fatal(err)
	}
	if err := contracttest.ValidateJSON(in, raw); err != nil {
		return nil, contract.Wrap(contract.CodeInvalidInput, err, "输入不符合 inputSchema: "+err.Error())
	}
	c := contracttest.NormalizedCall(p, id, raw)
	if spec.Authorize != nil {
		if err := spec.Authorize(t.Context(), p, c.Args); err != nil {
			return nil, err
		}
	}
	res, err := spec.Handler(t.Context(), c)
	if err != nil {
		return nil, err
	}
	if !res.Replayed {
		out, err := contracttest.CompileSchema(id+"/out", spec.Output)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(res.Value)
		if err := contracttest.ValidateJSON(out, b); err != nil {
			t.Fatalf("%s 输出不符合 outputSchema: %v（%s）", id, err, b)
		}
	}
	return res, nil
}

// mustInvoke 调用并要求成功，返回结果 JSON。
func (e *testEnv) mustInvoke(t *testing.T, p *contract.Principal, id string, args any) map[string]any {
	t.Helper()
	res, err := e.invoke(t, p, id, args)
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	return mustJSON(t, res.Value)
}
