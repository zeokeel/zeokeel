package workflow

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func connectorResource(name, spec string) string {
	return `{"apiVersion":"paas.example.com/v1","kind":"Connector","metadata":{"name":"` + name + `","id":"con_` + name + `"},"spec":` + spec + `}`
}

func (te *testEnv) httpFixture(t *testing.T, auth, do string) *fakeEndpoint {
	t.Helper()
	kr := te.withOutbound(t)
	ep := newFakeEndpoint(t)
	te.putSecret(t, kr, "erp_tok", "connector", "tok-1")
	te.putSecret(t, kr, "erp_basic", "connector", "alice:pw")
	do = strings.ReplaceAll(do, "BASE", ep.srv.URL)
	te.publish(t, 1, connectorResource("erp", `{"baseUrl":"`+ep.srv.URL+`/api","auth":`+auth+`,"allowedPaths":["/orders/*"]}`),
		wfResource("h", "flw_h", flowSpec(te.app, `{"type": "x.y"}`, do)))
	return ep
}

func (te *testEnv) runOne(t *testing.T, data map[string]any) *instanceRow {
	t.Helper()
	te.emit(t, "x.y", te.app+"/o", data)
	te.runJobs(t, 10)
	in := te.instances(t)
	if len(in) == 0 {
		t.Fatal("没有实例")
	}
	return in[len(in)-1]
}

func instanceOutput(t *testing.T, in *instanceRow) any {
	t.Helper()
	var st map[string]any
	json.Unmarshal(in.State, &st)
	return st["output"]
}

// 第 5.14 节、第 11.4.2 节：call: http 只能调用 Connector 声明的地址，按连接器认证，经出站客户端；
// 外部调用前先保存实例状态。
func TestCallHTTPViaConnector(t *testing.T) {
	te := newTestEnv(t)
	ep := te.httpFixture(t, `{"type":"bearer","secretRef":"erp_tok"}`, `[
	  {"h": {"call": "http", "with": {"method": "get", "endpoint": "${ 'BASE/api/orders/' + string(input.id) }",
	     "query": {"q": "${ input.q }"}, "headers": {"X-Trace": "t1"}}}},
	  {"s": {"set": {"n": "${ output.ok }"}}}]`)
	var positionDuringCall, statusDuringCall string
	ep.srv.Config.Handler = wrapHandler(ep.srv.Config.Handler, func() {
		te.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT position, status FROM `+te.names.SysSchema+`.flow_instance`).Scan(&positionDuringCall, &statusDuringCall)
		})
	})
	in := te.runOne(t, map[string]any{"id": 7, "q": "x y"})
	if in.Status != FlowCompleted {
		t.Fatalf("%s %s", in.Status, in.Error)
	}
	if out := instanceOutput(t, in).(map[string]any); out["n"] != true {
		t.Fatalf("content 输出为解析后的 JSON: %v", out)
	}
	r := ep.requests()[0]
	if r.Method != "GET" || r.Path != "/api/orders/7" || r.Query != "q=x+y" || r.Header.Get("Authorization") != "Bearer tok-1" || r.Header.Get("X-Trace") != "t1" {
		t.Fatalf("%+v", r)
	}
	if !strings.HasSuffix(positionDuringCall, "/h") || statusDuringCall != FlowRunning {
		t.Fatalf("外部调用前应已保存状态: %q %q", positionDuringCall, statusDuringCall)
	}
}

func wrapHandler(h http.Handler, before func()) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		before()
		h.ServeHTTP(w, r)
	})
}

func TestCallHTTPPostResponseAndBasicAuth(t *testing.T) {
	te := newTestEnv(t)
	ep := te.httpFixture(t, `{"type":"basic","secretRef":"erp_basic"}`, `[
	  {"h": {"call": "http", "with": {"method": "post", "endpoint": "BASE/api/orders/new", "body": {"amount": "${ input.a }"}, "output": "response"}}}]`)
	ep.set(201, `{"id":"o1"}`)
	in := te.runOne(t, map[string]any{"a": 5})
	if in.Status != FlowCompleted {
		t.Fatalf("%s %s", in.Status, in.Error)
	}
	out := instanceOutput(t, in).(map[string]any)
	if out["statusCode"] != 201.0 || out["content"].(map[string]any)["id"] != "o1" || out["headers"] == nil {
		t.Fatalf("%v", out)
	}
	r := ep.requests()[0]
	var body map[string]any
	json.Unmarshal(r.Body, &body)
	if body["amount"] != 5.0 || r.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("%s", r.Body)
	}
	if r.Header.Get("Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("alice:pw")) {
		t.Fatal(r.Header.Get("Authorization"))
	}
}

func TestCallHTTPRejectsUndeclaredAddresses(t *testing.T) {
	for name, endpoint := range map[string]string{
		"路径不在 allowedPaths": "BASE/api/customers/1",
		"不属于任何连接器":          "https://other.example.com/api/orders/1",
		"路径穿越":              "BASE/api/orders/../customers",
	} {
		te := newTestEnv(t)
		ep := te.httpFixture(t, `{"type":"none"}`, `[{"h": {"call": "http", "with": {"method": "get", "endpoint": "`+endpoint+`"}}}]`)
		in := te.runOne(t, map[string]any{})
		if in.Status != FlowFaulted || len(ep.requests()) != 0 {
			t.Fatalf("%s: %s %d", name, in.Status, len(ep.requests()))
		}
	}
}

// 非 2xx 为通信错误，可被 try 捕获。
func TestCallHTTPErrorStatusCatchable(t *testing.T) {
	te := newTestEnv(t)
	ep := te.httpFixture(t, `{"type":"none"}`, `[{"t": {"try": [{"h": {"call": "http", "with": {"method": "get", "endpoint": "BASE/api/orders/1"}}}],
	  "catch": {"errors": {"with": {"status": 503}}, "do": [{"c": {"set": {"caught": "${ task.error.status }"}}}]}}}]`)
	ep.set(503, "busy")
	in := te.runOne(t, map[string]any{})
	if in.Status != FlowCompleted || instanceOutput(t, in).(map[string]any)["caught"] != 503.0 {
		t.Fatalf("%s %v %s", in.Status, instanceOutput(t, in), in.Error)
	}
}

func TestCompileCallHTTP(t *testing.T) {
	compile := func(do string) (*Workflow, error) {
		return CompileWorkflow(WorkflowResource{ID: "w", Name: "w", Spec: []byte(flowSpec("crm", "", do))}, testEngine, nil, "paas.example.com")
	}
	w, err := compile(`[{"h": {"call": "http", "with": {"method": "get", "endpoint": "https://erp.example.com/api/x"}}}]`)
	if err != nil {
		t.Fatal(err)
	}
	if w.SyncCompatible() {
		t.Fatal("含 call: http 的流程不能被同步调用")
	}
	if _, err := compile(`[{"h": {"call": "http", "with": {"method": "get", "endpoint": {"uri": "https://erp.example.com/x", "authentication": {"basic": {"username": "a", "password": "b"}}}}}}]`); err == nil {
		t.Fatal("认证只能来自连接器")
	}
}
