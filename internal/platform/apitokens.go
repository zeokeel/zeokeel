package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 开放 API 的长期令牌（第 9.9 节，ADR-080）：个人访问令牌（zkp_，本人创建，scope 是本人当前有权的子集）
// 与服务账号密钥（zks_，平台管理员为 kind = service 的客户端创建）。只保存 sha256(完整令牌)；
// 校验在 oauth（VerifyBearer），吊销以 auth_revoked {client: "pat:<令牌 ID>"} 通知各实例清除缓存。

// 设置键（第 15.1.2 节）。
const (
	settingAPITokenEnabled        = "api_token.enabled"          // 布尔，默认 true
	settingAPITokenMaxDays        = "api_token.max_days"         // 个人令牌最长有效天数，默认 365
	settingAPITokenServiceMaxDays = "api_token.service_max_days" // 服务密钥最长有效天数，默认 730
	settingAPITokenAllowMCP       = "api_token.allow_mcp"        // 布尔，默认 true
)

const (
	defaultAPITokenMaxDays        = 365
	defaultAPITokenServiceMaxDays = 730
	// APITokenExpiryNoticeDays 是到期提醒的提前天数。
	APITokenExpiryNoticeDays = 7
)

// apiTokenRevokedClientPrefix 与 oauth.PATClientPrefix 相同：吊销通知中的 client 为 "pat:<令牌 ID>"。
const apiTokenRevokedClientPrefix = "pat:"

type apiTokenOut struct {
	ID            uuid.UUID  `json:"id"`
	Kind          string     `json:"kind"`
	UserID        uuid.UUID  `json:"userId"`
	ClientID      string     `json:"clientId,omitempty"`
	Name          string     `json:"name"`
	DisplayPrefix string     `json:"displayPrefix"`
	Scopes        []string   `json:"scopes"`
	ExpiresAt     time.Time  `json:"expiresAt"`
	LastUsedAt    *time.Time `json:"lastUsedAt"`
	LastUsedIP    *string    `json:"lastUsedIp"`
	RevokedAt     *time.Time `json:"revokedAt"`
	CreatedBy     uuid.UUID  `json:"createdBy"`
	CreatedAt     time.Time  `json:"createdAt"`
	Status        string     `json:"status"` // active | expired | revoked
	// Token 只在创建结果中出现一次，不保存到幂等行与审计。
	Token string `json:"token,omitempty"`
}

const apiTokenProps = `"id":{"type":"string","format":"uuid"},"kind":{"type":"string","enum":["personal","service"]},` +
	`"userId":{"type":"string","format":"uuid"},"clientId":{"type":"string"},"name":{"type":"string"},"displayPrefix":{"type":"string"},` +
	`"scopes":{"type":"array","items":{"type":"string"}},"expiresAt":` + dateTime + `,"lastUsedAt":` + nullDateStr + `,` +
	`"lastUsedIp":{"type":["string","null"]},"revokedAt":` + nullDateStr + `,"createdBy":{"type":"string","format":"uuid"},"createdAt":` + dateTime + `,` +
	`"status":{"type":"string","enum":["active","expired","revoked"]}`

var apiTokenSchema = outSchema(apiTokenProps, "id", "kind", "userId", "name", "displayPrefix", "scopes", "expiresAt", "status")

// apiTokenScopeS 是一个可申请的 scope（第 8.2 节）。
const apiTokenScopeS = `{"type":"string","pattern":"^(platform:(read|write|admin)|app:[a-z][a-z0-9]{1,23}:(read|write|admin))$"}`

