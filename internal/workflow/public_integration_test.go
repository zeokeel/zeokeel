package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type bodyMailer struct {
	mu    sync.Mutex
	mails []string // "收件人|标题|正文"
}

func (m *bodyMailer) Send(_ context.Context, to []string, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mails = append(m.mails, strings.Join(to, ",")+"|"+subject+"|"+body)
	return nil
}

func (m *bodyMailer) last() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.mails) == 0 {
		return ""
	}
	return m.mails[len(m.mails)-1]
}

func publicFormRes(spec string) string {
	return `{"apiVersion":"paas.example.com/v1","kind":"PublicForm","metadata":{"name":"repair","id":"pbf_1","title":"设备报修"},"spec":` + spec + `}`
}

const repairObject = `{"apiVersion":"paas.example.com/v1","kind":"Object","metadata":{"name":"ticket","id":"obj_t"},"spec":{"schema":{"type":"object",
"required":["title"],"properties":{
"title":{"type":"string","title":"标题"},
"number":{"type":"string","title":"编号","readOnly":true,"x-zeokeel-type":"autonumber"},
"contact_email":{"type":"string","format":"email","title":"邮箱"},
"photos":{"type":"array","title":"照片","x-zeokeel-type":"multifile","items":{"type":"string","format":"uuid"}},
"source":{"type":"string","title":"来源"},
"status":{"type":"string","title":"状态","oneOf":[{"const":"new","title":"待处理"},{"const":"done","title":"已解决"}]}}}}}`

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newPublicEnv(t *testing.T, spec string) (*testEnv, *clock, *bodyMailer) {
	t.Helper()
	te := newTestEnv(t)
	te.publish(t, 1, `{"apiVersion":"paas.example.com/v1","kind":"Application","metadata":{"name":"itsm","id":"app_1","title":"IT 服务台"},"spec":{"timezone":"Asia/Shanghai","branding":{"primaryColor":"#0F766E"}}}`,
		repairObject, publicFormRes(spec))
	clk := &clock{t: time.Now()}
	m := &bodyMailer{}
	te.deps.Signer = testSigner(t)
	te.deps.Now = clk.now
	te.deps.Mailer = m
	te.deps.PublicURL = "https://paas.example.com"
	te.rebuild(t)
	te.caps[te.key+".ticket.create"] = [2]bool{false, true}
	te.status = "new"
	te.inv.respond = func(c invokedCall) (*contract.Result, error) {
		switch {
		case strings.HasSuffix(c.Cap, ".file.upload"):
			return &contract.Result{Value: map[string]any{"fileId": "0193a5c0-0000-7000-8000-0000000000f1", "status": "uploading",
				"uploadUrl": "https://paas.example.com/files/x/1", "uploadToken": "ut"}}, nil
		case strings.HasSuffix(c.Cap, ".get"):
			return &contract.Result{Value: map[string]any{"id": c.Args["id"], "number": "T-0007", "status": te.status, "title": "秘密", "created_at": "2026-12-12T00:00:00Z"}}, nil
		}
		// 与真实写入能力一致：create 只返回 id 与 row_version，成功提示中的字段值要另行读取（ADR-089）
		return &contract.Result{Value: map[string]any{"id": "0193a5c0-0000-7000-8000-0000000000a1", "row_version": 1}}, nil
	}
	return te, clk, m
}

func submit(t *testing.T, te *testEnv, in map[string]any, ip string) (map[string]any, error) {
	t.Helper()
	b, _ := json.Marshal(in)
	return te.e.PublicSubmit(context.Background(), te.key, "repair", b, ip)
}

func solvePoW(challenge string, bits int) string {
	for i := 0; ; i++ {
		if leadingZeroBits(sha256.Sum256([]byte(challenge+strconv.Itoa(i)))) >= bits {
			return strconv.Itoa(i)
		}
	}
}

