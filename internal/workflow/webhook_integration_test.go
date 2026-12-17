package workflow

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

type recordedReq struct {
	Method, Path, Query string
	Header              http.Header
	Body                []byte
}

// fakeEndpoint 是测试用的外部 HTTP 服务。
type fakeEndpoint struct {
	srv    *httptest.Server
	mu     sync.Mutex
	reqs   []recordedReq
	status int
	body   string
	ctype  string
}

func newFakeEndpoint(t *testing.T) *fakeEndpoint {
	t.Helper()
	f := &fakeEndpoint{status: 200, body: `{"ok":true}`, ctype: "application/json"}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, recordedReq{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Header: r.Header.Clone(), Body: b})
		st, body, ct := f.status, f.body, f.ctype
		f.mu.Unlock()
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(st)
		io.WriteString(w, body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeEndpoint) requests() []recordedReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedReq(nil), f.reqs...)
}

func (f *fakeEndpoint) set(status int, body string) {
	f.mu.Lock()
	f.status, f.body = status, body
	f.mu.Unlock()
}

// withOutbound 为测试环境注入出站客户端（允许 127.0.0.1）与密钥环，返回用于加密测试密钥的 Keyring。
func (te *testEnv) withOutbound(t *testing.T) *crypto.Keyring {
	t.Helper()
	c, err := outbound.New(outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	kr := crypto.NewKeyring()
	dek := make([]byte, 32)
	rand.Read(dek)
	if err := kr.Add("dek_test", dek); err != nil {
		t.Fatal(err)
	}
	te.deps.HTTP = c
	te.deps.Secrets = kr
	te.rebuild(t)
	return kr
}

func (te *testEnv) putSecret(t *testing.T, kr *crypto.Keyring, name, purpose, value string) {
	t.Helper()
	ct, err := kr.Encrypt("dek_test", []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO `+te.names.SysSchema+`.secret (name, purpose, ciphertext, created_by, created_at, updated_at)
VALUES ($1, $2, $3, $4, now(), now())`, name, purpose, ct, uuid.New())
		return err
	})
}

func appResource(spec string) string {
	return `{"apiVersion":"paas.example.com/v1","kind":"Application","metadata":{"name":"crm","id":"app_1"},"spec":` + spec + `}`
}

func webhookApp(url string) string {
	return appResource(`{"timezone":"Asia/Shanghai","webhooks":[{"name":"erp","url":"` + url + `","events":["x.y"],"secretRef":"erp_key"}]}`)
}

func (te *testEnv) webhookState(t *testing.T) (int, bool) {
	t.Helper()
	var n int
	var disabled *time.Time
	found := true
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT consecutive_failures, disabled_at FROM `+te.names.SysSchema+`.webhook_state WHERE name = 'erp'`).Scan(&n, &disabled)
		if err == pgx.ErrNoRows {
			found = false
			return nil
		}
		return err
	})
	if !found {
		return 0, false
	}
	return n, disabled != nil
}

// 第 11.7 节：Webhook 投递 CloudEvents 结构化模式、HMAC 签名、成功清零失败计数。
func TestWebhookDeliverSignedCloudEvent(t *testing.T) {
	te := newTestEnv(t)
	kr := te.withOutbound(t)
	ep := newFakeEndpoint(t)
	te.publish(t, 1, webhookApp(ep.srv.URL+"/hooks"))
	te.putSecret(t, kr, "erp_key", "webhook", "s3cret")
	ev := te.emit(t, "x.y", te.app+"/o", map[string]any{"n": 1})
	te.emit(t, "other.type", te.app+"/o", map[string]any{})
	te.runJobs(t, 5)
	reqs := ep.requests()
	if len(reqs) != 1 {
		t.Fatalf("只投递订阅的事件类型: %d", len(reqs))
	}
	r := reqs[0]
	if r.Method != "POST" || r.Path != "/hooks" || r.Header.Get("Content-Type") != "application/cloudevents+json" {
		t.Fatalf("%+v", r)
	}
	var body map[string]any
	json.Unmarshal(r.Body, &body)
	if body["id"] != ev.ID || body["type"] != "x.y" || body["specversion"] != "1.0" {
		t.Fatalf("CloudEvent 的 id = outbox 记录 ID: %s", r.Body)
	}
	sig := r.Header.Get("X-ZeoKeel-Signature")
	parts := strings.Split(sig, ",")
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "t=") || !strings.HasPrefix(parts[1], "v1=") {
		t.Fatal(sig)
	}
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write([]byte(strings.TrimPrefix(parts[0], "t=") + "."))
	mac.Write(r.Body)
	if strings.TrimPrefix(parts[1], "v1=") != hex.EncodeToString(mac.Sum(nil)) {
		t.Fatal("签名不匹配")
	}
	jobs := te.jobs(t, KindWebhookDeliver)
	if len(jobs) != 1 || jobs[0].Queue != queue.QueueWebhook || jobs[0].MaxAttempts != 12 || jobs[0].UniqueKey != ev.ID+":webhook:erp" ||
		jobs[0].Status != queue.StatusSucceeded {
		t.Fatalf("%+v", jobs)
	}
}

