package federation

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound"
)

const (
	uuidType = `{"type":"string","format":"uuid"}`
	dateTime = `{"type":"string","format":"date-time"}`
	urlType  = `{"type":"string","minLength":1,"maxLength":2048}`
	exID     = "0193a6f2-7c1e-7d3a-9b2c-3f4e5d6c7b8a"
)

const authSchema = `{"type":"object","properties":{"type":{"type":"string","enum":["none","oauth2","apikey"]},` +
	`"in":{"type":"string","enum":["header","query","cookie"]},"name":{"type":"string","minLength":1,"maxLength":100},` +
	`"scheme":{"type":"string","maxLength":40},"per":{"type":"string","enum":["server","user"]},` +
	`"authorizationEndpoint":` + urlType + `,"tokenEndpoint":` + urlType + `,` +
	`"clientId":{"type":"string","minLength":1,"maxLength":512},` +
	`"scopes":{"type":"array","items":{"type":"string","minLength":1,"maxLength":200},"maxItems":50}},` +
	`"required":["type"],"additionalProperties":false}`

// secretInputs 是一次性密钥输入（第 10.1.1 节）：待确认记录中加密保存，审计中为 "***"。
// bounded: 只读常量表，初始化后不再写入。
var secretInputs = map[string][]string{
	"platform.federation.register":    {"clientSecret", "apiKey"},
	"platform.federation.update":      {"clientSecret", "apiKey"},
	"platform.federation.set_api_key": {"apiKey"},
}

// Specs 返回外部服务管理与本人授权能力（platform.federation.*，规格第 10.14.6 节）。
func (s *Service) Specs() []contract.CapabilitySpec {
	specs := s.staticSpecs()
	for i := range specs {
		specs[i].SecretInput = secretInputs[specs[i].ID]
	}
	return append(specs, s.personalSpecs()...) // 个人 MCP 连接（第 10.14.10 节）
}

