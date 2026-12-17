package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeAPI 是 dsl apply 的假服务端：记录调用顺序与参数，按能力返回预设结果。
type fakeAPI struct {
	mu      sync.Mutex
	calls   []string
	args    map[string]json.RawMessage
	token   string
	replies map[string]func() (int, string)
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"code":"unauthenticated","message":"令牌无效"}`)
		return
	}
	capID := strings.TrimPrefix(r.URL.Path, "/api/call/")
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.calls = append(f.calls, capID)
	f.args[capID] = body
	reply := f.replies[capID]
	f.mu.Unlock()
	if reply == nil {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"code":"not_found","message":"能力不存在"}`)
		return
	}
	code, out := reply()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, out)
}

func okReply(body string) func() (int, string) {
	return func() (int, string) { return http.StatusOK, body }
}

const (
	applyPublished = `{"id":"v1","status":"published","contentHash":"b1","content":{"resources":[` +
		`{"apiVersion":"g/v1","kind":"Application","metadata":{"name":"crm","id":"app_01JF8Z6X3T8ZK4MNT9Q2W7E400"}},` +
		`{"apiVersion":"g/v1","kind":"Object","metadata":{"name":"lead","id":"obj_01JF8Z6X3T8ZK4MNT9Q2W7E499"}}]}}`
	applyDraft = `{"id":"d1","status":"draft","contentHash":"c1","content":{"resources":[` +
		`{"apiVersion":"g/v1","kind":"Application","metadata":{"name":"crm","id":"app_01JF8Z6X3T8ZK4MNT9Q2W7E400"}},` +
		`{"apiVersion":"g/v1","kind":"Object","metadata":{"name":"customer","id":"obj_01JF8Z6X3T8ZK4MNT9Q2W7E401"},` +
		`"spec":{"schema":{"type":"object","properties":{"name":{"type":"string","title":"名称","x-zeokeel-id":"fld_01JF8Z6X3T8ZK4MNT9Q2W7E402"}}}}}]}}`
	applyApp = `apiVersion: paas.example.com/v1
kind: Application
metadata:
  name: crm
  id: app_01JF8Z6X3T8ZK4MNT9Q2W7E400
  title: 客户
`
	applyObj = `# 客户对象（注释应保留）
apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: customer
  title: 客户
spec:
  schema:
    type: object
    properties:
      name:
        type: string
        title: 名称
`
)

func newFakeAPI(t *testing.T) (*fakeAPI, *httptest.Server) {
	f := &fakeAPI{token: "zks_test", args: map[string]json.RawMessage{}, replies: map[string]func() (int, string){
		"crm.dsl.draft.get":      func() (int, string) { return http.StatusNotFound, `{"code":"not_found","message":"草稿不存在"}` },
		"crm.dsl.get":            okReply(applyPublished),
		"crm.dsl.draft.validate": okReply(`{"valid":true,"diagnostics":[],"candidate":{"baseContentHash":"b1","contentHash":"c1","changes":[]}}`),
		"crm.dsl.draft.save":     okReply(`{"id":"d1","contentHash":"c1","valid":true,"diagnostics":[],"assignedIds":[]}`),
		"crm.dsl.draft.plan":     okReply(`{"risk":"medium","summary":"新增 1 个对象，删除 1 个对象","text":"新增对象 customer","executable":true,"contentHash":"c1"}`),
		"crm.dsl.publish":        okReply(`{"migrationId":"mig_1","status":"running","risk":"medium"}`),
	}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func applyDir(t *testing.T) string {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "application.yaml"), []byte(applyApp), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "objects"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "objects", "customer.yaml"), []byte(applyObj), 0o644))
	return dir
}

func runApply(t *testing.T, srv *httptest.Server, o dslApplyOptions, env ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	o.Server = srv.URL
	if o.App == "" {
		o.App = "crm"
	}
	if o.MaxRisk == "" {
		o.MaxRisk = "medium"
	}
	err := runDSLApply(context.Background(), &out, env, srv.Client(), o)
	return out.String(), err
}

// plan-only：读取目录 → 候选校验（目录中没有的已发布资源列入 remove）→ 按资源保存草稿 → 计划；不发布。
func TestDSLApplyPlanOnly(t *testing.T) {
	f, srv := newFakeAPI(t)
	dir := applyDir(t)
	out, err := runApply(t, srv, dslApplyOptions{Dir: dir, PlanOnly: true}, "ZK_TOKEN=zks_test")
	require.NoError(t, err)
	assert.Equal(t, []string{"crm.dsl.draft.get", "crm.dsl.get", "crm.dsl.draft.validate", "crm.dsl.draft.save", "crm.dsl.draft.plan"}, f.calls)
	var save struct {
		Resources     []string `json:"resources"`
		Remove        []string `json:"remove"`
		IfContentHash string   `json:"ifContentHash"`
	}
	require.NoError(t, json.Unmarshal(f.args["crm.dsl.draft.save"], &save))
	assert.Equal(t, []string{"obj_01JF8Z6X3T8ZK4MNT9Q2W7E499"}, save.Remove, "目录中没有的资源从草稿中删除")
	assert.Equal(t, "b1", save.IfContentHash)
	require.Len(t, save.Resources, 2, "每个文件一项")
	assert.Equal(t, applyApp, save.Resources[0])
	assert.Equal(t, applyObj, save.Resources[1])
	assert.Contains(t, out, "新增 1 个对象")
	assert.Contains(t, out, "风险：medium")
}

