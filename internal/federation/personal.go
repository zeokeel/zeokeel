package federation

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/sqlfile"
)

// 个人 MCP 连接（规格第 10.14.10 节，ADR-339～342）：员工自己添加的外部 MCP 服务器，
// 只对本人可见、只在本人的 AI 助理中可用，不进入能力注册表。所有员工能力都以 owner_id = 调用者 过滤。

const (
	// SettingPersonalMCP 是管理员开关：{"allowed": bool}，未设置时允许。
	SettingPersonalMCP = "federation.personal_mcp"
	// MaxPersonalServers 是每人最多的连接数。
	MaxPersonalServers = 20
	// PersonalCallAuditID 是个人工具调用的审计 capability_id。
	PersonalCallAuditID = "platform.federation.mine.call"

	personalListTimeout = 10 * time.Second // 测试连接 / 刷新工具：10 秒没有响应即提示超时（U8）
	personalCallTimeout = 60 * time.Second
)

//go:embed personal.sql
var personalSQLText string

var personalSQL = parseNamedSQL(personalSQLText)

// pq 取出 personal.sql 中的命名语句（{{cols}} 替换为列清单）。
func pq(name string) string {
	s, ok := personalSQL[name]
	if !ok {
		panic("personal.sql 缺少 " + name)
	}
	return strings.ReplaceAll(s, "{{cols}}", personalSQL["personal_cols"])
}

// parseNamedSQL 按 "-- name: xxx" 切分 SQL 文件（忽略整行注释，去掉末尾分号）。
func parseNamedSQL(src string) map[string]string {
	return sqlfile.ParseWith(src, sqlfile.Options{StripComments: true, TrimSemicolon: true})
}

// personalRow 是 fed_personal_server 的一行（Cipher 为凭据密文，不出平台）。
type personalRow struct {
	ID          uuid.UUID
	Title       string
	URL         string
	Transport   string
	Cipher      string
	AuthSet     bool
	HeaderNames []string
	Enabled     bool
	Slug        string
	Tools       []PersonalTool
	ToolsAt     *time.Time
	LastError   *string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// AuthKind 是 static（无凭据 / 令牌 / 请求头）或 oauth（登录授权，ADR-377）。
	AuthKind string
	// NeedsReauth 表示登录授权已过期、需要员工重新授权（ADR-380）。
	NeedsReauth bool
	// 命令型（stdio）连接（ADR-413～416）
	Stdio         *stdioStored
	StdioEnv      string // 环境变量密文
	StdioEnvNames []string
	InstallState  string
	InstalledAt   *time.Time
	LastStartedAt *time.Time
	LastExitAt    *time.Time
	LastExit      string

	SessionEnabled bool
	ownerID        uuid.UUID // 由 loadPersonal 填入（不是列）
}

func scanPersonal(row pgx.Row) (personalRow, error) {
	var r personalRow
	var tools []byte
	var stdio string
	if err := row.Scan(&r.ID, &r.Title, &r.URL, &r.Transport, &r.Cipher, &r.AuthSet, &r.HeaderNames, &r.Enabled, &r.Slug,
		&tools, &r.ToolsAt, &r.LastError, &r.CreatedAt, &r.UpdatedAt, &r.AuthKind, &r.NeedsReauth,
		&stdio, &r.StdioEnv, &r.StdioEnvNames, &r.InstallState, &r.InstalledAt, &r.LastStartedAt, &r.LastExitAt, &r.LastExit,
		&r.SessionEnabled); err != nil {
		return r, err
	}
	if stdio != "" {
		r.Stdio = &stdioStored{}
		if err := json.Unmarshal([]byte(stdio), r.Stdio); err != nil {
			return r, fmt.Errorf("解析命令型连接定义: %w", err)
		}
	}
	if r.StdioEnvNames == nil {
		r.StdioEnvNames = []string{}
	}
	if err := json.Unmarshal(tools, &r.Tools); err != nil {
		return r, fmt.Errorf("解析个人连接工具快照: %w", err)
	}
	if r.HeaderNames == nil {
		r.HeaderNames = []string{}
	}
	return r, nil
}

func loadPersonal(ctx context.Context, tx pgx.Tx, id, owner uuid.UUID, forUpdate bool) (personalRow, error) {
	q := pq("personal_get")
	if forUpdate {
		q = pq("personal_get_for_update")
	}
	r, err := scanPersonal(tx.QueryRow(ctx, q, id, owner))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, notFound("MCP 连接")
	}
	if err != nil {
		return r, fmt.Errorf("读取个人 MCP 连接: %w", err)
	}
	r.ownerID = owner
	return r, nil
}

// personalToolView 是界面展示的工具（不含参数 schema）。
type personalToolView struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	ReadOnly    bool   `json:"readOnly"`
}

func toolViews(tools []PersonalTool) []personalToolView {
	out := make([]personalToolView, 0, len(tools))
	for _, t := range tools {
		out = append(out, personalToolView{Name: t.Name, Title: t.Title, Description: t.Description, ReadOnly: t.ReadOnly})
	}
	return out
}