func (s *Service) staticSpecs() []contract.CapabilitySpec {
	server := outSchema(prop("id", uuidType)+","+prop("prefix", `{"type":"string"}`)+","+prop("kind", `{"type":"string"}`)+","+
		prop("title", `{"type":"string"}`)+","+prop("url", `{"type":"string"}`)+","+prop("baseUrl", `{"type":"string"}`)+","+
		prop("authType", `{"type":"string"}`)+","+prop("auth", `{"type":"object"}`)+","+prop("status", `{"type":"string"}`)+","+
		prop("syncedAt", `{"type":["string","null"],"format":"date-time"}`)+","+
		prop("toolCounts", `{"type":"object","additionalProperties":{"type":"integer"}}`)+","+prop("apiKeySet", `{"type":"boolean"}`)+","+
		prop("syncError", `{"type":["string","null"]}`), "id", "prefix", "kind", "title", "url", "status")
	tool := outSchema(prop("name", `{"type":"string"}`)+","+prop("toolKey", `{"type":"string"}`)+","+prop("capabilityId", `{"type":"string"}`)+","+
		prop("status", `{"type":"string","enum":["pending","enabled","disabled"]}`)+","+prop("changed", `{"type":"boolean"}`)+","+
		prop("removed", `{"type":"boolean"}`)+","+prop("unsupportedReason", `{"type":"string"}`)+","+prop("kind", `{"type":"string"}`)+","+
		prop("risk", `{"type":"string"}`)+","+prop("approvedDef", `{"type":["object","null"]}`)+","+prop("currentDef", `{"type":"object"}`)+","+
		prop("approvedAt", `{"type":["string","null"],"format":"date-time"}`), "name", "toolKey", "capabilityId", "status")
	idIn := prop("id", uuidType)
	toolsIn := idIn + "," + prop("tools", `{"type":"array","items":{"type":"string","minLength":1,"maxLength":200},"minItems":1,"maxItems":100,"uniqueItems":true}`)
	updatedOut := outSchema(prop("updated", `{"type":"array","items":{"type":"string"}}`), "updated")
	statusOut := outSchema(prop("id", uuidType)+","+prop("status", `{"type":"string"}`), "id", "status")
	serverProps := prop("title", `{"type":"string","minLength":1,"maxLength":100}`) + "," + prop("url", urlType) + "," +
		prop("baseUrl", urlType) + "," + prop("auth", authSchema) + "," + prop("clientSecret", `{"type":"string","minLength":1,"maxLength":1024}`) + "," +
		prop("apiKey", `{"type":"string","minLength":1,"maxLength":4096}`)

	return []contract.CapabilitySpec{
		querySpec("platform.federation.list", "列出外部服务",
			"列出已登记的外部 MCP 服务与 OpenAPI 接口，以及各自工具的待批准、已启用、已停用、定义已变化、不可批准的数量。",
			"", outSchema(prop("servers", `{"type":"array","items":`+server+`}`), "servers"), s.list, ex("全部外部服务", `{}`)),
		querySpec("platform.federation.get", "查看外部服务",
			"查看一个外部服务及其全部工具：状态、对应能力 ID、已批准的定义与最近一次同步看到的定义（changed 为 true 时两者不同，需要重新批准新定义才生效）。",
			idIn, outSchema(prop("server", server)+","+prop("tools", `{"type":"array","items":`+tool+`}`), "server", "tools"), s.get,
			ex("查看外部服务", `{"id":"`+exID+`"}`)),
		adminSpec("platform.federation.register", "登记外部服务",
			"登记外部 MCP 服务（Streamable HTTP 端点）或 OpenAPI 3.x 接口（文档 URL）。prefix 是命名空间前缀，生成的能力 ID 为 platform.ext.<prefix>.<工具>，登记后不可修改。auth 为 none、oauth2（每个用户单独授权）或 apikey（per = server 时由 apiKey 给出服务共用的密钥，per = user 时每个用户用 platform.federation.set_api_key 各自设置）。登记后用 platform.federation.sync 拉取工具，再逐个批准。",
			false, prop("prefix", `{"type":"string","pattern":"^[a-z][a-z0-9]{1,15}$"}`)+","+prop("kind", `{"type":"string","enum":["mcp","openapi"]}`)+","+serverProps,
			outSchema(prop("id", uuidType)+","+prop("prefix", `{"type":"string"}`), "id", "prefix"),
			[]string{"prefix", "kind", "title", "url"}, s.register,
			ex("登记工单系统的 MCP 服务", `{"prefix":"jira","kind":"mcp","title":"工单系统","url":"https://jira.example.com/mcp"}`)),
		adminSpec("platform.federation.update", "修改外部服务",
			"修改外部服务的标题、地址、调用基地址或授权配置；clientSecret、apiKey 只能整体替换。修改 url 或 baseUrl 后全部工具回到待批准状态。",
			true, idIn+","+serverProps, outSchema(prop("id", uuidType)+","+prop("resetApprovals", `{"type":"boolean"}`), "id", "resetApprovals"),
			[]string{"id"}, s.update, ex("修改标题", `{"id":"`+exID+`","title":"新工单系统"}`)),
		adminSpec("platform.federation.disable", "停用外部服务", "停用外部服务：其全部工具不再作为能力提供。用户的外部授权保留。",
			true, idIn, statusOut, []string{"id"}, s.setStatus("disabled"), ex("停用", `{"id":"`+exID+`"}`)),
		adminSpec("platform.federation.enable", "启用外部服务", "重新启用已停用的外部服务。", false, idIn, statusOut, []string{"id"},
			s.setStatus("active"), ex("启用", `{"id":"`+exID+`"}`)),
		adminSpec("platform.federation.sync", "同步外部工具",
			"连接外部服务，读取工具列表（MCP）或文档中的操作（OpenAPI），与已有定义比较。新工具为待批准；定义变化的工具继续使用已批准的旧定义，直到重新批准。oauth2 服务使用调用者本人的外部授权。",
			false, idIn, outSchema(prop("added", `{"type":"integer"}`)+","+prop("changed", `{"type":"integer"}`)+","+prop("removed", `{"type":"integer"}`)+","+
				prop("unchanged", `{"type":"integer"}`)+","+prop("unsupported", `{"type":"integer"}`), "added", "changed", "removed", "unchanged", "unsupported"),
			[]string{"id"}, s.sync, ex("同步", `{"id":"`+exID+`"}`)),
		adminSpec("platform.federation.tool.approve", "批准外部工具",
			"批准外部服务中的工具（按外部名）：以最近一次同步看到的定义（描述、Schema、注解）为准锁定并启用，生成对应能力。",
			false, toolsIn, updatedOut, []string{"id", "tools"}, s.approve, ex("批准两个工具", `{"id":"`+exID+`","tools":["get_issue","search"]}`)),
		adminSpec("platform.federation.tool.disable", "停用外部工具", "停用外部服务中的工具（按外部名），对应能力不再提供。",
			true, toolsIn, updatedOut, []string{"id", "tools"}, s.disableTools, ex("停用工具", `{"id":"`+exID+`","tools":["delete_issue"]}`)),
		querySpec("platform.federation.connections", "我的外部授权",
			"列出可用的外部服务以及本人是否已完成外部授权（oauth2 服务需要本人授权后才能调用其工具）。",
			"", outSchema(prop("servers", `{"type":"array","items":`+outSchema(prop("id", uuidType)+","+prop("prefix", `{"type":"string"}`)+","+
				prop("title", `{"type":"string"}`)+","+prop("authType", `{"type":"string"}`)+","+
				prop("per", `{"type":["string","null"],"enum":["server","user",null],"description":"apikey 服务的密钥归属：server 为服务共用，user 为每人用 set_api_key 设置；其他类型为 null"}`)+","+prop("connected", `{"type":"boolean"}`)+","+
				prop("connectedAt", `{"type":["string","null"],"format":"date-time"}`), "id", "prefix", "title", "authType", "connected")+`}`), "servers"),
			s.connections, ex("我的外部授权", `{}`)),
		selfSpec("platform.federation.connect", "发起外部授权",
			"为本人发起对外部服务的 OAuth 授权：返回外部授权地址（10 分钟内有效），在浏览器中打开并同意后由回调页完成授权。",
			idIn, outSchema(prop("authorizeUrl", `{"type":"string"}`)+","+prop("expiresAt", dateTime), "authorizeUrl", "expiresAt"),
			[]string{"id"}, s.connect, ex("授权工单系统", `{"id":"`+exID+`"}`)),
		selfSpec("platform.federation.connect_finish", "完成外部授权",
			"外部授权回调页调用：以回调中的 state 与 code 换取外部令牌并加密保存。state 只能由发起授权的本人使用。",
			prop("state", `{"type":"string","minLength":1,"maxLength":200}`)+","+prop("code", `{"type":"string","minLength":1,"maxLength":4096}`),
			outSchema(prop("id", uuidType)+","+prop("prefix", `{"type":"string"}`)+","+prop("connected", `{"type":"boolean"}`), "id", "prefix", "connected"),
			[]string{"state", "code"}, s.connectFinish, ex("完成授权", `{"state":"abc","code":"xyz"}`)),
		selfSpec("platform.federation.set_api_key", "设置个人 API key",
			"为 auth.per = user 的 apikey 外部服务设置本人的 API key（加密保存，不回显；再次设置即替换）。",
			idIn+","+prop("apiKey", `{"type":"string","minLength":1,"maxLength":4096}`),
			outSchema(prop("id", uuidType)+","+prop("connected", `{"type":"boolean"}`), "id", "connected"),
			[]string{"id", "apiKey"}, s.setAPIKey, ex("设置个人 API key", `{"id":"`+exID+`","apiKey":"sk-xxxx"}`)),
		selfSpec("platform.federation.disconnect", "解除外部授权", "删除本人对外部服务的授权（保存的外部令牌或个人 API key）。",
			idIn, outSchema(prop("id", uuidType)+","+prop("removed", `{"type":"boolean"}`), "id", "removed"),
			[]string{"id"}, s.disconnect, ex("解除授权", `{"id":"`+exID+`"}`)),
	}
}