func (s *Service) apiTokenSpecs() []contract.CapabilitySpec {
	list := querySpec("platform.token.list", "API 令牌列表",
		"列出访问令牌（不含令牌本身）。省略参数为本人的个人访问令牌；平台管理员可给出 userId（某人的个人令牌）或 clientId（某个服务账号的密钥）。",
		prop("userId", uuidType)+","+prop("clientId", `{"type":"string","minLength":1,"maxLength":2048}`)+","+
			prop("includeRevoked", `{"type":"boolean","default":true,"description":"为 false 时不含已吊销的"}`),
		outSchema(`"items":{"type":"array","items":`+apiTokenSchema+`}`, "items"), s.apiTokenList, ex("我的令牌", `{}`, ""))

	common := prop("name", `{"type":"string","minLength":1,"maxLength":100}`) + "," +
		prop("scopes", `{"type":"array","minItems":1,"maxItems":20,"uniqueItems":true,"items":`+apiTokenScopeS+`}`) + "," +
		prop("expiresInDays", `{"type":"integer","minimum":1,"maximum":3650,"description":"有效天数；不超过设置 api_token.max_days（个人，默认 365）或 api_token.service_max_days（服务账号，默认 730）"}`)
	createOut := outSchema(apiTokenProps+`,"token":{"type":"string"}`, "id", "kind", "name", "displayPrefix", "scopes", "expiresAt", "status", "token")
	create := mutationSpec("platform.token.create", "创建个人访问令牌",
		"为本人创建访问令牌（zkp_ 开头），外部系统以 Authorization: Bearer 调用 /api/call。scope 只能是本人当前有权的范围；"+
			"令牌只在本次结果中显示一次，平台只保存其哈希。",
		contract.RiskMedium, false, common, createOut, []string{"name", "scopes", "expiresInDays"}, s.apiTokenCreate,
		ex("只读平台信息的脚本令牌", `{"name":"报表脚本","scopes":["platform:read"],"expiresInDays":90}`, ""))
	create.SecretOutput = []string{"token"}
	uiOnly(&create) // 令牌不能用令牌创建

	svc := mutationSpec("platform.token.service.create", "创建服务账号密钥",
		"为服务账号（OAuth 客户端 kind = service）创建长期密钥（zks_ 开头），以服务用户的身份与权限调用。"+
			"密钥只在本次结果中显示一次；吊销该服务账号会同时使其全部密钥失效。",
		contract.RiskHigh, false, prop("clientId", `{"type":"string","minLength":1,"maxLength":2048}`)+","+common, createOut,
		[]string{"clientId", "name", "scopes", "expiresInDays"}, s.apiTokenServiceCreate,
		ex("ERP 同步密钥", `{"clientId":"`+exSvcClient+`","name":"生产环境","scopes":["app:crm:write"],"expiresInDays":365}`, ""))
	svc.SecretOutput = []string{"token"}
	uiOnly(&svc)

	revoke := mutationSpec("platform.token.revoke", "吊销访问令牌",
		"吊销本人的个人访问令牌；平台管理员可吊销任何令牌（含服务账号密钥）。吊销后 60 秒内在所有实例失效。",
		contract.RiskMedium, false, prop("id", uuidType), outSchema(`"id":{"type":"string","format":"uuid"},"revokedAt":`+dateTime, "id", "revokedAt"),
		[]string{"id"}, s.apiTokenRevoke, ex("吊销泄露的令牌", `{"id":"`+exAPIToken+`"}`, ""))
	revoke.Scopes = []string{"platform:write"}
	return []contract.CapabilitySpec{list, create, svc, revoke}
}

//go:embed apitokens.sql
var apiTokenSQLText string

var apiTokenSQL = parseNamedSQL(apiTokenSQLText)

func apiTokenQ(name string) string { return namedQ(apiTokenSQL, "apitokens.sql", name) }

func scanAPIToken(row pgx.Row, now time.Time) (*apiTokenOut, error) {
	var t apiTokenOut
	err := row.Scan(&t.ID, &t.Kind, &t.UserID, &t.ClientID, &t.Name, &t.DisplayPrefix, &t.Scopes, &t.ExpiresAt, &t.LastUsedAt, &t.LastUsedIP,
		&t.RevokedAt, &t.CreatedBy, &t.CreatedAt)
	switch {
	case t.RevokedAt != nil:
		t.Status = "revoked"
	case !t.ExpiresAt.After(now):
		t.Status = "expired"
	default:
		t.Status = "active"
	}
	if t.Scopes == nil {
		t.Scopes = []string{}
	}
	return &t, err
}