func personalView(r personalRow) map[string]any {
	return map[string]any{
		"id": r.ID, "title": r.Title, "url": r.URL, "transport": r.Transport, "enabled": r.Enabled,
		"sessionEnabled": r.SessionEnabled, "authSet": r.AuthSet, "headerNames": r.HeaderNames,
		"toolPrefix": PersonalToolPrefix + r.Slug + "__", "toolCount": len(r.Tools), "tools": toolViews(r.Tools),
		"toolsAt": r.ToolsAt, "lastError": r.LastError, "createdAt": r.CreatedAt, "updatedAt": r.UpdatedAt,
		"authKind": r.AuthKind, "needsReauth": r.NeedsReauth, "stdio": stdioView(r),
	}
}

// ---- 管理员开关 ----

func personalAllowed(ctx context.Context, tx pgx.Tx) (bool, error) {
	raw, err := store.GetSetting(ctx, tx, SettingPersonalMCP)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("读取设置 %s: %w", SettingPersonalMCP, err)
	}
	var v struct {
		Allowed *bool `json:"allowed"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || v.Allowed == nil {
		return true, nil
	}
	return *v.Allowed, nil
}

func errPersonalDisabled() *contract.Error {
	e := contract.Errorf(contract.CodeForbidden, "管理员已关闭个人 MCP 连接")
	e.Hint = "如需使用，请联系平台管理员在 \"外部服务\" 页开启 \"允许员工添加个人 MCP 连接\""
	return e
}

func (s *Service) requirePersonalAllowed(ctx context.Context, c *contract.Call) error {
	return s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := personalAllowed(ctx, tx)
		if err != nil {
			return err
		}
		if !ok {
			return errPersonalDisabled()
		}
		return nil
	})
}

// ---- 能力 ----

func uiOnlySpec(sp contract.CapabilitySpec) contract.CapabilitySpec {
	sp.Expose = contract.Exposure{UI: true}
	return sp
}

func (s *Service) personalSpecs() []contract.CapabilitySpec {
	tool := outSchema(prop("name", `{"type":"string"}`)+","+prop("title", `{"type":"string"}`)+","+
		prop("description", `{"type":"string"}`)+","+prop("readOnly", `{"type":"boolean"}`), "name", "readOnly")
	conn := outSchema(prop("id", uuidType)+","+prop("title", `{"type":"string"}`)+","+prop("url", `{"type":"string"}`)+","+
		prop("transport", `{"type":"string","enum":["streamable","sse","stdio"]}`)+","+prop("enabled", `{"type":"boolean"}`)+","+
		prop("sessionEnabled", `{"type":"boolean"}`)+","+prop("authSet", `{"type":"boolean"}`)+","+
		prop("headerNames", `{"type":"array","items":{"type":"string"}}`)+","+prop("toolPrefix", `{"type":"string"}`)+","+
		prop("toolCount", `{"type":"integer"}`)+","+prop("tools", `{"type":"array","items":`+tool+`}`)+","+
		prop("toolsAt", `{"type":["string","null"],"format":"date-time"}`)+","+prop("lastError", `{"type":["string","null"]}`)+","+
		prop("createdAt", dateTime)+","+prop("updatedAt", dateTime)+","+
		prop("authKind", `{"type":"string","enum":["static","oauth"]}`)+","+prop("needsReauth", `{"type":"boolean"}`)+","+
		prop("stdio", `{"type":["object","null"],"description":"在电脑环境里运行的连接的状态：kind、commandLine、envNames、installState（installing/ready/failed）、installedAt、lastStartedAt、running、lastExit"}`),
		"id", "title", "url", "transport", "enabled", "authSet", "toolCount")
	idIn := prop("id", uuidType)
	transport := prop("transport", `{"type":"string","enum":["streamable","sse"],"description":"传输方式：streamable（Streamable HTTP，默认）或 sse"}`)
	token := prop("token", `{"type":"string","minLength":1,"maxLength":4096,"description":"访问令牌（以 Authorization: Bearer 发送）"}`)
	headers := prop("headers", `{"type":"object","maxProperties":20,"additionalProperties":{"type":"string","maxLength":4096},"description":"其他请求头（名称 → 值）"}`)
	title := prop("title", `{"type":"string","minLength":1,"maxLength":100}`)
	testOut := outSchema(prop("ok", `{"type":"boolean"}`)+","+prop("toolCount", `{"type":"integer"}`)+","+
		prop("tools", `{"type":"array","items":`+tool+`}`)+","+prop("error", `{"type":"string"}`)+","+prop("tookMs", `{"type":"integer"}`),
		"ok", "toolCount", "tools")
	adminOut := outSchema(prop("allowed", `{"type":"boolean"}`)+","+prop("servers", `{"type":"integer"}`)+","+
		prop("users", `{"type":"integer"}`)+","+prop("enabledServers", `{"type":"integer"}`), "allowed", "servers", "users", "enabledServers")
	secret := []string{"token", "headers"}

	add := selfSpec("platform.federation.mine.add", "添加我的 MCP 连接",
		"添加一个本人使用的外部 MCP 服务器（Streamable HTTP 或 SSE；可选访问令牌与请求头，加密保存、不回显）。保存后立即读取工具列表，读取失败时记录原因。只有本人可见可用。",
		title+","+prop("url", urlType)+","+transport+","+token+","+headers, conn, []string{"title", "url"}, s.mineAdd,
		ex("添加内网工单系统", `{"title":"工单系统","url":"http://10.0.0.8:8080/mcp","token":"xxxx"}`))
	add.SecretInput = secret
	update := selfSpec("platform.federation.mine.update", "修改我的 MCP 连接",
		"修改本人的 MCP 连接：名称、地址、传输方式、访问令牌（clearToken 清除）、请求头（整体替换）、启用 / 停用。地址、传输方式或凭据变化时重新读取工具。",
		idIn+","+title+","+prop("url", urlType)+","+transport+","+token+","+prop("clearToken", `{"type":"boolean"}`)+","+headers+","+
			prop("enabled", `{"type":"boolean"}`), conn, []string{"id"}, s.mineUpdate, ex("停用连接", `{"id":"`+exID+`","enabled":false}`))
	update.SecretInput = secret
	test := querySpec("platform.federation.mine.test", "测试 MCP 连接",
		"按表单内容连接外部 MCP 服务器并列出工具（不保存）。给出 id 时，未填写的地址、传输方式与凭据取已保存的。",
		idIn+","+prop("url", urlType)+","+transport+","+token+","+headers, testOut, s.mineTest,
		ex("测试连接", `{"url":"http://10.0.0.8:8080/mcp"}`))
	test.SecretInput = secret
	specs := []contract.CapabilitySpec{
		querySpec("platform.federation.mine.list", "我的 MCP 连接",
			"列出本人添加的 MCP 连接及其工具；给出 conversationId 时 sessionEnabled 表示该连接在这个会话中是否打开。allowed 为管理员是否允许个人连接。presets 为内置推荐连接（厂商官方托管的 MCP 服务，用 mine.connect 一键连接）。",
			prop("conversationId", uuidType),
			outSchema(prop("allowed", `{"type":"boolean"}`)+","+prop("max", `{"type":"integer"}`)+","+prop("servers", `{"type":"array","items":`+conn+`}`)+","+
				prop("presets", `{"type":"array","items":{"type":"object","properties":{"key":{"type":"string"},"title":{"type":"string"},"url":{"type":"string"},"description":{"type":"string"}},"required":["key","title","url","description"]}}`), "allowed", "max", "servers"),
			s.mineList, ex("我的 MCP 连接", `{}`)),
		add, update, test,
		selfSpec("platform.federation.mine.refresh", "刷新连接的工具", "重新连接外部 MCP 服务器，更新工具列表。",
			idIn, conn, []string{"id"}, s.mineRefresh, ex("刷新工具", `{"id":"`+exID+`"}`)),
		selfSpec("platform.federation.mine.delete", "删除我的 MCP 连接", "删除本人的 MCP 连接及其保存的凭据。",
			idIn, outSchema(prop("id", uuidType)+","+prop("deleted", `{"type":"boolean"}`), "id", "deleted"), []string{"id"}, s.mineDelete,
			ex("删除连接", `{"id":"`+exID+`"}`)),
		selfSpec("platform.federation.mine.session.set", "在本次对话中开关连接",
			"只对一个对话关闭或重新打开本人的某个 MCP 连接，影响该对话之后的回合。",
			idIn+","+prop("conversationId", uuidType)+","+prop("enabled", `{"type":"boolean"}`),
			outSchema(prop("id", uuidType)+","+prop("conversationId", uuidType)+","+prop("enabled", `{"type":"boolean"}`), "id", "conversationId", "enabled"),
			[]string{"id", "conversationId", "enabled"}, s.mineSession,
			ex("本次对话关闭", `{"id":"`+exID+`","conversationId":"`+exID+`","enabled":false}`)),
		querySpec("platform.federation.personal.get", "个人 MCP 连接设置",
			"管理员查看是否允许员工添加个人 MCP 连接，以及连接总数、添加过连接的员工数、启用中的连接数。", "", adminOut, s.personalGet,
			ex("查看设置", `{}`)),
	}
	set := selfSpec("platform.federation.personal.set", "设置个人 MCP 连接",
		"允许或禁止员工添加个人 MCP 连接。禁止后助理不再使用个人连接，员工仍可查看、停用、删除已有连接。",
		prop("allowed", `{"type":"boolean"}`), adminOut, []string{"allowed"}, s.personalSet, ex("关闭个人连接", `{"allowed":false}`))
	set.Risk, set.Scopes, set.Annotations = contract.RiskMedium, nil, contract.Annotations{}
	specs = append(specs, set)
	specs = append(specs, s.personalOAuthSpecs(conn, tool)...)
	specs = append(specs, s.stdioSpecs(conn)...)
	for i := range specs {
		specs[i] = uiOnlySpec(specs[i])
	}
	return specs
}

// ---- 输入与校验 ----

type personalDraft struct {
	ID         *uuid.UUID         `json:"id"`
	Title      *string            `json:"title"`
	URL        *string            `json:"url"`
	Transport  *string            `json:"transport"`
	Token      *string            `json:"token"`
	ClearToken bool               `json:"clearToken"`
	Headers    *map[string]string `json:"headers"`
	Enabled    *bool              `json:"enabled"`
}

func checkPersonalURL(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	if _, ok := normalizeEndpoint(u); !ok {
		return "", validation("url", reasonInvalid, "地址必须是 http:// 或 https:// 开头的完整网址")
	}
	return u, nil
}

func checkTransport(t string) (string, error) {
	switch t {
	case "", TransportStreamable:
		return TransportStreamable, nil
	case TransportSSE:
		return TransportSSE, nil
	}
	return "", validation("transport", reasonInvalid, "传输方式只能是 streamable 或 sse")
}

func checkHeaders(h map[string]string) error {
	if err := validatePersonalHeaders(h); err != nil {
		return validation("headers", reasonInvalid, err.Error())
	}
	return nil
}

func (s *Service) decryptPersonal(cipher string) (personalSecret, error) {
	var sec personalSecret
	if cipher == "" {
		return sec, nil
	}
	b, err := s.d.Cipher.Decrypt(cipher)
	if err != nil {
		return sec, fmt.Errorf("解密个人连接凭据: %w", err)
	}
	if err := json.Unmarshal(b, &sec); err != nil {
		return sec, fmt.Errorf("解析个人连接凭据: %w", err)
	}
	return sec, nil
}

// encryptPersonal 返回密文、是否设置了令牌、请求头名称（排序）。
func (s *Service) encryptPersonal(sec personalSecret) (string, bool, []string, error) {
	names := []string{}
	for k := range sec.Headers {
		names = append(names, k)
	}
	slices.Sort(names)
	if sec.Token == "" && len(sec.Headers) == 0 {
		return "", false, names, nil
	}
	b, _ := json.Marshal(sec)
	enc, err := s.d.Cipher.Encrypt(b)
	if err != nil {
		return "", false, nil, fmt.Errorf("加密个人连接凭据: %w", err)
	}
	return enc, sec.Token != "", names, nil
}

// personalErrText 把连接错误转成员工能看懂的原因（U8，ADR-365）：只给业务化中文，不附英文技术细节；
// timeout 是本次连接等待的上限，超时时写明等了多久。
func personalErrText(err error, timeout time.Duration) string {
	low := strings.ToLower(err.Error())
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(low, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("401", "403", "unauthorized", "forbidden"):
		return "身份验证失败：请检查访问令牌或请求头"
	case errors.Is(err, context.DeadlineExceeded) || has("deadline exceeded", "timeout", "timed out"):
		return fmt.Sprintf("连接超时（%d 秒内没有响应）：请检查地址是否正确、服务是否在运行", int(timeout/time.Second))
	case has("no such host"):
		return "地址无法访问：找不到这个服务器名，请检查地址拼写"
	case has("connection refused", "unreachable", "no route to host", "connection reset", "eof"):
		return "地址无法访问：服务没有在运行或端口不对，请检查地址"
	case has("x509", "certificate", "tls:"):
		return "地址无法安全连接：服务的 HTTPS 证书不受信任，请联系对方管理员"
	case has("404", "not found"):
		return "地址可以访问，但不是 MCP 服务：请检查路径（常见为 /mcp 或 /sse）与传输方式"
	}
	return "连接失败：服务没有按 MCP 协议响应，请检查地址与传输方式"
}

// fetchPersonalTools 连接外部服务读取工具；失败时返回业务化原因。
func (s *Service) fetchPersonalTools(ctx context.Context, url, transport string, sec personalSecret) ([]PersonalTool, string) {
	lctx, cancel := context.WithTimeout(ctx, personalListTimeout)
	defer cancel()
	tools, err := listPersonalTools(lctx, s.d.HTTP, url, transport, personalCredential(sec))
	if err != nil {
		return nil, personalErrText(err, personalListTimeout)
	}
	return tools, ""
}

// ---- handler ----

func (s *Service) mineList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ConversationID *uuid.UUID `json:"conversationId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	conv := uuid.Nil
	if in.ConversationID != nil {
		conv = *in.ConversationID
	}
	servers := []map[string]any{}
	allowed := true
	err := s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if allowed, err = personalAllowed(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, pq("personal_list"), c.Principal.UserID, conv)
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (personalRow, error) { return scanPersonal(r) })
		if err != nil {
			return err
		}
		for _, r := range list {
			servers = append(servers, s.decorateStdio(personalView(r), r))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &contract.Result{Value: map[string]any{"allowed": allowed, "max": MaxPersonalServers, "servers": servers, "presets": MCPPresets}}, nil
}

