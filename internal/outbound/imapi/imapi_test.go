package imapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
)

// 以下密钥、令牌均为测试假值。

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	m := map[string]any{}
	b, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(b, &m); err != nil {
		t.Errorf("请求体不是 JSON: %s", b)
	}
	return m
}

func newClients(t *testing.T, h http.Handler) (*imapi.Clients, *fakeClock) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	oc, err := outbound.New(outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	c := imapi.New(oc)
	c.SetBaseURLs(srv.URL)
	c.SetNow(clk.Now)
	return c, clk
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// ---- 企业微信 ----

func wecomMux(t *testing.T, tokens *atomic.Int32) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /cgi-bin/gettoken", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("corpid") != "ww-corp" || r.URL.Query().Get("corpsecret") != "fake-secret" {
			writeJSON(w, map[string]any{"errcode": 40001, "errmsg": "invalid credential"})
			return
		}
		n := tokens.Add(1)
		writeJSON(w, map[string]any{"errcode": 0, "access_token": fmt.Sprintf("TOK%d", n), "expires_in": 7200})
	})
	mux.HandleFunc("GET /cgi-bin/auth/getuserinfo", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("code") {
		case "member":
			writeJSON(w, map[string]any{"errcode": 0, "userid": "ZhangSan", "user_ticket": "x"})
		case "outsider":
			writeJSON(w, map[string]any{"errcode": 0, "openid": "oXYZ", "external_userid": ""})
		default:
			writeJSON(w, map[string]any{"errcode": 40029, "errmsg": "invalid code"})
		}
	})
	return mux
}

func TestWeComUserByCode(t *testing.T) {
	var tokens atomic.Int32
	c, _ := newClients(t, wecomMux(t, &tokens))
	ctx := context.Background()
	uid, err := c.WeCom.UserByCode(ctx, "ww-corp", "fake-secret", "member")
	if err != nil || uid != "ZhangSan" {
		t.Fatalf("成员登录: %q %v", uid, err)
	}
	if _, err := c.WeCom.UserByCode(ctx, "ww-corp", "fake-secret", "outsider"); !errors.Is(err, imapi.ErrNotMember) {
		t.Fatalf("非企业成员应返回 ErrNotMember，得到 %v", err)
	}
	_, err = c.WeCom.UserByCode(ctx, "ww-corp", "fake-secret", "expired")
	var ae *imapi.APIError
	if !errors.As(err, &ae) || ae.Code != 40029 || ae.Vendor != imapi.VendorWeCom {
		t.Fatalf("code 失效应返回 40029 APIError，得到 %v", err)
	}
	if strings.Contains(err.Error(), "expired") || strings.Contains(err.Error(), "TOK") {
		t.Fatalf("错误消息不应包含 code 或令牌: %v", err)
	}
	if tokens.Load() != 1 {
		t.Fatalf("令牌应缓存，只取一次，实际 %d 次", tokens.Load())
	}
}

func TestWeComTokenCacheExpiry(t *testing.T) {
	var tokens atomic.Int32
	c, clk := newClients(t, wecomMux(t, &tokens))
	ctx := context.Background()
	t1, err := c.WeCom.AccessToken(ctx, "ww-corp", "fake-secret")
	if err != nil {
		t.Fatal(err)
	}
	clk.Add(7200*time.Second - 301*time.Second)
	if t2, _ := c.WeCom.AccessToken(ctx, "ww-corp", "fake-secret"); t2 != t1 {
		t.Fatalf("过期前 300 秒内仍应使用缓存")
	}
	clk.Add(2 * time.Second)
	if t3, _ := c.WeCom.AccessToken(ctx, "ww-corp", "fake-secret"); t3 == t1 {
		t.Fatalf("距过期不足 300 秒应刷新令牌")
	}
	if _, err := c.WeCom.AccessToken(ctx, "ww-corp", "wrong"); err == nil {
		t.Fatal("密钥错误应失败")
	}
}

