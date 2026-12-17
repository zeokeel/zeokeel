// Package e2e 是平台的端到端测试：构建真实的 zeokeel 二进制，在 PG 19 上执行 init 并启动 serve，
// 按第 18 章 M1 验收标准走通关键路径（第 17.3 节）。testing.Short() 时跳过。
package e2e

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/test/pgtest"
)

const (
	apiGroup    = "paas.example.com"
	adminPass   = "e2e-admin-password"
	salesPass   = "e2e-sales-password"
	dbAdminPass = "e2e-db-admin"
	cookieName  = "__Host-zeokeel_sid"
	clientID    = "e2e-agent"
	redirectURI = "http://127.0.0.1:9/callback"
)

// appDSL 是验收用应用：5 个对象（M1 类型：文本、数字、小数、金额、日期、布尔、枚举、关联、人员），
// 角色 sales 只能读写自己负责的记录（rows: owner），看不到产品的折扣率（fields.deny）；角色 analyst 可读全部产品。MCP 阶段 write，以便验证 scope 检查。
const appDSL = `apiVersion: paas.example.com/v1alpha1
kind: Application
metadata: {name: crm, title: 客户关系管理}
spec:
  timezone: Asia/Shanghai
  mcp: {stage: write}
---
apiVersion: paas.example.com/v1alpha1
kind: Object
metadata: {name: customer, title: 客户}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 客户名称, maxLength: 200}
      level:
        type: string
        title: 等级
        enum: [A, B, C]
      vip: {type: boolean, title: 重点客户}
  mcp: {tier: core}
---
apiVersion: paas.example.com/v1alpha1
kind: Object
metadata: {name: contact, title: 联系人}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 姓名}
      customer: {type: string, format: uuid, title: 客户, x-zeokeel-ref: {object: customer}}
      age: {type: integer, title: 年龄}
---
apiVersion: paas.example.com/v1alpha1
kind: Object
metadata: {name: opportunity, title: 商机}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 商机名称}
      customer: {type: string, format: uuid, title: 客户, x-zeokeel-ref: {object: customer}}
      amount: {type: string, title: 金额, x-zeokeel-type: money}
      close_date: {type: string, format: date, title: 预计成交}
      reviewer: {type: string, format: uuid, title: 审核人, x-zeokeel-type: user}
---
apiVersion: paas.example.com/v1alpha1
kind: Object
metadata: {name: product, title: 产品}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 产品名称}
      rate: {type: string, title: 折扣率, x-zeokeel-type: decimal, x-zeokeel-precision: 6, x-zeokeel-scale: 4}
---
apiVersion: paas.example.com/v1alpha1
kind: Object
metadata: {name: followup, title: 跟进记录}
spec:
  titleField: subject
  schema:
    type: object
    required: [subject]
    properties:
      subject: {type: string, title: 主题}
      customer: {type: string, format: uuid, title: 客户, x-zeokeel-ref: {object: customer}}
      happened_on: {type: string, format: date, title: 日期}
---
apiVersion: paas.example.com/v1alpha1
kind: Role
metadata: {name: sales, title: 销售}
spec:
  permissions:
    - objects: [customer, contact, opportunity, followup]
      actions: [read, create, update]
      rows:
        - scope: owner
    - objects: [product]
      actions: [read]
      rows:
        - scope: owner
      fields:
        deny: [rate]
---
apiVersion: paas.example.com/v1alpha1
kind: Role
metadata: {name: analyst, title: 分析员}
spec:
  permissions:
    - objects: [product]
      actions: [read]
`

// env 是一次端到端运行的部署。
type env struct {
	t        *testing.T
	bin      string
	dir      string
	base     string
	super    string // 超级用户，连接 zeokeel 库
	cfg      string
	adminURL string
}

func repoRoot(t *testing.T) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func withDB(dsn, user, pass, db string) string {
	u, _ := url.Parse(dsn)
	if user != "" {
		u.User = url.UserPassword(user, pass)
		if pass == "" {
			u.User = url.User(user)
		}
	}
	u.Path = "/" + db
	return u.String()
}