func (s *Service) mineAdd(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in personalDraft
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Title == nil || strings.TrimSpace(*in.Title) == "" {
		return nil, validation("title", reasonRequired, "请填写连接名称")
	}
	if in.URL == nil {
		return nil, validation("url", reasonRequired, "请填写服务地址")
	}
	url, err := checkPersonalURL(*in.URL)
	if err != nil {
		return nil, err
	}
	transport, err := checkTransport(deref(in.Transport))
	if err != nil {
		return nil, err
	}
	sec := personalSecret{Token: strings.TrimSpace(deref(in.Token))}
	if in.Headers != nil {
		if err := checkHeaders(*in.Headers); err != nil {
			return nil, err
		}
		sec.Headers = *in.Headers
	}
	if err := s.requirePersonalAllowed(ctx, c); err != nil {
		return nil, err
	}
	tools, lastErr := s.fetchPersonalTools(ctx, url, transport, sec)
	cipher, authSet, names, err := s.encryptPersonal(sec)
	if err != nil {
		return nil, err
	}
	id := s.d.NewID()
	owner := c.Principal.UserID
	title := strings.TrimSpace(*in.Title)
	return s.mutatePersonal(ctx, c, func(ctx context.Context, tx pgx.Tx) (any, error) {
		var n int
		if err := tx.QueryRow(ctx, pq("personal_count"), owner).Scan(&n); err != nil {
			return nil, err
		}
		if n >= MaxPersonalServers {
			return nil, validation("url", reasonInvalid, fmt.Sprintf("每人最多添加 %d 个 MCP 连接", MaxPersonalServers))
		}
		slug, err := uniqueSlug(ctx, tx, owner, personalSlug(title, id))
		if err != nil {
			return nil, err
		}
		now := s.d.Now()
		toolsAt, errp := toolsStamp(tools, lastErr, now)
		tj, _ := json.Marshal(nonNilTools(tools))
		if _, err := tx.Exec(ctx, pq("personal_insert"), id, owner, slug, title, url, transport, cipher, authSet, names,
			tj, toolsAt, errp, now); err != nil {
			return nil, fmt.Errorf("保存个人 MCP 连接: %w", err)
		}
		r, err := loadPersonal(ctx, tx, id, owner, false)
		if err != nil {
			return nil, err
		}
		return personalView(r), nil
	})
}

