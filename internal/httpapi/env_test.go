package httpapi

import (
	"net/http"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第 10.11 节：ZeoKeel-Env: test 使本次调用的 Principal.Env = test；ZeoKeel-Act-As 设置 Principal.ActAs（只在测试环境中有效）。
func TestCallEnvHeaders(t *testing.T) {
	reg := &fakeReg{res: &contract.Result{Value: map[string]any{}}}
	h := newServer(t, reg, nil)
	hdr := func(k, v string) reqOpt { return func(r *http.Request) { r.Header.Set(k, v) } }

	resp, _, _ := do(t, h, http.MethodPost, "/api/call/crm.lead.query", `{}`, hdr(HeaderEnv, "test"), hdr(HeaderActAs, "sales"))
	if resp.StatusCode != 200 {
		t.Fatalf("%d", resp.StatusCode)
	}
	if p := reg.calls[0].p; p.Env != contract.EnvTest || p.ActAs != "sales" {
		t.Fatalf("Principal = %+v", p)
	}

	// 不带头：正式版
	do(t, h, http.MethodPost, "/api/call/crm.lead.query", `{}`)
	if p := reg.calls[1].p; p.Env != contract.EnvProd || p.ActAs != "" {
		t.Fatalf("Principal = %+v", p)
	}

	// 只接受 test：其他值 invalid_input，不调用
	resp, m, _ := do(t, h, http.MethodPost, "/api/call/crm.lead.query", `{}`, hdr(HeaderEnv, "prod"))
	if resp.StatusCode != 400 || m["code"] != "invalid_input" || len(reg.calls) != 2 {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}

	// Act-As 不带 Env：原样传给 registry（第 ② 步对正式版返回 forbidden）
	do(t, h, http.MethodPost, "/api/call/crm.lead.query", `{}`, hdr(HeaderActAs, "sales"))
	if p := reg.calls[2].p; p.Env != contract.EnvProd || p.ActAs != "sales" {
		t.Fatalf("Principal = %+v", p)
	}
}

// /api/capabilities?app=<key>&env=test 返回测试环境的能力（注册表中的应用引用 "<key>@test"）。
func TestCapabilitiesEnv(t *testing.T) {
	reg := &fakeReg{}
	h := newServer(t, reg, nil)
	resp, _, _ := do(t, h, http.MethodGet, "/api/capabilities?app=crm&env=test", "")
	if resp.StatusCode != 200 || reg.listApp != "crm@test" || reg.listP.Env != contract.EnvTest {
		t.Fatalf("%d app=%q p=%+v", resp.StatusCode, reg.listApp, reg.listP)
	}
	resp, _, _ = do(t, h, http.MethodGet, "/api/capabilities?app=crm", "", func(r *http.Request) { r.Header.Set(HeaderEnv, "test") })
	if resp.StatusCode != 200 || reg.listApp != "crm@test" {
		t.Fatalf("请求头同样有效：%q", reg.listApp)
	}
	resp, _, _ = do(t, h, http.MethodGet, "/api/capabilities?app=crm&env=prod", "")
	if resp.StatusCode != 200 || reg.listApp != "crm" {
		t.Fatalf("env=prod 为正式版：%q", reg.listApp)
	}
	resp, m, _ := do(t, h, http.MethodGet, "/api/capabilities?app=crm&env=dev", "")
	if resp.StatusCode != 400 || m["code"] != "invalid_input" {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}
}
