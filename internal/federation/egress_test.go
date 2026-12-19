package federation

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 外部工具的数据出境标记（第 20.4.3 节 "数据出境"）：目标主机按服务地址推导。
func TestToolEgress(t *testing.T) {
	cases := []struct {
		name string
		srv  serverRef
		def  ToolDef
		host string
	}{
		{"MCP 取端点主机", serverRef{Kind: KindMCP, URL: "https://jira.example.com/mcp"}, ToolDef{Name: "a"}, "jira.example.com"},
		{"MCP 保留端口", serverRef{Kind: KindMCP, URL: "http://10.0.0.5:8080/mcp"}, ToolDef{Name: "a"}, "10.0.0.5:8080"},
		{"OpenAPI 登记的 baseUrl 优先", serverRef{Kind: KindOpenAPI, URL: "https://docs.example.com/openapi.json", BaseURL: "https://api.example.com/v1"},
			ToolDef{Name: "a", HTTP: &HTTPBinding{Base: "https://other.example.com"}}, "api.example.com"},
		{"OpenAPI 退回文档中的基地址", serverRef{Kind: KindOpenAPI, URL: "https://docs.example.com/openapi.json"},
			ToolDef{Name: "a", HTTP: &HTTPBinding{Base: "https://pets.example.com/api"}}, "pets.example.com"},
		{"无法解析的地址", serverRef{Kind: KindMCP, URL: "::bad"}, ToolDef{Name: "a"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			egress, host := toolEgress(tc.srv, tc.def)
			if !egress {
				t.Fatal("外部工具一律 egress = true")
			}
			if host != tc.host {
				t.Fatalf("host = %q，期望 %q", host, tc.host)
			}
		})
	}
}

func TestEgressPreview(t *testing.T) {
	if got := egressPreview("Jira", "jira.example.com"); got != "会发送数据到 jira.example.com（外部服务 Jira）" {
		t.Fatalf("%q", got)
	}
	if got := egressPreview("Jira", ""); got != "会发送数据到外部服务 Jira" {
		t.Fatalf("%q", got)
	}
}

// 确认卡（确认页与助理对话内嵌卡）的摘要来自 DryRun 第一段：外部工具写操作显示目标主机。
func TestBuildSpecEgressDryRun(t *testing.T) {
	srv := serverRef{Prefix: "jira", Title: "Jira", Kind: KindMCP, URL: "https://jira.example.com/mcp"}
	def := normalizeDef(ToolDef{Name: "close_issue", InputSchema: json.RawMessage(`{"type":"object"}`)})
	s := buildSpec(srv, toolRow{Name: "close_issue", Key: "close_issue", Approved: def, ApprovedHash: def.Hash()}, nil)
	if s.DryRun == nil {
		t.Fatal("外部工具需要 DryRun 以在确认卡上显示目标主机")
	}
	got, err := s.DryRun(context.Background(), &contract.Call{CapabilityID: s.ID, Args: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if got != "会发送数据到 jira.example.com（外部服务 Jira）" {
		t.Fatalf("preview = %q", got)
	}
}
