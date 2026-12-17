package bi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// CredentialStore 设置 BI 登录角色的密码（迁移器连接池；第 6.18 节 "密码"）。
type CredentialStore interface {
	// BILoginExists 报告 zeokeel_bi_<key> 是否存在（首次开启 BI 时创建）。
	BILoginExists(ctx context.Context, key string) (bool, error)
	// SetBILoginPassword 以 SCRAM 校验串执行 ALTER ROLE（明文不出现在 SQL 中）。
	SetBILoginPassword(ctx context.Context, key, password string) error
}

// PoolStore 是基于迁移器连接池的 CredentialStore（store.SetBILoginPassword）。
type PoolStore struct{ DB store.DBTX }

// BILoginExists 实现 CredentialStore。
func (s PoolStore) BILoginExists(ctx context.Context, key string) (bool, error) {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return false, err
	}
	var ok bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, n.BILogin).Scan(&ok); err != nil {
		return false, fmt.Errorf("查询 BI 登录角色: %w", err)
	}
	return ok, nil
}

// SetBILoginPassword 实现 CredentialStore。
func (s PoolStore) SetBILoginPassword(ctx context.Context, key, password string) error {
	return store.SetBILoginPassword(ctx, s.DB, key, password)
}

// CredentialDeps 是 <app>.bi.credentials.reset 的依赖（cmd/zeokeel 注入）。
type CredentialDeps struct {
	Store CredentialStore
	// Authorize 判定调用者是应用管理员（第 8.11 节：<app>.bi.credentials.reset 要求应用 admin）；为空时一律拒绝。
	Authorize func(ctx context.Context, p *contract.Principal, args json.RawMessage) error
	// Rand 默认 crypto/rand。
	Rand io.Reader
}

// Credentials 是重置结果：只在确认页显示一次，平台不保存明文。
type Credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Schema   string `json:"schema"`
}

// PasswordBytes 是随机密码的字节数（第 6.18 节）。
const PasswordBytes = 32

// CredentialsResetSpec 返回能力 <app>.bi.credentials.reset（第 6.18 节、第 10.4.2 节；mutation、high、human）。
func CredentialsResetSpec(key string, d CredentialDeps) contract.CapabilitySpec {
	authz := d.Authorize
	if authz == nil {
		authz = func(context.Context, *contract.Principal, json.RawMessage) error {
			return contract.Errorf(contract.CodeForbidden, "需要应用 %s 的管理员角色", key)
		}
	}
	rnd := d.Rand
	if rnd == nil {
		rnd = rand.Reader
	}
	return contract.CapabilitySpec{
		ID: key + ".bi.credentials.reset", Scope: contract.ScopeApp, App: key, Kind: contract.KindMutation, Verb: contract.VerbOther,
		Title: "重置 BI 登录密码",
		Description: "为 BI 登录角色 zeokeel_bi_<应用> 生成新的 32 字节随机密码，旧密码立即失效。新密码只在本次结果中显示一次，平台不保存明文。" +
			"BI 登录只能读取 app_<应用>_bi 中的视图（不做应用层的行级、字段级权限裁剪）。要求应用已开启 BI 视图。",
		Input: json.RawMessage(`{"type":"object","properties":{"idempotency_key":{"type":"string","minLength":1,"maxLength":128,` +
			`"description":"幂等键：相同键与相同参数的重复请求返回第一次的结果"}},"additionalProperties":false}`),
		Output: json.RawMessage(`{"type":"object","properties":{"username":{"type":"string","description":"PG 登录名"},` +
			`"password":{"type":"string","description":"新密码，只显示一次"},"schema":{"type":"string","description":"BI 视图所在 schema"}},` +
			`"required":["username","password","schema"]}`),
		Examples:    []contract.Example{{Title: "重置 BI 密码", Input: json.RawMessage(`{}`)}},
		Annotations: contract.Annotations{Destructive: true},
		Risk:        contract.RiskHigh, Confirm: contract.ConfirmHuman, Idempotent: true, Authorize: authz,
		Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic,
		SecretOutput: []string{"password"},
		Handler: func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			n, err := store.AppNamesFor(key)
			if err != nil {
				return nil, err
			}
			ok, err := d.Store.BILoginExists(ctx, key)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, contract.Errorf(contract.CodeInvalidInput, "应用 %s 未开启 BI 视图（Application.spec.bi.enabled）", key)
			}
			buf := make([]byte, PasswordBytes)
			if _, err := io.ReadFull(rnd, buf); err != nil {
				return nil, fmt.Errorf("生成随机密码: %w", err)
			}
			pw := base64.RawURLEncoding.EncodeToString(buf)
			if err := d.Store.SetBILoginPassword(ctx, key, pw); err != nil {
				return nil, err
			}
			return &contract.Result{Value: Credentials{Username: n.BILogin, Password: pw, Schema: n.BISchema}}, nil
		},
	}
}
