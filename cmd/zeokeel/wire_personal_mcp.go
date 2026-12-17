package main

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/federation"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// personalMCPBridge 把 federation 的个人 MCP 连接适配为 platform.AgentPersonalMCP（第 10.14.10 节，ADR-341）。
// federation 在 platform 之后创建，因此延迟取用；未就绪时不提供工具。
type personalMCPBridge struct {
	fed func() *federation.Service
}

func (b personalMCPBridge) PersonalTools(ctx context.Context, userID, conversationID uuid.UUID) ([]platform.AgentPersonalMCPTool, error) {
	f := b.fed()
	if f == nil {
		return nil, nil
	}
	tools, err := f.PersonalToolsFor(ctx, userID, conversationID)
	if err != nil {
		return nil, err
	}
	out := make([]platform.AgentPersonalMCPTool, 0, len(tools))
	for _, t := range tools {
		out = append(out, platform.AgentPersonalMCPTool{ServerID: t.ServerID, Connection: t.Connection, Name: t.Name, Tool: t.Tool.Name,
			Title: t.Tool.Title, Description: t.Tool.Description, InputSchema: t.Tool.InputSchema, ReadOnly: t.Tool.ReadOnly, Stdio: t.Stdio})
	}
	return out, nil
}

func (b personalMCPBridge) CallPersonalTool(ctx context.Context, userID uuid.UUID, clientID, requestID string, serverID uuid.UUID, tool string, args json.RawMessage) (*platform.AgentPersonalMCPResult, error) {
	f := b.fed()
	if f == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "外部服务模块尚未就绪")
	}
	res, err := f.CallPersonal(ctx, federation.PersonalCallMeta{UserID: userID, ClientID: clientID, RequestID: requestID}, serverID, tool, args)
	if err != nil {
		return nil, err
	}
	return &platform.AgentPersonalMCPResult{Content: res.Content, Truncated: res.Truncated, Structured: res.StructuredContent, IsError: res.IsError}, nil
}

// StdioRunning 报告在电脑环境里运行的连接进程是否已在运行（platform.AgentPersonalMCPStdio，ADR-416）。
func (b personalMCPBridge) StdioRunning(serverID uuid.UUID) bool {
	f := b.fed()
	return f != nil && f.StdioRunning(serverID)
}