func setup(t *testing.T) *env {
	if testing.Short() {
		t.Skip("端到端测试")
	}
	e := &env{t: t, dir: t.TempDir()}
	root := repoRoot(t)

	// 构建真实二进制（与 make build 相同的构建标签）。
	e.bin = filepath.Join(e.dir, "zeokeel")
	build := exec.Command("go", "build", "-tags", "ne", "-o", e.bin, "./cmd/zeokeel")
	build.Dir = root
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	out, err := build.CombinedOutput()
	require.NoError(t, err, string(out))

	// 第 15.3.2 节第 1 步（超级用户）。
	superPG := pgtest.SuperuserDSN(t)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, superPG)
	require.NoError(t, err)
	require.NoError(t, resetCluster(ctx, conn)) // 同一进程中的上一个验收测试（cluster_test.go）
	require.NoError(t, store.PrepareCluster(ctx, conn, store.PrepareOptions{AdminPassword: dbAdminPass}))
	conn.Close(ctx)
	e.super = withDB(superPG, "", "", "zeokeel")
	e.adminURL = withDB(superPG, store.RoleAdmin, "", "zeokeel") // 不含密码（第 15.2 节）

	// KEK 与配置。
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	kek := filepath.Join(e.dir, "kek")
	require.NoError(t, os.WriteFile(kek, []byte(base64.StdEncoding.EncodeToString(k)), 0o600))
	port := freePort(t)
	e.base = fmt.Sprintf("http://localhost:%d", port) // WebAuthn 的 RP ID 必须是域名（不能是 IP）
	ru, _ := url.Parse(withDB(superPG, "", "", "zeokeel"))
	ru.User = url.User(store.RoleRuntime)
	mu, _ := url.Parse(withDB(superPG, "", "", "zeokeel"))
	mu.User = url.User(store.RoleMigrator)
	e.cfg = filepath.Join(e.dir, "zeokeel.yaml")
	cfg := fmt.Sprintf(`
server:
  listen: "127.0.0.1:%d"
  public_url: %q
  shutdown_timeout: 5s
database:
  url: %q
  runtime_password_file: %s
  migrator_url: %q
  migrator_password_file: %s
security:
  kek_file: %s
files:
  local: {dir: %s}
observability:
  log_level: debug
  log_format: text
`, port, e.base, ru.String(), filepath.Join(e.dir, "runtime_pw"), mu.String(), filepath.Join(e.dir, "migrator_pw"),
		kek, filepath.Join(e.dir, "files"))
	require.NoError(t, os.WriteFile(e.cfg, []byte(cfg), 0o600))

	// zeokeel init。
	pw := filepath.Join(e.dir, "admin_pw")
	require.NoError(t, os.WriteFile(pw, []byte(adminPass), 0o600))
	dbpw := filepath.Join(e.dir, "admin_db_pw")
	require.NoError(t, os.WriteFile(dbpw, []byte(dbAdminPass), 0o600))
	cmd := exec.Command(e.bin, "init", "--config", e.cfg, "--api-group", apiGroup, "--admin-url", e.adminURL,
		"--admin-db-password-file", dbpw,
		"--admin-username", "admin", "--admin-password-file", pw,
		"--migrator-password-file", filepath.Join(e.dir, "migrator_pw"), "--runtime-password-file", filepath.Join(e.dir, "runtime_pw"))
	out, err = cmd.CombinedOutput()
	require.NoError(t, err, string(out))

	// zeokeel doctor（M1 工程项）。
	cmd = exec.Command(e.bin, "doctor", "--config", e.cfg)
	out, err = cmd.CombinedOutput()
	require.NoError(t, err, "doctor 不应有错误项：\n%s", out)

	// zeokeel serve。
	logf, err := os.Create(filepath.Join(e.dir, "serve.log"))
	require.NoError(t, err)
	srv := exec.Command(e.bin, "serve", "--config", e.cfg)
	srv.Stdout, srv.Stderr = logf, logf
	srv.Dir = root // 词典 dict/dict.txt 相对工作目录查找
	require.NoError(t, srv.Start())
	t.Cleanup(func() {
		_ = srv.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		run.Go(context.Background(), "serve-wait", func(context.Context) error { _ = srv.Wait(); close(done); return nil }, nil)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = srv.Process.Kill()
		}
		logf.Close()
		if t.Failed() {
			b, _ := os.ReadFile(logf.Name())
			t.Logf("serve 日志：\n%s", b)
		}
	})
	e.eventually(30*time.Second, "serve 就绪", func() bool {
		resp, err := http.Get(e.base + "/readyz")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == 200
	})
	return e
}

