package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/obs"
)

// ADR-467：最外层 obs.HTTPMiddleware 生成的请求 ID 贯穿访问日志、响应头、registry 请求信息与错误结构的 traceId。
func TestRequestIDSharedWithAccessLog(t *testing.T) {
	var buf bytes.Buffer
	log, err := obs.NewLogger(&buf, obs.LogOptions{Level: "info", Format: "json", Instance: "i"})
	if err != nil {
		t.Fatal(err)
	}
	nf := contract.Errorf(contract.CodeNotFound, "能力 x.y 不存在")
	nf.Details = map[string]any{"reason": "capability_not_found"}
	reg := &fakeReg{err: nf}
	h := obs.HTTPMiddleware(log, nil, newServer(t, reg, nil))
	resp, m, raw := do(t, h, http.MethodPost, "/api/call/x.y", `{}`)
	rid := resp.Header.Get("X-Request-Id")
	if rid == "" || m["traceId"] != rid || reg.calls[0].info.RequestID != rid {
		t.Fatalf("请求 ID 不一致：header=%q body=%s registry=%q", rid, raw, reg.calls[0].info.RequestID)
	}
	if !strings.Contains(buf.String(), `"request_id":"`+rid+`"`) {
		t.Fatalf("访问日志里搜不到编号 %s：%s", rid, buf.String())
	}
	// 合法的入站 X-Request-Id 仍沿用
	resp, m, _ = do(t, h, http.MethodPost, "/api/call/x.y", `{}`, func(r *http.Request) { r.Header.Set("X-Request-Id", "req-7") })
	if resp.Header.Get("X-Request-Id") != "req-7" || m["traceId"] != "req-7" {
		t.Fatalf("入站请求 ID 未沿用：%v %v", resp.Header.Get("X-Request-Id"), m)
	}
}

// ADR-467：所有错误响应（不只是 internal）都带 traceId，且等于 X-Request-Id。
func TestAllErrorsCarryTraceID(t *testing.T) {
	cases := []struct {
		name string
		reg  *fakeReg
		sess contract.SessionVerifier
		opts []reqOpt
		code string
	}{
		{"registry not_found", &fakeReg{err: contract.Errorf(contract.CodeNotFound, "x")}, nil, nil, "not_found"},
		{"registry forbidden", &fakeReg{err: contract.Errorf(contract.CodeForbidden, "x")}, nil, nil, "forbidden"},
		{"origin", &fakeReg{}, nil, []reqOpt{withOrigin("https://evil.example")}, "forbidden"},
		{"no session", &fakeReg{}, nil, []reqOpt{noCookie()}, "unauthenticated"},
		{"content-type", &fakeReg{}, nil, []reqOpt{withCT("text/plain")}, "invalid_input"},
	}
	for _, c := range cases {
		resp, m, raw := do(t, newServer(t, c.reg, c.sess), http.MethodPost, "/api/call/x.y", `{}`, c.opts...)
		rid := resp.Header.Get("X-Request-Id")
		if m["code"] != c.code || rid == "" || m["traceId"] != rid {
			t.Errorf("%s: header=%q body=%s", c.name, rid, raw)
		}
	}
	// SSE 的 error 事件同样带 traceId
	reg := &fakeReg{err: contract.Errorf(contract.CodeNotFound, "x")}
	resp, _, raw := do(t, newServer(t, reg, nil), http.MethodPost, "/api/call/x.y", `{}`,
		func(r *http.Request) {
			r.Header.Set("Accept", "text/event-stream")
			r.Header.Set("X-Request-Id", "req-s")
		})
	if !strings.Contains(raw, `"traceId":"req-s"`) {
		t.Fatalf("SSE 错误事件缺 traceId：%d %s", resp.StatusCode, raw)
	}
}

// D：列出能力失败时只记录一次 request_id（上下文里已有，不再手动重复传）。
func TestCapabilitiesInternalLogsRequestIDOnce(t *testing.T) {
	var buf bytes.Buffer
	log, err := obs.NewLogger(&buf, obs.LogOptions{Level: "info", Format: "json", Instance: "i"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Registry: &fakeReg{listErr: errors.New("db down")}, Sessions: fakeSessions{}, PublicURL: site + "/", Logger: log})
	if err != nil {
		t.Fatal(err)
	}
	resp, m, _ := do(t, obs.HTTPMiddleware(log, nil, s), http.MethodGet, "/api/capabilities", "")
	if resp.StatusCode != 500 || m["traceId"] != resp.Header.Get("X-Request-Id") {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if strings.Contains(line, "列出能力失败") && strings.Count(line, `"request_id"`) != 1 {
			t.Fatalf("request_id 重复：%s", line)
		}
	}
	if !strings.Contains(buf.String(), "列出能力失败") {
		t.Fatalf("未记录内部错误：%s", buf.String())
	}
}

// 外部入口（入站接口/公开表单）的 4xx 同样带 traceId。
func TestExternalErrorsCarryTraceID(t *testing.T) {
	b := &fakeBackend{err: contract.Errorf(contract.CodeUnauthenticated, "签名不匹配")}
	h := newExt(t, b, nil)
	for _, p := range []string{"/hooks/itsm/x", "/hooks/Bad/x"} {
		r := httptest.NewRequest("POST", p, strings.NewReader(`{}`))
		r.Header.Set("X-Request-Id", "req-e")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var ce contract.Error
		_ = json.Unmarshal(w.Body.Bytes(), &ce)
		if ce.TraceID != "req-e" || w.Header().Get("X-Request-Id") != "req-e" {
			t.Errorf("%s: %d %s", p, w.Code, w.Body)
		}
	}
}