func (s *Service) apiTokenList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	in := struct {
		UserID         *uuid.UUID `json:"userId"`
		ClientID       string     `json:"clientId"`
		IncludeRevoked *bool      `json:"includeRevoked"`
	}{}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	q, arg := apiTokenQ("token_list_by_user"), any(me)
	if in.ClientID != "" {
		q, arg = apiTokenQ("token_list_by_client"), in.ClientID
	} else if in.UserID != nil {
		arg = *in.UserID
	}
	if in.ClientID != "" || (in.UserID != nil && *in.UserID != me) {
		if err := s.requirePlatformAdmin(ctx, me, "只能查看本人的令牌"); err != nil {
			return nil, err
		}
	}
	withRevoked := in.IncludeRevoked == nil || *in.IncludeRevoked
	items := []*apiTokenOut{}
	now := s.d.Now()
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, arg, withRevoked)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scanAPIToken(rows, now)
			if err != nil {
				return err
			}
			items = append(items, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

type apiTokenCreateIn struct {
	ClientID      string   `json:"clientId"`
	Name          string   `json:"name"`
	Scopes        []string `json:"scopes"`
	ExpiresInDays int      `json:"expiresInDays"`
}

func (s *Service) apiTokenCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in apiTokenCreateIn
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	if err := s.checkPersonalScopes(ctx, me, in.Scopes); err != nil {
		return nil, err
	}
	return s.createAPIToken(ctx, c, in, "personal", me, settingAPITokenMaxDays, defaultAPITokenMaxDays)
}

func (s *Service) apiTokenServiceCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in apiTokenCreateIn
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var kind, status string
	var svcUser *uuid.UUID
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, apiTokenQ("token_service_client"), in.ClientID).Scan(&kind, &status, &svcUser)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if kind != ClientKindService || svcUser == nil {
		return nil, validation("clientId", reasonInvalid, "只能为服务账号创建密钥")
	}
	if status != "active" {
		return nil, validation("clientId", reasonInvalid, "服务账号已吊销")
	}
	return s.createAPIToken(ctx, c, in, "service", *svcUser, settingAPITokenServiceMaxDays, defaultAPITokenServiceMaxDays)
}

// createAPIToken 生成令牌并写入（只存哈希），结果中的 token 只返回一次。
func (s *Service) createAPIToken(ctx context.Context, c *contract.Call, in apiTokenCreateIn, kind string, user uuid.UUID,
	maxKey string, maxDefault int) (*contract.Result, error) {
	var enabled = true
	maxDays := maxDefault
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		if err := readSetting(ctx, tx, settingAPITokenEnabled, &enabled); err != nil {
			return err
		}
		return readSetting(ctx, tx, maxKey, &maxDays)
	})
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, contract.Errorf(contract.CodeUnavailable, "平台已停用访问令牌")
	}
	if in.ExpiresInDays > maxDays {
		return nil, validation("expiresInDays", reasonInvalid, fmt.Sprintf("有效期不能超过 %d 天", maxDays))
	}
	id := s.d.NewID()
	prefix := crypto.APITokenPersonal
	if kind == "service" {
		prefix = crypto.APITokenService
	}
	token, hash, err := crypto.NewAPIToken(prefix, id)
	if err != nil {
		return nil, err
	}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		now := s.d.Now()
		exp := now.Add(time.Duration(in.ExpiresInDays) * 24 * time.Hour)
		if _, err := tx.Exec(ctx, apiTokenQ("token_insert"), id, kind, user, in.ClientID, strings.TrimSpace(in.Name), hash, token[:12],
			in.Scopes, exp, c.Principal.UserID, now); err != nil {
			return nil, fmt.Errorf("写入令牌: %w", err)
		}
		t, err := scanAPIToken(tx.QueryRow(ctx, apiTokenQ("token_get"), id), now)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: t, Ident: map[string]any{"id": id}, Summary: map[string]any{"id": id, "kind": kind, "scopes": in.Scopes, "expiresAt": exp}}, nil
	})
	if err != nil || res.Replayed {
		return res, err
	}
	res.Value.(*apiTokenOut).Token = token
	return res, nil
}