func (e *env) eventually(d time.Duration, what string, fn func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	e.t.Fatalf("超时：%s", what)
}

func (e *env) sql(query string, args ...any) {
	e.t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, e.super)
	require.NoError(e.t, err)
	defer conn.Close(ctx)
	_, err = conn.Exec(ctx, query, args...)
	require.NoError(e.t, err, query)
}

func (e *env) login(user, pass string) string {
	e.t.Helper()
	req, _ := http.NewRequest("POST", e.base+"/auth/login", strings.NewReader(fmt.Sprintf(`{"username":%q,"password":%q}`, user, pass)))
	req.Header.Set("Origin", e.base)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	require.Equal(e.t, 200, resp.StatusCode, string(b))
	for _, c := range resp.Cookies() {
		if c.Name == cookieName {
			return c.Value
		}
	}
	e.t.Fatalf("登录没有返回会话 Cookie")
	return ""
}

// call 以浏览器会话调用 /api/call/{capability}，返回状态码与解码后的正文。
func (e *env) call(sid, capability string, args any) (int, map[string]any) {
	e.t.Helper()
	b, _ := json.Marshal(args)
	req, _ := http.NewRequest("POST", e.base+"/api/call/"+capability, strings.NewReader(string(b)))
	req.Header.Set("Origin", e.base)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: cookieName, Value: sid})
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{"_raw": string(raw)}
	}
	return resp.StatusCode, out
}

func (e *env) mustCall(sid, capability string, args any) map[string]any {
	e.t.Helper()
	code, out := e.call(sid, capability, args)
	require.Equal(e.t, 200, code, "%s: %v", capability, out)
	return out
}

// confirmAndCall：Confirm = human 的能力先返回 confirmation_required，再由本人在确认页确认（第 10.6.3 节）。
func (e *env) confirmAndCall(sid, capability string, args any) map[string]any {
	e.t.Helper()
	code, out := e.call(sid, capability, args)
	if code == 200 {
		return out
	}
	require.Equal(e.t, "confirmation_required", out["code"], "%s: %v", capability, out)
	id, _ := out["confirmationId"].(string)
	require.NotEmpty(e.t, id, "%v", out)
	res := e.mustCall(sid, "platform.confirmation.decide", map[string]any{"id": id, "decision": "approve"})
	require.Equal(e.t, "executed", res["status"], "%v", res)
	r, _ := res["result"].(map[string]any)
	return r
}

func items(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	raw, ok := out["items"].([]any)
	require.True(t, ok, "缺少 items：%v", out)
	var res []map[string]any
	for _, it := range raw {
		res = append(res, it.(map[string]any))
	}
	return res
}

