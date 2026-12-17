package auth

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	ber "github.com/go-asn1-ber/asn1-ber"
	"github.com/go-ldap/ldap/v3"
	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"
)

// fakeLDAP 是测试内的最小 LDAP 服务器：支持 Bind（简单认证）、Search（按过滤器中的等值条件匹配）、Unbind。
type fakeLDAP struct {
	t        *testing.T
	ln       net.Listener
	bindDN   string
	bindPass string

	mu       sync.Mutex
	entries  map[string]fakeEntry // dn → 条目
	searches []string             // 收到的过滤器
}

type fakeEntry struct {
	password string
	attrs    map[string][]string
}

func newFakeLDAP(t *testing.T) *fakeLDAP {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeLDAP{t: t, ln: ln, bindDN: "cn=svc,dc=corp,dc=example", bindPass: "svc-pass", entries: map[string]fakeEntry{}}
	go f.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return f
}

func (f *fakeLDAP) url() string { return "ldap://" + f.ln.Addr().String() }

func (f *fakeLDAP) add(uid, password string, attrs map[string][]string) string {
	dn := "uid=" + uid + ",ou=people,dc=corp,dc=example"
	a := map[string][]string{"uid": {uid}, "objectClass": {"person"}, "entryUUID": {uuid.NewString()}}
	for k, v := range attrs {
		a[k] = v
	}
	f.mu.Lock()
	f.entries[dn] = fakeEntry{password: password, attrs: a}
	f.mu.Unlock()
	return dn
}

func (f *fakeLDAP) serve() {
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		go f.handle(c)
	}
}

func ldapMsg(id int64, op *ber.Packet) *ber.Packet {
	env := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSequence, nil, "LDAPMessage")
	env.AppendChild(ber.NewInteger(ber.ClassUniversal, ber.TypePrimitive, ber.TagInteger, id, "id"))
	env.AppendChild(op)
	return env
}

func ldapResult(app ber.Tag, code int64) *ber.Packet {
	op := ber.Encode(ber.ClassApplication, ber.TypeConstructed, app, nil, "result")
	op.AppendChild(ber.NewInteger(ber.ClassUniversal, ber.TypePrimitive, ber.TagEnumerated, code, "code"))
	op.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, "", "matchedDN"))
	op.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, "", "diag"))
	return op
}

var filterTerm = regexp.MustCompile(`\(([A-Za-z]+)=([^()]*)\)`)

func unescapeFilter(v string) string {
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] == '\\' && i+2 < len(v) {
			if x, err := hex.DecodeString(v[i+1 : i+3]); err == nil {
				b.Write(x)
				i += 2
				continue
			}
		}
		b.WriteByte(v[i])
	}
	return b.String()
}

func (f *fakeLDAP) handle(c net.Conn) {
	defer c.Close()
	for {
		p, err := ber.ReadPacket(c)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return
			}
			return
		}
		id, _ := p.Children[0].Value.(int64)
		op := p.Children[1]
		var out []*ber.Packet
		switch op.Tag {
		case ldap.ApplicationBindRequest:
			dn, _ := op.Children[1].Value.(string)
			pass := op.Children[2].Data.String()
			code := int64(ldap.LDAPResultInvalidCredentials)
			f.mu.Lock()
			if dn == f.bindDN && pass == f.bindPass {
				code = ldap.LDAPResultSuccess
			} else if e, ok := f.entries[dn]; ok && pass != "" && pass == e.password {
				code = ldap.LDAPResultSuccess
			}
			f.mu.Unlock()
			out = append(out, ldapMsg(id, ldapResult(ldap.ApplicationBindResponse, code)))
		case ldap.ApplicationSearchRequest:
			filter, err := ldap.DecompileFilter(op.Children[6])
			if err != nil {
				out = append(out, ldapMsg(id, ldapResult(ldap.ApplicationSearchResultDone, ldap.LDAPResultProtocolError)))
				break
			}
			f.mu.Lock()
			f.searches = append(f.searches, filter)
			for dn, e := range f.entries {
				if !matchFilter(filter, dn, e) {
					continue
				}
				entry := ber.Encode(ber.ClassApplication, ber.TypeConstructed, ldap.ApplicationSearchResultEntry, nil, "entry")
				entry.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, dn, "dn"))
				attrs := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSequence, nil, "attrs")
				for k, vs := range e.attrs {
					a := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSequence, nil, "attr")
					a.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, k, "type"))
					set := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSet, nil, "vals")
					for _, v := range vs {
						set.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, v, "val"))
					}
					a.AppendChild(set)
					attrs.AppendChild(a)
				}
				entry.AppendChild(attrs)
				out = append(out, ldapMsg(id, entry))
			}
			f.mu.Unlock()
			out = append(out, ldapMsg(id, ldapResult(ldap.ApplicationSearchResultDone, ldap.LDAPResultSuccess)))
		case ldap.ApplicationUnbindRequest:
			return
		default:
			return
		}
		for _, o := range out {
			if _, err := c.Write(o.Bytes()); err != nil {
				return
			}
		}
	}
}