func TestDSLApplyPublish(t *testing.T) {
	f, srv := newFakeAPI(t)
	tokenFile := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("zks_test\n"), 0o600))
	out, err := runApply(t, srv, dslApplyOptions{Dir: applyDir(t), TokenFile: tokenFile, Publish: true})
	require.NoError(t, err)
	assert.Equal(t, "crm.dsl.publish", f.calls[len(f.calls)-1])
	assert.JSONEq(t, `{"contentHash":"c1"}`, string(f.args["crm.dsl.publish"]))
	assert.Contains(t, out, "mig_1")

	// 风险超过 --max-risk：不发布，非零退出
	f.calls = nil
	_, err = runApply(t, srv, dslApplyOptions{Dir: applyDir(t), Publish: true, MaxRisk: "low"}, "ZK_TOKEN=zks_test")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--max-risk")
	assert.NotContains(t, f.calls, "crm.dsl.publish")
}

// 发布需要人工确认（428）：打印确认地址，退出码 3。
func TestDSLApplyConfirmationExit3(t *testing.T) {
	f, srv := newFakeAPI(t)
	f.replies["crm.dsl.publish"] = func() (int, string) {
		return 428, `{"code":"confirmation_required","message":"需要人工确认","confirmUrl":"https://paas.example.com/confirm/c1","confirmationId":"0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"}`
	}
	out, err := runApply(t, srv, dslApplyOptions{Dir: applyDir(t), Publish: true}, "ZK_TOKEN=zks_test")
	var ee *exitCodeError
	require.True(t, errors.As(err, &ee), "%v", err)
	assert.Equal(t, 3, ee.code)
	assert.Contains(t, out, "https://paas.example.com/confirm/c1")
	assert.Equal(t, 3, execute(context.Background(), &deps{stdout: io.Discard, stderr: io.Discard, environ: []string{"ZK_TOKEN=zks_test"}},
		[]string{"dsl", "apply", applyDir(t), "--server", srv.URL, "--app", "crm", "--publish"}))
}

// 候选校验失败：打印诊断，不保存。
func TestDSLApplyInvalid(t *testing.T) {
	f, srv := newFakeAPI(t)
	f.replies["crm.dsl.draft.validate"] = okReply(`{"valid":false,"diagnostics":[{"severity":"error","kind":"Object","name":"customer","path":"/spec","message":"titleField 不存在"}]}`)
	out, err := runApply(t, srv, dslApplyOptions{Dir: applyDir(t)}, "ZK_TOKEN=zks_test")
	require.Error(t, err)
	assert.Contains(t, out, "titleField 不存在")
	assert.NotContains(t, f.calls, "crm.dsl.draft.save")
}

func TestDSLApplyToken(t *testing.T) {
	_, srv := newFakeAPI(t)
	_, err := runApply(t, srv, dslApplyOptions{Dir: applyDir(t)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ZK_TOKEN")
	_, err = runApply(t, srv, dslApplyOptions{Dir: applyDir(t)}, "ZK_TOKEN=wrong")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "令牌无效")
}

// --write-ids：把服务端分配的稳定 ID 写回文件，保留注释与键顺序；已有 ID 的文件不变。
func TestDSLApplyWriteIDs(t *testing.T) {
	f, srv := newFakeAPI(t)
	draftCalls := 0
	f.replies["crm.dsl.draft.get"] = func() (int, string) {
		draftCalls++
		if draftCalls == 1 {
			return http.StatusNotFound, `{"code":"not_found","message":"草稿不存在"}`
		}
		return http.StatusOK, applyDraft
	}
	dir := applyDir(t)
	_, err := runApply(t, srv, dslApplyOptions{Dir: dir, WriteIDs: true}, "ZK_TOKEN=zks_test")
	require.NoError(t, err)
	b, err := os.ReadFile(filepath.Join(dir, "objects", "customer.yaml"))
	require.NoError(t, err)
	got := string(b)
	assert.True(t, strings.HasPrefix(got, "# 客户对象（注释应保留）\n"), got)
	assert.Contains(t, got, "id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E401")
	assert.Contains(t, got, "x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E402")
	app, _ := os.ReadFile(filepath.Join(dir, "application.yaml"))
	assert.Equal(t, applyApp, string(app))
}

// --create：以目录内容经 platform.app.import 新建应用（保留目录中的稳定 ID），等待就绪后照常生成计划。
func TestDSLApplyCreate(t *testing.T) {
	f, srv := newFakeAPI(t)
	polls := 0
	f.replies["platform.app.import"] = okReply(`{"status":"queued","jobId":"0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"}`)
	f.replies["platform.app.get"] = func() (int, string) {
		polls++
		if polls < 2 {
			return http.StatusOK, `{"key":"crm","status":"provisioning"}`
		}
		return http.StatusOK, `{"key":"crm","status":"active"}`
	}
	_, err := runApply(t, srv, dslApplyOptions{Dir: applyDir(t), Create: true, Name: "客户管理", PlanOnly: true, pollEvery: 1}, "ZK_TOKEN=zks_test")
	require.NoError(t, err)
	assert.Equal(t, "platform.app.import", f.calls[0])
	var imp struct{ Key, Name, Content string }
	require.NoError(t, json.Unmarshal(f.args["platform.app.import"], &imp))
	assert.Equal(t, "crm", imp.Key)
	assert.Equal(t, "客户管理", imp.Name)
	assert.Contains(t, imp.Content, "app_01JF8Z6X3T8ZK4MNT9Q2W7E400")
	assert.Contains(t, f.calls, "crm.dsl.draft.plan")
}