func names(rows []map[string]any, field string) []string {
	var out []string
	for _, r := range rows {
		if s, ok := r[field].(string); ok {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

func pkce() (verifier, challenge string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// oauthToken 以浏览器会话 sid 走完授权码 + PKCE（S256）+ resource 绑定，返回 access token（第 9.3 节）。
func (e *env) oauthToken(sid, resource, scope string) string {
	e.t.Helper()
	verifier, challenge := pkce()
	q := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirectURI}, "scope": {scope},
		"state": {"st-1"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}, "resource": {resource},
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequest("GET", e.base+"/oauth/authorize?"+q.Encode(), nil)
	req.AddCookie(&http.Cookie{Name: cookieName, Value: sid})
	resp, err := noRedirect.Do(req)
	require.NoError(e.t, err)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.Equal(e.t, http.StatusFound, resp.StatusCode, string(b))
	loc, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(e.t, err)

	// 需要同意时跳转授权页 /consent/{id}；本人在界面上同意（platform.consent.decide）。
	if strings.HasPrefix(loc.Path, "/consent/") {
		id := strings.TrimPrefix(loc.Path, "/consent/")
		view := e.mustCall(sid, "platform.consent.get", map[string]any{"id": id})
		require.Equal(e.t, clientID, view["clientId"])
		require.Equal(e.t, resource, view["resource"])
		dec := e.mustCall(sid, "platform.consent.decide", map[string]any{"id": id, "decision": "approve"})
		loc, err = url.Parse(dec["redirectUrl"].(string))
		require.NoError(e.t, err)
	}
	require.Equal(e.t, "st-1", loc.Query().Get("state"))
	code := loc.Query().Get("code")
	require.NotEmpty(e.t, code, loc.String())

	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirectURI},
		"client_id": {clientID}, "code_verifier": {verifier}, "resource": {resource}}
	resp, err = http.PostForm(e.base+"/oauth/token", form)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	b, _ = io.ReadAll(resp.Body)
	require.Equal(e.t, 200, resp.StatusCode, string(b))
	var tok struct {
		AccessToken string `json:"access_token"`
		Scope       string `json:"scope"`
	}
	require.NoError(e.t, json.Unmarshal(b, &tok))
	require.NotEmpty(e.t, tok.AccessToken)
	return tok.AccessToken
}

type bearer struct {
	token string
	base  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}

func (e *env) mcpSession(ctx context.Context, endpoint, token string) *mcp.ClientSession {
	e.t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil)
	s, err := c.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: &http.Client{Transport: bearer{token, http.DefaultTransport}},
		DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	require.NoError(e.t, err)
	e.t.Cleanup(func() { _ = s.Close() })
	return s
}

func structured(t *testing.T, r *mcp.CallToolResult) map[string]any {
	t.Helper()
	require.False(t, r.IsError, "工具返回错误：%v", r.Content)
	b, err := json.Marshal(r.StructuredContent)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	return m
}

