package auth

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
)

// imFake 是企业微信、钉钉、飞书的协议 fake（ADR-083）；code 到用户的映射由用例登记。全部为测试假值。
type imFake struct {
	srv   *httptest.Server
	users map[string]map[string]any // code → 用户
}

func newIMFake(t *testing.T) *imFake {
	f := &imFake{users: map[string]map[string]any{}}
	mux := http.NewServeMux()
	// 企业微信
	mux.HandleFunc("GET /cgi-bin/gettoken", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("corpsecret") != "fake-app-secret" {
			writeTestJSON(w, map[string]any{"errcode": 40001, "errmsg": "invalid credential"})
			return
		}
		writeTestJSON(w, map[string]any{"errcode": 0, "access_token": "WTOK", "expires_in": 7200})
	})
	mux.HandleFunc("GET /cgi-bin/auth/getuserinfo", func(w http.ResponseWriter, r *http.Request) {
		u, ok := f.users[r.URL.Query().Get("code")]
		if !ok {
			writeTestJSON(w, map[string]any{"errcode": 40029, "errmsg": "invalid code"})
			return
		}
		writeTestJSON(w, u)
	})
	// 钉钉
	mux.HandleFunc("POST /v1.0/oauth2/accessToken", func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, map[string]any{"accessToken": "DAPP", "expireIn": 7200})
	})
	mux.HandleFunc("POST /v1.0/oauth2/userAccessToken", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if _, ok := f.users[in["code"]]; !ok {
			w.WriteHeader(400)
			writeTestJSON(w, map[string]any{"code": "invalidAuthCode", "message": "授权码无效"})
			return
		}
		writeTestJSON(w, map[string]any{"accessToken": "DU-" + in["code"], "expireIn": 7200})
	})
	mux.HandleFunc("GET /v1.0/contact/users/me", func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, f.users[strings.TrimPrefix(r.Header.Get("x-acs-dingtalk-access-token"), "DU-")])
	})
	mux.HandleFunc("POST /topapi/user/getbyunionid", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		for _, u := range f.users {
			if u["unionId"] == in["unionid"] && u["userid"] != nil {
				writeTestJSON(w, map[string]any{"errcode": 0, "result": map[string]any{"userid": u["userid"]}})
				return
			}
		}
		writeTestJSON(w, map[string]any{"errcode": 60121, "errmsg": "找不到该用户"})
	})
	// 飞书
	mux.HandleFunc("POST /open-apis/authen/v2/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if _, ok := f.users[in["code"]]; !ok || !strings.HasSuffix(in["redirect_uri"], "/callback") {
			writeTestJSON(w, map[string]any{"code": 20003, "error": "invalid_grant"})
			return
		}
		writeTestJSON(w, map[string]any{"code": 0, "access_token": "FU-" + in["code"], "expires_in": 7200})
	})
	mux.HandleFunc("GET /open-apis/authen/v1/user_info", func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, map[string]any{"code": 0, "data": f.users[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer FU-")]})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func newIMEnv(t *testing.T) (*env, *imFake) {
	f := newIMFake(t)
	e := newEnv(t, func(o *Options) {
		ob, err := outbound.New(outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		c := imapi.New(ob)
		c.SetBaseURLs(f.srv.URL)
		o.IM = c
	})
	return e, f
}

func (e *env) imStart(idp uuid.UUID, path string, cookies ...*http.Cookie) (*url.URL, *http.Cookie) {
	e.t.Helper()
	r := e.do(http.MethodGet, "/auth/im/"+idp.String()+"/"+path, nil, cookies...)
	if r.status != http.StatusFound {
		e.t.Fatalf("发起 IM 登录应 302: %+v", r)
	}
	u, _ := url.Parse(r.header.Get("Location"))
	c := r.cookie(imCookieName)
	if c == nil || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
		e.t.Fatalf("缺少或属性错误的 IM 状态 Cookie: %+v", c)
	}
	return u, c
}

func (e *env) imCallback(idp uuid.UUID, query string, cookies ...*http.Cookie) result {
	e.t.Helper()
	return e.do(http.MethodGet, "/auth/im/"+idp.String()+"/callback?"+query, nil, cookies...)
}

func (e *env) imLogin(idp uuid.UUID, code string) result {
	e.t.Helper()
	u, c := e.imStart(idp, "login?returnTo=/apps/crm")
	return e.imCallback(idp, "code="+code+"&state="+u.Query().Get("state"), c)
}

func TestIMWeComLogin(t *testing.T) {
	e, f := newIMEnv(t)
	idp := e.newIdP("wecom", map[string]any{"clientId": "ww-corp", "agentId": "1000002"}, `{"app":"fake-app-secret"}`)
	uid := fmt.Sprintf("WeUser%d", seq.Add(1))
	f.users["member-"+uid] = map[string]any{"errcode": 0, "userid": uid}
	f.users["outsider-"+uid] = map[string]any{"errcode": 0, "openid": "oXYZ"}

	// 扫码：wwlogin；客户端内：网页授权（snsapi_base）
	u, c := e.imStart(idp, "login?mode=qr&returnTo=/apps/crm")
	if u.Host != "login.work.weixin.qq.com" || u.Query().Get("appid") != "ww-corp" || u.Query().Get("agentid") != "1000002" ||
		u.Query().Get("redirect_uri") != site+"/auth/im/"+idp.String()+"/callback" || u.Query().Get("state") == "" {
		t.Fatalf("扫码地址: %s", u)
	}
	if in, _ := e.imStart(idp, "login?mode=inapp"); in.Host != "open.weixin.qq.com" || in.Query().Get("scope") != "snsapi_base" {
		t.Fatalf("客户端内免登地址: %s", in)
	}
	r := e.imCallback(idp, "code=member-"+uid+"&state="+u.Query().Get("state"), c)
	if r.status != http.StatusFound || r.header.Get("Location") != "/apps/crm" || r.cookie(CookieName) == nil {
		t.Fatalf("回调: %+v", r)
	}
	if cc := r.cookie(imCookieName); cc == nil || cc.MaxAge >= 0 {
		t.Fatal("回调后应清除状态 Cookie")
	}
	user := e.identityUser(idp, uid)
	if e.queryInt(`SELECT count(*) FROM platform.user_identity WHERE idp_id = $1 AND subject = $2 AND im_user_id = $2`, idp, uid) != 1 {
		t.Fatal("subject = userid，并写入 im_user_id")
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.web_session WHERE id_hash = $1 AND auth_methods = '{im}' AND user_id = $2`,
		hashID(r.cookie(CookieName).Value), user); n != 1 {
		t.Fatal("auth_methods 应为 [im]")
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.users WHERE id = $1 AND username = lower($2)`, user, uid); n != 1 {
		t.Fatal("自动创建的用户名取 userid 小写")
	}
	// 非企业成员、code 失效、state 不匹配
	if got := loginError(e.imLogin(idp, "outsider-"+uid)); got != "not_allowed" {
		t.Fatalf("非企业成员: %s", got)
	}
	if got := loginError(e.imLogin(idp, "expired")); got != "im_failed" {
		t.Fatalf("code 失效: %s", got)
	}
	u, c = e.imStart(idp, "login")
	if got := loginError(e.imCallback(idp, "code=member-"+uid+"&state=wrong", c)); got != "im_failed" {
		t.Fatalf("state 不匹配: %s", got)
	}
	if got := loginError(e.imCallback(idp, "code=member-"+uid+"&state="+u.Query().Get("state"))); got != "im_failed" {
		t.Fatalf("缺少状态 Cookie: %s", got)
	}
	if got := loginError(e.imCallback(idp, "error=access_denied&state="+u.Query().Get("state"), c)); got != "access_denied" {
		t.Fatalf("用户拒绝: %s", got)
	}
}

// 组织同步先建立了身份（subject = userid）：登录映射到同一用户（ADR-083 第 4 条）。
func TestIMLoginMatchesSyncedIdentity(t *testing.T) {
	e, f := newIMEnv(t)
	idp := e.newIdP("wecom", map[string]any{"clientId": "ww-corp", "agentId": "1000002"}, `{"app":"fake-app-secret"}`)
	synced := e.newUser()
	uid := fmt.Sprintf("Synced%d", seq.Add(1))
	e.exec(`INSERT INTO platform.user_identity (idp_id, subject, user_id) VALUES ($1, $2, $3)`, idp, uid, synced.id)
	f.users["c-"+uid] = map[string]any{"errcode": 0, "userid": uid}
	r := e.imLogin(idp, "c-"+uid)
	p, err := e.verify(r.cookie(CookieName), http.MethodGet)
	if err != nil || p.UserID != synced.id {
		t.Fatalf("应映射到同步建立的用户: %v %+v", err, p)
	}
}

func TestIMDingTalkAndFeishuLogin(t *testing.T) {
	e, f := newIMEnv(t)
	n := seq.Add(1)
	ding := e.newIdP("dingtalk", map[string]any{"clientId": "ding-key"}, "fake-app-secret")
	union := fmt.Sprintf("UNION%d", n)
	f.users[fmt.Sprintf("auth-%d", n)] = map[string]any{"unionId": union, "nick": "李四", "email": "ls@example.com", "userid": fmt.Sprintf("ls%d", n)}
	u, c := e.imStart(ding, "login")
	if u.Host != "login.dingtalk.com" || u.Query().Get("client_id") != "ding-key" {
		t.Fatalf("钉钉授权地址: %s", u)
	}
	// 钉钉回调参数为 authCode
	r := e.imCallback(ding, fmt.Sprintf("authCode=auth-%d&state=%s", n, u.Query().Get("state")), c)
	if r.cookie(CookieName) == nil {
		t.Fatalf("钉钉登录: %+v %s", r, r.header.Get("Location"))
	}
	if e.queryInt(`SELECT count(*) FROM platform.user_identity i JOIN platform.users u ON u.id = i.user_id
 WHERE i.idp_id = $1 AND i.subject = $2 AND i.im_user_id = $3 AND u.display_name = '李四' AND u.email IS NULL`, ding, union, fmt.Sprintf("ls%d", n)) != 1 {
		t.Fatal("钉钉：subject = unionId，im_user_id = userid；email 默认视为未验证")
	}
	// 不在企业通讯录中（getbyunionid 找不到）：不能登录
	f.users[fmt.Sprintf("auth-x%d", n)] = map[string]any{"unionId": "OUTSIDER", "nick": "外人"}
	if got := loginError(e.imLogin(ding, fmt.Sprintf("auth-x%d", n))); got != "not_allowed" {
		t.Fatalf("非企业成员: %s", got)
	}

	fs := e.newIdP("feishu", map[string]any{"clientId": "cli_fake", "domain": "feishu", "emailVerified": true}, `{"app":"fake-app-secret"}`)
	fsUser := fmt.Sprintf("fsuser%d", n)
	f.users["fs-"+fsUser] = map[string]any{"user_id": fsUser, "union_id": "on_" + fsUser, "open_id": "ou_" + fsUser, "name": "王五",
		"enterprise_email": fsUser + "@corp.example.com"}
	u, _ = e.imStart(fs, "login")
	if u.Host != "accounts.feishu.cn" || u.Query().Get("client_id") != "cli_fake" {
		t.Fatalf("飞书授权地址: %s", u)
	}
	r = e.imLogin(fs, "fs-"+fsUser)
	if r.cookie(CookieName) == nil {
		t.Fatalf("飞书登录: %s", r.header.Get("Location"))
	}
	if e.queryInt(`SELECT count(*) FROM platform.user_identity i JOIN platform.users u ON u.id = i.user_id
 WHERE i.idp_id = $1 AND i.subject = $2 AND i.im_user_id = $2 AND lower(u.email) = $3`, fs, fsUser, fsUser+"@corp.example.com") != 1 {
		t.Fatal("飞书：subject 默认 user_id；emailVerified 时写入 email")
	}
}

func TestIMReauth(t *testing.T) {
	e, f := newIMEnv(t)
	idp := e.newIdP("wecom", map[string]any{"clientId": "ww-corp", "agentId": "1000002"}, `{"app":"fake-app-secret"}`)
	uid := fmt.Sprintf("Re%d", seq.Add(1))
	f.users["me-"+uid] = map[string]any{"errcode": 0, "userid": uid}
	f.users["other-"+uid] = map[string]any{"errcode": 0, "userid": "Other" + uid}
	sess := e.imLogin(idp, "me-"+uid).cookie(CookieName)

	u, c := e.imStart(idp, "reauth?returnTo=/settings", sess)
	if u.Host != "login.work.weixin.qq.com" {
		t.Fatalf("重新认证以扫码方式授权: %s", u)
	}
	r := e.imCallback(idp, "code=other-"+uid+"&state="+u.Query().Get("state"), c, sess)
	if loc, _ := url.Parse(r.header.Get("Location")); loc.Path != "/settings" || loc.Query().Get("reauth_error") != "mismatch" {
		t.Fatalf("subject 不一致: %s", r.header.Get("Location"))
	}
	e.advance(2 * time.Minute)
	u, c = e.imStart(idp, "reauth?returnTo=/settings", sess)
	r = e.imCallback(idp, "code=me-"+uid+"&state="+u.Query().Get("state"), c, sess)
	if r.header.Get("Location") != "/settings" {
		t.Fatalf("重新认证: %s", r.header.Get("Location"))
	}
	p, _ := e.verify(sess, http.MethodGet)
	if !p.AuthTime.Equal(e.clock()) {
		t.Fatalf("重新认证应更新 auth_time: %v", p.AuthTime)
	}
	// 不是经该 IdP 登录的用户不能发起
	local := e.newUser()
	other := e.login(local, local.password).cookie(CookieName)
	if r := e.do(http.MethodGet, "/auth/im/"+idp.String()+"/reauth", nil, other); r.status != http.StatusForbidden {
		t.Fatalf("非 IM 用户发起重新认证应 403: %d", r.status)
	}
}

func TestIMListIdPsAndModes(t *testing.T) {
	e, _ := newIMEnv(t)
	we := e.newIdP("wecom", map[string]any{"clientId": "ww-corp", "agentId": "1000002"}, `{"app":"fake-app-secret"}`)
	fs := e.newIdP("feishu", map[string]any{"clientId": "cli_fake", "qrLogin": false}, `{"app":"fake-app-secret"}`)
	r := e.do(http.MethodGet, "/auth/idps", nil)
	got := map[string]map[string]any{}
	for _, it := range r.body["items"].([]any) {
		m := it.(map[string]any)
		got[m["id"].(string)] = m
	}
	w := got[we.String()]
	if w["kind"] != "wecom" || w["loginUrl"] != "/auth/im/"+we.String()+"/login" || w["inApp"] != true ||
		w["inAppUrl"] != "/auth/im/"+we.String()+"/login?mode=inapp" || w["uaHint"] != "wxwork" {
		t.Fatalf("企业微信: %v", w)
	}
	x := got[fs.String()]
	if x["uaHint"] != "lark" || x["loginUrl"] != nil || x["inApp"] != true {
		t.Fatalf("飞书（关闭扫码）: %v", x)
	}
	if r := e.do(http.MethodGet, "/auth/im/"+fs.String()+"/login?mode=qr", nil); r.status != http.StatusForbidden {
		t.Fatalf("关闭扫码后发起扫码应 403: %d", r.status)
	}
	// ADR-422：扫码与客户端内免登都关闭 = 只用于通讯录 / 通知，登录页不列出
	dt := e.newIdP("dingtalk", map[string]any{"clientId": "ding-nologin", "qrLogin": false, "inAppLogin": false}, `{"app":"fake-app-secret"}`)
	r = e.do(http.MethodGet, "/auth/idps", nil)
	for _, it := range r.body["items"].([]any) {
		if it.(map[string]any)["id"] == dt.String() {
			t.Fatalf("不用于登录的身份源不应出现在登录页: %v", it)
		}
	}
	if r := e.do(http.MethodGet, "/auth/im/"+uuid.NewString()+"/login", nil); r.status != http.StatusNotFound {
		t.Fatalf("不存在的 IdP 应 404: %d", r.status)
	}
	// OIDC 类型不能走 IM 端点
	oidc := e.newIdP("oidc", map[string]any{"issuer": "https://idp.example.com", "clientId": "c"}, "s")
	if r := e.do(http.MethodGet, "/auth/im/"+oidc.String()+"/login", nil); r.status != http.StatusNotFound {
		t.Fatalf("OIDC 类型走 IM 端点应 404: %d", r.status)
	}
}

// 重新认证方式（ADR-089）：/auth/session 列出当前用户可用的重新认证方式——本地或目录密码，以及有外部身份、启用的
// OIDC 与企业微信 / 钉钉 / 飞书（扫码）身份源；界面据此提供 "用 xx 重新验证"，而不只是密码。
func TestSessionReauthOptions(t *testing.T) {
	e, f := newIMEnv(t)
	idp := e.newIdP("wecom", map[string]any{"clientId": "ww-corp", "agentId": "1000002"}, `{"app":"fake-app-secret"}`)
	e.newIdP("feishu", map[string]any{"clientId": "cli_x"}, `{"app":"fake-app-secret"}`) // 没有外部身份：不列出
	uid := fmt.Sprintf("Ro%d", seq.Add(1))
	f.users["me-"+uid] = map[string]any{"errcode": 0, "userid": uid}
	sess := e.imLogin(idp, "me-"+uid).cookie(CookieName)

	r := e.do(http.MethodGet, "/auth/session", nil, sess)
	opts, _ := r.body["reauth"].(map[string]any)
	if opts == nil {
		t.Fatalf("缺少 reauth: %+v", r.body)
	}
	if opts["password"] != false {
		t.Fatalf("IM 用户没有密码: %+v", opts)
	}
	idps, _ := opts["idps"].([]any)
	if len(idps) != 1 {
		t.Fatalf("只列出有外部身份的身份源: %+v", idps)
	}
	it := idps[0].(map[string]any)
	if it["id"] != idp.String() || it["kind"] != "wecom" || it["name"] != "测试 wecom" || it["url"] != "/auth/im/"+idp.String()+"/reauth" {
		t.Fatalf("身份源项: %+v", it)
	}

	local := e.newUser()
	lc := e.login(local, local.password).cookie(CookieName)
	r = e.do(http.MethodGet, "/auth/session", nil, lc)
	opts, _ = r.body["reauth"].(map[string]any)
	if opts["password"] != true || len(opts["idps"].([]any)) != 0 {
		t.Fatalf("本地用户: %+v", opts)
	}
}
