package federation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// HTTPDoer 发送出站 HTTP 请求；由 *outbound.Client 实现（规格第 16.6 节：外部请求必须经统一出站客户端）。
type HTTPDoer interface {
	Do(ctx context.Context, req *http.Request) (*http.Response, error)
}

// maxTools 是一次同步接受的工具 / 操作数上限（规格第 10.14.2 节）。
const maxTools = 500

var clientInfo = &mcp.Implementation{Name: "zeokeel-federation", Version: "1"}

// doerTransport 把 go-sdk 的 HTTP 请求交给出站客户端。只设置外部凭据，去掉其他凭据头。
type doerTransport struct {
	doer HTTPDoer
	cred credential
}

func (t doerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	t.cred.apply(r)
	return t.doer.Do(r.Context(), r)
}

// httpClientFor 构造只经出站客户端发送的 *http.Client（go-sdk 需要；重定向由出站客户端处理）。
func httpClientFor(doer HTTPDoer, cred credential) *http.Client {
	return &http.Client{
		Transport:     doerTransport{doer: doer, cred: cred},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// connectMCP 建立一次性会话（不建立独立 SSE 流、不重连）。
func connectMCP(ctx context.Context, doer HTTPDoer, endpoint string, cred credential) (*mcp.ClientSession, error) {
	tr := &mcp.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: httpClientFor(doer, cred),
		MaxRetries: -1, DisableStandaloneSSE: true,
	}
	cs, err := mcp.NewClient(clientInfo, nil).Connect(ctx, tr, nil)
	if err != nil {
		return nil, fmt.Errorf("连接外部 MCP 服务: %w", err)
	}
	return cs, nil
}

func listMCPTools(ctx context.Context, doer HTTPDoer, endpoint string, cred credential) ([]ToolDef, error) {
	return listMCPToolsLimit(ctx, doer, endpoint, cred, maxTools)
}

func listMCPToolsLimit(ctx context.Context, doer HTTPDoer, endpoint string, cred credential, limit int) ([]ToolDef, error) {
	cs, err := connectMCP(ctx, doer, endpoint, cred)
	if err != nil {
		return nil, err
	}
	defer cs.Close()
	var out []ToolDef
	for tl, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("读取外部工具列表: %w", err)
		}
		if len(out) >= limit {
			return nil, fmt.Errorf("外部工具超过 %d 个", limit)
		}
		d, err := toolDefFromMCP(tl)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

func toolDefFromMCP(tl *mcp.Tool) (ToolDef, error) {
	sch, err := json.Marshal(tl.InputSchema)
	if err != nil {
		return ToolDef{}, fmt.Errorf("编码工具 %s 的 inputSchema: %w", tl.Name, err)
	}
	if string(sch) == "null" {
		sch = []byte(`{"type":"object"}`)
	}
	title := tl.Title
	var hints *Hints
	if a := tl.Annotations; a != nil {
		if title == "" {
			title = a.Title
		}
		hints = &Hints{Destructive: a.DestructiveHint, OpenWorld: a.OpenWorldHint}
		if a.ReadOnlyHint {
			hints.ReadOnly = new(true)
		}
		if a.IdempotentHint {
			hints.Idempotent = new(true)
		}
	}
	return normalizeDef(ToolDef{Name: tl.Name, Title: title, Description: tl.Description, InputSchema: sch, Annotations: hints}), nil
}

// callMCPTool 调用外部工具。传输错误返回 error；工具错误在结果的 IsError 中。
func callMCPTool(ctx context.Context, doer HTTPDoer, endpoint string, cred credential, name string, args json.RawMessage) (*mcp.CallToolResult, error) {
	cs, err := connectMCP(ctx, doer, endpoint, cred)
	if err != nil {
		return nil, err
	}
	defer cs.Close()
	var a any = map[string]any{}
	if len(args) > 0 {
		a = args
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: a})
	if err != nil {
		return nil, fmt.Errorf("调用外部工具 %s: %w", name, err)
	}
	if res == nil {
		return nil, errors.New("外部工具没有返回结果")
	}
	return res, nil
}

// mcpResultContent 取出文本内容（非文本内容记为占位）与结构化内容（规格第 10.14.5 节）。
func mcpResultContent(res *mcp.CallToolResult) (string, any) {
	parts := make([]string, 0, len(res.Content))
	for _, c := range res.Content {
		switch v := c.(type) {
		case *mcp.TextContent:
			parts = append(parts, v.Text)
		case *mcp.ImageContent:
			parts = append(parts, "[image 内容已省略]")
		case *mcp.AudioContent:
			parts = append(parts, "[audio 内容已省略]")
		case *mcp.ResourceLink:
			parts = append(parts, "[resource_link 内容已省略]")
		case *mcp.EmbeddedResource:
			parts = append(parts, "[resource 内容已省略]")
		default:
			parts = append(parts, "[其他内容已省略]")
		}
	}
	return strings.Join(parts, "\n"), res.StructuredContent
}
