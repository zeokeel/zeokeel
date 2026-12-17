package federation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPersonalSlug(t *testing.T) {
	id := uuid.MustParse("0193a6f2-7c1e-7d3a-9b2c-3f4e5d6c7b8a")
	cases := map[string]string{
		"GitLab 工单":               "gitlab",
		"My-Jira Server 2":        "myjiraserver",
		"一个中文名字":                  "c0193",
		"  ":                      "c0193",
		"9lives":                  "c9lives",
		"averyveryverylongname01": "averyveryver",
	}
	for title, want := range cases {
		if got := personalSlug(title, id); got != want {
			t.Errorf("personalSlug(%q) = %q，期望 %q", title, got, want)
		}
	}
}

func TestPersonalToolName(t *testing.T) {
	if got := PersonalToolName("gitlab", "get_issue"); got != "mcp__gitlab__get_issue" {
		t.Fatalf("工具名 %q", got)
	}
	if got := PersonalToolName("gitlab", "issues.search/v2"); got != "mcp__gitlab__issues_search_v2" {
		t.Fatalf("非法字符应替换为下划线：%q", got)
	}
	long := strings.Repeat("x", 80)
	a := PersonalToolName("gitlab", long)
	b := PersonalToolName("gitlab", long+"y")
	if len(a) > 64 || len(b) > 64 || a == b || !strings.HasPrefix(a, "mcp__gitlab__") {
		t.Fatalf("超长工具名应截短并带哈希：%q %q", a, b)
	}
	if !IsPersonalToolName(a) || IsPersonalToolName("platform_app_list") {
		t.Fatal("IsPersonalToolName 判定错误")
	}
}

func TestValidatePersonalHeaders(t *testing.T) {
	if err := validatePersonalHeaders(map[string]string{"X-Api-Key": "k", "X-Tenant": "t"}); err != nil {
		t.Fatalf("合法请求头被拒：%v", err)
	}
	for _, bad := range []map[string]string{
		{"Host": "x"}, {"content-type": "x"}, {"Mcp-Session-Id": "x"}, {"Cookie": "a=b"},
		{"Bad Name": "x"}, {"X-A": "line\nbreak"}, {"": "x"},
	} {
		if err := validatePersonalHeaders(bad); err == nil {
			t.Errorf("应拒绝请求头 %v", bad)
		}
	}
	many := map[string]string{}
	for i := 0; i < 21; i++ {
		many["X-H"+strings.Repeat("a", i+1)] = "v"
	}
	if err := validatePersonalHeaders(many); err == nil {
		t.Fatal("超过 20 个请求头应拒绝")
	}
}

// 个人连接的令牌与自定义请求头都随请求发送，且不透传平台凭据。
func TestPersonalHeadersSent(t *testing.T) {
	f := newFakeMCP(t, objSchemaTool("get_issue", "读取", readOnlyAnn()))
	f.requireToken = "tok"
	f.requireHeader = [2]string{"X-Tenant", "acme"}
	cred := personalCredential(personalSecret{Token: "tok", Headers: map[string]string{"X-Tenant": "acme"}})
	defs, err := listPersonalTools(context.Background(), testDoer(t), f.URL(), TransportStreamable, cred)
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) != 1 || defs[0].Name != "get_issue" || !defs[0].ReadOnly {
		t.Fatalf("工具快照错误：%+v", defs)
	}
}

