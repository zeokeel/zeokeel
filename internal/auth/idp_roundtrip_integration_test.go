package auth

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// createIdPViaPlatform 经 platform.idp.create 保存 IdP（第 9.1.1 节：配置与 auth 共用同一份类型定义）。
func (e *env) createIdPViaPlatform(kind string, cfg map[string]any, secret string) uuid.UUID {
	e.t.Helper()
	svc, err := platform.New(platform.Deps{DB: e.db.Runtime, EncryptSecret: func(_, s string) (string, error) {
		return e.kr.Encrypt(testDEK, []byte(s))
	}})
	if err != nil {
		e.t.Fatal(err)
	}
	spec, ok := svc.Spec("platform.idp.create")
	if !ok {
		e.t.Fatal("缺少 platform.idp.create")
	}
	args, _ := json.Marshal(map[string]any{"kind": kind, "name": fmt.Sprintf("往返 %s %d", kind, seq.Add(1)), "config": cfg, "secret": secret})
	admin := &contract.Principal{UserID: uuid.MustParse(e.db.AdminUserID), ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI, AuthTime: time.Now()}
	res, err := spec.Handler(e.t.Context(), &contract.Call{CapabilityID: spec.ID, Principal: admin, Args: args, RequestID: uuid.NewString()})
	if err != nil {
		e.t.Fatalf("platform.idp.create: %v", err)
	}
	b, _ := json.Marshal(res.Value)
	var out struct {
		ID uuid.UUID `json:"id"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		e.t.Fatal(err)
	}
	return out.ID
}

func TestPlatformOIDCConfigRoundTrip(t *testing.T) {
	e, f := newOIDCEnv(t, true)
	idp := e.createIdPViaPlatform("oidc", map[string]any{
		"issuer": f.srv.URL, "clientId": f.clientID, "tokenAuthMethod": "client_secret_post",
		"claims": map[string]any{"subject": "unionid", "username": "nick"},
	}, f.clientSecret)
	union := fmt.Sprintf("UN-%d", seq.Add(1))
	r := e.oidcLogin(f, idp, map[string]any{"sub": "openid-x", "unionid": union, "nick": "rt" + union[3:]})
	if r.cookie(CookieName) == nil {
		t.Fatalf("经 platform 保存的 OIDC 配置登录失败: %+v", r)
	}
	e.identityUser(idp, union) // claims.subject 生效
}

func TestPlatformLDAPConfigRoundTrip(t *testing.T) {
	e := newEnv(t)
	f := newFakeLDAP(t)
	idp := e.createIdPViaPlatform("ldap", map[string]any{
		"url": f.url(), "allowInsecure": true, "bindDn": f.bindDN, "baseDn": "ou=people,dc=corp,dc=example",
		"attributes": map[string]any{"subject": "dn"},
	}, f.bindPass)
	uid := fmt.Sprintf("rtldap%d", seq.Add(1))
	dn := f.add(uid, "ldap-secret", nil)
	if r := e.ldapLogin(idp, uid, "ldap-secret"); r.cookie(CookieName) == nil {
		t.Fatalf("经 platform 保存的 LDAP 配置登录失败: %+v", r)
	}
	e.identityUser(idp, dn)
}