func TestWeComSendCardBatchesAndInvalid(t *testing.T) {
	var tokens atomic.Int32
	mux := wecomMux(t, &tokens)
	var batches []int
	var mu sync.Mutex
	var first map[string]any
	mux.HandleFunc("POST /cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
		m := readJSON(t, r)
		to := strings.Split(m["touser"].(string), "|")
		mu.Lock()
		batches = append(batches, len(to))
		if first == nil {
			first = m
		}
		mu.Unlock()
		writeJSON(w, map[string]any{"errcode": 0, "invaliduser": "u0|u1001"})
	})
	c, _ := newClients(t, mux)
	to := make([]string, 1002)
	for i := range to {
		to[i] = fmt.Sprintf("u%d", i)
	}
	invalid, err := c.WeCom.SendCard(context.Background(), "ww-corp", "fake-secret", "1000002", to,
		imapi.Card{Title: "待审批：采购申请", Body: "张三提交了采购申请", URL: "https://paas.example.com/a/purchase/approvals/1", Button: "查看"})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(batches) != "[1000 2]" {
		t.Fatalf("应按 1000 人分批，得到 %v", batches)
	}
	if fmt.Sprint(invalid) != "[u0 u1001 u0 u1001]" && len(invalid) != 4 {
		t.Fatalf("invalid: %v", invalid)
	}
	if first["msgtype"] != "textcard" || first["agentid"].(float64) != 1000002 {
		t.Fatalf("消息格式: %v", first)
	}
	card := first["textcard"].(map[string]any)
	if card["title"] != "待审批：采购申请" || card["url"] != "https://paas.example.com/a/purchase/approvals/1" || card["btntxt"] != "查看" {
		t.Fatalf("textcard: %v", card)
	}
}

func TestWeComTokenExpiredRetriesOnce(t *testing.T) {
	var tokens atomic.Int32
	mux := wecomMux(t, &tokens)
	var sends atomic.Int32
	mux.HandleFunc("POST /cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
		if sends.Add(1) == 1 {
			writeJSON(w, map[string]any{"errcode": 42001, "errmsg": "access_token expired"})
			return
		}
		if r.URL.Query().Get("access_token") != "TOK2" {
			t.Errorf("重试应使用新令牌，得到 %s", r.URL.Query().Get("access_token"))
		}
		writeJSON(w, map[string]any{"errcode": 0})
	})
	c, _ := newClients(t, mux)
	if _, err := c.WeCom.SendCard(context.Background(), "ww-corp", "fake-secret", "1", []string{"a"}, imapi.Card{Title: "t"}); err != nil {
		t.Fatal(err)
	}
	if sends.Load() != 2 || tokens.Load() != 2 {
		t.Fatalf("令牌过期应刷新并重试一次：sends=%d tokens=%d", sends.Load(), tokens.Load())
	}
}

func TestWeComSendAllInvalidIsPermanent(t *testing.T) {
	var tokens atomic.Int32
	mux := wecomMux(t, &tokens)
	mux.HandleFunc("POST /cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"errcode": 81013, "errmsg": "user & party & tag all invalid"})
	})
	c, _ := newClients(t, mux)
	invalid, err := c.WeCom.SendCard(context.Background(), "ww-corp", "fake-secret", "1", []string{"a", "b"}, imapi.Card{Title: "t"})
	if err != nil {
		t.Fatalf("全部接收人无效不应作为可重试错误: %v", err)
	}
	if len(invalid) != 2 {
		t.Fatalf("invalid: %v", invalid)
	}
}