func (s *Service) mineUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in personalDraft
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.ID == nil {
		return nil, validation("id", reasonRequired, "缺少连接 ID")
	}
	owner := c.Principal.UserID
	var cur personalRow
	if err := s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		cur, err = loadPersonal(ctx, tx, *in.ID, owner, false)
		return err
	}); err != nil {
		return nil, err
	}
	stdio := cur.Transport == TransportStdio
	if stdio && (in.URL != nil || in.Transport != nil || in.Token != nil || in.Headers != nil || in.ClearToken) {
		return nil, validation("url", reasonInvalid, "这个连接在电脑环境里运行，没有地址与令牌；请修改启动命令或环境变量")
	}
	next := cur
	if in.Title != nil {
		if strings.TrimSpace(*in.Title) == "" {
			return nil, validation("title", reasonRequired, "请填写连接名称")
		}
		next.Title = strings.TrimSpace(*in.Title)
	}
	refetch := false
	if in.URL != nil {
		u, err := checkPersonalURL(*in.URL)
		if err != nil {
			return nil, err
		}
		if cur.AuthKind == authKindOAuth && u != cur.URL {
			return nil, validation("url", reasonInvalid, "这个连接是登录授权的，不能修改地址；如需连接别的服务，请删除后重新添加")
		}
		refetch = refetch || u != cur.URL
		next.URL = u
	}
	if in.Transport != nil {
		t, err := checkTransport(*in.Transport)
		if err != nil {
			return nil, err
		}
		refetch = refetch || t != cur.Transport
		next.Transport = t
	}
	sec, err := s.decryptPersonal(cur.Cipher)
	if err != nil {
		return nil, err
	}
	credChanged := false
	if in.ClearToken {
		credChanged = credChanged || sec.Token != ""
		sec.Token = ""
	}
	if in.Token != nil && strings.TrimSpace(*in.Token) != "" {
		if cur.AuthKind == authKindOAuth {
			return nil, validation("token", reasonInvalid, "这个连接是登录授权的，不需要填写访问令牌")
		}
		credChanged = true
		sec.Token = strings.TrimSpace(*in.Token)
	}
	if in.Headers != nil {
		if err := checkHeaders(*in.Headers); err != nil {
			return nil, err
		}
		credChanged = true
		sec.Headers = *in.Headers
	}
	refetch = refetch || credChanged
	if in.Enabled != nil {
		if *in.Enabled && !cur.Enabled {
			refetch = refetch || len(cur.Tools) == 0
		}
		next.Enabled = *in.Enabled
	}
	if stdio {
		refetch = false // 命令型连接的工具在安装时读取（重新安装另有能力）
	}
	if refetch || (next.Enabled && !cur.Enabled) {
		if err := s.requirePersonalAllowed(ctx, c); err != nil {
			return nil, err
		}
	}
	var tools []PersonalTool
	lastErr := ""
	if refetch {
		tools, lastErr = s.fetchPersonalToolsRow(ctx, owner, next, sec)
	}
	cipher, authSet, names, err := s.encryptPersonal(sec)
	if err != nil {
		return nil, err
	}
	// 没能启动的命令型连接：重新打开开关时重新尝试启动（不重新安装）
	restart := stdio && next.Enabled && !cur.Enabled && stdioStartFailed(cur) && s.stdioHostOrNil() != nil
	res, err := s.mutatePersonal(ctx, c, func(ctx context.Context, tx pgx.Tx) (any, error) {
		r, err := loadPersonal(ctx, tx, cur.ID, owner, true)
		if err != nil {
			return nil, err
		}
		now := s.d.Now()
		toolsAt, errp, tj := r.ToolsAt, r.LastError, mustJSON(nonNilTools(r.Tools))
		if refetch {
			toolsAt, errp = toolsStamp(tools, lastErr, now)
			if lastErr == "" {
				tj = mustJSON(nonNilTools(tools))
			}
		}
		if _, err := tx.Exec(ctx, pq("personal_update"), r.ID, owner, next.Title, next.URL, next.Transport, cipher, authSet, names,
			next.Enabled, tj, toolsAt, errp, now); err != nil {
			return nil, fmt.Errorf("修改个人 MCP 连接: %w", err)
		}
		if restart {
			if _, err := tx.Exec(ctx, pq("personal_stdio_installing"), r.ID, owner, now); err != nil {
				return nil, fmt.Errorf("重新启动命令型连接: %w", err)
			}
		}
		r, err = loadPersonal(ctx, tx, cur.ID, owner, false)
		if err != nil {
			return nil, err
		}
		return personalView(r), nil
	})
	if err == nil && stdio && !next.Enabled && cur.Enabled {
		s.stopStdio(cur.ID, "连接已停用")
	}
	if err == nil && restart {
		s.kickStdioInstall(owner, cur.ID)
	}
	return res, err
}