// ---- 查询 ----

type serverOut struct {
	ID         uuid.UUID      `json:"id"`
	Prefix     string         `json:"prefix"`
	Kind       string         `json:"kind"`
	Title      string         `json:"title"`
	URL        string         `json:"url"`
	BaseURL    string         `json:"baseUrl,omitempty"`
	AuthType   string         `json:"authType"`
	Auth       AuthConfig     `json:"auth"`
	Status     string         `json:"status"`
	SyncedAt   *time.Time     `json:"syncedAt"`
	ToolCounts map[string]int `json:"toolCounts,omitempty"`
	APIKeySet  bool           `json:"apiKeySet"`
	SyncError  *string        `json:"syncError"`
}

const listSQL = `SELECT s.id, s.prefix, s.kind, s.title, s.url, coalesce(s.base_url, ''), s.auth, s.status, s.synced_at, s.api_key IS NOT NULL, s.sync_error,
  count(t.name) FILTER (WHERE t.status = 'pending' AND NOT t.removed),
  count(t.name) FILTER (WHERE t.status = 'enabled' AND NOT t.removed),
  count(t.name) FILTER (WHERE t.status = 'disabled' AND NOT t.removed),
  count(t.name) FILTER (WHERE t.approved_hash IS NOT NULL AND t.approved_hash <> t.current_hash AND NOT t.removed),
  count(t.name) FILTER (WHERE t.unsupported IS NOT NULL AND NOT t.removed)
FROM platform.fed_server s LEFT JOIN platform.fed_tool t ON t.server_id = s.id`