func TestWeComHTTPErrorRetryable(t *testing.T) {
	var tokens atomic.Int32
	mux := wecomMux(t, &tokens)
	mux.HandleFunc("POST /cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad gateway", http.StatusBadGateway)
	})
	c, _ := newClients(t, mux)
	_, err := c.WeCom.SendCard(context.Background(), "ww-corp", "fake-secret", "1", []string{"a"}, imapi.Card{Title: "t"})
	var ae *imapi.APIError
	if !errors.As(err, &ae) || ae.HTTPStatus != 502 || ae.Permanent() {
		t.Fatalf("HTTP 502 应为可重试错误: %v", err)
	}
	if strings.Contains(err.Error(), "TOK") {
		t.Fatalf("错误消息不应包含令牌: %v", err)
	}
}

// ---- 钉钉 ----

func dingMux(t *testing.T) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1.0/oauth2/accessToken", func(w http.ResponseWriter, r *http.Request) {
		m := readJSON(t, r)
		if m["appKey"] != "ding-key" || m["appSecret"] != "fake-secret" {
			w.WriteHeader(400)
			writeJSON(w, map[string]any{"code": "invalidClientIdOrSecret", "message": "无效的应用凭据"})
			return
		}
		writeJSON(w, map[string]any{"accessToken": "APPTOK", "expireIn": 7200})
	})
	mux.HandleFunc("POST /v1.0/oauth2/userAccessToken", func(w http.ResponseWriter, r *http.Request) {
		m := readJSON(t, r)
		if m["code"] != "auth-ok" || m["clientId"] != "ding-key" || m["grantType"] != "authorization_code" {
			w.WriteHeader(400)
			writeJSON(w, map[string]any{"code": "invalidAuthCode", "message": "授权码无效"})
			return
		}
		writeJSON(w, map[string]any{"accessToken": "USERTOK", "expireIn": 7200})
	})
	mux.HandleFunc("GET /v1.0/contact/users/me", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-acs-dingtalk-access-token") != "USERTOK" {
			w.WriteHeader(401)
			writeJSON(w, map[string]any{"code": "InvalidAuthentication", "message": "无效令牌"})
			return
		}
		writeJSON(w, map[string]any{"nick": "李四", "unionId": "UNION-LS", "openId": "OPEN-LS", "email": "lisi@example.com", "mobile": "13800000000"})
	})
	mux.HandleFunc("POST /topapi/user/getbyunionid", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("access_token") != "APPTOK" {
			writeJSON(w, map[string]any{"errcode": 40014, "errmsg": "不合法的access_token"})
			return
		}
		m := readJSON(t, r)
		if m["unionid"] != "UNION-LS" {
			writeJSON(w, map[string]any{"errcode": 60121, "errmsg": "找不到该用户"})
			return
		}
		writeJSON(w, map[string]any{"errcode": 0, "result": map[string]any{"contact_type": 0, "userid": "lisi01"}})
	})
	return mux
}

func TestDingTalkLogin(t *testing.T) {
	c, _ := newClients(t, dingMux(t))
	ctx := context.Background()
	me, err := c.DingTalk.UserByAuthCode(ctx, "ding-key", "fake-secret", "auth-ok")
	if err != nil {
		t.Fatal(err)
	}
	if me.UnionID != "UNION-LS" || me.Nick != "李四" || me.Email != "lisi@example.com" {
		t.Fatalf("me: %+v", me)
	}
	uid, err := c.DingTalk.UserIDByUnionID(ctx, "ding-key", "fake-secret", me.UnionID)
	if err != nil || uid != "lisi01" {
		t.Fatalf("userid: %q %v", uid, err)
	}
	_, err = c.DingTalk.UserByAuthCode(ctx, "ding-key", "fake-secret", "bad")
	var ae *imapi.APIError
	if !errors.As(err, &ae) || ae.HTTPStatus != 400 || ae.Vendor != imapi.VendorDingTalk {
		t.Fatalf("授权码无效应返回 APIError: %v", err)
	}
	if _, err := c.DingTalk.UserIDByUnionID(ctx, "ding-key", "fake-secret", "nobody"); !errors.As(err, &ae) || ae.Code != 60121 {
		t.Fatalf("code != 0 应返回错误: %v", err)
	}
}