func (s *Service) mineRefresh(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in idArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	owner := c.Principal.UserID
	var cur personalRow
	if err := s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		cur, err = loadPersonal(ctx, tx, in.ID, owner, false)
		return err
	}); err != nil {
		return nil, err
	}
	if err := s.requirePersonalAllowed(ctx, c); err != nil {
		return nil, err
	}
	sec, err := s.decryptPersonal(cur.Cipher)
	if err != nil {
		return nil, err
	}
	tools, lastErr := s.fetchPersonalToolsRow(ctx, owner, cur, sec)
	return s.mutatePersonal(ctx, c, func(ctx context.Context, tx pgx.Tx) (any, error) {
		r, err := loadPersonal(ctx, tx, cur.ID, owner, true)
		if err != nil {
			return nil, err
		}
		now := s.d.Now()
		toolsAt, errp := toolsStamp(tools, lastErr, now)
		tj := mustJSON(nonNilTools(r.Tools))
		if lastErr == "" {
			tj = mustJSON(nonNilTools(tools))
		}
		if _, err := tx.Exec(ctx, pq("personal_update"), r.ID, owner, r.Title, r.URL, r.Transport, r.Cipher, r.AuthSet, r.HeaderNames,
			r.Enabled, tj, toolsAt, errp, now); err != nil {
			return nil, fmt.Errorf("刷新个人 MCP 连接: %w", err)
		}
		r, err = loadPersonal(ctx, tx, cur.ID, owner, false)
		if err != nil {
			return nil, err
		}
		return personalView(r), nil
	})
}

