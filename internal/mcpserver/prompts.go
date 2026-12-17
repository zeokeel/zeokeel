package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// addPrompts 把视图中的提示词注册到 Server（规格第 5.13 节、第 10.10.1 节）。
func (h *Handler) addPrompts(s *mcp.Server, rc *requestCtx) {
	for i := range rc.view.Prompts {
		p := &rc.view.Prompts[i]
		if p.Name == "" {
			continue
		}
		mp := &mcp.Prompt{Name: p.Name, Title: p.Title, Description: p.Description}
		for _, a := range p.Arguments {
			mp.Arguments = append(mp.Arguments, &mcp.PromptArgument{Name: a.Name, Description: a.Description, Required: a.Required})
		}
		s.AddPrompt(mp, promptHandler(p.Name))
	}
}

func invalidParams(format string, a ...any) error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf(format, a...)}
}

func promptHandler(name string) mcp.PromptHandler {
	return func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		rc, ok := requestFrom(ctx)
		if !ok {
			return nil, errNoRequest
		}
		var p *PromptSpec
		for i := range rc.view.Prompts {
			if rc.view.Prompts[i].Name == name {
				p = &rc.view.Prompts[i]
			}
		}
		if p == nil {
			return nil, invalidParams("未知提示词 %q", name)
		}
		return renderPrompt(p, req.Params.Arguments)
	}
}

// renderPrompt 替换消息中的 {{参数名}}：只替换声明过的参数，未提供的可选参数替换为空串；
// 必填参数缺失或传入未声明的参数返回 -32602。
func renderPrompt(p *PromptSpec, args map[string]string) (*mcp.GetPromptResult, error) {
	declared := map[string]bool{}
	var pairs []string
	for _, a := range p.Arguments {
		declared[a.Name] = true
		v, ok := args[a.Name]
		if a.Required && (!ok || v == "") {
			return nil, invalidParams("缺少必填参数 %q", a.Name)
		}
		pairs = append(pairs, "{{"+a.Name+"}}", v)
	}
	for k := range args {
		if !declared[k] {
			return nil, invalidParams("未知参数 %q", k)
		}
	}
	rep := strings.NewReplacer(pairs...)
	res := &mcp.GetPromptResult{Description: p.Description, Messages: []*mcp.PromptMessage{}}
	for _, m := range p.Messages {
		role := mcp.Role(m.Role)
		if role != "assistant" {
			role = "user"
		}
		res.Messages = append(res.Messages, &mcp.PromptMessage{Role: role, Content: &mcp.TextContent{Text: rep.Replace(m.Text)}})
	}
	return res, nil
}
