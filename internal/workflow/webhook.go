package workflow

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// outboundDefaults 使用客户端默认的超时（10 秒）与响应上限（1 MB）。
var outboundDefaults = outbound.RequestOptions{}

// Webhook 的限制（第 11.7 节）。
const (
	webhookMaxAttempts    = 12
	webhookDisableAfter   = 100
	webhookErrorBodyLimit = 1024
)

// webhookSignatureHeader 是回调签名头（前缀来自品牌名，见 brand.XHeader）。
var webhookSignatureHeader = brand.XHeader("Signature")

type webhookPayload struct {
	App   string      `json:"app"`
	Name  string      `json:"name"`
	Event *CloudEvent `json:"event"`
}

func disabledWebhooks(ctx context.Context, tx pgx.Tx, n store.AppNames) ([]string, error) {
	rows, err := tx.Query(ctx, sqlq("webhook_disabled", n))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// readSecret 读取并解密 app_<key>_sys.secret 中的密钥（第 4.6.2 节）。
func (e *Engine) readSecret(ctx context.Context, app, name string) ([]byte, error) {
	if e.d.Secrets == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "密钥解密不可用")
	}
	var ct string
	err := appTx(ctx, e.d.DB, app, true, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		return tx.QueryRow(ctx, sqlq("secret_get", n), name).Scan(&ct)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, contract.Errorf(contract.CodeNotFound, "密钥 %s 不存在", name)
	}
	if err != nil {
		return nil, err
	}
	v, err := e.d.Secrets.Decrypt(ct)
	if err != nil {
		return nil, fmt.Errorf("解密密钥 %s: %w", name, err)
	}
	return v, nil
}

// WebhookSignature 返回 X-ZeoKeel-Signature 的值：t=<时间戳>,v1=<hex(HMAC-SHA256(密钥, "<时间戳>." + 请求体))>（第 11.7 节）。
func WebhookSignature(secret []byte, ts int64, body []byte) string {
	t := strconv.FormatInt(ts, 10)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(t + "."))
	mac.Write(body)
	return "t=" + t + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}

// handleWebhook 投递一个（事件，Webhook）：HTTP POST CloudEvents 结构化模式；2xx 成功并清零连续失败计数，
// 其他状态码、超时、连接错误按任务重试（webhook 队列退避，max_attempts = 12）。
func (e *Engine) handleWebhook(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
	var p webhookPayload
	if err := decodePayload(j, &p); err != nil {
		return queue.Outcome{}, err
	}
	defs, err := e.d.Defs.Current(ctx, p.App)
	if err != nil {
		return queue.Outcome{}, err
	}
	var hook *WebhookDef
	for _, w := range defs.Webhooks {
		if w.Name == p.Name {
			hook = w
		}
	}
	if hook == nil {
		return queue.Outcome{}, nil // Webhook 已删除
	}
	if appEnv(p.App).IsTest() { // 测试环境：不发出请求，只记录（第 6.20.4 节）
		return queue.Outcome{}, e.intercept(ctx, nil, p.App, Effect{Kind: EffectWebhook, Source: hook.Name, Target: stripQuery(hook.URL),
			Summary: eventSummary(p.Event), RecordIDs: eventRecordIDs(p.Event)})
	}
	if e.d.HTTP == nil {
		return queue.Outcome{}, errors.New("出站客户端未配置")
	}
	secret, err := e.readSecret(ctx, p.App, hook.SecretRef)
	if err != nil {
		return queue.Outcome{}, err
	}
	body, err := json.Marshal(p.Event)
	if err != nil {
		return queue.Outcome{}, queue.Permanent(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hook.URL, bytes.NewReader(body))
	if err != nil {
		return queue.Outcome{}, queue.Permanent(fmt.Errorf("webhook %s 的 url 无效: %w", hook.Name, err))
	}
	req.Header.Set("Content-Type", "application/cloudevents+json")
	req.Header.Set(webhookSignatureHeader, WebhookSignature(secret, e.d.Now().Unix(), body))
	resp, err := e.d.HTTP.DoWith(ctx, req, outboundDefaults)
	if err != nil {
		return queue.Outcome{}, fmt.Errorf("投递 Webhook %s: %w", hook.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, webhookErrorBodyLimit))
		return queue.Outcome{}, fmt.Errorf("webhook %s 返回 HTTP %d: %s", hook.Name, resp.StatusCode, b)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	err = appTx(ctx, e.d.DB, p.App, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		_, err := tx.Exec(ctx, sqlq("webhook_succeeded", n), hook.Name)
		return err
	})
	return queue.Outcome{}, err
}

// webhookExhausted 在投递任务最终失败时累计连续失败；达到 100 次后停用并通知应用管理员（第 11.7 节）。
func (e *Engine) webhookExhausted(ctx context.Context, j *queue.Job, cause error) {
	var p webhookPayload
	if json.Unmarshal(j.Payload, &p) != nil {
		return
	}
	err := appTx(ctx, e.d.DB, p.App, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		var count int
		var disabled bool
		if err := tx.QueryRow(ctx, sqlq("webhook_failed", n), p.Name).Scan(&count, &disabled); err != nil {
			return err
		}
		if count < webhookDisableAfter || disabled {
			return nil
		}
		if _, err := tx.Exec(ctx, sqlq("webhook_disable", n), p.Name); err != nil {
			return err
		}
		admins, err := e.appAdmins(ctx, p.App)
		if err != nil {
			return err
		}
		return EnqueueNotification(ctx, tx, Notification{App: p.App, Users: admins, Kind: NotifySystem,
			Title: "Webhook " + p.Name + " 连续失败 " + strconv.Itoa(count) + " 次，已停用",
			Body:  truncateRunes(cause.Error(), 1000), Email: true}, "webhook:"+p.App+":"+p.Name+":disabled:"+j.ID.String())
	})
	if err != nil {
		e.d.Logger.Error("记录 Webhook 失败", "app", p.App, "webhook", p.Name, "err", err)
	}
}

// OnPublished 在应用发布新的 DSL 版本后调用（cmd/zeokeel 接到发布通知时注入调用）：清空当前版本中各 Webhook 的
// 连续失败计数与停用状态（第 11.7 节）。定时流程的调度起点由调度键中的 cron 摘要处理（第 11.6 节）。
func (e *Engine) OnPublished(ctx context.Context, app string) error {
	defs, err := e.d.Defs.Current(ctx, app)
	if err != nil {
		return err
	}
	names := []string{}
	for _, w := range defs.Webhooks {
		names = append(names, w.Name)
	}
	if len(names) == 0 {
		return nil
	}
	return appTx(ctx, e.d.DB, app, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		_, err := tx.Exec(ctx, sqlq("webhook_reset", n), names)
		return err
	})
}
