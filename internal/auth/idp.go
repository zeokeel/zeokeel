package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// 身份提供方类型（platform.idp.kind，第 4.5.4 节）。
const (
	IdPKindOIDC = "oidc"
	IdPKindLDAP = "ldap"
)

// IdP 配置类型只在 platform 定义一份（第 9.1.1 节，JSON 字段 camelCase）：platform.idp.create / update 按它校验并保存，
// auth 按它解析，二者不会出现字段名不一致。
type (
	LinkRules      = platform.LinkRules
	ClaimMapping   = platform.OIDCClaims
	OIDCEndpoints  = platform.OIDCEndpoints
	OIDCConfig     = platform.OIDCConfig
	LDAPAttributes = platform.LDAPAttributes
	LDAPConfig     = platform.LDAPConfig
)

// idpRow 是 platform.idp 的一行（只读取启用的 IdP）。
type idpRow struct {
	id        uuid.UUID
	kind      string
	name      string
	config    json.RawMessage
	secretEnc string
}

func (r *idpRow) links() LinkRules {
	var l LinkRules
	_ = json.Unmarshal(r.config, &l)
	return l
}

// secret 解密 IdP 的密钥（OIDC 客户端密钥或 LDAP 绑定密码）；未设置时返回空串。
func (s *Service) idpSecret(r *idpRow) (string, error) {
	if r.secretEnc == "" {
		return "", nil
	}
	if s.o.Keyring == nil {
		return "", errors.New("未配置 Keyring，无法解密 IdP 密钥")
	}
	b, err := s.o.Keyring.Decrypt(r.secretEnc)
	if err != nil {
		return "", fmt.Errorf("解密 IdP 密钥: %w", err)
	}
	return string(b), nil
}

var errNoIdP = errors.New("身份提供方不存在或未启用")

// loadIdP 读取启用的 IdP；id 不是 UUID、不存在、未启用或类型不符时返回 errNoIdP。
func (s *Service) loadIdP(ctx context.Context, rawID, kind string) (*idpRow, error) {
	id, err := uuid.Parse(rawID)
	if err != nil {
		return nil, errNoIdP
	}
	var row *idpRow
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r := &idpRow{id: id}
		err := tx.QueryRow(ctx, q("get_idp"), id).Scan(&r.kind, &r.name, &r.config, &r.secretEnc)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		row = r
		return err
	})
	if err != nil {
		return nil, err
	}
	if row == nil || row.kind != kind {
		return nil, errNoIdP
	}
	return row, nil
}

// ValidateIdPConfig 校验 platform.idp.config（platform.idp.create / update 调用，第 4.5.4 节）。
func ValidateIdPConfig(kind string, config json.RawMessage) error {
	dec := func(v any) error {
		if err := json.Unmarshal(config, v); err != nil {
			return fmt.Errorf("IdP 配置不是合法 JSON: %w", err)
		}
		return nil
	}
	switch kind {
	case IdPKindOIDC:
		var c OIDCConfig
		if err := dec(&c); err != nil {
			return err
		}
		return c.Validate()
	case IdPKindLDAP:
		var c LDAPConfig
		if err := dec(&c); err != nil {
			return err
		}
		return c.Validate()
	}
	return fmt.Errorf("未知的 IdP 类型 %q", kind)
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// handleListIdPs：GET /auth/idps，登录页列出启用的身份提供方（只返回 id、名称、类型与登录入口，不返回配置）。
func (s *Service) handleListIdPs(w http.ResponseWriter, r *http.Request) {
	type item struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Kind     string `json:"kind"`
		LoginURL string `json:"loginUrl,omitempty"`
		// 以下只用于企业微信、钉钉、飞书（ADR-083 第 6 条）：在对应 IM 客户端（User-Agent 含 uaHint）内打开登录页时，
		// inApp 为 true 则自动跳转 inAppUrl 免登。
		InApp    bool   `json:"inApp,omitempty"`
		InAppURL string `json:"inAppUrl,omitempty"`
		UAHint   string `json:"uaHint,omitempty"`
	}
	items := []item{}
	password := true
	err := s.tx(r.Context(), func(ctx context.Context, tx pgx.Tx) error {
		// 账号密码登录开关（ADR-423）：关闭时登录页不显示账号密码表单
		on, err := platform.PasswordLoginOn(ctx, tx)
		if err != nil {
			return err
		}
		password = on
		rows, err := tx.Query(ctx, q("list_idps"))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var it item
			var id uuid.UUID
			var cfg json.RawMessage
			if err := rows.Scan(&id, &it.Name, &it.Kind, &cfg); err != nil {
				return err
			}
			it.ID = id.String()
			switch {
			case it.Kind == IdPKindOIDC:
				it.LoginURL = "/auth/oidc/" + it.ID + "/login"
			case platform.IsIMKind(it.Kind):
				var c platform.IMConfig
				// 扫码与客户端内免登都关闭 = 只用于通讯录 / 通知，登录页不列出（ADR-422）
				if json.Unmarshal(cfg, &c) != nil || !c.LoginEnabled() {
					continue
				}
				if c.QR() {
					it.LoginURL = "/auth/im/" + it.ID + "/login"
				}
				if c.InApp() {
					it.InApp, it.InAppURL = true, "/auth/im/"+it.ID+"/login?mode=inapp"
				}
				it.UAHint = imUAHint[it.Kind]
			}
			items = append(items, it)
		}
		return rows.Err()
	})
	if err != nil {
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "读取身份提供方失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "password": password})
}