func scanServerOut(r pgx.Row) (serverOut, error) {
	var o serverOut
	var auth []byte
	var p, e, d, ch, un int
	if err := r.Scan(&o.ID, &o.Prefix, &o.Kind, &o.Title, &o.URL, &o.BaseURL, &auth, &o.Status, &o.SyncedAt, &o.APIKeySet, &o.SyncError, &p, &e, &d, &ch, &un); err != nil {
		return o, err
	}
	if err := json.Unmarshal(auth, &o.Auth); err != nil {
		return o, err
	}
	o.AuthType = o.Auth.Type
	o.ToolCounts = map[string]int{"pending": p, "enabled": e, "disabled": d, "changed": ch, "unsupported": un}
	return o, nil
}

func (s *Service) list(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var out []serverOut
	err := s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, listSQL+` GROUP BY s.id ORDER BY s.prefix`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (serverOut, error) { return scanServerOut(r) })
		return err
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []serverOut{}
	}
	return &contract.Result{Value: map[string]any{"servers": out}}, nil
}

type toolOut struct {
	Name              string     `json:"name"`
	ToolKey           string     `json:"toolKey"`
	CapabilityID      string     `json:"capabilityId"`
	Status            string     `json:"status"`
	Changed           bool       `json:"changed"`
	Removed           bool       `json:"removed"`
	UnsupportedReason string     `json:"unsupportedReason,omitempty"`
	Kind              string     `json:"kind"`
	Risk              string     `json:"risk"`
	ApprovedDef       *ToolDef   `json:"approvedDef"`
	CurrentDef        ToolDef    `json:"currentDef"`
	ApprovedAt        *time.Time `json:"approvedAt"`
}

type idArgs struct {
	ID uuid.UUID `json:"id"`
}

func (s *Service) get(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in idArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var srv serverOut
	var tools []toolState
	err := s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		srv, err = scanServerOut(tx.QueryRow(ctx, listSQL+` WHERE s.id = $1 GROUP BY s.id`, in.ID))
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("外部服务")
		}
		if err != nil {
			return err
		}
		tools, err = loadTools(ctx, tx, in.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	outs := make([]toolOut, 0, len(tools))
	for _, t := range tools {
		eff := t.Current
		if t.Approved != nil {
			eff = *t.Approved
		}
		outs = append(outs, toolOut{Name: t.Name, ToolKey: t.Key, CapabilityID: CapabilityID(srv.Prefix, t.Key), Status: t.Status,
			Changed: t.ApprovedHash != "" && t.ApprovedHash != t.CurrentHash, Removed: t.Removed, UnsupportedReason: t.Unsupported,
			Kind: string(eff.Kind()), Risk: eff.Risk().String(), ApprovedDef: t.Approved, CurrentDef: t.Current, ApprovedAt: t.ApprovedAt})
	}
	return &contract.Result{Value: map[string]any{"server": srv, "tools": outs}}, nil
}

// ---- 管理 ----

type serverArgs struct {
	ID           uuid.UUID   `json:"id"`
	Prefix       string      `json:"prefix"`
	Kind         string      `json:"kind"`
	Title        *string     `json:"title"`
	URL          *string     `json:"url"`
	BaseURL      *string     `json:"baseUrl"`
	Auth         *AuthConfig `json:"auth"`
	ClientSecret *string     `json:"clientSecret"`
	APIKey       *string     `json:"apiKey"`
}

func validHTTPURL(field, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.Fragment != "" {
		return validation(field, reasonInvalid, field+" 必须是 http(s) 绝对地址")
	}
	return nil
}