// matchFilter：过滤器中的全部等值条件都满足（大小写不敏感）；"*" 只匹配字面量星号（已转义）。
func matchFilter(filter, dn string, e fakeEntry) bool {
	terms := filterTerm.FindAllStringSubmatch(filter, -1)
	if len(terms) == 0 {
		return false
	}
	for _, m := range terms {
		attr, val := m[1], unescapeFilter(m[2])
		if strings.Contains(m[2], "*") {
			return false // 测试中不支持通配
		}
		found := false
		for k, vs := range e.attrs {
			if !strings.EqualFold(k, attr) {
				continue
			}
			for _, v := range vs {
				if strings.EqualFold(v, val) {
					found = true
				}
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// ---- 用例 ----

func (e *env) ldapIdP(f *fakeLDAP, extra map[string]any) uuid.UUID {
	cfg := map[string]any{"url": f.url(), "allowInsecure": true, "bindDn": f.bindDN, "baseDn": "ou=people,dc=corp,dc=example"}
	for k, v := range extra {
		cfg[k] = v
	}
	return e.newIdP("ldap", cfg, f.bindPass)
}

func (e *env) ldapLogin(idp uuid.UUID, username, password string) result {
	return e.do(http.MethodPost, "/auth/login", map[string]string{"idp": idp.String(), "username": username, "password": password})
}

func TestLDAPLogin(t *testing.T) {
	e := newEnv(t)
	f := newFakeLDAP(t)
	idp := e.ldapIdP(f, nil)
	uid := fmt.Sprintf("ldapuser%d", seq.Add(1))
	f.add(uid, "ldap-secret", map[string][]string{"mail": {uid + "@corp.example.com"}, "displayName": {"王五"}})
	subject := ""
	for _, en := range f.entries {
		if en.attrs["uid"][0] == uid {
			subject = en.attrs["entryUUID"][0]
		}
	}

	r := e.ldapLogin(idp, strings.ToUpper(uid), "ldap-secret")
	if r.status != 200 || r.body["status"] != "ok" || r.cookie(CookieName) == nil {
		t.Fatalf("LDAP 登录: %+v", r)
	}
	userID := e.identityUser(idp, subject)
	if n := e.queryInt(`SELECT count(*) FROM platform.users WHERE id = $1 AND username = $2 AND display_name = '王五' AND password_hash IS NULL`, userID, uid); n != 1 {
		t.Fatal("LDAP 首次登录应创建用户")
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.web_session WHERE id_hash = $1 AND auth_methods = '{pwd}'`, hashID(r.cookie(CookieName).Value)); n != 1 {
		t.Fatal("auth_methods 应为 [pwd]")
	}
	// 用户名在过滤器中被转义（防注入）
	if r := e.ldapLogin(idp, "*", "ldap-secret"); r.status != 401 {
		t.Fatalf("通配用户名: %+v", r)
	}
	if got := f.searches[len(f.searches)-1]; !strings.Contains(got, `\2a`) {
		t.Fatalf("用户名应转义: %s", got)
	}
	// 错误密码、空密码、不存在的用户：相同的 401
	for _, c := range []struct{ user, pass string }{{uid, "wrong"}, {uid, ""}, {"nosuchuser", "ldap-secret"}} {
		if r := e.ldapLogin(idp, c.user, c.pass); r.status != 401 || r.body["message"] != "用户名或密码错误" {
			t.Fatalf("%v: %+v", c, r)
		}
	}
	if n := e.queryInt(`SELECT count FROM platform.login_failure WHERE key = $1`, "user:"+uid); n != 2 {
		t.Fatalf("失败计入用户名计数: %d", n)
	}
	// 锁定（第 9.2.1 节）
	for range 3 {
		e.ldapLogin(idp, uid, "wrong")
	}
	if r := e.ldapLogin(idp, uid, "ldap-secret"); r.status != 401 {
		t.Fatalf("锁定期间应拒绝: %+v", r)
	}
	e.advance(16 * time.Minute)
	if r := e.ldapLogin(idp, uid, "ldap-secret"); r.status != 200 {
		t.Fatalf("锁定结束: %+v", r)
	}

	// 映射到的用户被停用
	e.exec(`UPDATE platform.users SET status = 'disabled' WHERE id = $1`, userID)
	if r := e.ldapLogin(idp, uid, "ldap-secret"); r.status != 401 {
		t.Fatalf("停用用户: %+v", r)
	}
	// 不存在的 IdP
	if r := e.ldapLogin(uuid.Must(uuid.NewV7()), uid, "ldap-secret"); r.status != 404 {
		t.Fatalf("不存在的 IdP: %+v", r)
	}
}

func TestLDAPMisconfigured(t *testing.T) {
	e := newEnv(t)
	f := newFakeLDAP(t)
	uid := fmt.Sprintf("ldapuser%d", seq.Add(1))
	f.add(uid, "ldap-secret", nil)
	// 服务账号密码错误
	wrong := e.newIdP("ldap", map[string]any{"url": f.url(), "allowInsecure": true, "bindDn": f.bindDN, "baseDn": "ou=people,dc=corp,dc=example"}, "bad")
	if r := e.ldapLogin(wrong, uid, "ldap-secret"); r.status != 503 {
		t.Fatalf("服务账号绑定失败应 503: %+v", r)
	}
	// 明文 ldap:// 未开启 start_tls 或 allow_insecure
	plain := e.newIdP("ldap", map[string]any{"url": f.url(), "bindDn": f.bindDN, "baseDn": "ou=people,dc=corp,dc=example"}, f.bindPass)
	if r := e.ldapLogin(plain, uid, "ldap-secret"); r.status != 503 {
		t.Fatalf("明文 LDAP 应拒绝: %+v", r)
	}
	// 服务器不可达
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	_ = ln.Close()
	down := e.newIdP("ldap", map[string]any{"url": "ldap://" + addr, "allowInsecure": true, "baseDn": "dc=x"}, "")
	if r := e.ldapLogin(down, uid, "ldap-secret"); r.status != 503 {
		t.Fatalf("服务器不可达应 503: %+v", r)
	}
	// 用户名不唯一
	f.add(uid+"b", "x", map[string][]string{"mail": {"dup@corp.example.com"}})
	f.add(uid+"c", "x", map[string][]string{"mail": {"dup@corp.example.com"}})
	byMail := e.ldapIdP(f, map[string]any{"userFilter": "(mail={username})"})
	if r := e.ldapLogin(byMail, "dup@corp.example.com", "x"); r.status != 401 {
		t.Fatalf("匹配多个条目应拒绝: %+v", r)
	}
}

func TestLDAPTOTPAndReauth(t *testing.T) {
	e := newEnv(t)
	f := newFakeLDAP(t)
	idp := e.ldapIdP(f, map[string]any{"attributes": map[string]any{"subject": "dn"}})
	uid := fmt.Sprintf("ldapuser%d", seq.Add(1))
	dn := f.add(uid, "ldap-secret", nil)
	r := e.ldapLogin(idp, uid, "ldap-secret")
	sess := r.cookie(CookieName)
	userID := e.identityUser(idp, dn)

	// LDAP 用户（无本地密码）用目录密码重新认证
	e.advance(6 * time.Minute)
	if r := e.do(http.MethodPost, "/auth/reauth", map[string]string{"password": "wrong"}, sess); r.status != 401 {
		t.Fatalf("错误目录密码: %+v", r)
	}
	if r := e.do(http.MethodPost, "/auth/reauth", map[string]string{"password": "ldap-secret"}, sess); r.status != 200 {
		t.Fatalf("目录密码重新认证: %+v", r)
	}
	p, _ := e.verify(sess, http.MethodGet)
	if e.svc.ReauthRequired(p) {
		t.Fatal("重新认证后应更新 auth_time")
	}

	// 启用 TOTP 的 LDAP 用户：第二步
	secret := e.enableTOTP(user{id: userID, username: uid})
	r = e.ldapLogin(idp, uid, "ldap-secret")
	if r.body["status"] != "mfa_required" || r.cookie(CookieName) != nil {
		t.Fatalf("应要求 TOTP: %+v", r)
	}
	code, _ := totp.GenerateCode(secret, e.clock())
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"code": code}, r.cookie(mfaCookieName)); r.status != 200 || r.cookie(CookieName) == nil {
		t.Fatalf("LDAP 用户的 TOTP 第二步: %+v", r)
	}
}
