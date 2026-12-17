package main

import (
	"context"
	"encoding/json"
	"io/fs"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/mcpserver"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/web"
)

// mcpAppConfig 是 MCP Apps 页面配置（与 web/packages/renderer/src/mcpapp/config.ts 的 McpAppConfig 一致）。
// 只含能力元数据，不含记录数据与令牌（第 12.8 节）；数据由页面经宿主转发的 tools/call 获取。
type mcpAppConfig struct {
	App         string          `json:"app"`
	Tool        string          `json:"tool"`
	Capability  string          `json:"capability"`
	Title       string          `json:"title"`
	Kind        string          `json:"kind"` // form：create / update / 流转表单；approval：审批卡片（<app>.approval.decide）
	InputSchema json.RawMessage `json:"inputSchema"`
}

// mcpUIPages 实现 mcpserver.UIPageSource：ui://<app>/<工具名> 的独立页面（packages/renderer 构建）。
// 是否为该工具提供 UI（能力类型、确认要求、阶段）由 mcpserver 判断（providesUI）。
type mcpUIPages struct {
	snapshot func() *registry.Snapshot
	app      *web.MCPApp
}

// newMCPUIPages 在 MCP Apps 页面已构建时返回页面源；未构建时返回 nil（不提供 MCP Apps）。
func newMCPUIPages(fsys fs.FS, snapshot func() *registry.Snapshot) mcpserver.UIPageSource {
	app, err := web.LoadMCPApp(fsys)
	if err != nil {
		return nil
	}
	return mcpUIPages{snapshot: snapshot, app: app}
}

func (p mcpUIPages) UIPage(_ context.Context, app, name string) (string, error) {
	snap := p.snapshot()
	id, ok := snap.Resolve(app, name)
	if !ok {
		return "", contract.Errorf(contract.CodeNotFound, "工具 %s 不存在", name)
	}
	c, ok := snap.Capability(id)
	if !ok {
		return "", contract.Errorf(contract.CodeNotFound, "工具 %s 不存在", name)
	}
	kind := "form"
	if id == app+".approval.decide" {
		kind = "approval"
	}
	return p.app.Page(c.Title, mcpAppConfig{App: app, Tool: name, Capability: id, Title: c.Title, Kind: kind, InputSchema: c.InputDoc})
}
