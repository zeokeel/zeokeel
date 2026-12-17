package federation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/store"
)

// testDoer 返回出站客户端（httptest 监听回环地址；出站默认允许内网地址，ADR-027）。
func testDoer(t *testing.T) *outbound.Client {
	t.Helper()
	c, err := outbound.New(outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// fakeMCP 是 httptest 伪造的外部 MCP 服务器。
type fakeMCP struct {
	srv *httptest.Server
	mu  sync.Mutex
	// 收到的 Authorization 头（每个 HTTP 请求一条）。
	auth []string
	// 收到的 Cookie 头（必须始终为空）。
	cookies []string
	// tools 是当前工具（可在测试中修改，下一次请求生效）。
	tools []*mcp.Tool
	// calls 记录 tools/call 的名称与参数。
	calls []fakeCall
	// requireToken 非空时，Authorization 必须是 "Bearer <requireToken>"，否则 401。
	requireToken string
	// requireHeader 非空时，该请求头必须等于给定值，否则 401。
	requireHeader [2]string
	// tokenOK 非空时用它判断 Bearer 令牌是否有效（接 fakeAS 签发的令牌，ADR-377）；无效返回 401。
	tokenOK func(token string) bool
	// wwwAuth 是 401 响应的 WWW-Authenticate 头（空则不带）。
	wwwAuth string
	// routes 是优先于 MCP 处理的路径（如 /.well-known/oauth-protected-resource）。
	routes map[string]http.HandlerFunc
}

type fakeCall struct {
	Name string
	Args json.RawMessage
}

func newFakeMCP(t *testing.T, tools ...*mcp.Tool) *fakeMCP {
	t.Helper()
	f := &fakeMCP{tools: tools, routes: map[string]http.HandlerFunc{}}
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return f.server() },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		route := f.routes[r.URL.Path]
		f.mu.Unlock()
		if route != nil {
			route(w, r)
			return
		}
		f.mu.Lock()
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		f.cookies = append(f.cookies, r.Header.Get("Cookie"))
		need := f.requireToken
		hdr := f.requireHeader
		tokOK := f.tokenOK
		www := f.wwwAuth
		f.mu.Unlock()
		deny := func() {
			if www != "" {
				w.Header().Set("WWW-Authenticate", www)
			}
			w.WriteHeader(http.StatusUnauthorized)
		}
		if hdr[0] != "" && r.Header.Get(hdr[0]) != hdr[1] {
			deny()
			return
		}
		if need != "" && r.Header.Get("Authorization") != "Bearer "+need {
			deny()
			return
		}
		if tokOK != nil {
			tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !tokOK(tok) {
				deny()
				return
			}
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMCP) URL() string { return f.srv.URL + "/mcp" }

func (f *fakeMCP) setTools(tools ...*mcp.Tool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tools = tools
}

func (f *fakeMCP) server() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, nil)
	f.mu.Lock()
	tools := append([]*mcp.Tool(nil), f.tools...)
	f.mu.Unlock()
	for _, tl := range tools {
		name := tl.Name
		s.AddTool(tl, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := append(json.RawMessage(nil), req.Params.Arguments...)
			f.mu.Lock()
			f.calls = append(f.calls, fakeCall{Name: name, Args: args})
			f.mu.Unlock()
			switch name {
			case "fail":
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "issue not found"}}}, nil
			case "big":
				b := make([]byte, 20000)
				for i := range b {
					b[i] = 'x'
				}
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil
			}
			return &mcp.CallToolResult{
				Content:           []mcp.Content{&mcp.TextContent{Text: "echo " + string(args)}, &mcp.ImageContent{Data: []byte{1}, MIMEType: "image/png"}},
				StructuredContent: map[string]any{"ok": true},
			}, nil
		})
	}
	return s
}

func (f *fakeMCP) lastCall() fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return fakeCall{}
	}
	return f.calls[len(f.calls)-1]
}

func (f *fakeMCP) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeMCP) seenAuth() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.auth...)
}

func objSchemaTool(name, desc string, ann *mcp.ToolAnnotations) *mcp.Tool {
	return &mcp.Tool{Name: name, Description: desc, Annotations: ann,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`)}
}

func readOnlyAnn() *mcp.ToolAnnotations { return &mcp.ToolAnnotations{ReadOnlyHint: true} }

// nilBeginner 只用于不访问数据库的单元测试。
type nilBeginner struct{ store.Beginner }

type nopCipher struct{}

func (nopCipher) Encrypt(p []byte) (string, error) { return string(p), nil }
func (nopCipher) Decrypt(c string) ([]byte, error) { return []byte(c), nil }

// route 注册一个优先于 MCP 的路径处理。
func (f *fakeMCP) route(path string, h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[path] = h
}

// jsonRoute 让 path 返回固定 JSON。
func (f *fakeMCP) jsonRoute(path string, v any) {
	f.route(path, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	})
}

// origin 返回 http://127.0.0.1:port。
func (f *fakeMCP) origin() string { return f.srv.URL }