func (s *Service) mineTest(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in personalDraft
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var url, transport string
	var sec personalSecret
	var saved *personalRow
	if in.ID != nil {
		if err := s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
			r, err := loadPersonal(ctx, tx, *in.ID, c.Principal.UserID, false)
			if err != nil {
				return err
			}
			saved = &r
			url, transport = r.URL, r.Transport
			sec, err = s.decryptPersonal(r.Cipher)
			return err
		}); err != nil {
			return nil, err
		}
	}
	if saved != nil && saved.Transport == TransportStdio {
		return nil, validation("id", reasonInvalid, "这个连接在电脑环境里运行，请用「重新安装」检查它能否正常启动")
	}
	if in.URL != nil {
		u, err := checkPersonalURL(*in.URL)
		if err != nil {
			return nil, err
		}
		url = u
	}
	if url == "" {
		return nil, validation("url", reasonRequired, "请填写服务地址")
	}
	if in.Transport != nil {
		t, err := checkTransport(*in.Transport)
		if err != nil {
			return nil, err
		}
		transport = t
	} else if transport == "" {
		transport = TransportStreamable
	}
	if in.Token != nil && strings.TrimSpace(*in.Token) != "" {
		sec.Token = strings.TrimSpace(*in.Token)
	}
	if in.Headers != nil {
		if err := checkHeaders(*in.Headers); err != nil {
			return nil, err
		}
		sec.Headers = *in.Headers
	}
	if err := s.requirePersonalAllowed(ctx, c); err != nil {
		return nil, err
	}
	start := time.Now()
	var tools []PersonalTool
	var lastErr string
	if saved != nil && saved.AuthKind == authKindOAuth {
		// 登录授权的连接：用保存的授权测试（地址不能改）
		if url != saved.URL {
			return nil, validation("url", reasonInvalid, "这个连接是登录授权的，不能修改地址；如需连接别的服务，请删除后重新添加")
		}
		row := *saved
		row.Transport = transport
		tools, lastErr = s.fetchPersonalToolsRow(ctx, c.Principal.UserID, row, sec)
	} else {
		tools, lastErr = s.fetchPersonalTools(ctx, url, transport, sec)
	}
	out := map[string]any{"ok": lastErr == "", "toolCount": len(tools), "tools": toolViews(tools), "tookMs": time.Since(start).Milliseconds()}
	if lastErr != "" {
		out["error"] = lastErr
	}
	return &contract.Result{Value: out}, nil
}

