package platform

import (
	"context"
	"encoding/base64"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// WebAuthnCredential 是用户的一条 WebAuthn 凭据（不含公钥）。
type WebAuthnCredential struct {
	ID         []byte
	Name       string
	CreatedAt  time.Time
	LastUsedAt *time.Time
}

// WebAuthnStore 列出、删除用户本人的 WebAuthn 凭据（第 9.2.3 节）。由 cmd/zeokeel 以 auth.Service 的
// ListWebAuthnCredentials / DeleteWebAuthnCredential 适配注入（platform → auth 注入边）。
// Delete 在凭据不存在或不属于该用户时返回 contract.CodeNotFound。
type WebAuthnStore interface {
	ListWebAuthnCredentials(ctx context.Context, userID uuid.UUID) ([]WebAuthnCredential, error)
	DeleteWebAuthnCredential(ctx context.Context, userID uuid.UUID, id []byte) error
}

// webAuthnItem 是 platform.auth.webauthn.list 的一项（第 10.13 节：id 为凭据 ID 的标准 base64）。
type webAuthnItem struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
}

func (s *Service) webAuthnSpecs() []contract.CapabilitySpec {
	idS := `{"type":"string","minLength":1,"maxLength":1400,"description":"凭据 ID（标准 base64，取自 list）"}`
	item := outSchema(prop("id", `{"type":"string"}`)+","+prop("name", `{"type":"string"}`)+","+prop("createdAt", dateTime)+","+
		prop("lastUsedAt", nullDateStr), "id", "name", "createdAt")
	list := querySpec("platform.auth.webauthn.list", "我的安全密钥",
		"列出本人注册的 WebAuthn 安全密钥 / 通行密钥（名称、注册时间、最近使用时间）。注册在浏览器中进行。",
		"", outSchema(prop("items", `{"type":"array","items":`+item+`}`), "items"), s.webAuthnList, ex("列出安全密钥", `{}`, ""))
	uiOnly(&list)
	del := mutationSpec("platform.auth.webauthn.delete", "删除安全密钥", "删除本人的一个 WebAuthn 安全密钥 / 通行密钥，之后不能再用它登录。",
		contract.RiskMedium, true, prop("id", idS),
		outSchema(prop("id", `{"type":"string"}`)+","+prop("deleted", `{"type":"boolean"}`), "id", "deleted"), []string{"id"}, s.webAuthnDelete,
		ex("删除安全密钥", `{"id":"AQID"}`, ""))
	uiOnly(&del)
	del.Scopes = []string{"platform:write"}
	return []contract.CapabilitySpec{list, del}
}

func (s *Service) webAuthn() (WebAuthnStore, error) {
	if s.d.WebAuthn == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "WebAuthn 不可用")
	}
	return s.d.WebAuthn, nil
}

func (s *Service) webAuthnList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	wa, err := s.webAuthn()
	if err != nil {
		return nil, err
	}
	creds, err := wa.ListWebAuthnCredentials(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	items := make([]webAuthnItem, 0, len(creds))
	for _, x := range creds {
		items = append(items, webAuthnItem{ID: base64.StdEncoding.EncodeToString(x.ID), Name: x.Name, CreatedAt: x.CreatedAt, LastUsedAt: x.LastUsedAt})
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) webAuthnDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(in.ID)
	if err != nil || len(raw) == 0 {
		return nil, validation("id", reasonInvalid, "凭据 ID 不是有效的 base64")
	}
	wa, err := s.webAuthn()
	if err != nil {
		return nil, err
	}
	// 凭据在 auth 的事务中删除；本事务负责幂等与平台审计。删除失败（含 not_found）时本事务回滚。
	return s.mutate(ctx, c, func(ctx context.Context, _ pgx.Tx) (*outcome, error) {
		if err := wa.DeleteWebAuthnCredential(ctx, c.Principal.UserID, raw); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": in.ID, "deleted": true}}, nil
	})
}