func TestDingTalkSendWorkNoticeBatches(t *testing.T) {
	mux := dingMux(t)
	var batches []int
	var first map[string]any
	mux.HandleFunc("POST /topapi/message/corpconversation/asyncsend_v2", func(w http.ResponseWriter, r *http.Request) {
		m := readJSON(t, r)
		batches = append(batches, len(strings.Split(m["userid_list"].(string), ",")))
		if first == nil {
			first = m
		}
		writeJSON(w, map[string]any{"errcode": 0, "task_id": 1})
	})
	c, _ := newClients(t, mux)
	to := make([]string, 205)
	for i := range to {
		to[i] = fmt.Sprintf("u%d", i)
	}
	err := c.DingTalk.SendWorkNotice(context.Background(), "ding-key", "fake-secret", "3000001", to,
		imapi.Card{Title: "待审批", Body: "请处理", URL: "https://paas.example.com/x", Button: "查看"})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(batches) != "[100 100 5]" {
		t.Fatalf("应按 100 人分批: %v", batches)
	}
	if first["agent_id"].(float64) != 3000001 {
		t.Fatalf("agent_id: %v", first["agent_id"])
	}
	msg := first["msg"].(map[string]any)
	ac := msg["action_card"].(map[string]any)
	if msg["msgtype"] != "action_card" || ac["single_url"] != "https://paas.example.com/x" || ac["single_title"] != "查看" || ac["title"] != "待审批" {
		t.Fatalf("action_card: %v", msg)
	}
	if !strings.Contains(ac["markdown"].(string), "请处理") {
		t.Fatalf("markdown: %v", ac["markdown"])
	}
}

func TestDingTalkSendErrorCode(t *testing.T) {
	mux := dingMux(t)
	mux.HandleFunc("POST /topapi/message/corpconversation/asyncsend_v2", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"errcode": 88, "errmsg": "系统繁忙"})
	})
	c, _ := newClients(t, mux)
	err := c.DingTalk.SendWorkNotice(context.Background(), "ding-key", "fake-secret", "1", []string{"a"}, imapi.Card{Title: "t"})
	var ae *imapi.APIError
	if !errors.As(err, &ae) || ae.Code != 88 || ae.Permanent() {
		t.Fatalf("系统繁忙应为可重试错误: %v", err)
	}
}

// ---- 飞书 ----

func feishuMux(t *testing.T, tokens *atomic.Int32) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		m := readJSON(t, r)
		if m["app_id"] != "cli_fake" || m["app_secret"] != "fake-secret" {
			writeJSON(w, map[string]any{"code": 10014, "msg": "app secret invalid"})
			return
		}
		tokens.Add(1)
		writeJSON(w, map[string]any{"code": 0, "tenant_access_token": "TENANT", "expire": 7200})
	})
	mux.HandleFunc("POST /open-apis/authen/v2/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		m := readJSON(t, r)
		if m["code"] != "fs-ok" || m["client_id"] != "cli_fake" || m["redirect_uri"] != "https://paas.example.com/auth/im/x/callback" {
			writeJSON(w, map[string]any{"code": 20003, "error": "invalid_grant", "error_description": "授权码无效"})
			return
		}
		writeJSON(w, map[string]any{"code": 0, "access_token": "U-TOKEN", "expires_in": 7200, "token_type": "Bearer"})
	})
	mux.HandleFunc("GET /open-apis/authen/v1/user_info", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer U-TOKEN" {
			writeJSON(w, map[string]any{"code": 99991663, "msg": "invalid token"})
			return
		}
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"name": "王五", "open_id": "ou_ww", "union_id": "on_ww",
			"user_id": "wangwu", "enterprise_email": "wangwu@corp.example.com", "email": "ww@example.com"}})
	})
	return mux
}

