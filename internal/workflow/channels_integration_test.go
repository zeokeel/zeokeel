package workflow

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type fakeChannels []NotifyChannel

func (f fakeChannels) NotifyChannels(context.Context) ([]NotifyChannel, error) { return f, nil }

func b64hmac(key, msg string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(msg))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// 通知渠道（第 1 章）：企业微信、钉钉、飞书机器人；每条通知按类别推送一次，经出站客户端。
func TestNotifyChannelsPushOncePerNotification(t *testing.T) {
	te := newTestEnv(t)
	te.withOutbound(t)
	wecom, ding, feishu := newFakeEndpoint(t), newFakeEndpoint(t), newFakeEndpoint(t)
	wecom.set(200, `{"errcode":0}`)
	ding.set(200, `{"errcode":0}`)
	feishu.set(200, `{"code":0}`)
	te.deps.Channels = fakeChannels{
		{Name: "wx", Type: "wecom", URL: wecom.srv.URL + "/cgi-bin/webhook/send?key=k"},
		{Name: "dd", Type: "dingtalk", URL: ding.srv.URL + "/robot/send?access_token=t", Secret: "ds"},
		{Name: "fs", Type: "feishu", URL: feishu.srv.URL + "/hook/x", Secret: "fsec"},
		{Name: "only-sys", Type: "wecom", URL: wecom.srv.URL + "/other", Kinds: []string{NotifySystem}},
	}
	te.rebuild(t)
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return EnqueueNotification(ctx, tx, Notification{App: te.app, Users: []uuid.UUID{uuid.New(), uuid.New()}, Kind: NotifyApproval,
			Title: "待审批：报销", Body: "金额 100"}, "n1")
	})
	te.runJobs(t, 5)
	// 重放 notify.deliver 不重复推送
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET status = 'queued', run_at = now() WHERE kind = 'notify.deliver' AND app_key = $1`, te.app)
		return err
	})
	te.runJobs(t, 5)

	wr := wecom.requests()
	if len(wr) != 1 || wr[0].Path != "/cgi-bin/webhook/send" || wr[0].Query != "key=k" {
		t.Fatalf("企业微信推送一次，类别不匹配的渠道不推送: %+v", wr)
	}
	var wb map[string]any
	json.Unmarshal(wr[0].Body, &wb)
	if wb["msgtype"] != "text" || !strings.Contains(wb["text"].(map[string]any)["content"].(string), "待审批：报销") {
		t.Fatalf("%s", wr[0].Body)
	}

	dr := ding.requests()
	if len(dr) != 1 {
		t.Fatal(len(dr))
	}
	q, _ := url.ParseQuery(dr[0].Query)
	if q.Get("access_token") != "t" || q.Get("timestamp") == "" || q.Get("sign") != b64hmac("ds", q.Get("timestamp")+"\nds") {
		t.Fatalf("钉钉加签: %s", dr[0].Query)
	}
	var db map[string]any
	json.Unmarshal(dr[0].Body, &db)
	if db["msgtype"] != "text" || !strings.Contains(db["text"].(map[string]any)["content"].(string), "金额 100") {
		t.Fatalf("%s", dr[0].Body)
	}

	fr := feishu.requests()
	if len(fr) != 1 {
		t.Fatal(len(fr))
	}
	var fb map[string]any
	json.Unmarshal(fr[0].Body, &fb)
	ts, _ := fb["timestamp"].(string)
	if fb["msg_type"] != "text" || ts == "" || fb["sign"] != b64hmac(ts+"\nfsec", "") ||
		!strings.Contains(fb["content"].(map[string]any)["text"].(string), "待审批：报销") {
		t.Fatalf("飞书加签: %s", fr[0].Body)
	}
}

// 机器人返回业务错误码时按任务重试。
func TestNotifyChannelErrorRetries(t *testing.T) {
	te := newTestEnv(t)
	te.withOutbound(t)
	ep := newFakeEndpoint(t)
	ep.set(200, `{"errcode":93000,"errmsg":"invalid webhook url"}`)
	te.deps.Channels = fakeChannels{{Name: "wx", Type: "wecom", URL: ep.srv.URL + "/send"}}
	te.rebuild(t)
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return EnqueueNotification(ctx, tx, Notification{App: te.app, Users: []uuid.UUID{uuid.New()}, Kind: NotifyApproval, Title: "x"}, "n1")
	})
	te.runJobs(t, 3)
	js := te.jobs(t, KindNotifyChannel)
	if len(js) != 1 || js[0].Status != "queued" || !strings.Contains(js[0].LastError, "93000") {
		t.Fatalf("%+v", js)
	}
}