func TestPublicFormSubmit(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	te, clk, _ := newPublicEnv(t, `{"object":"ticket","fields":["title","contact_email"],"defaults":{"source":"'portal'","status":"'new'"},
		"antiSpam":{"proofOfWork":4,"minSeconds":3,"perIpPerHour":3,"perDay":2},"success":"已收到，编号 {number}（{status}）","status":{"fields":["number","status","created_at"]}}`)
	ctx := context.Background()
	info, err := te.e.PublicFormInfo(ctx, te.key, "repair", "1.1.1.1")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(info)
	if !strings.Contains(string(b), `"title":"设备报修"`) || !strings.Contains(string(b), `"primaryColor":"#0F766E"`) || !strings.Contains(string(b), `"title":"IT 服务台"`) ||
		strings.Contains(string(b), `"source"`) || info["open"] != true || info["formToken"] == "" {
		t.Fatalf("表单信息 %s", b)
	}
	tok, ch := info["formToken"].(string), info["challenge"].(string)
	nonce := solvePoW(ch, 4)
	good := map[string]any{"formToken": tok, "nonce": nonce, "values": map[string]any{"title": "打印机卡纸", "contact_email": "a@b.cn", "source": "hack"}}
	// 填写太快
	if _, err := submit(t, te, good, "1.1.1.1"); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("最短填写时间：%v", err)
	}
	clk.add(5 * time.Second)
	// 蜜罐
	hp := map[string]any{"formToken": tok, "nonce": nonce, "values": good["values"], "website": "http://spam"}
	if _, err := submit(t, te, hp, "1.1.1.1"); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("蜜罐：%v", err)
	}
	// 工作量证明错误
	bad := map[string]any{"formToken": tok, "nonce": "x", "values": good["values"]}
	if leadingZeroBits(sha256.Sum256([]byte(ch+"x"))) < 4 {
		if _, err := submit(t, te, bad, "1.1.1.1"); codeOf(err) != contract.CodeValidationFailed {
			t.Fatalf("工作量证明：%v", err)
		}
	}
	out, err := submit(t, te, good, "2.2.2.2")
	if err != nil {
		t.Fatal(err)
	}
	if out["message"] != "已收到，编号 T-0007（待处理）" || !strings.HasPrefix(out["statusUrl"].(string), "https://paas.example.com/p/s/") {
		t.Fatalf("提交结果 %+v", out)
	}
	calls := te.inv.Calls()
	var last invokedCall
	for _, c := range calls {
		if c.Cap == te.key+".ticket.create" {
			last = c
		}
	}
	if last.Cap != te.key+".ticket.create" || last.Args["source"] != "portal" || last.Args["status"] != "new" || last.Args["title"] != "打印机卡纸" ||
		last.P.ClientID != "publicform:pbf_1" || last.P.Channel != contract.ChannelWorkflow || last.Args["idempotency_key"] == nil {
		t.Fatalf("创建调用 %+v %+v", last.Args, last.P)
	}
	// 同一 formToken 再次提交：幂等键相同（写入管道重放）
	if _, err := submit(t, te, good, "2.2.2.2"); err != nil {
		t.Fatal(err)
	}
	calls = te.inv.Calls()
	var again invokedCall
	for _, c := range calls {
		if c.Cap == te.key+".ticket.create" {
			again = c
		}
	}
	if again.Args["idempotency_key"] != last.Args["idempotency_key"] {
		t.Fatal("同一份表单的幂等键应相同")
	}
	// perDay = 2：已成功 2 次
	if _, err := submit(t, te, good, "3.3.3.3"); codeOf(err) != contract.CodeRateLimited {
		t.Fatalf("每天上限：%v", err)
	}
	// 进度页：只返回 status.fields，枚举显示为标题
	te.status = "done"
	st, err := te.e.PublicStatus(ctx, out["statusToken"].(string), "")
	if err != nil {
		t.Fatal(err)
	}
	sb, _ := json.Marshal(st)
	if strings.Contains(string(sb), "秘密") || !strings.Contains(string(sb), `"display":"已解决"`) || !strings.Contains(string(sb), `"title":"提交时间"`) {
		t.Fatalf("进度 %s", sb)
	}
	if _, err := te.e.PublicStatus(ctx, out["statusToken"].(string)+"x", ""); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("篡改的进度链接：%v", err)
	}
	// 过期的 formToken
	clk.add(3 * time.Hour)
	if _, err := submit(t, te, good, "4.4.4.4"); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("formToken 过期：%v", err)
	}
	logs := te.inboundLogs(t)
	accepted := 0
	for _, l := range logs {
		if l.Outcome == "accepted" {
			accepted++
		}
	}
	if accepted != 2 {
		t.Fatalf("日志 %+v", logs)
	}
}