func TestFeishuUserByCode(t *testing.T) {
	var tokens atomic.Int32
	c, _ := newClients(t, feishuMux(t, &tokens))
	u, err := c.Feishu.UserByCode(context.Background(), "", "cli_fake", "fake-secret", "fs-ok", "https://paas.example.com/auth/im/x/callback")
	if err != nil {
		t.Fatal(err)
	}
	if u.UserID != "wangwu" || u.UnionID != "on_ww" || u.OpenID != "ou_ww" || u.Name != "王五" || u.EnterpriseEmail != "wangwu@corp.example.com" {
		t.Fatalf("user: %+v", u)
	}
	_, err = c.Feishu.UserByCode(context.Background(), "", "cli_fake", "fake-secret", "bad", "https://paas.example.com/auth/im/x/callback")
	var ae *imapi.APIError
	if !errors.As(err, &ae) || ae.Code != 20003 {
		t.Fatalf("授权码无效: %v", err)
	}
}

func TestFeishuSendCard(t *testing.T) {
	var tokens atomic.Int32
	mux := feishuMux(t, &tokens)
	var got map[string]any
	mux.HandleFunc("POST /open-apis/im/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("receive_id_type") != "user_id" || r.Header.Get("Authorization") != "Bearer TENANT" {
			t.Errorf("请求参数: %s %s", r.URL.RawQuery, r.Header.Get("Authorization"))
		}
		m := readJSON(t, r)
		if m["receive_id"] == "gone" {
			writeJSON(w, map[string]any{"code": 230013, "msg": "Bot has NO availability to this user."})
			return
		}
		got = m
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"message_id": "om_1"}})
	})
	c, _ := newClients(t, mux)
	card := imapi.Card{Title: "待审批：报销", Body: "金额 100 元", URL: "https://paas.example.com/a/exp/approvals/9", Button: "查看"}
	if err := c.Feishu.SendCard(context.Background(), "", "cli_fake", "fake-secret", "wangwu", card); err != nil {
		t.Fatal(err)
	}
	if got["msg_type"] != "interactive" || got["receive_id"] != "wangwu" {
		t.Fatalf("消息: %v", got)
	}
	content := got["content"].(string)
	for _, want := range []string{"待审批：报销", "金额 100 元", "https://paas.example.com/a/exp/approvals/9", "查看"} {
		if !strings.Contains(content, want) {
			t.Fatalf("卡片缺少 %q: %s", want, content)
		}
	}
	err := c.Feishu.SendCard(context.Background(), "", "cli_fake", "fake-secret", "gone", card)
	var ae *imapi.APIError
	if !errors.As(err, &ae) || !ae.Permanent() {
		t.Fatalf("对该用户不可见应为单人错误（不重试）: %v", err)
	}
	if tokens.Load() != 1 {
		t.Fatalf("租户令牌应缓存: %d", tokens.Load())
	}
}