// checkPersonalScopes：个人访问令牌的 scope 只能是本人当前有权的子集（ADR-080）。
// platform:admin 需要平台管理员；app:<k>:read|write 需要在该应用有任一有效角色；app:<k>:admin 需要该应用的负责人、开发者或业务管理员（第 8.11 节）。
func (s *Service) checkPersonalScopes(ctx context.Context, user uuid.UUID, scopes []string) error {
	for _, sc := range scopes {
		parts := strings.Split(sc, ":")
		switch {
		case sc == "platform:read" || sc == "platform:write":
		case sc == "platform:admin":
			admin, err := s.isPlatformAdmin(ctx, user)
			if err != nil {
				return err
			}
			if !admin {
				return validation("scopes", reasonInvalid, "只有平台管理员可以申请 platform:admin")
			}
		case len(parts) == 3 && parts[0] == "app" && store.ValidateAppKey(parts[1]) == nil &&
			(parts[2] == "read" || parts[2] == "write" || parts[2] == "admin"):
			roles, err := s.appRoleIDs(ctx, parts[1], user)
			if errors.Is(err, ErrAppNotReady) || (err == nil && len(roles) == 0) {
				return validation("scopes", reasonInvalid, "你在应用 "+parts[1]+" 中没有角色，不能申请 "+sc)
			}
			if err != nil {
				return err
			}
			if b := (AppBuiltinRoles{}).with(roles); parts[2] == "admin" && !b.Owner && !b.Developer && !b.BizAdmin {
				return validation("scopes", reasonInvalid, "只有应用负责人、开发者或业务管理员可以申请 "+sc)
			}
		default:
			return validation("scopes", reasonInvalid, "scope "+sc+" 无效")
		}
	}
	return nil
}

func (s *Service) apiTokenRevoke(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	admin, err := s.isPlatformAdmin(ctx, me)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		now := s.d.Now()
		t, err := scanAPIToken(tx.QueryRow(ctx, apiTokenQ("token_get"), in.ID), now)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !admin && (t.Kind != "personal" || t.UserID != me)) {
			return nil, notFound("令牌") // 不泄露他人令牌是否存在
		}
		if err != nil {
			return nil, err
		}
		if t.RevokedAt != nil {
			return &outcome{Value: map[string]any{"id": in.ID, "revokedAt": *t.RevokedAt}}, nil
		}
		if _, err := tx.Exec(ctx, apiTokenQ("token_revoke"), in.ID, now, me); err != nil {
			return nil, fmt.Errorf("吊销令牌: %w", err)
		}
		if err := store.NotifyEvent(ctx, tx, store.Event{Type: store.EventAuthRevoked, Client: apiTokenRevokedClientPrefix + in.ID.String()}); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": in.ID, "revokedAt": now}}, nil
	})
}

// requirePlatformAdmin 在调用者不是平台管理员时返回 forbidden。
func (s *Service) requirePlatformAdmin(ctx context.Context, user uuid.UUID, msg string) error {
	admin, err := s.isPlatformAdmin(ctx, user)
	if err != nil {
		return err
	}
	if !admin {
		return contract.Errorf(contract.CodeForbidden, "%s", msg)
	}
	return nil
}

// readSetting 读取 JSON 设置到 v；未设置时保持 v 的默认值。
func readSetting(ctx context.Context, tx pgx.Tx, key string, v any) error {
	raw, err := store.GetSetting(ctx, tx, key)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, v) != nil {
		return nil // 类型不符按默认值处理（设置能力已校验类型）
	}
	return nil
}

// NotifyExpiringAPITokens 是每日维护任务 api_token.expiry_notice：为 6–7 天后到期的未吊销令牌给本人
// （服务密钥给创建者）发站内通知。窗口为一天，每日执行一次即每个令牌只提醒一次。
func (s *Service) NotifyExpiringAPITokens(ctx context.Context) error {
	now := s.d.Now()
	from := now.Add((APITokenExpiryNoticeDays - 1) * 24 * time.Hour)
	to := now.Add(APITokenExpiryNoticeDays * 24 * time.Hour)
	return store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession("api_token.expiry_notice")},
		func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, apiTokenQ("token_expiry_notice"), from, to, now)
			return err
		})
}
