package wxmp_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound/wxmp"
	"github.com/zeokeel/zeokeel/internal/outbound/wxmp/wxmptest"
)

type doer struct{}

func (doer) Do(ctx context.Context, req *http.Request) (*http.Response, error) {
	return http.DefaultClient.Do(req.WithContext(ctx))
}

func newClient(srv *wxmptest.Server) *wxmp.Client {
	return &wxmp.Client{HTTP: doer{}, BaseURL: srv.URL}
}

func TestClient_SendTextCachesToken(t *testing.T) {
	srv := wxmptest.New(t, "wxAPP", "sec")
	c := newClient(srv)
	ctx := context.Background()
	for _, s := range []string{"第一条", "第二条"} {
		if err := c.SendText(ctx, "wxAPP", "sec", "oUser", s); err != nil {
			t.Fatal(err)
		}
	}
	sent := srv.Sent()
	if len(sent) != 2 || sent[0].ToUser != "oUser" || sent[0].Content != "第一条" || sent[1].Content != "第二条" {
		t.Fatalf("发出的客服消息：%+v", sent)
	}
	if n := srv.TokenCalls(); n != 1 {
		t.Fatalf("访问令牌应缓存，只换取一次，实际 %d 次", n)
	}
	if srv.LastForceRefresh() {
		t.Fatal("正常换取不应强制刷新（会让别处使用的令牌失效）")
	}
}

func TestClient_TokenExpiredRetriesOnce(t *testing.T) {
	srv := wxmptest.New(t, "wxAPP", "sec")
	c := newClient(srv)
	ctx := context.Background()
	if err := c.SendText(ctx, "wxAPP", "sec", "o", "a"); err != nil {
		t.Fatal(err)
	}
	srv.ExpireTokens() // 令牌被别处刷新或过期
	if err := c.SendText(ctx, "wxAPP", "sec", "o", "b"); err != nil {
		t.Fatalf("令牌失效后应重新换取并重试：%v", err)
	}
	if n := srv.TokenCalls(); n != 2 || !srv.LastForceRefresh() {
		t.Fatalf("应强制刷新一次令牌：调用 %d 次，force=%v", n, srv.LastForceRefresh())
	}
	if len(srv.Sent()) != 2 {
		t.Fatalf("应发出 2 条：%+v", srv.Sent())
	}
}

func TestClient_Errors(t *testing.T) {
	srv := wxmptest.New(t, "wxAPP", "sec")
	c := newClient(srv)
	ctx := context.Background()
	err := c.SendText(ctx, "wxAPP", "wrong", "o", "a")
	var ae *wxmp.APIError
	if !errors.As(err, &ae) || ae.Code != 40125 || !ae.CredentialProblem() {
		t.Fatalf("Secret 不对应返回 40125：%v", err)
	}
	srv.FailSend(45015) // 用户超过 48 小时没有互动
	err = c.SendText(ctx, "wxAPP", "sec", "o", "a")
	if !errors.As(err, &ae) || ae.Code != 45015 || !ae.WindowClosed() || ae.CredentialProblem() {
		t.Fatalf("应返回 45015：%v", err)
	}
	srv.FailSend(48001)
	err = c.SendText(ctx, "wxAPP", "sec", "o", "a")
	if !errors.As(err, &ae) || ae.Code != 48001 {
		t.Fatalf("应返回 48001：%v", err)
	}
	srv.FailToken(40164) // 出口 IP 不在白名单
	c2 := newClient(srv)
	err = c2.SendText(ctx, "wxAPP", "sec", "o", "a")
	if !errors.As(err, &ae) || ae.Code != 40164 {
		t.Fatalf("应返回 40164：%v", err)
	}
}

func TestAPIErrorReasons(t *testing.T) {
	cases := map[int]string{
		40125: "AppID 或 AppSecret 不对",
		40013: "AppID 或 AppSecret 不对",
		40164: "IP 白名单",
		48001: "客服消息",
		45015: "48 小时",
		45047: "条数",
		-1:    "微信服务繁忙",
	}
	for code, want := range cases {
		e := &wxmp.APIError{Code: code, Msg: "x"}
		if got := e.Reason(); !contains(got, want) {
			t.Errorf("%d 的原因 %q 应包含 %q", code, got, want)
		}
	}
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestClient_TokenRefreshBeforeExpiry(t *testing.T) {
	srv := wxmptest.New(t, "wxAPP", "sec")
	now := time.Unix(1_700_000_000, 0)
	c := &wxmp.Client{HTTP: doer{}, BaseURL: srv.URL, Now: func() time.Time { return now }}
	ctx := context.Background()
	_ = c.SendText(ctx, "wxAPP", "sec", "o", "a")
	now = now.Add(7200*time.Second - 4*time.Minute) // 提前 5 分钟刷新
	_ = c.SendText(ctx, "wxAPP", "sec", "o", "b")
	if n := srv.TokenCalls(); n != 2 {
		t.Fatalf("快过期时应重新换取，实际 %d 次", n)
	}
}
