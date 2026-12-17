package main

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/auth"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// 应用密钥用平台 DEK 加密；流程执行器以同一 Keyring 解密（workflow.Deps.Secrets = w.keyring，第 4.6.2 节）。
func TestAppSecretEncryptMatchesWorkflowDecrypt(t *testing.T) {
	k := testKeyring(t, dekPlatformSecrets)
	ct, err := appSecretEncrypt(k)("whsec-1")
	require.NoError(t, err)
	assert.Contains(t, ct, dekPlatformSecrets)
	pt, err := k.Decrypt(ct)
	require.NoError(t, err)
	assert.Equal(t, "whsec-1", string(pt))
}

func TestAppSecretSpecsWired(t *testing.T) {
	w := &wiring{}
	ids := map[string]bool{}
	for _, sp := range w.platformAppSpecs("crm") {
		ids[sp.ID] = true
	}
	assert.Equal(t, map[string]bool{"crm.secret.list": true, "crm.secret.set": true, "crm.secret.delete": true}, ids)
	set, err := registry.BuildAppSet(registry.AppCapabilities{App: "crm", SnapshotNo: 1, Specs: w.platformAppSpecs("crm")})
	require.NoError(t, err, "注册表应接受应用密钥能力")
	_, hasTool := set.ToolName("crm.secret.set")
	assert.False(t, hasTool, "仅界面的能力没有 MCP 工具名")
}

func TestWebAuthnBridgeUnavailableBeforeAuth(t *testing.T) {
	b := webAuthnBridge{svc: func() *auth.Service { return nil }}
	_, err := b.ListWebAuthnCredentials(context.Background(), uuid.New())
	assert.Equal(t, contract.CodeUnavailable, contract.AsError(err).Code)
	err = b.DeleteWebAuthnCredential(context.Background(), uuid.New(), []byte{1})
	assert.Equal(t, contract.CodeUnavailable, contract.AsError(err).Code)
}

func TestWebAuthnCredentialConversion(t *testing.T) {
	now := time.Now()
	got := toPlatformWebAuthn([]auth.WebAuthnCredential{{ID: []byte{1}, Name: "k", CreatedAt: now, LastUsedAt: &now}})
	assert.Equal(t, []platform.WebAuthnCredential{{ID: []byte{1}, Name: "k", CreatedAt: now, LastUsedAt: &now}}, got)
}

// /api/call 的请求体上限要容纳 10 MiB 的导出包文本（platform.app.import 的 content）及 JSON 转义。
func TestAPIBodyLimitFitsImportContent(t *testing.T) {
	assert.GreaterOrEqual(t, apiMaxBodyBytes, int64(platform.MaxImportContentBytes)*3/2)
}

func TestSecretRefsIn(t *testing.T) {
	a := &dsl.App{
		Application: &dsl.Application{Spec: dsl.ApplicationSpec{Webhooks: []dsl.Webhook{
			{Name: "erp_sync", SecretRef: "erp_key"}, {Name: "other", SecretRef: "x"}}}},
		Connectors: []*dsl.Connector{{Spec: dsl.ConnectorSpec{Auth: dsl.ConnectorAuth{Type: "bearer", SecretRef: "erp_key"}}}},
	}
	a.Connectors[0].Metadata.Name = "erp"
	a.Inbounds = []*dsl.Inbound{{Spec: dsl.InboundSpec{Auth: dsl.InboundAuthSpec{Type: "token", SecretRef: "erp_key"}}}}
	a.Inbounds[0].Metadata.Name = "erp_hook"
	assert.Equal(t, []string{"Application.spec.webhooks[erp_sync]", "Connector erp", "Inbound erp_hook"}, secretRefsIn(a, "erp_key"))
	assert.Empty(t, secretRefsIn(a, "none"))
	assert.Empty(t, secretRefsIn(nil, "erp_key"))
}

// 待确认记录中的一次性输入以 dek_platform_secrets 加密（registry.Sealer）。
func TestKeyringSealer(t *testing.T) {
	var s registry.Sealer = keyringSealer{testKeyring(t, dekPlatformSecrets)}
	ct, err := s.Seal(`"p@ss"`)
	require.NoError(t, err)
	assert.Contains(t, ct, dekPlatformSecrets)
	assert.NotContains(t, ct, "p@ss")
	pt, err := s.Open(ct)
	require.NoError(t, err)
	assert.Equal(t, `"p@ss"`, pt)
}

// platform 的确认页按 registry 的前缀识别加密保存的参数（platform 不能 import registry）。
func TestSealedPrefixShared(t *testing.T) {
	assert.Equal(t, registry.SealedPrefix, platform.SealedArgPrefix)
}