func validAuth(a AuthConfig, kind string) error {
	oauthSet := a.AuthorizationEndpoint != "" || a.TokenEndpoint != "" || a.ClientID != "" || len(a.Scopes) > 0
	keySet := a.In != "" || a.Name != "" || a.Scheme != "" || a.Per != ""
	switch a.Type {
	case AuthNone:
		if oauthSet || keySet {
			return validation("auth", reasonInvalid, "auth.type 为 none 时不能给出其他字段")
		}
	case AuthOAuth2:
		if keySet {
			return validation("auth", reasonInvalid, "oauth2 不能给出 in、name、scheme、per")
		}
		if a.ClientID == "" {
			return validation("auth.clientId", reasonRequired, "oauth2 需要 clientId")
		}
		if err := validHTTPURL("auth.authorizationEndpoint", a.AuthorizationEndpoint); err != nil {
			return err
		}
		if err := validHTTPURL("auth.tokenEndpoint", a.TokenEndpoint); err != nil {
			return err
		}
	case AuthAPIKey:
		if oauthSet {
			return validation("auth", reasonInvalid, "apikey 不能给出 oauth2 的字段")
		}
		if a.Per != PerServer && a.Per != PerUser {
			return validation("auth.per", reasonInvalid, "auth.per 只能是 server 或 user")
		}
		if a.Name == "" || len(a.Name) > 100 {
			return validation("auth.name", reasonRequired, "apikey 需要 name（1–100 字符）")
		}
		switch a.In {
		case "header":
			if !headerNameRe.MatchString(a.Name) || reservedHeader(a.Name) {
				return validation("auth.name", reasonInvalid, "auth.name 不是可用的请求头名")
			}
			if strings.ContainsAny(a.Scheme, " \t\r\n") || len(a.Scheme) > 40 {
				return validation("auth.scheme", reasonInvalid, "auth.scheme 不合法")
			}
		case "query", "cookie":
			if kind == KindMCP {
				return validation("auth.in", reasonInvalid, "MCP 服务的 API key 只能放在请求头中")
			}
			if a.Scheme != "" {
				return validation("auth.scheme", reasonInvalid, "auth.scheme 只用于请求头")
			}
			if strings.ContainsAny(a.Name, " ;=,\t\r\n") {
				return validation("auth.name", reasonInvalid, "auth.name 不合法")
			}
		default:
			return validation("auth.in", reasonInvalid, "auth.in 只能是 header、query 或 cookie")
		}
	default:
		return validation("auth.type", reasonInvalid, "auth.type 只能是 none、oauth2 或 apikey")
	}
	return nil
}

func (s *Service) encryptAPIKey(key *string, auth AuthConfig) (*string, error) {
	if key == nil {
		return nil, nil
	}
	if auth.Type != AuthAPIKey || auth.Per != PerServer {
		return nil, validation("apiKey", reasonInvalid, "只有 auth.per 为 server 的 apikey 服务可以设置 apiKey")
	}
	enc, err := s.d.Cipher.Encrypt([]byte(*key))
	if err != nil {
		return nil, err
	}
	return &enc, nil
}

func (s *Service) encryptSecret(secret *string, auth AuthConfig) (*string, error) {
	if secret == nil {
		return nil, nil
	}
	if auth.Type != AuthOAuth2 {
		return nil, validation("clientSecret", reasonInvalid, "只有 oauth2 服务可以设置 clientSecret")
	}
	enc, err := s.d.Cipher.Encrypt([]byte(*secret))
	if err != nil {
		return nil, err
	}
	return &enc, nil
}

