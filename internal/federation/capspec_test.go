package federation

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
)

func TestBuildSpecMCPQuery(t *testing.T) {
	srv := serverRef{Prefix: "jira", Title: "Jira", Kind: KindMCP}
	def := normalizeDef(ToolDef{Name: "get_issue", Title: "读取工单", Description: "按编号读取工单", Annotations: &Hints{ReadOnly: bptr(true)},
		InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`)})
	s := buildSpec(srv, toolRow{Name: "get_issue", Key: "get_issue", Approved: def, ApprovedHash: def.Hash()}, nil)
	if s.ID != "platform.ext.jira.get_issue" || s.Scope != contract.ScopePlatform || s.Source != contract.SourceFederated {
		t.Fatalf("%+v", s)
	}
	if s.Kind != contract.KindQuery || s.Risk != contract.RiskMedium || s.Confirm != contract.ConfirmNone {
		t.Fatalf("kind/risk/confirm: %s %v %s", s.Kind, s.Risk, s.Confirm)
	}
	if s.Tier != contract.TierExtended || !s.Expose.MCP || !s.Expose.UI {
		t.Fatalf("tier/expose: %s %+v", s.Tier, s.Expose)
	}
	if len(s.Scopes) != 1 || s.Scopes[0] != "platform:read" {
		t.Fatalf("scopes %v", s.Scopes)
	}
	if s.Title != "读取工单" || !strings.HasPrefix(s.Description, "[外部服务 Jira] 按编号读取工单") {
		t.Fatalf("title/desc: %q %q", s.Title, s.Description)
	}
	if !s.Annotations.ReadOnly || s.Idempotent {
		t.Fatalf("query 注解: %+v", s.Annotations)
	}
	if len(s.Examples) == 0 || len(s.Output) == 0 {
		t.Fatal("需要示例与输出 Schema")
	}
}

func TestBuildSpecMutationDefaults(t *testing.T) {
	srv := serverRef{Prefix: "jira", Title: "Jira", Kind: KindMCP}
	def := normalizeDef(ToolDef{Name: "delete_issue", Description: strings.Repeat("删", 1024), InputSchema: json.RawMessage(`{"type":"object"}`)})
	noop := func(context.Context, *contract.Call) (*contract.Result, error) { return nil, nil }
	s := buildSpec(srv, toolRow{Name: "delete_issue", Key: "delete_issue", Approved: def, ApprovedHash: def.Hash()}, noop)
	if s.Kind != contract.KindMutation || s.Risk != contract.RiskHigh || s.Confirm != contract.ConfirmHuman || !s.Idempotent {
		t.Fatalf("%s %v %s %v", s.Kind, s.Risk, s.Confirm, s.Idempotent)
	}
	if len(s.Scopes) != 1 || s.Scopes[0] != "platform:write" {
		t.Fatalf("scopes %v", s.Scopes)
	}
	if !s.Annotations.Destructive || s.Annotations.ReadOnly {
		t.Fatalf("注解 %+v", s.Annotations)
	}
	if n := len([]rune(s.Description)); n > 1024 {
		t.Fatalf("描述超长 %d", n)
	}
	if s.Title != "delete_issue" {
		t.Fatalf("无 title 时用外部名: %q", s.Title)
	}
	if !strings.Contains(string(s.Input), "idempotency_key") {
		t.Fatal("mutation 输入需要 idempotency_key")
	}
	if errs := contracttest.CheckSpecStatic(s); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestBuildSpecHandlerWired(t *testing.T) {
	called := false
	h := func(ctx context.Context, c *contract.Call) (*contract.Result, error) { called = true; return nil, nil }
	def := normalizeDef(ToolDef{Name: "x", Description: "d", InputSchema: json.RawMessage(`{"type":"object"}`)})
	s := buildSpec(serverRef{Prefix: "p1", Title: "P"}, toolRow{Name: "x", Key: "x", Approved: def}, h)
	_, _ = s.Handler(context.Background(), &contract.Call{})
	if !called {
		t.Fatal("handler 未接入")
	}
}

func TestExampleInputNestedRequired(t *testing.T) {
	sch := json.RawMessage(`{"type":"object","properties":{"body":{"type":"object","properties":{"name":{"type":"string"},"n":{"type":["integer","null"]}},"required":["name","n"]},"opt":{"type":"string"}},"required":["body"]}`)
	got := string(exampleInput(sch))
	if got != `{"body":{"n":0,"name":""}}` {
		t.Fatalf("示例 %s", got)
	}
}