func TestPublicFormPerIPAndClosed(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	te, clk, _ := newPublicEnv(t, `{"object":"ticket","fields":["title"],"antiSpam":{"proofOfWork":0,"minSeconds":0,"perIpPerHour":1}}`)
	ctx := context.Background()
	newTok := func() string {
		info, err := te.e.PublicFormInfo(ctx, te.key, "repair", "")
		if err != nil {
			t.Fatal(err)
		}
		return info["formToken"].(string)
	}
	in := map[string]any{"formToken": newTok(), "values": map[string]any{"title": "a"}}
	if out, err := submit(t, te, in, "9.9.9.9"); err != nil || out["statusUrl"] != nil || out["message"] != "提交成功，感谢你的填写。" {
		t.Fatalf("第一次：%+v %v", out, err)
	}
	in["formToken"] = newTok()
	if _, err := submit(t, te, in, "9.9.9.9"); codeOf(err) != contract.CodeRateLimited {
		t.Fatalf("每 IP 每小时：%v", err)
	}
	clk.add(61 * time.Minute)
	in["formToken"] = newTok()
	if _, err := submit(t, te, in, "9.9.9.9"); err != nil {
		t.Fatalf("一小时后：%v", err)
	}
	// 截止日期已过：页面显示已停止收集，提交被拒绝
	te.publish(t, 2, `{"apiVersion":"paas.example.com/v1","kind":"Application","metadata":{"name":"itsm","id":"app_1"},"spec":{"timezone":"Asia/Shanghai"}}`,
		repairObject, publicFormRes(`{"object":"ticket","fields":["title"],"until":"2020-01-01"}`))
	info, err := te.e.PublicFormInfo(ctx, te.key, "repair", "")
	if err != nil || info["open"] != false || info["formToken"] != nil {
		t.Fatalf("已截止：%+v %v", info, err)
	}
	if _, err := submit(t, te, in, "8.8.8.8"); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("截止后提交：%v", err)
	}
	if _, err := te.e.PublicFormInfo(ctx, te.key, "nope", ""); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("不存在：%v", err)
	}
}

var codeRe = regexp.MustCompile(`验证码是 (\d{6})`)

func TestPublicFormEmailCodeAndUpload(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	te, _, mailer := newPublicEnv(t, `{"object":"ticket","fields":["title","contact_email","photos"],"identity":{"mode":"email","emailField":"contact_email"},
		"antiSpam":{"proofOfWork":0,"minSeconds":0},"status":{"fields":["status"]}}`)
	ctx := context.Background()
	info, _ := te.e.PublicFormInfo(ctx, te.key, "repair", "")
	tok := info["formToken"].(string)
	call := func(f func(context.Context, string, string, json.RawMessage, string) (map[string]any, error), in map[string]any) (map[string]any, error) {
		b, _ := json.Marshal(in)
		return f(ctx, te.key, "repair", b, "5.5.5.5")
	}
	if _, err := call(te.e.PublicCode, map[string]any{"formToken": tok, "email": "bad"}); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("邮箱格式：%v", err)
	}
	cr, err := call(te.e.PublicCode, map[string]any{"formToken": tok, "email": "Li@Example.com"})
	if err != nil {
		t.Fatal(err)
	}
	m := codeRe.FindStringSubmatch(mailer.last())
	if m == nil || !strings.HasPrefix(mailer.last(), "li@example.com|") {
		t.Fatalf("验证码邮件 %q", mailer.last())
	}
	code := m[1]
	up, err := call(te.e.PublicUpload, map[string]any{"formToken": tok, "field": "photos", "name": "a.png", "size": 10, "mime": "image/png"})
	if err != nil || up["uploadUrl"] == nil || up["ref"] == nil {
		t.Fatalf("上传：%+v %v", up, err)
	}
	if _, err := call(te.e.PublicUpload, map[string]any{"formToken": tok, "field": "title", "name": "a.png", "size": 10, "mime": "image/png"}); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("非文件字段：%v", err)
	}
	values := map[string]any{"title": "投影仪", "contact_email": "li@example.com", "photos": []any{up["ref"]}}
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	if _, err := submit(t, te, map[string]any{"formToken": tok, "values": values, "code": wrong, "codeToken": cr["codeToken"]}, "5.5.5.5"); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("验证码错误：%v", err)
	}
	if _, err := submit(t, te, map[string]any{"formToken": tok, "values": map[string]any{"title": "x", "contact_email": "li@example.com", "photos": []any{"forged"}},
		"code": code, "codeToken": cr["codeToken"]}, "5.5.5.5"); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("伪造的附件引用：%v", err)
	}
	out, err := submit(t, te, map[string]any{"formToken": tok, "values": values, "code": code, "codeToken": cr["codeToken"]}, "5.5.5.5")
	if err != nil {
		t.Fatal(err)
	}
	calls := te.inv.Calls()
	args := calls[len(calls)-1].Args
	if p, _ := args["photos"].([]any); len(p) != 1 || p[0] != "0193a5c0-0000-7000-8000-0000000000f1" {
		t.Fatalf("附件应换回文件 ID：%+v", args)
	}
	if !strings.Contains(mailer.last(), out["statusUrl"].(string)) || !strings.HasPrefix(mailer.last(), "li@example.com|") {
		t.Fatalf("进度链接邮件 %q", mailer.last())
	}
}
