package workflow

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
)

// fakeIMDir 是测试用的 IMDirectory：固定的 IdP 与用户映射。
type fakeIMDir struct{ targets []IMTarget }

func (f *fakeIMDir) IMTargets(_ context.Context, users []uuid.UUID) ([]IMTarget, error) {
	var out []IMTarget
	for _, t := range f.targets {
		c := t
		c.Users = map[uuid.UUID]string{}
		for _, u := range users {
			if id, ok := t.Users[u]; ok {
				c.Users[u] = id
			}
		}
		if len(c.Users) > 0 {
			out = append(out, c)
		}
	}
	return out, nil
}

// imVendor 是企业微信、飞书的协议 fake，记录工作通知请求。全部为测试假值。
type imVendor struct {
	srv      *httptest.Server
	mu       sync.Mutex
	sends    []map[string]any
	wecomRes string // message/send 的响应
	feishuNo map[string]bool
	feishu5x map[string]bool // 返回 HTTP 503 的接收人
}

func newIMVendor(t *testing.T) *imVendor {
	v := &imVendor{wecomRes: `{"errcode":0}`, feishuNo: map[string]bool{}, feishu5x: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /cgi-bin/gettoken", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"errcode":0,"access_token":"T","expires_in":7200}`)
	})
	mux.HandleFunc("POST /cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		v.mu.Lock()
		v.sends = append(v.sends, m)
		res := v.wecomRes
		v.mu.Unlock()
		if strings.HasPrefix(res, "HTTP") {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, res)
	})
	mux.HandleFunc("POST /open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"code":0,"tenant_access_token":"FT","expire":7200}`)
	})
	mux.HandleFunc("POST /open-apis/im/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		v.mu.Lock()
		v.sends = append(v.sends, m)
		no, busy := v.feishuNo[m["receive_id"].(string)], v.feishu5x[m["receive_id"].(string)]
		v.mu.Unlock()
		if busy {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		if no {
			io.WriteString(w, `{"code":230013,"msg":"Bot has NO availability to this user."}`)
			return
		}
		io.WriteString(w, `{"code":0}`)
	})
	v.srv = httptest.NewServer(mux)
	t.Cleanup(v.srv.Close)
	return v
}

func (v *imVendor) all() []map[string]any {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]map[string]any(nil), v.sends...)
}

func (te *testEnv) withIM(t *testing.T, v *imVendor, targets ...IMTarget) {
	t.Helper()
	oc, err := outbound.New(outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	c := imapi.New(oc)
	c.SetBaseURLs(v.srv.URL)
	te.deps.IM = &fakeIMDir{targets: targets}
	te.deps.IMClients = c
	te.deps.PublicURL = "https://paas.example.com"
	te.rebuild(t)
}

func (te *testEnv) jobStatus(t *testing.T, kind string) (status string, result string) {
	t.Helper()
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status, coalesce(replace(result::text, ' ', ''), '') FROM platform.job WHERE kind = $1 AND app_key = $2 ORDER BY created_at DESC LIMIT 1`,
			kind, te.key).Scan(&status, &result)
	})
	return
}

// ADR-084：审批通知 → notify.im 任务 → 企业微信 textcard，链接为站点地址；重放不重复；类别不匹配不推送。
func TestNotifyIMWeComApproval(t *testing.T) {
	te := newTestEnv(t)
	v := newIMVendor(t)
	u1, u2, u3 := uuid.New(), uuid.New(), uuid.New()
	te.withIM(t, v, IMTarget{IdPID: "idp-we", Kind: "wecom", ClientID: "ww-corp", AgentID: "1000002", Secret: "fake-app-secret",
		Kinds: []string{NotifyApproval, NotifyMention}, Users: map[uuid.UUID]string{u1: "ZhangSan", u2: "LiSi"}})
	inst := uuid.New()
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return EnqueueNotification(ctx, tx, Notification{App: te.app, Users: []uuid.UUID{u1, u2, u3}, Kind: NotifyApproval,
			Title: "待审批：采购申请", Body: "张三提交了采购申请", Link: approvalLink(te.app, inst)}, "im-n1")
	})
	te.runJobs(t, 5)
	// 重放 notify.deliver 不重复推送
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET status = 'queued', run_at = now() WHERE kind = 'notify.deliver' AND app_key = $1`, te.key)
		return err
	})
	te.runJobs(t, 5)
	sends := v.all()
	if len(sends) != 1 {
		t.Fatalf("应只推送一次: %v", sends)
	}
	m := sends[0]
	to := strings.Split(m["touser"].(string), "|")
	if len(to) != 2 || m["msgtype"] != "textcard" {
		t.Fatalf("只推送有 im_user_id 的接收人: %v", m)
	}
	card := m["textcard"].(map[string]any)
	if card["title"] != "待审批：采购申请" || card["url"] != "https://paas.example.com/a/"+te.key+"/approvals?instance="+inst.String() || card["btntxt"] != "查看" {
		t.Fatalf("textcard: %v", card)
	}
	if st, res := te.jobStatus(t, KindNotifyIM); st != "succeeded" || !strings.Contains(res, `"sent":2`) {
		t.Fatalf("任务: %s %s", st, res)
	}
	// 类别不在 messageKinds 中：不推送
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return EnqueueNotification(ctx, tx, Notification{App: te.app, Users: []uuid.UUID{u1}, Kind: NotifyAutomation, Title: "自动化完成"}, "im-n2")
	})
	te.runJobs(t, 5)
	if len(v.all()) != 1 {
		t.Fatal("automation 类别默认不推送")
	}
	// 站内通知照常写入（IM 是附加渠道）
	if n := te.countPlatform(t, `SELECT count(*) FROM platform.notification WHERE user_id = ANY($1)`, []uuid.UUID{u1, u2, u3}); n != 4 {
		t.Fatalf("站内通知: %d", n)
	}
}

