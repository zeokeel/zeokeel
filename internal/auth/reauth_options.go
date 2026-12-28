package auth

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/platform"
)

// reauthIdP 是一个可用于重新认证的外部身份源（/auth/session 的 reauth.idps，ADR-089）。
type reauthIdP struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	URL  string `json:"url"`
}

// reauthOptions 列出当前用户可用的重新认证方式：password 为本地密码或目录（LDAP）密码；webauthn 为用户已注册
// 通行密钥（ADR-550）；idps 为用户有外部身份、
// 启用的 OIDC 身份源，以及开启扫码登录的企业微信 / 钉钉 / 飞书身份源（发起地址见第 9.2.4、9.2.5 节）。
func (s *Service) reauthOptions(ctx context.Context, u *userRow) (map[string]any, error) {
	idps := []reauthIdP{}
	password := u.pwHash != ""
	var passkey bool
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if !u.service {
			if err := tx.QueryRow(ctx, q("has_webauthn"), u.id).Scan(&passkey); err != nil {
				return err
			}
		}
		if !password && !u.service {
			if err := tx.QueryRow(ctx, q("user_has_ldap_identity"), u.id).Scan(&password); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, q("user_reauth_idps"), u.id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var it reauthIdP
			var cfg json.RawMessage
			if err := rows.Scan(&id, &it.Name, &it.Kind, &cfg); err != nil {
				return err
			}
			it.ID = id.String()
			switch {
			case it.Kind == IdPKindOIDC:
				it.URL = "/auth/oidc/" + it.ID + "/reauth"
			case platform.IsIMKind(it.Kind) && s.o.IM != nil:
				var c platform.IMConfig
				if json.Unmarshal(cfg, &c) != nil || !c.QR() {
					continue
				}
				it.URL = "/auth/im/" + it.ID + "/reauth"
			default:
				continue
			}
			idps = append(idps, it)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"password": password, "idps": idps, "webauthn": passkey}, nil
}
