package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ADR-467：所有错误都带 traceId（不只是 internal），便于用户凭编号查日志。
func TestPublicErrorAllCodesCarryTraceID(t *testing.T) {
	s := querySpec("crm", "crm.a.locked")
	s.Handler = func(context.Context, *contract.Call) (*contract.Result, error) {
		return nil, contract.Errorf(contract.CodeRecordLocked, "记录处于审批锁定中")
	}
	e := newEnv(t, nil, AppCapabilities{App: "crm", Specs: []contract.CapabilitySpec{s}})
	rctx := WithRequestInfo(ctx, RequestInfo{RequestID: "r-4xx"})
	for _, id := range []string{"crm.a.locked", "crm.a.missing"} {
		_, err := e.reg.Invoke(rctx, uiP(), id, nil)
		var ce *contract.Error
		if !errors.As(err, &ce) || ce.TraceID != "r-4xx" {
			t.Fatalf("%s: 缺 traceId：%+v", id, err)
		}
	}
	// 取消/超时映射成 unavailable 时同样带编号
	s2 := querySpec("crm", "crm.a.deadline")
	s2.Handler = func(context.Context, *contract.Call) (*contract.Result, error) { return nil, context.DeadlineExceeded }
	e = newEnv(t, nil, AppCapabilities{App: "crm", Specs: []contract.CapabilitySpec{s2}})
	_, err := e.reg.Invoke(rctx, uiP(), "crm.a.deadline", nil)
	if ce := contract.AsError(err); ce.Code != contract.CodeUnavailable || ce.TraceID != "r-4xx" {
		t.Fatalf("%+v", ce)
	}
}

// ADR-467：capability_not_found 记一条 Warn 日志（capability、env、app、channel、request_id），调用日志记录 reason 与 message。
func TestCapabilityNotFoundLogged(t *testing.T) {
	e := newEnv(t, nil, AppCapabilities{App: "crm", Specs: []contract.CapabilitySpec{querySpec("crm", "crm.a.x")}})
	var buf bytes.Buffer
	e.reg.deps.Logger = slog.New(slog.NewJSONHandler(&buf, nil))
	p := uiP()
	p.Env = contract.EnvTest
	_, err := e.reg.Invoke(WithRequestInfo(ctx, RequestInfo{RequestID: "r-nf"}), p, "crm.a.nope", nil)
	if contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("%v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &m); err != nil {
		t.Fatalf("应恰好一条日志：%v %s", err, buf.String())
	}
	if m["level"] != "WARN" || m["capability"] != "crm.a.nope" || m["env"] != "test" || m["app"] != "crm" ||
		m["channel"] != "ui" || m["request_id"] != "r-nf" || m["reason"] != ReasonCapabilityNotFound {
		t.Fatalf("日志字段 %v", m)
	}
	l := e.log.last(t)
	if l.ErrorCode != contract.CodeNotFound || l.ErrorReason != ReasonCapabilityNotFound || l.ErrorMessage != "能力 crm.a.nope 不存在" || l.TraceID != "r-nf" {
		t.Fatalf("调用日志 %+v", l)
	}
	// 平台能力不存在时 app 为空
	buf.Reset()
	_, _ = e.reg.Invoke(ctx, uiP(), "platform.nope.x", nil)
	if !strings.Contains(buf.String(), `"capability":"platform.nope.x"`) || strings.Contains(buf.String(), `"app":"platform"`) {
		t.Fatalf("%s", buf.String())
	}
	// 其他 4xx 不记 Warn（避免日志被正常的校验失败刷屏）
	buf.Reset()
	_, _ = e.reg.Invoke(ctx, nil, "crm.a.x", nil)
	if buf.Len() != 0 {
		t.Fatalf("未认证不应记日志：%s", buf.String())
	}
}

// C：调用日志的 error_message 对 internal 存内部原因摘要（脱敏、截断到 2000 字符），对外错误存 message。
func TestCallLogErrorMessage(t *testing.T) {
	long := strings.Repeat("长", 3000)
	mk := func(id string, err error) contract.CapabilitySpec {
		s := querySpec("crm", id)
		s.Handler = func(context.Context, *contract.Call) (*contract.Result, error) { return nil, err }
		return s
	}
	e := newEnv(t, nil, AppCapabilities{App: "crm", Specs: []contract.CapabilitySpec{
		mk("crm.a.plain", errors.New(`连接数据库: postgres://app:s3cr3t@db:5432/x password=hunter2 token: abc123 Authorization: Bearer eyJhbGciOi.xyz api_key="k-999"`)),
		mk("crm.a.long", errors.New(long)),
		mk("crm.a.locked", contract.Errorf(contract.CodeRecordLocked, "记录处于审批锁定中")),
	}})
	ce := contract.AsError(err2(e.reg.Invoke(ctx, uiP(), "crm.a.plain", nil)))
	if ce.Message != "内部错误" {
		t.Fatalf("对外不暴露内部原因：%+v", ce)
	}
	l := e.log.last(t)
	if l.ErrorCode != contract.CodeInternal || !strings.Contains(l.ErrorMessage, "连接数据库") {
		t.Fatalf("应记录内部原因摘要：%+v", l)
	}
	for _, secret := range []string{"s3cr3t", "hunter2", "abc123", "eyJhbGciOi", "k-999"} {
		if strings.Contains(l.ErrorMessage, secret) {
			t.Errorf("内部原因含密钥 %q：%s", secret, l.ErrorMessage)
		}
	}
	_, _ = e.reg.Invoke(ctx, uiP(), "crm.a.long", nil)
	if l := e.log.last(t); utf8.RuneCountInString(l.ErrorMessage) != 2000 || !utf8.ValidString(l.ErrorMessage) {
		t.Fatalf("应截断到 2000 字符：%d", utf8.RuneCountInString(l.ErrorMessage))
	}
	_, _ = e.reg.Invoke(ctx, uiP(), "crm.a.locked", nil)
	if l := e.log.last(t); l.ErrorMessage != "记录处于审批锁定中" || l.ErrorReason != "" {
		t.Fatalf("%+v", l)
	}
	_, _ = e.reg.Invoke(ctx, uiP(), "crm.a.x", nil)
	if l := e.log.last(t); l.Outcome == "ok" && (l.ErrorMessage != "" || l.ErrorReason != "") {
		t.Fatalf("成功调用不应有错误信息：%+v", l)
	}
}