// SSE 传输（2024-11-05）也能列工具与调用。
func TestPersonalSSETransport(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "sse", Version: "1"}, nil)
	srv.AddTool(objSchemaTool("echo", "回显", nil), func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "hi " + string(req.Params.Arguments)}}}, nil
	})
	var mu sync.Mutex
	var auth []string
	h := mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	cred := personalCredential(personalSecret{Token: "s1"})
	defs, err := listPersonalTools(context.Background(), testDoer(t), ts.URL, TransportSSE, cred)
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) != 1 || defs[0].Name != "echo" || defs[0].ReadOnly {
		t.Fatalf("SSE 工具快照错误：%+v", defs)
	}
	out, err := callPersonalTool(context.Background(), testDoer(t), ts.URL, TransportSSE, cred, "echo", json.RawMessage(`{"id":"1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if out.IsError || !strings.Contains(out.Content, `hi {"id":"1"}`) {
		t.Fatalf("SSE 调用结果错误：%+v", out)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, a := range auth {
		if a != "Bearer s1" {
			t.Fatalf("SSE 请求应带令牌：%q", a)
		}
	}
}

func TestPersonalCallTruncatesAndReportsToolError(t *testing.T) {
	f := newFakeMCP(t, objSchemaTool("big", "大结果", nil), objSchemaTool("fail", "失败", nil))
	out, err := callPersonalTool(context.Background(), testDoer(t), f.URL(), TransportStreamable, credential{}, "big", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Truncated || len([]rune(out.Content)) != MaxContentRunes {
		t.Fatalf("应截断到 %d 字符：truncated=%v len=%d", MaxContentRunes, out.Truncated, len([]rune(out.Content)))
	}
	out, err = callPersonalTool(context.Background(), testDoer(t), f.URL(), TransportStreamable, credential{}, "fail", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !out.IsError || !strings.Contains(out.Content, "issue not found") {
		t.Fatalf("外部工具错误应作为 IsError 返回：%+v", out)
	}
}

// 能力仅界面，员工能力不暴露给 MCP / 助理。
func TestPersonalMCPSpecsUIOnly(t *testing.T) {
	svc, err := New(Deps{DB: nilBeginner{}, HTTP: testDoer(t), Cipher: nopCipher{}})
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, s := range svc.Specs() {
		if strings.HasPrefix(s.ID, "platform.federation.mine.") || strings.HasPrefix(s.ID, "platform.federation.personal.") {
			seen++
			if s.Expose.MCP || !s.Expose.UI {
				t.Errorf("%s 应仅界面", s.ID)
			}
		}
	}
	if seen != 20 { // 9 个 + 登录授权 5 个（ADR-377～380）+ 命令型连接 6 个（ADR-413～416；重新启动见 r7 复查）
		t.Fatalf("个人 MCP 能力应为 20 个，得到 %d", seen)
	}
}

// U8（ADR-365）：连接失败的原因写成业务化中文，不露出英文技术细节；超时写明等了多久。
func TestPersonalErrTextBusiness(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{fmt.Errorf("连接外部 MCP 服务: %w", context.DeadlineExceeded), "连接超时（10 秒内没有响应）"},
		{errors.New(`Post "http://10.0.0.9:9/mcp": dial tcp 10.0.0.9:9: i/o timeout`), "连接超时（10 秒内没有响应）"},
		{errors.New("dial tcp 127.0.0.1:9: connect: connection refused"), "地址无法访问"},
		{errors.New("dial tcp: lookup mcp.example.invalid: no such host"), "地址无法访问"},
		{errors.New("unexpected status 401"), "身份验证失败"},
		{errors.New("unexpected status 404 Not Found"), "不是 MCP 服务"},
		{errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority"), "证书"},
		{errors.New("invalid character '<' looking for beginning of value"), "连接失败"},
	}
	for _, c := range cases {
		got := personalErrText(c.err, 10*time.Second)
		if !strings.Contains(got, c.want) {
			t.Errorf("personalErrText(%v) = %q，want 含 %q", c.err, got, c.want)
		}
		for _, bad := range []string{"context", "deadline", "dial", "tcp", "Post", "x509", "invalid character"} {
			if strings.Contains(got, bad) {
				t.Errorf("personalErrText(%v) = %q 不应包含英文技术细节 %q", c.err, got, bad)
			}
		}
	}
	if personalListTimeout > 10*time.Second {
		t.Fatalf("测试连接的超时应缩短到 10 秒左右: %v", personalListTimeout)
	}
}
