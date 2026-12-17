package platform

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ConsentView 是授权确认页显示的数据（platform.consent.get，第 9.3.6 节），字段与 oauth.ConsentView 一致。
type ConsentView struct {
	ID           string `json:"id"`
	ClientID     string `json:"clientId"`
	ClientKind   string `json:"clientKind"`
	ClientName   string `json:"clientName"`
	ClientDomain string `json:"clientDomain,omitempty"` // CIMD：client_id 的域名
	RedirectHost string `json:"redirectHost"`
	// LocalhostWarning：全部 redirect_uris 都是本机回调（第 9.3.3 节）。
	LocalhostWarning bool      `json:"localhostWarning"`
	Resource         string    `json:"resource"`
	App              string    `json:"app,omitempty"`
	Scopes           []string  `json:"scopes"`
	ExpiresAt        time.Time `json:"expiresAt,omitzero"`
}

// ConsentBackend 读取与决定 OAuth 授权请求（第 9.3.6 节）。由 cmd/zeokeel 以 oauth.Server 的
// ConsentRequest / DecideConsent 适配实现（platform → oauth 注入边）。授权请求不存在、已过期或不属于 p 时返回 not_found。
type ConsentBackend interface {
	ConsentRequest(ctx context.Context, p *contract.Principal, id string) (*ConsentView, error)
	// DecideConsent 记录同意或拒绝，返回浏览器应跳转的客户端回调地址。
	DecideConsent(ctx context.Context, p *contract.Principal, id string, approve bool) (redirectURL string, err error)
}

// 示例中的授权数据。
const (
	exConsentClient   = "https://agent.example.com/client.json"
	exConsentResource = "https://zeokeel.example.com/mcp/apps/crm"
)

func (s *Service) consentSpecs() []contract.CapabilitySpec {
	item := outSchema(`"clientId":{"type":"string"},"clientName":{"type":"string"},"clientKind":{"type":"string"},"resource":{"type":"string"},`+
		`"app":{"type":"string"},"scopes":{"type":"array","items":{"type":"string"}},"grantedAt":`+dateTime,
		"clientId", "clientName", "resource", "scopes", "grantedAt")
	list := querySpec("platform.consent.list", "我的授权", "列出本人授予 MCP 客户端（Agent）的访问授权：客户端、访问的端点与范围、授权时间。",
		"", outSchema(`"items":{"type":"array","items":`+item+`}`, "items"), s.consentList, ex("查看我的授权", `{}`, ""))

	key := prop("clientId", `{"type":"string","minLength":1,"maxLength":2048}`) + "," + prop("resource", `{"type":"string","minLength":1,"maxLength":2048}`)
	revoke := mutationSpec("platform.consent.revoke", "撤销授权",
		"撤销本人对某个客户端访问某个端点的授权，并吊销该客户端对该端点的全部刷新令牌；已签发的访问令牌最多 10 分钟内失效。",
		contract.RiskLow, true, key,
		outSchema(`"clientId":{"type":"string"},"resource":{"type":"string"},"revoked":{"type":"boolean"}`, "clientId", "resource", "revoked"),
		[]string{"clientId", "resource"}, s.consentRevoke,
		ex("撤销报表助手对 CRM 的授权", `{"clientId":"`+exConsentClient+`","resource":"`+exConsentResource+`"}`,
			`{"clientId":"`+exConsentClient+`","resource":"`+exConsentResource+`","revoked":true}`))
	revoke.Scopes = []string{"platform:write"} // 自助类（第 8.2 节）

	idIn := prop("id", uuidType)
	get := querySpec("platform.consent.get", "授权请求详情",
		"授权确认页加载 OAuth 授权请求：客户端名称与来源、请求的端点、scope。只有授权请求所属的浏览器会话用户本人可以读取。",
		idIn, outSchema(`"id":{"type":"string"},"clientId":{"type":"string"},"clientKind":{"type":"string"},"clientName":{"type":"string"},`+
			`"clientDomain":{"type":"string"},"redirectHost":{"type":"string"},"localhostWarning":{"type":"boolean"},"resource":{"type":"string"},`+
			`"app":{"type":"string"},"scopes":{"type":"array","items":{"type":"string"}},"expiresAt":`+dateTime,
			"id", "clientId", "clientName", "redirectHost", "localhostWarning", "resource", "scopes"),
		s.consentGet, ex("打开授权页", `{"id":"`+exConsentReq+`"}`, ""))
	get.Input = json.RawMessage(objSchema(idIn, "id"))
	uiOnly(&get)

	decide := mutationSpec("platform.consent.decide", "同意或拒绝授权",
		"本人在授权确认页上同意或拒绝 MCP 客户端的授权请求，返回浏览器应跳转的客户端回调地址。同意后同一客户端、同一端点、scope 不扩大时不再询问。",
		contract.RiskLow, false, idIn+","+prop("decision", `{"type":"string","enum":["approve","reject"]}`),
		outSchema(`"id":{"type":"string"},"decision":{"type":"string","enum":["approve","reject"]},"redirectUrl":{"type":"string"}`, "id", "decision"),
		[]string{"id", "decision"}, s.consentDecide,
		ex("同意授权", `{"id":"`+exConsentReq+`","decision":"approve"}`, ""),
		ex("拒绝授权", `{"id":"`+exConsentReq2+`","decision":"reject"}`, ""))
	decide.Annotations = contract.Annotations{}
	uiOnly(&decide)
	decide.Scopes = []string{"platform:write"}
	return []contract.CapabilitySpec{list, revoke, get, decide}
}

