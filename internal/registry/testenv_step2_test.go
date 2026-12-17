package registry

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func testEnvReg(t *testing.T) *env {
	t.Helper()
	e := stdEnv(t)
	specs := []contract.CapabilitySpec{querySpec("crm", "crm.opportunity.query"), mutationSpec("crm", "crm.opportunity.create", contract.VerbCreate)}
	if err := e.reg.PutApp(AppCapabilities{App: "crm", Env: contract.EnvTest, SnapshotNo: 3, Specs: specs}); err != nil {
		t.Fatal(err)
	}
	if err := e.reg.PutApp(AppCapabilities{App: "hr", Env: contract.EnvTest, SnapshotNo: 1, Specs: []contract.CapabilitySpec{
		querySpec("hr", "hr.employee.query"), mutationSpec("hr", "hr.employee.create", contract.VerbCreate)}}); err != nil {
		t.Fatal(err)
	}
	return e
}

// 第 10.5 节第 ② 步（v2）：Env = test 时检查测试环境状态。
func TestStep2TestEnvStatus(t *testing.T) {
	e := testEnvReg(t)
	p := &contract.Principal{UserID: uuid.New(), Channel: contract.ChannelUI, Env: contract.EnvTest}
	for _, st := range []string{"ready", "syncing", "blocked", "failed"} {
		s := e.apps.states["crm"]
		s.TestEnvStatus = st
		e.apps.states["crm"] = s
		if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", json.RawMessage(`{}`)); err != nil {
			t.Errorf("%s 可调用：%v", st, err)
		}
	}
	for _, st := range []string{"none", "provisioning", "deleting", ""} {
		s := e.apps.states["crm"]
		s.TestEnvStatus = st
		e.apps.states["crm"] = s
		if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", json.RawMessage(`{}`)); !isCode(err, contract.CodeUnavailable) {
			t.Errorf("%q 应为 unavailable：%v", st, err)
		}
	}
	// 正式版不检查测试环境状态
	p.Env = contract.EnvProd
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
}

// 测试环境的 MCP 接入阶段取草稿（AppState.TestMCPStage）。
func TestStep2TestEnvMCPStage(t *testing.T) {
	e := testEnvReg(t)
	s := e.apps.states["crm"]
	s.TestMCPStage = StageReadonly
	e.apps.states["crm"] = s
	p := &contract.Principal{UserID: uuid.New(), Channel: contract.ChannelMCP, Env: contract.EnvTest, Scopes: []string{"app:crm:write", "app:crm:read"}}
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`)); !isCode(err, contract.CodeForbidden) {
		t.Fatalf("测试环境只读阶段：%v", err)
	}
	p.Env = contract.EnvProd
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`)); isCode(err, contract.CodeForbidden) {
		t.Fatalf("正式版阶段为 write：%v", err)
	}
}

// 流程以 Env = test 调用其他应用或平台的非 query 能力（platform.notification.send 除外）：兜底 forbidden（第 6.20.4 节）。
func TestStep2TestEnvWorkflowFallback(t *testing.T) {
	e := testEnvReg(t)
	p := wfP(uuid.New(), "crm")
	p.Env = contract.EnvTest
	cases := map[string]contract.Code{
		"hr.employee.create":   contract.CodeForbidden,
		"platform.user.create": contract.CodeForbidden,
	}
	for id, code := range cases {
		if _, err := e.reg.Invoke(ctx, p, id, json.RawMessage(`{"name":"x"}`)); !isCode(err, code) {
			t.Errorf("%s：%v", id, err)
		}
	}
	for _, id := range []string{"hr.employee.query", "crm.opportunity.create", "platform.notification.send", "platform.user.me"} {
		if _, err := e.reg.Invoke(ctx, p, id, json.RawMessage(`{"name":"x"}`)); isCode(err, contract.CodeForbidden) {
			t.Errorf("%s 不应被兜底拒绝：%v", id, err)
		}
	}
}

// ZeoKeel-Act-As：正式版与 MCP 返回 forbidden；平台能力忽略。
func TestStep2ActAs(t *testing.T) {
	e := testEnvReg(t)
	p := &contract.Principal{UserID: uuid.New(), Channel: contract.ChannelUI, ActAs: "sales"}
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", json.RawMessage(`{}`)); !isCode(err, contract.CodeForbidden) {
		t.Fatalf("正式版：%v", err)
	}
	if _, err := e.reg.Invoke(ctx, p, "platform.user.me", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("平台能力忽略 ActAs：%v", err)
	}
	p.Env = contract.EnvTest
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("测试环境交给第 ⑤ 步：%v", err)
	}
	p.Channel = contract.ChannelMCP
	p.Scopes = []string{"app:crm:read"}
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", json.RawMessage(`{}`)); !isCode(err, contract.CodeForbidden) {
		t.Fatalf("MCP 不支持：%v", err)
	}
}