func (s *Service) register(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in serverArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if !ValidPrefix(in.Prefix) {
		return nil, validation("prefix", reasonInvalid, "prefix 只能是 2–16 位小写字母或数字，以字母开头")
	}
	if in.Kind != KindMCP && in.Kind != KindOpenAPI {
		return nil, validation("kind", reasonInvalid, "kind 只能是 mcp 或 openapi")
	}
	if in.Title == nil || *in.Title == "" {
		return nil, validation("title", reasonRequired, "title 必填")
	}
	if in.URL == nil {
		return nil, validation("url", reasonRequired, "url 必填")
	}
	if err := validHTTPURL("url", *in.URL); err != nil {
		return nil, err
	}
	if in.BaseURL != nil {
		if in.Kind != KindOpenAPI {
			return nil, validation("baseUrl", reasonInvalid, "只有 openapi 服务可以设置 baseUrl")
		}
		if err := validHTTPURL("baseUrl", *in.BaseURL); err != nil {
			return nil, err
		}
	}
	auth := AuthConfig{Type: AuthNone}
	if in.Auth != nil {
		auth = *in.Auth
	}
	if err := validAuth(auth, in.Kind); err != nil {
		return nil, err
	}
	secret, err := s.encryptSecret(in.ClientSecret, auth)
	if err != nil {
		return nil, err
	}
	apiKey, err := s.encryptAPIKey(in.APIKey, auth)
	if err != nil {
		return nil, err
	}
	authJSON, _ := json.Marshal(auth)
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		id := s.d.NewID()
		now := s.d.Now()
		if _, err := tx.Exec(ctx, `INSERT INTO platform.fed_server (id, prefix, kind, title, url, base_url, auth, client_secret, api_key, status, created_by, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'active', $10, $11, $11)`,
			id, in.Prefix, in.Kind, *in.Title, *in.URL, in.BaseURL, authJSON, secret, apiKey, c.Principal.UserID, now); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": id, "prefix": in.Prefix}}, nil
	})
}

func (s *Service) update(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in serverArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.URL != nil {
		if err := validHTTPURL("url", *in.URL); err != nil {
			return nil, err
		}
	}
	if in.BaseURL != nil {
		if err := validHTTPURL("baseUrl", *in.BaseURL); err != nil {
			return nil, err
		}
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		srv, err := loadServer(ctx, tx, in.ID, true)
		if err != nil {
			return nil, err
		}
		if in.BaseURL != nil && srv.Kind != KindOpenAPI {
			return nil, validation("baseUrl", reasonInvalid, "只有 openapi 服务可以设置 baseUrl")
		}
		auth := srv.Auth
		if in.Auth != nil {
			auth = *in.Auth
			if err := validAuth(auth, srv.Kind); err != nil {
				return nil, err
			}
		}
		secret := &srv.ClientSecret
		if srv.ClientSecret == "" || auth.Type != AuthOAuth2 {
			secret = nil
		}
		if in.ClientSecret != nil {
			if secret, err = s.encryptSecret(in.ClientSecret, auth); err != nil {
				return nil, err
			}
		}
		apiKey := &srv.APIKey
		if srv.APIKey == "" || auth.Type != AuthAPIKey || auth.Per != PerServer {
			apiKey = nil
		}
		if in.APIKey != nil {
			if apiKey, err = s.encryptAPIKey(in.APIKey, auth); err != nil {
				return nil, err
			}
		}
		reset := (in.URL != nil && *in.URL != srv.URL) || (in.BaseURL != nil && *in.BaseURL != srv.BaseURL)
		title, u, base := srv.Title, srv.URL, srv.BaseURL
		if in.Title != nil {
			title = *in.Title
		}
		if in.URL != nil {
			u = *in.URL
		}
		if in.BaseURL != nil {
			base = *in.BaseURL
		}
		var basePtr *string
		if base != "" {
			basePtr = &base
		}
		authJSON, _ := json.Marshal(auth)
		if _, err := tx.Exec(ctx, `UPDATE platform.fed_server SET title = $2, url = $3, base_url = $4, auth = $5, client_secret = $6, api_key = $7, updated_at = $8
WHERE id = $1`, srv.ID, title, u, basePtr, authJSON, secret, apiKey, s.d.Now()); err != nil {
			return nil, err
		}
		if reset {
			if _, err := tx.Exec(ctx, `UPDATE platform.fed_tool SET status = 'pending', approved_def = NULL, approved_hash = NULL,
  approved_by = NULL, approved_at = NULL, updated_at = $2 WHERE server_id = $1`, srv.ID, s.d.Now()); err != nil {
				return nil, err
			}
		}
		return &outcome{Value: map[string]any{"id": srv.ID, "resetApprovals": reset}, Changed: true}, nil
	})
}

func (s *Service) setStatus(status string) handler {
	return func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
		var in idArgs
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
			tag, err := tx.Exec(ctx, `UPDATE platform.fed_server SET status = $2, updated_at = $3 WHERE id = $1`, in.ID, status, s.d.Now())
			if err != nil {
				return nil, err
			}
			if tag.RowsAffected() == 0 {
				return nil, notFound("外部服务")
			}
			return &outcome{Value: map[string]any{"id": in.ID, "status": status}, Changed: true}, nil
		})
	}
}