// 失败处理：HTTP 非 2xx 按任务重试；接收人全部无效（单人错误）不重试，记录在结果中。
func TestNotifyIMFailures(t *testing.T) {
	te := newTestEnv(t)
	v := newIMVendor(t)
	u1 := uuid.New()
	te.withIM(t, v, IMTarget{IdPID: "idp-we", Kind: "wecom", ClientID: "ww-corp", AgentID: "1", Secret: "s",
		Kinds: []string{NotifyApproval}, Users: map[uuid.UUID]string{u1: "Gone"}})
	v.wecomRes = "HTTP"
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return EnqueueNotification(ctx, tx, Notification{App: te.app, Users: []uuid.UUID{u1}, Kind: NotifyApproval, Title: "待审批"}, "im-f1")
	})
	te.runJobs(t, 1) // notify.deliver
	te.runJobs(t, 1) // notify.im 第一次：503
	if st, _ := te.jobStatus(t, KindNotifyIM); st != "queued" {
		t.Fatalf("HTTP 503 应重试: %s", st)
	}
	v.mu.Lock()
	v.wecomRes = `{"errcode":81013,"errmsg":"user & party & tag all invalid"}`
	v.mu.Unlock()
	te.runJobs(t, 3)
	st, res := te.jobStatus(t, KindNotifyIM)
	if st != "succeeded" || !strings.Contains(res, `"invalid":["Gone"]`) {
		t.Fatalf("接收人无效不重试、记录在结果中: %s %s", st, res)
	}
}

// 飞书逐人发送：对单人不可见记为无效；部分成功后其余可重试的人另起任务，不重复发送已成功的人。
func TestNotifyIMFeishuPerUser(t *testing.T) {
	te := newTestEnv(t)
	v := newIMVendor(t)
	u1, u2 := uuid.New(), uuid.New()
	v.feishuNo["nobot"] = true
	te.withIM(t, v, IMTarget{IdPID: "idp-fs", Kind: "feishu", ClientID: "cli_fake", Secret: "s", Kinds: []string{NotifyMention},
		Users: map[uuid.UUID]string{u1: "wangwu", u2: "nobot"}})
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return EnqueueNotification(ctx, tx, Notification{App: te.app, Users: []uuid.UUID{u1, u2}, Kind: NotifyMention, Title: "有人提到了你",
			Link: json.RawMessage(`{"app":"` + te.key + `","object":"ticket","id":"T1"}`)}, "im-fs1")
	})
	te.runJobs(t, 5)
	sends := v.all()
	if len(sends) != 2 {
		t.Fatalf("逐人发送: %v", sends)
	}
	var content string
	for _, s := range sends {
		if s["receive_id"] == "wangwu" {
			content = s["content"].(string)
		}
	}
	if !strings.Contains(content, "https://paas.example.com/a/"+te.key+"/objects/ticket/T1") {
		t.Fatalf("卡片链接: %s", content)
	}
	if st, res := te.jobStatus(t, KindNotifyIM); st != "succeeded" || !strings.Contains(res, `"invalid":["nobot"]`) {
		t.Fatalf("%s %s", st, res)
	}
}

