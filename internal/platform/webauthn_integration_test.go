package platform

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// fakeWebAuthn 模拟 auth 的 WebAuthn 凭据存储（生产由 cmd/zeokeel 以 auth.Service 适配）。
type fakeWebAuthn struct {
	creds   map[uuid.UUID][]WebAuthnCredential
	deleted [][]byte
}

func (f *fakeWebAuthn) ListWebAuthnCredentials(_ context.Context, user uuid.UUID) ([]WebAuthnCredential, error) {
	return f.creds[user], nil
}

func (f *fakeWebAuthn) DeleteWebAuthnCredential(_ context.Context, user uuid.UUID, id []byte) error {
	for i, c := range f.creds[user] {
		if bytes.Equal(c.ID, id) {
			f.creds[user] = append(f.creds[user][:i], f.creds[user][i+1:]...)
			f.deleted = append(f.deleted, id)
			return nil
		}
	}
	return contract.Errorf(contract.CodeNotFound, "凭据不存在")
}

func TestWebAuthnSpecs(t *testing.T) {
	s, _ := New(Deps{DB: noDB{}})
	for _, id := range []string{"platform.auth.webauthn.list", "platform.auth.webauthn.delete"} {
		sp, ok := s.Spec(id)
		if !ok {
			t.Fatalf("缺少 %s", id)
		}
		if sp.Expose.MCP || !sp.Expose.UI || sp.Tier != contract.TierHidden {
			t.Fatalf("%s 应仅界面（第 10.12 节）", id)
		}
		if err := sp.Authorize(context.Background(), &contract.Principal{Channel: contract.ChannelMCP}, nil); contract.AsError(err).Code != contract.CodeNotFound {
			t.Fatalf("%s 非界面通道应视为不存在", id)
		}
	}
	del, _ := s.Spec("platform.auth.webauthn.delete")
	if del.Risk != contract.RiskMedium || del.Kind != contract.KindMutation || del.Confirm != contract.ConfirmNone {
		t.Fatalf("delete 为 medium mutation（第 10.13 节）: %+v", del)
	}
	if !slicesEqual(del.Scopes, []string{"platform:write"}) {
		t.Fatalf("自助类能力 scope 为 platform:write: %v", del.Scopes)
	}
}

// noDB 是不可用的连接池（只检查能力描述的单元测试）。
type noDB struct{}

func (noDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) {
	return nil, errors.New("无数据库")
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestWebAuthnListDelete(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	used := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	other := uuid.Must(uuid.NewV7())
	wa := &fakeWebAuthn{creds: map[uuid.UUID][]WebAuthnCredential{}}
	e := newTestEnv(t, func(d *Deps) { d.WebAuthn = wa })
	u := e.admin.UserID
	wa.creds[u] = []WebAuthnCredential{{ID: []byte{1, 2, 3}, Name: "YubiKey", CreatedAt: used, LastUsedAt: &used}, {ID: []byte{9}, Name: "", CreatedAt: used}}
	wa.creds[other] = []WebAuthnCredential{{ID: []byte{7}, Name: "别人的", CreatedAt: used}}

	// 审计条数按增量比较（共享部署中可重复运行）
	auditBefore := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.auth.webauthn.delete' AND user_id = $1`, u)
	out := e.mustInvoke(t, e.admin, "platform.auth.webauthn.list", nil)
	items := out["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("只列出本人的凭据: %v", items)
	}
	first := items[0].(map[string]any)
	if first["id"] != base64.StdEncoding.EncodeToString([]byte{1, 2, 3}) || first["name"] != "YubiKey" || first["lastUsedAt"] == nil {
		t.Fatalf("列表项: %v", first)
	}
	id := first["id"].(string)
	got := e.mustInvoke(t, e.admin, "platform.auth.webauthn.delete", map[string]any{"id": id})
	if got["id"] != id || got["deleted"] != true {
		t.Fatalf("delete 输出: %v", got)
	}
	if len(wa.deleted) != 1 || !bytes.Equal(wa.deleted[0], []byte{1, 2, 3}) {
		t.Fatalf("应删除本人的凭据: %v", wa.deleted)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.auth.webauthn.delete' AND user_id = $1`, u); n != auditBefore+1 {
		t.Fatalf("删除应写平台审计: %d → %d", auditBefore, n)
	}
	// 别人的凭据：按本人查找，不存在
	if _, err := e.invoke(t, e.admin, "platform.auth.webauthn.delete", map[string]any{"id": base64.StdEncoding.EncodeToString([]byte{7})}); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("不能删除他人的凭据: %v", err)
	}
	if _, err := e.invoke(t, e.admin, "platform.auth.webauthn.delete", map[string]any{"id": "!!不是 base64"}); contract.AsError(err).Code != contract.CodeInvalidInput && contract.AsError(err).Code != contract.CodeValidationFailed {
		t.Fatalf("非法 ID: %v", err)
	}
}

func TestWebAuthnUnavailable(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	if _, err := e.invoke(t, e.admin, "platform.auth.webauthn.list", nil); contract.AsError(err).Code != contract.CodeUnavailable {
		t.Fatalf("未注入时应为 unavailable: %v", err)
	}
}
