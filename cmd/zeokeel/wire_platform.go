package main

import (
	"context"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/auth"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/snapshot"
)

// 平台领域的补充接线：应用密钥（<app>.secret.*）、WebAuthn 凭据（platform.auth.webauthn.*）、/api/call 请求体上限。

// apiMaxBodyBytes 是 /api/call 的请求体上限：容纳 platform.app.import 的 content（≤ 10 MiB）及其 JSON 转义。
const apiMaxBodyBytes int64 = 16 << 20

// appSecretEncrypt 以平台 DEK（dek_platform_secrets，第 4.4 节）加密应用密钥；流程执行器以同一 Keyring 解密。
func appSecretEncrypt(k *crypto.Keyring) func(string) (string, error) {
	return func(plaintext string) (string, error) {
		if k == nil {
			return "", contract.Errorf(contract.CodeUnavailable, "密钥加密不可用")
		}
		return k.Encrypt(dekPlatformSecrets, []byte(plaintext))
	}
}

// platformAppSpecs 返回 platform 提供的应用级能力：<app>.secret.list / set / delete（第 4.6.2 节）。
func (w *wiring) platformAppSpecs(app string) []contract.CapabilitySpec {
	o := platform.AppSecretsOptions{Encrypt: appSecretEncrypt(w.keyring), Refs: snapshotSecretRefs{w}}
	if w.pools != nil {
		o.DB = w.pools.Runtime
	}
	return platform.NewAppSecrets(o).Specs(app)
}

// webAuthnBridge 把 auth.Service 的 WebAuthn 凭据列表与删除适配为 platform.WebAuthnStore（auth 晚于 platform 创建，延迟取用）。
type webAuthnBridge struct{ svc func() *auth.Service }

func (b webAuthnBridge) get() (*auth.Service, error) {
	if b.svc == nil || b.svc() == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "认证服务尚未就绪")
	}
	return b.svc(), nil
}

func (b webAuthnBridge) ListWebAuthnCredentials(ctx context.Context, user uuid.UUID) ([]platform.WebAuthnCredential, error) {
	s, err := b.get()
	if err != nil {
		return nil, err
	}
	creds, err := s.ListWebAuthnCredentials(ctx, user)
	if err != nil {
		return nil, err
	}
	return toPlatformWebAuthn(creds), nil
}

func (b webAuthnBridge) DeleteWebAuthnCredential(ctx context.Context, user uuid.UUID, id []byte) error {
	s, err := b.get()
	if err != nil {
		return err
	}
	return s.DeleteWebAuthnCredential(ctx, user, id)
}

func toPlatformWebAuthn(in []auth.WebAuthnCredential) []platform.WebAuthnCredential {
	out := make([]platform.WebAuthnCredential, 0, len(in))
	for _, c := range in {
		out = append(out, platform.WebAuthnCredential{ID: c.ID, Name: c.Name, CreatedAt: c.CreatedAt, LastUsedAt: c.LastUsedAt})
	}
	return out
}

// snapshotSecretRefs 按应用当前快照中的 DSL 查找密钥引用（<app>.secret.delete 被引用时 conflict）。
type snapshotSecretRefs struct{ w *wiring }

func (r snapshotSecretRefs) SecretReferences(_ context.Context, app, name string) ([]string, error) {
	if r.w == nil || r.w.snaps == nil {
		return nil, nil
	}
	s := r.w.snaps.Current(app)
	if s == nil {
		return nil, nil
	}
	a, err := snapshot.ArtifactOf[*dsl.App](s, schema.ArtifactDSL)
	if err != nil {
		return nil, nil // 快照中没有 DSL（尚未发布）
	}
	return secretRefsIn(a, name), nil
}

// secretRefsIn 返回 DSL 中引用密钥 name 的位置：Application.spec.webhooks[].secretRef、Connector.spec.auth.secretRef、
// Inbound.spec.auth.secretRef（ADR-081）。
func secretRefsIn(a *dsl.App, name string) []string {
	var out []string
	if a == nil {
		return out
	}
	if a.Application != nil {
		for _, wh := range a.Application.Spec.Webhooks {
			if wh.SecretRef == name {
				out = append(out, "Application.spec.webhooks["+wh.Name+"]")
			}
		}
	}
	for _, c := range a.Connectors {
		if c.Spec.Auth.SecretRef == name {
			out = append(out, "Connector "+c.Metadata.Name)
		}
	}
	for _, in := range a.Inbounds {
		if in.Spec.Auth.SecretRef == name {
			out = append(out, "Inbound "+in.Metadata.Name)
		}
	}
	return out
}

// keyringSealer 以平台 DEK（dek_platform_secrets）加密待确认记录中的一次性输入（registry.Sealer，第 10.1.1 节）。
type keyringSealer struct{ k *crypto.Keyring }

func (s keyringSealer) Seal(plaintext string) (string, error) {
	return s.k.Encrypt(dekPlatformSecrets, []byte(plaintext))
}

func (s keyringSealer) Open(ciphertext string) (string, error) {
	b, err := s.k.Decrypt(ciphertext)
	return string(b), err
}
