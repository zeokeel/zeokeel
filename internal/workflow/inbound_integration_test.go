package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

func inboundRes(name, id, spec string) string {
	return `{"apiVersion":"zeokeel.com/v1","kind":"Inbound","metadata":{"name":"` + name + `","id":"` + id + `"},"spec":` + spec + `}`
}

type inboundLogRow struct {
	Name, Outcome string
	Status        int
	Dedupe        *string
	EventID       *uuid.UUID
	Error         *string
}

func (te *testEnv) inboundLogs(t *testing.T) []inboundLogRow {
	t.Helper()
	var out []inboundLogRow
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT name, outcome, status, dedupe_key, event_id, error FROM `+te.names.SysSchema+`.inbound_log ORDER BY at, id`)
		if err != nil {
			return err
		}
		var r inboundLogRow
		_, err = pgx.ForEachRow(rows, []any{&r.Name, &r.Outcome, &r.Status, &r.Dedupe, &r.EventID, &r.Error}, func() error {
			out = append(out, r)
			return nil
		})
		return err
	})
	return out
}

func codeOf(err error) contract.Code {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

// svcDirectory 在 fakeDirectory 上实现 ServiceUsers。
type svcDirectory struct {
	*fakeDirectory
	users map[string]uuid.UUID
}

func (d svcDirectory) ServiceUserByName(_ context.Context, name string) (uuid.UUID, bool, error) {
	id, ok := d.users[name]
	return id, ok, nil
}

func TestInboundCallMode(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	te := newTestEnv(t)
	cap := te.key + ".ticket.create"
	te.publish(t, 1, inboundRes("gitlab", "inb_1", `{"auth":{"type":"token","secretRef":"gl","header":"X-Gitlab-Token"},
		"when":"request.body.action == 'open'","dedupe":"string(request.body.id)","rateLimit":5,
		"call":{"capability":"`+cap+`","args":"{'title': request.body.title, 'source': request.headers['x-src']}"},
		"response":{"body":"{'ticketId': result.id}"}}`))
	kr := te.withOutbound(t)
	te.putSecret(t, kr, "gl", "inbound", "tok-1")
	te.caps[cap] = [2]bool{false, true}
	ctx := context.Background()
	req := func(tok, body string) InboundRequest {
		return InboundRequest{Method: "POST", ContentType: "application/json", RemoteIP: "203.0.113.5",
			Headers: map[string]string{"x-gitlab-token": tok, "x-src": "gitlab"}, Body: []byte(body)}
	}
	res, err := te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "gitlab", req("tok-1", `{"action":"open","id":42,"title":"服务器宕机"}`))
	if err != nil || res.Status != 200 {
		t.Fatalf("call：%+v %v", res, err)
	}
	if m, _ := res.Body.(map[string]any); m["ticketId"] != "r1" {
		t.Fatalf("响应体 %+v", res.Body)
	}
	calls := te.inv.Calls()
	if len(calls) != 1 || calls[0].Cap != cap || calls[0].Args["title"] != "服务器宕机" || calls[0].Args["source"] != "gitlab" {
		t.Fatalf("调用 %+v", calls)
	}
	p := calls[0].P
	if p.UserID != contract.SystemUserID || p.Channel != contract.ChannelWorkflow || p.ClientID != "inbound:inb_1" || p.App != te.key {
		t.Fatalf("执行身份 %+v", p)
	}
	if k := calls[0].Args["idempotency_key"]; k != inboundDedupeKey("inb_1", "42") {
		t.Fatalf("幂等键 %v", k)
	}
	// when 为假 → 202 ignored，不调用
	res, err = te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "gitlab", req("tok-1", `{"action":"close","id":43}`))
	if err != nil || res.Status != 202 || len(te.inv.Calls()) != 1 {
		t.Fatalf("ignored：%+v %v", res, err)
	}
	// 令牌错误 → 401；同一秒内的第二次失败不再记日志
	for range 2 {
		if _, err = te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "gitlab", req("bad", `{}`)); codeOf(err) != contract.CodeUnauthenticated {
			t.Fatalf("应 401：%v", err)
		}
	}
	// 能力返回错误 → 原样返回并记 failed
	te.inv.respond = func(invokedCall) (*contract.Result, error) {
		return nil, contract.Errorf(contract.CodeValidationFailed, "标题必填")
	}
	if _, err = te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "gitlab", req("tok-1", `{"action":"open","id":44}`)); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("能力错误：%v", err)
	}
	// 限流：rateLimit 5，前面已用 5 次
	if _, err = te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "gitlab", req("tok-1", `{}`)); codeOf(err) != contract.CodeRateLimited {
		t.Fatalf("应限流：%v", err)
	}
	logs := te.inboundLogs(t)
	got := []string{}
	for _, l := range logs {
		got = append(got, l.Outcome)
	}
	if strings.Join(got, ",") != "accepted,ignored,rejected,failed" || logs[0].Dedupe == nil || logs[2].Status != 401 || logs[3].Status != 422 {
		t.Fatalf("日志 %v", got)
	}
	// 不存在的接口与未发布的应用 → 404
	if _, err = te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "nope", req("tok-1", `{}`)); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("应 404：%v", err)
	}
}

func TestInboundGuards(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	te := newTestEnv(t)
	cap := te.key + ".ticket.create"
	te.publish(t, 1,
		inboundRes("ip", "inb_ip", `{"auth":{"type":"token","secretRef":"k"},"ipAllowlist":["10.0.0.0/8"],"call":{"capability":"`+cap+`"}}`),
		inboundRes("small", "inb_small", `{"auth":{"type":"token","secretRef":"k"},"maxBodyBytes":10,"call":{"capability":"`+cap+`"}}`),
		inboundRes("nosecret", "inb_ns", `{"auth":{"type":"token","secretRef":"missing"},"call":{"capability":"`+cap+`"}}`),
		inboundRes("svc", "inb_svc", `{"auth":{"type":"token","secretRef":"k"},"runAs":"bot","call":{"capability":"`+cap+`"}}`),
		inboundRes("off", "inb_off", `{"enabled":false,"auth":{"type":"token","secretRef":"k"},"call":{"capability":"`+cap+`"}}`),
		inboundRes("hmac", "inb_h", `{"auth":{"type":"hmac","secretRef":"k","header":"X-Sig","prefix":"sha256="},"accept":"form","call":{"capability":"`+cap+`","args":"{'title': request.body.t}"}}`))
	kr := te.withOutbound(t)
	te.putSecret(t, kr, "k", "inbound", "secret")
	te.caps[cap] = [2]bool{false, true}
	ctx := context.Background()
	tok := map[string]string{"x-token": "secret"}
	in := func(ip string, body string) InboundRequest {
		return InboundRequest{Method: "POST", RemoteIP: ip, Headers: tok, Body: []byte(body)}
	}
	if _, err := te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "ip", in("8.8.8.8", `{}`)); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("IP 白名单：%v", err)
	}
	if res, err := te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "ip", in("10.1.1.1", `{}`)); err != nil || res.Status != 200 {
		t.Fatalf("白名单内：%+v %v", res, err)
	}
	if res, err := te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "small", in("1.1.1.1", `{"a":"0123456789"}`)); err != nil || res.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("请求体上限：%+v %v", res, err)
	}
	if _, err := te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "nosecret", in("1.1.1.1", `{}`)); codeOf(err) != contract.CodeUnavailable {
		t.Fatalf("密钥未设置：%v", err)
	}
	if _, err := te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "svc", in("1.1.1.1", `{}`)); codeOf(err) != contract.CodeUnavailable {
		t.Fatalf("服务账号无法解析：%v", err)
	}
	if _, err := te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "off", in("1.1.1.1", `{}`)); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("停用：%v", err)
	}
	bot := uuid.Must(uuid.NewV7())
	te.deps.Directory = svcDirectory{fakeDirectory: te.dir, users: map[string]uuid.UUID{"bot": bot}}
	te.rebuild(t)
	if res, err := te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "svc", in("1.1.1.1", `{}`)); err != nil || res.Status != 200 {
		t.Fatalf("服务账号：%+v %v", res, err)
	}
	calls := te.inv.Calls()
	if calls[len(calls)-1].P.UserID != bot {
		t.Fatalf("应以服务账号执行：%+v", calls[len(calls)-1].P)
	}
	body := "t=%E6%89%93%E5%8D%B0&x=1"
	sig := "sha256=" + hmacHex("secret", body)
	res, err := te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "hmac", InboundRequest{Method: "POST", Headers: map[string]string{"x-sig": sig}, Body: []byte(body)})
	if err != nil || res.Status != 200 || te.inv.Calls()[len(te.inv.Calls())-1].Args["title"] != "打印" {
		t.Fatalf("hmac + form：%+v %v", res, err)
	}
}

func hmacHex(key, msg string) string {
	return strings.ToLower(hexUpper(mac(sha256.New, key, msg)))
}

func TestInboundEmitEmail(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	te := newTestEnv(t)
	te.publish(t, 1, inboundRes("mail_in", "inb_m", `{"auth":{"type":"token","secretRef":"mail"},"accept":"email","dedupe":"request.email.messageId","emit":{}}`))
	kr := te.withOutbound(t)
	te.putSecret(t, kr, "mail", "inbound", "m-1")
	ctx := context.Background()
	raw := strings.ReplaceAll("From: =?UTF-8?B?5byg5LiJ?= <zs@example.com>\nSubject: =?UTF-8?B?5omT5Y2w5py65Z2P5LqG?=\nMessage-ID: <m1@x>\nContent-Type: text/plain; charset=utf-8\n\n三楼\n", "\n", "\r\n")
	in := InboundRequest{Method: "POST", ContentType: "message/rfc822", Headers: map[string]string{"x-token": "m-1"}, Body: []byte(raw)}
	res, err := te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "mail_in", in)
	if err != nil || res.Status != 202 {
		t.Fatalf("emit：%+v %v", res, err)
	}
	id := res.Body.(map[string]any)["eventId"].(string)
	var evJSON []byte
	te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT event FROM `+te.names.SysSchema+`.outbox WHERE id = $1`, id).Scan(&evJSON)
	})
	ev := ev(t, string(evJSON))
	if ev.Type != EventTypePrefix(te.env.APIGroup)+".inbound.received" || ev.Subject != te.key+"/mail_in" {
		t.Fatalf("事件 %s %s", ev.Type, ev.Subject)
	}
	data := ev.generic()["data"].(map[string]any)
	email := data["request"].(map[string]any)["email"].(map[string]any)
	if data["inbound"] != "mail_in" || email["subject"] != "打印机坏了" || email["from"].(map[string]any)["name"] != "张三" {
		t.Fatalf("事件数据 %+v", data)
	}
	if _, ok := data["request"].(map[string]any)["raw"]; ok {
		t.Fatal("事件不应包含原始请求体")
	}
	res, err = te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "mail_in", in)
	if err != nil || res.Status != 200 || res.Body.(map[string]any)["duplicate"] != true {
		t.Fatalf("重复投递：%+v %v", res, err)
	}
	if _, err := te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "mail_in", InboundRequest{Headers: in.Headers, Body: []byte("garbage")}); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("无效邮件：%v", err)
	}
	logs := te.inboundLogs(t)
	if len(logs) != 3 || logs[0].Outcome != "accepted" || logs[0].EventID == nil || logs[1].Outcome != "duplicate" || logs[2].Outcome != "failed" {
		t.Fatalf("日志 %+v", logs)
	}
	// 30 天前的日志被清理
	if err := store.MigratorTx(ctx, te.env.Migrator, store.MigratorTxOptions{Role: te.names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE `+te.names.SysSchema+`.inbound_log SET at = now() - interval '31 days' WHERE outcome = 'failed'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.app SET status = 'active' WHERE key = $1`, te.key)
		return err
	})
	if err := te.e.CleanInboundLog(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(te.inboundLogs(t)); n != 2 {
		t.Fatalf("清理后应剩 2 条，实际 %d", n)
	}
}

func TestInboundTestEnv(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	te := newTestEnvIn(t, contract.EnvTest)
	cap := te.key + ".ticket.create"
	te.publish(t, 1, inboundRes("gitlab", "inb_1", `{"auth":{"type":"token","secretRef":"gl"},"call":{"capability":"`+cap+`"}}`))
	kr := te.withOutbound(t)
	te.putSecret(t, kr, "gl", "inbound", "tok")
	te.caps[cap] = [2]bool{false, true}
	res, err := te.e.ReceiveInbound(context.Background(), contract.EnvTest, te.key, "gitlab",
		InboundRequest{Headers: map[string]string{"x-token": "tok"}, Body: []byte(`{}`)})
	if err != nil || res.Status != 200 {
		t.Fatalf("测试版：%+v %v", res, err)
	}
	if p := te.inv.Calls()[0].P; p.Env != contract.EnvTest || p.App != te.key {
		t.Fatalf("测试版执行身份 %+v", p)
	}
	if _, err := te.e.ReceiveInbound(context.Background(), contract.EnvProd, te.key, "gitlab",
		InboundRequest{Headers: map[string]string{"x-token": "tok"}, Body: []byte(`{}`)}); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("正式版未发布应 404：%v", err)
	}
	_ = time.Now
}

func TestInboundCapabilities(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	te, _, _ := newPublicEnv(t, `{"object":"ticket","fields":["title"],"antiSpam":{"proofOfWork":0,"minSeconds":0}}`)
	te.publish(t, 2, `{"apiVersion":"zeokeel.com/v1","kind":"Application","metadata":{"name":"itsm","id":"app_1"},"spec":{"timezone":"Asia/Shanghai"}}`,
		repairObject, publicFormRes(`{"object":"ticket","fields":["title"],"antiSpam":{"proofOfWork":0,"minSeconds":0}}`),
		inboundRes("mail_in", "inb_m", `{"auth":{"type":"token","secretRef":"mail"},"accept":"email","emit":{}}`))
	ctx := context.Background()
	if _, err := te.e.ReceiveInbound(ctx, contract.EnvProd, te.key, "mail_in", InboundRequest{Headers: map[string]string{"x-token": "x"}}); err == nil {
		t.Fatal("密钥未设置应失败")
	}
	specs := map[string]contract.CapabilitySpec{}
	for _, s := range te.e.AppCapabilities(te.app) {
		specs[s.ID] = s
	}
	list, logs := specs[te.key+".inbound.list"], specs[te.key+".inbound.logs"]
	if list.Handler == nil || logs.Handler == nil || list.Kind != contract.KindQuery {
		t.Fatal("缺少 inbound.list / inbound.logs")
	}
	admin := &contract.Principal{UserID: contract.SystemUserID, App: te.key, Channel: contract.ChannelUI}
	res, err := list.Handler(ctx, &contract.Call{Principal: admin, Args: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Value)
	s := string(b)
	if !strings.Contains(s, `"url":"https://paas.example.com/hooks/`+te.key+`/mail_in"`) || !strings.Contains(s, `"url":"https://paas.example.com/p/`+te.key+`/repair"`) ||
		!strings.Contains(s, `"failed24h":1`) || !strings.Contains(s, `"secretRef":"mail"`) {
		t.Fatalf("inbound.list %s", s)
	}
	res, err = logs.Handler(ctx, &contract.Call{Principal: admin, Args: []byte(`{"name":"mail_in","limit":1}`)})
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(res.Value)
	if !strings.Contains(string(b), `"outcome":"rejected"`) || !strings.Contains(string(b), `"nextBefore"`) {
		t.Fatalf("inbound.logs %s", b)
	}
	other := &contract.Principal{UserID: uuid.Must(uuid.NewV7()), App: te.key, Channel: contract.ChannelUI}
	if _, err := logs.Handler(ctx, &contract.Call{Principal: other, Args: []byte(`{}`)}); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("非管理员：%v", err)
	}
}

// 入站日志按月分区（ADR-532）：整月早于 30 天的分区由每日分区维护删除，保留期内的分区保留。
func TestInboundLogPartitionExpiry(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	te := newTestEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()
	old := time.Date(now.Year(), now.Month()-3, 1, 0, 0, 0, 0, time.UTC)
	if err := store.MigratorTx(ctx, te.env.Migrator, store.MigratorTxOptions{Role: te.names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		return store.EnsureMonthlyPartitions(ctx, tx, te.names.SysSchema, "inbound_log", old, 0)
	}); err != nil {
		t.Fatal(err)
	}
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.app SET status = 'active' WHERE key = $1`, te.key)
		return err
	})
	if err := te.e.RunSystemTask(ctx, "partition_maintenance"); err != nil {
		t.Fatal(err)
	}
	exists := func(name string) bool {
		var ok bool
		if err := store.MigratorTx(ctx, te.env.Migrator, store.MigratorTxOptions{Role: te.names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&ok)
		}); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if exists(te.names.SysSchema + ".inbound_log_" + old.Format("200601")) {
		t.Error("30 天前的整月分区应删除")
	}
	if !exists(te.names.SysSchema + ".inbound_log_" + now.Format("200601")) {
		t.Error("当月分区应保留")
	}
}
