package federation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 个人 MCP 连接的客户端与命名（规格第 10.14.10 节，ADR-339～341）。

// 个人连接的传输方式。
const (
	TransportStreamable = "streamable"
	TransportSSE        = "sse"
)

const (
	// PersonalToolPrefix 是个人 MCP 工具名的前缀：mcp__<slug>__<工具>。
	PersonalToolPrefix = "mcp__"
	// maxPersonalTools 是一个个人连接保存的工具数上限。
	maxPersonalTools = 200
	// maxPersonalHeaders 是自定义请求头个数上限。
	maxPersonalHeaders = 20
	// maxSlugLen 是连接短名长度上限。
	maxSlugLen = 12
	// modelToolNameMax 是模型提供方的工具名长度上限。
	modelToolNameMax = 64
)

// personalSecret 是加密保存的凭据：可选 Bearer 令牌与自定义请求头。
type personalSecret struct {
	Token   string            `json:"token,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// PersonalTool 是个人连接的工具快照（运行时据此组装模型工具）。
type PersonalTool struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
	ReadOnly    bool            `json:"readOnly"`
}

// PersonalCallOutput 是一次个人工具调用的结果。
type PersonalCallOutput struct {
	Content           string
	Truncated         bool
	StructuredContent json.RawMessage
	IsError           bool
}

// validatePersonalHeaders 校验自定义请求头：名称合法、非平台管理、值不含换行，最多 20 个。
func validatePersonalHeaders(h map[string]string) error {
	if len(h) > maxPersonalHeaders {
		return fmt.Errorf("请求头最多 %d 个", maxPersonalHeaders)
	}
	for k, v := range h {
		lk := strings.ToLower(k)
		switch {
		case !headerNameRe.MatchString(k):
			return fmt.Errorf("请求头名称 %q 不合法", k)
		case reservedHeader(k) || strings.HasPrefix(lk, "mcp-"):
			return fmt.Errorf("请求头 %q 由平台管理，不能自定义", k)
		case strings.ContainsAny(v, "\r\n\x00"):
			return fmt.Errorf("请求头 %q 的值不能包含换行", k)
		}
	}
	return nil
}

// personalCredential 把保存的凭据转为出站凭据。
func personalCredential(s personalSecret) credential {
	c := credential{Bearer: s.Token}
	if len(s.Headers) > 0 {
		c.Headers = map[string]string{}
		for k, v := range s.Headers {
			if strings.EqualFold(k, "Authorization") && s.Token != "" {
				continue // 令牌优先
			}
			c.Headers[k] = v
		}
	}
	return c
}

// personalSlug 由标题生成连接短名：小写 ASCII 字母数字，≤ 12 字符，以字母开头；没有可用字符时为 c + ID 前 4 位十六进制。
func personalSlug(title string, id uuid.UUID) string {
	var b strings.Builder
	for _, r := range strings.ToLower(title) {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if s == "" {
		return "c" + strings.ReplaceAll(id.String(), "-", "")[:4]
	}
	if s[0] >= '0' && s[0] <= '9' {
		s = "c" + s
	}
	if len(s) > maxSlugLen {
		s = s[:maxSlugLen]
	}
	return s
}

// PersonalToolName 返回个人 MCP 工具发给模型的名称：mcp__<slug>__<工具>（非法字符换成 _，超长截短加哈希）。
func PersonalToolName(slug, tool string) string {
	var b strings.Builder
	for _, r := range tool {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := PersonalToolPrefix + slug + "__" + b.String()
	if len(name) <= modelToolNameMax {
		return name
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(tool))
	suffix := fmt.Sprintf("_%08x", h.Sum32())
	return name[:modelToolNameMax-len(suffix)] + suffix
}

// IsPersonalToolName 报告工具名是否属于个人 MCP 工具。
func IsPersonalToolName(name string) bool { return strings.HasPrefix(name, PersonalToolPrefix) }

// connectPersonal 按传输方式建立一次性会话。
func connectPersonal(ctx context.Context, doer HTTPDoer, endpoint, transport string, cred credential) (*mcp.ClientSession, error) {
	if transport != TransportSSE {
		return connectMCP(ctx, doer, endpoint, cred)
	}
	tr := &mcp.SSEClientTransport{Endpoint: endpoint, HTTPClient: httpClientFor(doer, cred)}
	cs, err := mcp.NewClient(clientInfo, nil).Connect(ctx, tr, nil)
	if err != nil {
		return nil, fmt.Errorf("连接外部 MCP 服务: %w", err)
	}
	return cs, nil
}

// listPersonalTools 读取工具快照（最多 200 个，描述截短）。
func listPersonalTools(ctx context.Context, doer HTTPDoer, endpoint, transport string, cred credential) ([]PersonalTool, error) {
	cs, err := connectPersonal(ctx, doer, endpoint, transport, cred)
	if err != nil {
		return nil, err
	}
	defer cs.Close()
	return listOnSession(ctx, cs)
}

// listOnSession 在已建立的会话上读取工具快照（最多 200 个，描述截短）。
func listOnSession(ctx context.Context, cs *mcp.ClientSession) ([]PersonalTool, error) {
	out := []PersonalTool{}
	for tl, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("读取外部工具列表: %w", err)
		}
		if len(out) >= maxPersonalTools {
			break
		}
		d, err := toolDefFromMCP(tl)
		if err != nil {
			return nil, err
		}
		desc, _ := truncateRunes(d.Description, maxDescRunes)
		out = append(out, PersonalTool{Name: d.Name, Title: d.Title, Description: desc, InputSchema: d.InputSchema,
			ReadOnly: d.Annotations != nil && d.Annotations.ReadOnly != nil && *d.Annotations.ReadOnly})
	}
	return out, nil
}

// callPersonalTool 调用个人连接的工具：传输错误返回 error，工具错误在 IsError。
func callPersonalTool(ctx context.Context, doer HTTPDoer, endpoint, transport string, cred credential, name string, args json.RawMessage) (*PersonalCallOutput, error) {
	cs, err := connectPersonal(ctx, doer, endpoint, transport, cred)
	if err != nil {
		return nil, err
	}
	defer cs.Close()
	return callOnSession(ctx, cs, name, args)
}

// callOnSession 在已建立的会话上调用工具：传输错误返回 error，工具错误在 IsError。
func callOnSession(ctx context.Context, cs *mcp.ClientSession, name string, args json.RawMessage) (*PersonalCallOutput, error) {
	var a any = map[string]any{}
	if len(args) > 0 && string(args) != "null" {
		a = args
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: a})
	if err != nil {
		return nil, fmt.Errorf("调用外部工具 %s: %w", name, err)
	}
	if res == nil {
		return nil, errors.New("外部工具没有返回结果")
	}
	text, structured := mcpResultContent(res)
	c, truncated := truncateRunes(text, MaxContentRunes)
	out := &PersonalCallOutput{Content: c, Truncated: truncated, IsError: res.IsError}
	if structured != nil {
		if b, err := json.Marshal(structured); err == nil && len(b) <= maxStructuredBytes {
			out.StructuredContent = b
		}
	}
	return out, nil
}

// headerApplier 设置自定义请求头（在凭据清理之后）。
func applyHeaders(r *http.Request, h map[string]string) {
	for k, v := range h {
		r.Header.Set(k, v)
	}
}