// 失败按任务重试（last_error 截断）；最终失败累计，连续 100 次后停用并通知应用管理员；重新发布清空状态。
func TestWebhookFailuresDisableAndReset(t *testing.T) {
	te := newTestEnv(t)
	kr := te.withOutbound(t)
	admin := uuid.New()
	te.dir.admins = []uuid.UUID{admin}
	ep := newFakeEndpoint(t)
	ep.set(500, strings.Repeat("x", 5000))
	te.publish(t, 1, webhookApp(ep.srv.URL))
	te.putSecret(t, kr, "erp_key", "webhook", "k")
	te.emit(t, "x.y", te.app+"/o", map[string]any{})
	te.runJobs(t, 1)
	j := te.jobs(t, KindWebhookDeliver)[0]
	if j.Status != queue.StatusQueued || !strings.Contains(j.LastError, "500") || len(j.LastError) > 1200 {
		t.Fatalf("非 2xx 按任务重试，响应体截断到 1 KB: %s %d", j.Status, len(j.LastError))
	}
	// 让该任务成为最终失败
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET max_attempts = 2, run_at = now() WHERE id = $1`, j.ID)
		if err != nil {
			return err
		}
		return nil
	})
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO `+te.names.SysSchema+`.webhook_state (name, consecutive_failures, updated_at) VALUES ('erp', 98, now())`)
		return err
	})
	te.runJobs(t, 3)
	if n, disabled := te.webhookState(t); n != 99 || disabled {
		t.Fatalf("最终失败计数 +1: %d %v", n, disabled)
	}
	te.emit(t, "x.y", te.app+"/o", map[string]any{})
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET max_attempts = 1 WHERE kind = $1 AND status = 'queued'`, KindWebhookDeliver)
		return err
	})
	te.runJobs(t, 1) // 分发生成任务
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET max_attempts = 1, run_at = now() WHERE kind = $1 AND status = 'queued'`, KindWebhookDeliver)
		return err
	})
	te.runJobs(t, 5)
	if n, disabled := te.webhookState(t); n != 100 || !disabled {
		t.Fatalf("连续失败 100 次后停用: %d %v", n, disabled)
	}
	found := false
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.notification WHERE user_id = $1 AND title LIKE '%Webhook%')`, admin).Scan(&found)
	})
	if !found {
		t.Fatal("应通知应用管理员")
	}
	before := len(te.jobs(t, KindWebhookDeliver))
	te.emit(t, "x.y", te.app+"/o", map[string]any{})
	te.runJobs(t, 3)
	if after := len(te.jobs(t, KindWebhookDeliver)); after != before {
		t.Fatal("停用后不再生成投递任务")
	}
	// 重新发布包含该 Webhook 的 DSL：清空停用与计数；投递成功清零
	if err := te.e.OnPublished(context.Background(), te.app); err != nil {
		t.Fatal(err)
	}
	if _, ok := te.webhookState(t); ok {
		t.Fatal("重新发布后状态清空")
	}
	ep.set(204, "")
	te.emit(t, "x.y", te.app+"/o", map[string]any{})
	te.runJobs(t, 5)
	if n, disabled := te.webhookState(t); n != 0 || disabled {
		t.Fatalf("%d %v", n, disabled)
	}
}

func TestBuildAppDefsWebhooksAndConnectors(t *testing.T) {
	content := testContent(t, webhookApp("https://erp.example.com/h"),
		`{"apiVersion":"paas.example.com/v1","kind":"Connector","metadata":{"name":"erp","id":"con_1"},"spec":{"baseUrl":"https://erp.example.com/api","auth":{"type":"bearer","secretRef":"tok"},"allowedPaths":["/orders/*"],"timeoutMs":60000}}`)
	d, err := BuildAppDefs("crm", 1, content, testEngine, "paas.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Webhooks) != 1 || d.Webhooks[0].Name != "erp" || d.Webhooks[0].SecretRef != "erp_key" || d.Webhooks[0].Events[0] != "x.y" {
		t.Fatalf("%+v", d.Webhooks)
	}
	c := d.Connectors["erp"]
	if c == nil || c.BaseURL != "https://erp.example.com/api" || c.Auth.Type != "bearer" || c.Timeout() != 30*time.Second {
		t.Fatalf("%+v", c)
	}
	if (&ConnectorDef{}).Timeout() != 10*time.Second || (&ConnectorDef{TimeoutMs: 5000}).Timeout() != 5*time.Second {
		t.Fatal("超时 = min(timeoutMs, 30000)，省略时 10000")
	}
}