func (s *Service) mineDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in idArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var gone personalRow
	res, err := s.mutatePersonal(ctx, c, func(ctx context.Context, tx pgx.Tx) (any, error) {
		r, err := loadPersonal(ctx, tx, in.ID, c.Principal.UserID, true)
		if err != nil {
			return nil, err
		}
		gone = r
		tag, err := tx.Exec(ctx, pq("personal_delete"), in.ID, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, notFound("MCP 连接")
		}
		return map[string]any{"id": in.ID, "deleted": true}, nil
	})
	if err == nil && gone.Transport == TransportStdio {
		s.cleanupStdio(c.Principal.UserID, gone)
	}
	return res, err
}

func (s *Service) mineSession(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID             uuid.UUID `json:"id"`
		ConversationID uuid.UUID `json:"conversationId"`
		Enabled        bool      `json:"enabled"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutatePersonal(ctx, c, func(ctx context.Context, tx pgx.Tx) (any, error) {
		if _, err := loadPersonal(ctx, tx, in.ID, c.Principal.UserID, false); err != nil {
			return nil, err
		}
		var err error
		if in.Enabled {
			_, err = tx.Exec(ctx, pq("personal_session_on"), in.ID, in.ConversationID)
		} else {
			_, err = tx.Exec(ctx, pq("personal_session_off"), in.ID, in.ConversationID, s.d.Now())
		}
		if err != nil {
			return nil, fmt.Errorf("设置会话开关: %w", err)
		}
		return map[string]any{"id": in.ID, "conversationId": in.ConversationID, "enabled": in.Enabled}, nil
	})
}

func personalStats(ctx context.Context, tx pgx.Tx) (map[string]any, error) {
	allowed, err := personalAllowed(ctx, tx)
	if err != nil {
		return nil, err
	}
	var servers, users, enabled int
	if err := tx.QueryRow(ctx, pq("personal_stats")).Scan(&servers, &users, &enabled); err != nil {
		return nil, fmt.Errorf("统计个人 MCP 连接: %w", err)
	}
	return map[string]any{"allowed": allowed, "servers": servers, "users": users, "enabledServers": enabled}, nil
}

func (s *Service) personalGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var out map[string]any
	err := s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = personalStats(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &contract.Result{Value: out}, nil
}

func (s *Service) personalSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Allowed bool `json:"allowed"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutatePersonal(ctx, c, func(ctx context.Context, tx pgx.Tx) (any, error) {
		by := ""
		if c.Principal != nil {
			by = c.Principal.UserID.String()
		}
		if err := store.PutSetting(ctx, tx, SettingPersonalMCP, map[string]any{"allowed": in.Allowed}, by, s.d.Now()); err != nil {
			return nil, fmt.Errorf("保存设置 %s: %w", SettingPersonalMCP, err)
		}
		return personalStats(ctx, tx)
	})
}

// mutatePersonal 在一个事务内执行写操作并写审计（个人连接不改变平台能力集）。
func (s *Service) mutatePersonal(ctx context.Context, c *contract.Call, fn func(ctx context.Context, tx pgx.Tx) (any, error)) (*contract.Result, error) {
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		v, err := fn(ctx, tx)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: v}, nil
	})
}

// uniqueSlug 在本人范围内为连接短名去重：base、base2、base3…
func uniqueSlug(ctx context.Context, tx pgx.Tx, owner uuid.UUID, base string) (string, error) {
	rows, err := tx.Query(ctx, pq("personal_slugs"), owner)
	if err != nil {
		return "", err
	}
	used, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", err
	}
	if !slices.Contains(used, base) {
		return base, nil
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s%d", base, i)
		if !slices.Contains(used, cand) {
			return cand, nil
		}
	}
}

func toolsStamp(tools []PersonalTool, lastErr string, now time.Time) (*time.Time, *string) {
	if lastErr != "" {
		return nil, &lastErr
	}
	return &now, nil
}