// appOfResource 从端点 URL（…/mcp/apps/<key>）取应用 key；平台端点为空。
func appOfResource(resource string) string {
	u, err := url.Parse(resource)
	if err != nil {
		return ""
	}
	rest, ok := strings.CutPrefix(u.Path, "/mcp/apps/")
	if !ok {
		return ""
	}
	app, _, _ := strings.Cut(rest, "/")
	return app
}

type consentItem struct {
	ClientID   string    `json:"clientId"`
	ClientName string    `json:"clientName"`
	ClientKind string    `json:"clientKind,omitempty"`
	Resource   string    `json:"resource"`
	App        string    `json:"app,omitempty"`
	Scopes     []string  `json:"scopes"`
	GrantedAt  time.Time `json:"grantedAt"`
}

func (s *Service) consentList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	items := []consentItem{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT oc.client_id, coalesce(cl.name, oc.client_id), coalesce(cl.kind, ''), oc.resource, oc.scopes, oc.granted_at
FROM platform.oauth_consent oc LEFT JOIN platform.oauth_client cl ON cl.id = oc.client_id
WHERE oc.user_id = $1 AND oc.revoked_at IS NULL ORDER BY oc.granted_at DESC, oc.client_id, oc.resource`, c.Principal.UserID)
		if err != nil {
			return err
		}
		var it consentItem
		_, err = pgx.ForEachRow(rows, []any{&it.ClientID, &it.ClientName, &it.ClientKind, &it.Resource, &it.Scopes, &it.GrantedAt}, func() error {
			x := it
			x.App = appOfResource(x.Resource)
			items = append(items, x)
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) consentRevoke(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ClientID string `json:"clientId"`
		Resource string `json:"resource"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if s.d.Revoker == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "令牌吊销服务未启用")
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		uid := c.Principal.UserID
		var one int
		err := tx.QueryRow(ctx, `SELECT 1 FROM platform.oauth_consent WHERE user_id = $1 AND client_id = $2 AND resource = $3 AND revoked_at IS NULL FOR UPDATE`,
			uid, in.ClientID, in.Resource).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("授权")
		}
		if err != nil {
			return nil, err
		}
		if err := s.d.Revoker.RevokeConsent(ctx, tx, uid.String(), in.ClientID, in.Resource, s.d.Now()); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"clientId": in.ClientID, "resource": in.Resource, "revoked": true}}, nil
	})
}

func (s *Service) consentBackend() (ConsentBackend, error) {
	if s.d.Consent == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "OAuth 授权服务未启用")
	}
	return s.d.Consent, nil
}

func (s *Service) consentGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	backend, err := s.consentBackend()
	if err != nil {
		return nil, err
	}
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	v, err := backend.ConsentRequest(ctx, c.Principal, id.String())
	if err != nil {
		return nil, err
	}
	return result(v), nil
}

func (s *Service) consentDecide(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	backend, err := s.consentBackend()
	if err != nil {
		return nil, err
	}
	var in struct {
		ID       string `json:"id"`
		Decision string `json:"decision"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	// 授权请求由 oauth 在自己的事务中处理（删除请求、写 oauth_consent、签发授权码）；本事务负责幂等与审计。
	// 回调地址含授权码，只返回给本次调用，不写入幂等行与审计。
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		target, err := backend.DecideConsent(ctx, c.Principal, in.ID, in.Decision == "approve")
		if err != nil {
			return nil, err
		}
		ident := map[string]any{"id": in.ID, "decision": in.Decision}
		return &outcome{Value: map[string]any{"id": in.ID, "decision": in.Decision, "redirectUrl": target}, Ident: ident}, nil
	})
}