func TestFeishuDirectoryPagination(t *testing.T) {
	var tokens atomic.Int32
	mux := feishuMux(t, &tokens)
	children := map[string][]map[string]any{
		"0":     {{"name": "研发部", "open_department_id": "od-rd", "parent_department_id": "0", "leader_user_id": "lead", "order": "10"}, {"name": "销售部", "open_department_id": "od-sales", "parent_department_id": "0", "order": "20"}},
		"od-rd": {{"name": "测试组", "open_department_id": "od-qa", "parent_department_id": "od-rd", "order": "5"}},
	}
	mux.HandleFunc("GET /open-apis/contact/v3/departments/{id}/children", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("department_id_type") != "open_department_id" || q.Get("user_id_type") != "user_id" {
			t.Errorf("参数: %s", r.URL.RawQuery)
		}
		items := children[r.PathValue("id")]
		// 第一页一条，第二页其余
		if q.Get("page_token") == "" && len(items) > 1 {
			writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"has_more": true, "page_token": "p2", "items": items[:1]}})
			return
		}
		if q.Get("page_token") == "p2" {
			items = items[1:]
		}
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "items": items}})
	})
	mux.HandleFunc("GET /open-apis/contact/v3/users/find_by_department", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("user_id_type") != "user_id" || q.Get("department_id_type") != "open_department_id" {
			t.Errorf("参数: %s", r.URL.RawQuery)
		}
		if q.Get("department_id") != "od-rd" {
			writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "items": []any{}}})
			return
		}
		if q.Get("page_token") == "" {
			writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"has_more": true, "page_token": "u2", "items": []any{
				map[string]any{"user_id": "lead", "union_id": "on_lead", "name": "组长", "department_ids": []string{"od-rd"}, "job_title": "经理",
					"status": map[string]any{"is_resigned": false, "is_frozen": false}}}}})
			return
		}
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "items": []any{
			map[string]any{"user_id": "Dev1", "name": "开发一", "department_ids": []string{"od-rd", "od-qa"}, "leader_user_id": "lead",
				"status": map[string]any{"is_resigned": true}}}}})
	})
	c, _ := newClients(t, mux)
	ctx := context.Background()
	depts, err := c.Feishu.Departments(ctx, "", "cli_fake", "fake-secret", "0")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, d := range depts {
		ids = append(ids, d.OpenDepartmentID)
	}
	if fmt.Sprint(ids) != "[od-rd od-sales od-qa]" {
		t.Fatalf("部门应逐层分页读取: %v", ids)
	}
	if depts[0].LeaderUserID != "lead" || depts[2].ParentDepartmentID != "od-rd" || depts[0].Order != 10 {
		t.Fatalf("部门字段: %+v", depts)
	}
	users, err := c.Feishu.UsersByDepartment(ctx, "", "cli_fake", "fake-secret", "od-rd")
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || users[1].UserID != "Dev1" || !users[1].Status.IsResigned || users[1].LeaderUserID != "lead" || users[0].JobTitle != "经理" {
		t.Fatalf("人员: %+v", users)
	}
}

// ---- 授权地址 ----

func TestAuthorizeURL(t *testing.T) {
	cases := []struct {
		p        imapi.AuthParams
		host     string
		path     string
		frag     string
		wantKeys map[string]string
	}{
		{imapi.AuthParams{Vendor: imapi.VendorWeCom, ClientID: "ww-corp", AgentID: "1000002", RedirectURI: "https://p.example.com/auth/im/1/callback", State: "S"},
			"login.work.weixin.qq.com", "/wwlogin/sso/login", "",
			map[string]string{"login_type": "CorpApp", "appid": "ww-corp", "agentid": "1000002", "redirect_uri": "https://p.example.com/auth/im/1/callback", "state": "S"}},
		{imapi.AuthParams{Vendor: imapi.VendorWeCom, InApp: true, ClientID: "ww-corp", AgentID: "1000002", RedirectURI: "https://p.example.com/cb", State: "S"},
			"open.weixin.qq.com", "/connect/oauth2/authorize", "wechat_redirect",
			map[string]string{"appid": "ww-corp", "agentid": "1000002", "scope": "snsapi_base", "response_type": "code", "state": "S"}},
		{imapi.AuthParams{Vendor: imapi.VendorDingTalk, ClientID: "ding-key", RedirectURI: "https://p.example.com/cb", State: "S"},
			"login.dingtalk.com", "/oauth2/auth", "",
			map[string]string{"client_id": "ding-key", "response_type": "code", "scope": "openid", "prompt": "consent", "state": "S"}},
		{imapi.AuthParams{Vendor: imapi.VendorDingTalk, InApp: true, ClientID: "ding-key", RedirectURI: "https://p.example.com/cb", State: "S"},
			"login.dingtalk.com", "/oauth2/auth", "", map[string]string{"client_id": "ding-key"}},
		{imapi.AuthParams{Vendor: imapi.VendorFeishu, ClientID: "cli_fake", RedirectURI: "https://p.example.com/cb", State: "S"},
			"accounts.feishu.cn", "/open-apis/authen/v1/authorize", "", map[string]string{"client_id": "cli_fake", "state": "S"}},
		{imapi.AuthParams{Vendor: imapi.VendorFeishu, Domain: "lark", ClientID: "cli_fake", RedirectURI: "https://p.example.com/cb", State: "S"},
			"accounts.larksuite.com", "/open-apis/authen/v1/authorize", "", map[string]string{"client_id": "cli_fake"}},
	}
	for _, tc := range cases {
		raw, err := imapi.AuthorizeURL(tc.p)
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(raw)
		if u.Scheme != "https" || u.Host != tc.host || u.Path != tc.path || u.Fragment != tc.frag {
			t.Errorf("%s inApp=%v: %s", tc.p.Vendor, tc.p.InApp, raw)
		}
		for k, v := range tc.wantKeys {
			if u.Query().Get(k) != v {
				t.Errorf("%s: 参数 %s = %q，期望 %q", raw, k, u.Query().Get(k), v)
			}
		}
	}
	if _, err := imapi.AuthorizeURL(imapi.AuthParams{Vendor: "qq"}); err == nil {
		t.Fatal("未知厂商应报错")
	}
}