func (s *Service) sync(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in idArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var srv serverRef
	if err := s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		srv, err = loadServer(ctx, tx, in.ID, false)
		return err
	}); err != nil {
		return nil, err
	}
	cred, err := s.credentialFor(ctx, c, srv)
	if err != nil {
		return nil, err
	}
	found, err := s.discover(ctx, srv, cred)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cur, err := loadServer(ctx, tx, in.ID, true)
		if err != nil {
			return nil, err
		}
		if cur.URL != srv.URL {
			e := contract.Errorf(contract.CodeConflict, "同步期间外部服务地址已被修改，请重试")
			e.Retryable = true
			return nil, e
		}
		cnt, changed, err := applySync(ctx, tx, cur, found, s.d.Now())
		if err != nil {
			return nil, err
		}
		// 定时同步沿用最近一次手工同步者的外部凭据（规格第 10.14.9 节）。
		if _, err := tx.Exec(ctx, `UPDATE platform.fed_server SET sync_user = $2, sync_error = NULL WHERE id = $1`, cur.ID, c.Principal.UserID); err != nil {
			return nil, err
		}
		return &outcome{Value: cnt, Changed: changed}, nil
	})
}

// discover 读取外部服务的工具定义。
func (s *Service) discover(ctx context.Context, srv serverRef, cred credential) ([]discovered, error) {
	if srv.Kind == KindOpenAPI {
		_, ops, err := fetchOpenAPI(ctx, s.d.HTTP, srv.URL, cred)
		if err != nil {
			return nil, externalError("读取 OpenAPI 文档失败", err)
		}
		return ops, nil
	}
	defs, err := listMCPTools(ctx, s.d.HTTP, srv.URL, cred)
	if err != nil {
		return nil, externalError("读取外部工具列表失败", err)
	}
	out := make([]discovered, len(defs))
	for i, d := range defs {
		out[i] = discovered{Def: d, Reason: unsupportedReason(d)}
	}
	return out, nil
}

// externalError 把外部通信错误映射为 unavailable（出站被拒时不可重试）。
func externalError(msg string, err error) *contract.Error {
	e := contract.Wrap(contract.CodeUnavailable, err, msg)
	var denied *outbound.DeniedError
	if errors.As(err, &denied) {
		e.Hint = denied.Error()
		return e
	}
	e.Retryable = true
	return e
}

type toolsArgs struct {
	ID    uuid.UUID `json:"id"`
	Tools []string  `json:"tools"`
}

func (s *Service) approve(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	return s.updateTools(ctx, c, true)
}

func (s *Service) disableTools(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	return s.updateTools(ctx, c, false)
}

func (s *Service) updateTools(ctx context.Context, c *contract.Call, approve bool) (*contract.Result, error) {
	var in toolsArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := loadServer(ctx, tx, in.ID, true); err != nil {
			return nil, err
		}
		tools, err := loadTools(ctx, tx, in.ID)
		if err != nil {
			return nil, err
		}
		for _, name := range in.Tools {
			i := slices.IndexFunc(tools, func(t toolState) bool { return t.Name == name })
			if i < 0 || tools[i].Removed {
				return nil, validation("tools", reasonNotFound, "工具 "+name+" 不存在")
			}
			if approve && tools[i].Unsupported != "" {
				return nil, validation("tools", reasonInvalid, "工具 "+name+" 不可批准："+tools[i].Unsupported)
			}
		}
		now := s.d.Now()
		for _, name := range in.Tools {
			var q string
			args := []any{in.ID, name, now}
			if approve {
				q = `UPDATE platform.fed_tool SET status = 'enabled', approved_def = current_def, approved_hash = current_hash,
  approved_by = $4, approved_at = $3, updated_at = $3 WHERE server_id = $1 AND name = $2`
				args = append(args, c.Principal.UserID)
			} else {
				q = `UPDATE platform.fed_tool SET status = 'disabled', updated_at = $3 WHERE server_id = $1 AND name = $2`
			}
			if _, err := tx.Exec(ctx, q, args...); err != nil {
				return nil, err
			}
		}
		return &outcome{Value: map[string]any{"updated": in.Tools}, Changed: true}, nil
	})
}