func TestM1Acceptance(t *testing.T) {
	e := setup(t)
	ctx := context.Background()

	// 管理员登录。
	admin := e.login("admin", adminPass)
	me := e.mustCall(admin, "platform.user.me", map[string]any{})
	require.Equal(t, "admin", me["username"])
	// 本测试连续执行大量调用：放宽调用频率（第 8.12 节），避免偶发 rate_limited。
	for _, k := range []string{"ratelimit.write_rps", "ratelimit.read_rps"} {
		e.confirm(admin, "platform.settings.update", map[string]any{"key": k, "value": 1000})
	}

	// 新建用户（销售）。
	u := e.confirmAndCall(admin, "platform.user.create", map[string]any{"username": "sales1", "displayName": "销售一", "password": salesPass})
	salesID := u["id"].(string)

	// 新建应用并等待建库任务完成（app.provision）。
	e.confirmAndCall(admin, "platform.app.create", map[string]any{"key": "crm", "name": "客户关系管理"})
	e.eventually(60*time.Second, "应用 crm 变为 active", func() bool {
		_, out := e.call(admin, "platform.app.get", map[string]any{"key": "crm"})
		return out["status"] == "active"
	})

	// 保存 DSL 草稿（5 个对象）并发布（Confirm = human：确认页确认），等待迁移完成。
	e.eventually(30*time.Second, "应用能力已注册", func() bool {
		code, _ := e.call(admin, "crm.dsl.get", map[string]any{})
		return code != 404
	})
	// 应用创建时已生成 Application（稳定 ID 不可修改）：沿用它的 ID。
	cur := e.mustCall(admin, "crm.dsl.get", map[string]any{})
	appID := ""
	for _, r := range cur["content"].(map[string]any)["resources"].([]any) {
		r := r.(map[string]any)
		if r["kind"] == "Application" {
			appID = r["metadata"].(map[string]any)["id"].(string)
		}
	}
	require.NotEmpty(t, appID, "%v", cur)
	src := strings.Replace(appDSL, "metadata: {name: crm, title: 客户关系管理}", "metadata: {name: crm, id: "+appID+", title: 客户关系管理}", 1)
	saved := e.mustCall(admin, "crm.dsl.draft.save", map[string]any{"source": src})
	require.Equal(t, true, saved["valid"], "%v", saved["diagnostics"])
	e.confirmAndCall(admin, "crm.dsl.publish", map[string]any{})
	// 确认执行的结果只保留标识性字段：迁移 ID 从 migration.list 取最新一条。
	migs := items(t, e.mustCall(admin, "crm.migration.list", map[string]any{"limit": 1}))
	require.Len(t, migs, 1)
	migID := migs[0]["id"].(string)
	e.eventually(90*time.Second, "迁移完成", func() bool {
		_, m := e.call(admin, "crm.migration.get", map[string]any{"id": migID})
		if m["status"] == "failed" || m["status"] == "aborted" {
			t.Fatalf("迁移失败：%v", m)
		}
		return m["status"] == "completed"
	})
	e.eventually(30*time.Second, "对象能力已注册", func() bool {
		code, _ := e.call(admin, "crm.customer.query", map[string]any{})
		return code == 200
	})

	// 绑定销售角色（<app>.role.bind，人工确认）。
	// 确认后执行的结果不回传（只保留标识性字段）；绑定是否生效由下面的权限过滤检验。
	e.confirmAndCall(admin, "crm.role.bind", map[string]any{"role": "sales", "subjectType": "user", "subjectId": salesID})

	// 写入数据：管理员与销售各建客户（写能力经 HTTP）。
	sales := e.login("sales1", salesPass)
	for _, n := range []string{"甲公司", "乙公司"} {
		e.mustCall(admin, "crm.customer.create", map[string]any{"name": n, "level": "A"})
	}
	var salesCust string
	e.eventually(10*time.Second, "销售获得角色", func() bool {
		code, out := e.call(sales, "crm.customer.create", map[string]any{"name": "丙公司", "level": "B", "vip": true})
		if code == 200 {
			salesCust, _ = out["id"].(string)
		}
		return code == 200
	})
	e.mustCall(sales, "crm.customer.create", map[string]any{"name": "丁公司", "level": "A"})
	require.NotEmpty(t, salesCust)

	// 界面 API 查询：按权限过滤。
	all := items(t, e.mustCall(admin, "crm.customer.query", map[string]any{"limit": 50}))
	assert.Equal(t, []string{"丁公司", "丙公司", "乙公司", "甲公司"}, names(all, "name"), "admin 看到全部")
	own := items(t, e.mustCall(sales, "crm.customer.query", map[string]any{"limit": 50}))
	assert.Equal(t, []string{"丁公司", "丙公司"}, names(own, "name"), "rows: owner 只看到自己的")
	// 不可见记录的直接访问返回 404（第 17.3 节第 4 条）。
	adminCust := ""
	for _, r := range all {
		if r["name"] == "甲公司" {
			adminCust = r["id"].(string)
		}
	}
	code, _ := e.call(sales, "crm.customer.get", map[string]any{"id": adminCust})
	assert.Equal(t, 404, code)

	// 界面元数据（<app>.ui.manifest，第 12.3.1 节）：字段按当前用户的权限标注 x-zeokeel-access；
	// ETag 随用户角色集合变化。
	access := func(m map[string]any, object, field string) any {
		o, _ := m["objects"].(map[string]any)[object].(map[string]any)
		require.NotNil(t, o, "manifest 中没有对象 %s", object)
		return o["schema"].(map[string]any)["properties"].(map[string]any)[field].(map[string]any)["x-zeokeel-access"]
	}
	man := e.mustCall(sales, "crm.ui.manifest", map[string]any{})
	assert.Equal(t, "none", access(man, "product", "rate"), "fields.deny 的字段标注为 none")
	assert.Equal(t, "read", access(man, "product", "name"), "只授予 read")
	assert.Equal(t, "write", access(man, "customer", "name"))
	assert.Contains(t, slices.Collect(maps.Values(man["objectIds"].(map[string]any))), any("customer"), "对象稳定 ID → api_name")
	etag, _ := man["etag"].(string)
	require.NotEmpty(t, etag)
	nm := e.mustCall(sales, "crm.ui.manifest", map[string]any{"ifNoneMatch": etag})
	assert.Equal(t, map[string]any{"etag": etag, "notModified": true}, nm, "未变化时只返回 etag")
	assert.Equal(t, "write", access(e.mustCall(admin, "crm.ui.manifest", map[string]any{}), "product", "rate"), "admin 可写")
	// 角色变化：再绑定 analyst 后折扣率可读，ETag 改变。
	e.confirmAndCall(admin, "crm.role.bind", map[string]any{"role": "analyst", "subjectType": "user", "subjectId": salesID})
	e.eventually(15*time.Second, "角色变化后 manifest 的 ETag 改变", func() bool {
		code, m := e.call(sales, "crm.ui.manifest", map[string]any{})
		return code == 200 && m["etag"] != etag && access(m, "product", "rate") == "read"
	})

	// MCP：注册客户端（M1 无 DCR；CIMD 要求 https 的 client_id，测试环境用登记客户端）。
	e.sql(`INSERT INTO platform.oauth_client (id, kind, name, redirect_uris, status, created_at)
		VALUES ($1, 'registered', 'E2E Agent', $2, 'active', now())`, clientID, []string{redirectURI})
	resource := e.base + "/mcp/apps/crm"
	// 按人授权只收紧（ADR-198）：无匹配 grant 时按应用 stage，Agent 代表销售与管理员无需显式授权。

	// PRM 指向授权服务器（第 9.3.4 节）。
	resp, err := http.Get(e.base + "/.well-known/oauth-protected-resource/mcp/apps/crm")
	require.NoError(t, err)
	var prm map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&prm))
	resp.Body.Close()
	assert.Equal(t, resource, prm["resource"])

	token := e.oauthToken(sales, resource, "app:crm:read")
	s := e.mcpSession(ctx, resource, token)

	// tools/list：渐进式披露——核心工具 + catalog_*。
	tl, err := s.ListTools(ctx, nil)
	require.NoError(t, err)
	var tools []string
	for _, tool := range tl.Tools {
		tools = append(tools, tool.Name)
	}
	assert.Contains(t, tools, "customer_query")
	for _, c := range []string{"catalog_search", "catalog_describe", "catalog_invoke"} {
		assert.Contains(t, tools, c)
	}

	// query：只看到自己的客户。
	r, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "customer_query", Arguments: map[string]any{"limit": 50}})
	require.NoError(t, err)
	assert.Equal(t, []string{"丁公司", "丙公司"}, names(items(t, structured(t, r)), "name"))

	// get：自己的记录可读；别人的记录 not_found。
	r, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "customer_get", Arguments: map[string]any{"id": salesCust}})
	require.NoError(t, err)
	assert.Equal(t, "丙公司", structured(t, r)["name"])
	r, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "customer_get", Arguments: map[string]any{"id": adminCust}})
	require.NoError(t, err)
	assert.True(t, r.IsError, "不可见记录")

	// aggregate：count 按权限过滤。
	r, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "customer_aggregate", Arguments: map[string]any{"metrics": []any{map[string]any{"fn": "count", "as": "n"}}}})
	require.NoError(t, err)
	agg, _ := json.Marshal(structured(t, r))
	assert.Contains(t, string(agg), `"n":2`, string(agg))

	// catalog_search / catalog_describe：渐进式披露。
	r, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "catalog_search", Arguments: map[string]any{"query": "跟进记录"}})
	require.NoError(t, err)
	found, _ := json.Marshal(structured(t, r))
	assert.Contains(t, string(found), "followup_", string(found))
	r, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "catalog_describe", Arguments: map[string]any{"names": []any{"followup_query"}}})
	require.NoError(t, err)
	desc, _ := json.Marshal(structured(t, r))
	assert.Contains(t, string(desc), "inputSchema", string(desc))

	// 只读 token 调用写工具 → HTTP 403 + insufficient_scope（第 10.9.4 节）。
	body := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"customer_create","arguments":{"name":"戊公司"}}}`
	req, _ := http.NewRequest("POST", resource, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2025-11-25")
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, string(b))
	assert.Contains(t, resp.Header.Get("WWW-Authenticate"), "insufficient_scope")

	// 管理员经 MCP 看到全部客户（admin 角色）。
	adminTok := e.oauthToken(admin, resource, "app:crm:read")
	as := e.mcpSession(ctx, resource, adminTok)
	r, err = as.CallTool(ctx, &mcp.CallToolParams{Name: "customer_query", Arguments: map[string]any{"limit": 50}})
	require.NoError(t, err)
	assert.Len(t, items(t, structured(t, r)), 4)
}