func TestCardURLMustBeAbsolute(t *testing.T) {
	if err := (imapi.Card{Title: "t", URL: "/a/x"}).Validate(); err == nil {
		t.Fatal("相对链接应被拒绝")
	}
	if err := (imapi.Card{Title: "", URL: "https://x"}).Validate(); err == nil {
		t.Fatal("标题必填")
	}
}

// 企业微信智能机器人的命令行访问令牌（连接器 wecom，ADR-404）：签名 = sha256_hex(secret + bot_id + time + nonce)。
func TestWeComBotCLIToken(t *testing.T) {
	var got map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("POST /cgi-bin/aibot/cli/get_cli_config", func(w http.ResponseWriter, r *http.Request) {
		got = readJSON(t, r)
		if got["bot_id"] == "bad" {
			writeJSON(w, map[string]any{"errcode": 853001, "errmsg": "invalid signature"})
			return
		}
		writeJSON(w, map[string]any{"errcode": 0, "errmsg": "ok", "token": "CLI-TOKEN"})
	})
	c, _ := newClients(t, mux)
	tok, err := c.WeCom.BotCLIToken(context.Background(), "aibot1", "bot-secret")
	if err != nil || tok != "CLI-TOKEN" {
		t.Fatalf("换取令牌: %q %v", tok, err)
	}
	ts := fmt.Sprintf("%.0f", got["time"].(float64))
	nonce, _ := got["nonce"].(string)
	if !strings.HasPrefix(nonce, "cli_"+ts+"_") {
		t.Fatalf("nonce 格式不对: %q（time=%s）", nonce, ts)
	}
	if want := imapi.WeComBotSignature("bot-secret", "aibot1", ts, nonce); got["signature"] != want {
		t.Fatalf("签名不对: %v，期望 %s", got["signature"], want)
	}
	if _, ok := got["secret"]; ok {
		t.Fatal("请求里不应带 secret 明文")
	}
	_, err = c.WeCom.BotCLIToken(context.Background(), "bad", "x")
	var ae *imapi.APIError
	if !errors.As(err, &ae) || ae.Code != 853001 {
		t.Fatalf("签名错误应返回 APIError 853001，得到 %v", err)
	}
	// 签名算法固定（与 wecom-cli 源码一致）
	if s := imapi.WeComBotSignature("s", "b", "1", "n"); s != "ac036ddad1dd1df6c156f24fe436bd44e9d782d0ea35907da11b0a95f7a94dbf" {
		t.Fatalf("签名应是 64 位十六进制: %s", s)
	}
}