func nonNilTools(t []PersonalTool) []PersonalTool {
	if t == nil {
		return []PersonalTool{}
	}
	return t
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// ---- 助理运行时（经 cmd/zeokeel 适配注入 platform，ADR-341）----

// PersonalRuntimeTool 是运行时提供给模型的一个个人 MCP 工具。
type PersonalRuntimeTool struct {
	ServerID   uuid.UUID
	Connection string // 连接标题
	Name       string // 模型工具名 mcp__<slug>__<工具>
	Tool       PersonalTool
	// Stdio 表示连接在员工电脑环境里运行（第一次调用时需要启动进程，ADR-414）。
	Stdio bool
}

// PersonalToolsFor 返回本人启用、本会话未关闭、授权未过期的连接的工具；管理员关闭时返回空。
func (s *Service) PersonalToolsFor(ctx context.Context, userID, conversationID uuid.UUID) ([]PersonalRuntimeTool, error) {
	var out []PersonalRuntimeTool
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: store.Session{UserID: userID.String()}, ReadOnly: true},
		func(ctx context.Context, tx pgx.Tx) error {
			out = nil
			ok, err := personalAllowed(ctx, tx)
			if err != nil || !ok {
				return err
			}
			rows, err := tx.Query(ctx, pq("personal_runtime"), userID, conversationID)
			if err != nil {
				return err
			}
			list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (personalRow, error) { return scanPersonal(r) })
			if err != nil {
				return err
			}
			seen := map[string]bool{}
			stdioOK := false
			if h := s.stdioHostOrNil(); h != nil {
				stdioOK, _ = h.Available()
			}
			for _, r := range list {
				isStdio := r.Transport == TransportStdio
				if isStdio && (!stdioOK || r.InstallState != "ready") {
					continue // 电脑环境没启用或还没装好：不给模型
				}
				if r.NeedsReauth {
					continue // 授权过期：重新授权前不给模型（ADR-502）
				}
				for _, t := range r.Tools {
					name := PersonalToolName(r.Slug, t.Name)
					for i := 2; seen[name]; i++ {
						name = PersonalToolName(r.Slug, fmt.Sprintf("%s_%d", t.Name, i))
					}
					seen[name] = true
					out = append(out, PersonalRuntimeTool{ServerID: r.ID, Connection: r.Title, Name: name, Tool: t, Stdio: isStdio})
				}
			}
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("读取个人 MCP 工具: %w", err)
	}
	return out, nil
}

// PersonalCallMeta 是个人工具调用的审计信息。
type PersonalCallMeta struct {
	UserID    uuid.UUID
	ClientID  string
	RequestID string
}

// CallPersonal 调用本人连接的工具：连接不存在 / 不属于本人 / 已停用 → not_found；管理员关闭 → forbidden；
// 连接失败 → unavailable；外部工具错误在 IsError。每次调用写审计（不含参数值与正文）。
func (s *Service) CallPersonal(ctx context.Context, m PersonalCallMeta, serverID uuid.UUID, tool string, args json.RawMessage) (*PersonalCallOutput, error) {
	var r personalRow
	sess := store.Session{UserID: m.UserID.String(), RequestID: m.RequestID}
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: sess, ReadOnly: true},
		func(ctx context.Context, tx pgx.Tx) error {
			ok, err := personalAllowed(ctx, tx)
			if err != nil {
				return err
			}
			if !ok {
				return errPersonalDisabled()
			}
			r, err = loadPersonal(ctx, tx, serverID, m.UserID, false)
			if err != nil {
				return err
			}
			if !r.Enabled {
				return contract.Errorf(contract.CodeNotFound, "MCP 连接 %q 已停用", r.Title)
			}
			return nil
		})
	if err != nil {
		return nil, mapDBError(err)
	}
	if r.Transport == TransportStdio {
		start := s.d.Now()
		out, err := s.callStdio(ctx, r, tool, args)
		s.auditPersonalCall(context.WithoutCancel(ctx), m, r, tool, err == nil && out != nil && !out.IsError, start)
		return out, err
	}
	sec, err := s.decryptPersonal(r.Cipher)
	if err != nil {
		return nil, err
	}
	start := s.d.Now()
	var out *PersonalCallOutput
	callErr := s.withPersonalCred(ctx, m.UserID, r, sec, func(doer HTTPDoer, cred credential) error {
		cctx, cancel := context.WithTimeout(ctx, personalCallTimeout)
		defer cancel()
		var err error
		out, err = callPersonalTool(cctx, doer, r.URL, r.Transport, cred, tool, args)
		return err
	})
	s.auditPersonalCall(context.WithoutCancel(ctx), m, r, tool, callErr == nil && out != nil && !out.IsError, start)
	if callErr != nil {
		var ce *contract.Error
		if errors.As(callErr, &ce) {
			return nil, ce // 需要重新授权、对方令牌地址不可用等已是业务化错误
		}
		e := contract.Errorf(contract.CodeUnavailable, "%s", personalErrText(callErr, personalCallTimeout))
		e.Retryable = true
		return nil, e
	}
	return out, nil
}

func (s *Service) auditPersonalCall(ctx context.Context, m PersonalCallMeta, r personalRow, tool string, ok bool, start time.Time) {
	actx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args, _ := json.Marshal(map[string]any{"connectionId": r.ID, "connection": r.Title, "tool": tool})
	sum, _ := json.Marshal(map[string]any{"ok": ok})
	outcome := "ok"
	if !ok {
		outcome = "error"
	}
	user, client := m.UserID, m.ClientID
	ch := string(contract.ChannelAgent)
	trace := m.RequestID
	d := int(s.d.Now().Sub(start).Milliseconds())
	err := store.InTx(actx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: store.Session{UserID: user.String(), RequestID: m.RequestID}},
		func(ctx context.Context, tx pgx.Tx) error {
			_, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{ID: s.d.NewID(), At: s.d.Now(), UserID: &user,
				ClientID: &client, Channel: &ch, CapabilityID: PersonalCallAuditID, Outcome: outcome, Args: args, ResultSummary: sum,
				TraceID: &trace, DurationMS: &d})
			return err
		})
	if err != nil {
		s.d.Logger.WarnContext(ctx, "写个人 MCP 调用审计失败", "err", err)
	}
}