// 测试环境不推送（第 6.20.4 节）。
func TestNotifyIMSkipsTestEnv(t *testing.T) {
	te := newTestEnvIn(t, contract.EnvTest)
	v := newIMVendor(t)
	u1 := uuid.New()
	te.withIM(t, v, IMTarget{IdPID: "idp-we", Kind: "wecom", ClientID: "ww", AgentID: "1", Secret: "s", Kinds: []string{NotifyApproval},
		Users: map[uuid.UUID]string{u1: "ZhangSan"}})
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return EnqueueNotification(ctx, tx, Notification{App: te.app, Users: []uuid.UUID{u1}, Kind: NotifyApproval, Title: "待审批"}, "im-t1")
	})
	te.runJobs(t, 5)
	if len(v.all()) != 0 {
		t.Fatal("测试环境不推送工作通知")
	}
}

func (te *testEnv) countPlatform(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error { return tx.QueryRow(ctx, sql, args...).Scan(&n) })
	return n
}

// 部分接收人可重试失败：已发出的不重发，其余另起补发任务。
func TestNotifyIMPartialRetry(t *testing.T) {
	te := newTestEnv(t)
	v := newIMVendor(t)
	u1, u2 := uuid.New(), uuid.New()
	v.feishu5x["busy"] = true
	te.withIM(t, v, IMTarget{IdPID: "idp-fs", Kind: "feishu", ClientID: "cli_fake", Secret: "s", Kinds: []string{NotifyApproval},
		Users: map[uuid.UUID]string{u1: "ok", u2: "busy"}})
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return EnqueueNotification(ctx, tx, Notification{App: te.app, Users: []uuid.UUID{u1, u2}, Kind: NotifyApproval, Title: "待审批"}, "im-p1")
	})
	te.runJobs(t, 2)
	var payload string
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT payload::text FROM platform.job WHERE kind = 'notify.im' AND app_key = $1 AND status = 'queued'`, te.key).Scan(&payload)
	})
	if !strings.Contains(payload, u2.String()) || strings.Contains(payload, u1.String()) || !strings.Contains(payload, `"round": 1`) {
		t.Fatalf("补发任务只含失败的接收人: %s", payload)
	}
	okSends := 0
	for _, s := range v.all() {
		if s["receive_id"] == "ok" {
			okSends++
		}
	}
	if okSends != 1 {
		t.Fatalf("已发出的接收人不重发: %d", okSends)
	}
}

// ADR-244：平台已写入站内通知的个人通知（助理在等你）以 InAppWritten 入队：不再写站内通知，
// 按偏好推送 IM（agent_waiting 默认推）与邮件；IM 卡片链接为平台页面（ADR-245）。
func TestNotifyPersonalInAppWritten(t *testing.T) {
	te := newTestEnv(t)
	v := newIMVendor(t)
	u1 := uuid.New()
	te.withIM(t, v, IMTarget{IdPID: "idp-we", Kind: "wecom", ClientID: "ww-corp", AgentID: "1000002", Secret: "fake-app-secret",
		Kinds: []string{NotifyApproval, NotifyAgentWaiting}, Users: map[uuid.UUID]string{u1: "ZhangSan"}})
	conv, task := uuid.New(), uuid.New()
	link := []byte(`{"page":"assistant","conversation":"` + conv.String() + `","task":"` + task.String() + `"}`)
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return EnqueueNotification(ctx, tx, Notification{App: te.app, Users: []uuid.UUID{u1}, Kind: NotifyAgentWaiting, // 测试夹具只跑应用任务
			Title: "助理需要你确认：在客户关系管理里新建客户", Body: "新建客户张三", Link: link, InAppWritten: true}, "agent_notify:1")
	})
	te.runJobs(t, 5)
	sends := v.all()
	if len(sends) != 1 {
		t.Fatalf("应推送一次: %v", sends)
	}
	card := sends[0]["textcard"].(map[string]any)
	if card["title"] != "助理需要你确认：在客户关系管理里新建客户" ||
		card["url"] != "https://paas.example.com/assistant/c/"+conv.String()+"?task="+task.String() {
		t.Fatalf("textcard: %v", card)
	}
	if n := te.countPlatform(t, `SELECT count(*) FROM platform.notification WHERE user_id = $1`, u1); n != 0 {
		t.Fatalf("InAppWritten 时不应再写站内通知: %d", n)
	}
}
