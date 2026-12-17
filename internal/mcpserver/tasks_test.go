package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

var jobT0 = time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)

type fakeJobs struct {
	mu      sync.Mutex
	jobs    map[string]*Job
	owners  map[string]uuid.UUID
	gets    []string // app/id
	cancels []string
}

func newFakeJobs() *fakeJobs {
	f := &fakeJobs{jobs: map[string]*Job{}, owners: map[string]uuid.UUID{}}
	f.put("job-1", testUser, &Job{Status: JobQueued})
	return f
}

func (f *fakeJobs) put(id string, owner uuid.UUID, j *Job) {
	f.mu.Lock()
	defer f.mu.Unlock()
	j.ID = id
	if j.CreatedAt.IsZero() {
		j.CreatedAt, j.UpdatedAt = jobT0, jobT0.Add(time.Second)
	}
	f.jobs[id] = j
	f.owners[id] = owner
}

func (f *fakeJobs) find(p *contract.Principal, id string) (*Job, error) {
	j, ok := f.jobs[id]
	if !ok || f.owners[id] != p.UserID {
		return nil, contract.Errorf(contract.CodeNotFound, "任务不存在")
	}
	c := *j
	return &c, nil
}

func (f *fakeJobs) GetJob(_ context.Context, p *contract.Principal, app, id string) (*Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets = append(f.gets, app+"/"+id)
	return f.find(p, id)
}

func (f *fakeJobs) CancelJob(_ context.Context, p *contract.Principal, app, id string) (*Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, app+"/"+id)
	j, err := f.find(p, id)
	if err != nil {
		return nil, err
	}
	if j.Status.terminal() {
		return nil, contract.Errorf(contract.CodeConflict, "任务已结束")
	}
	f.jobs[id].Status = JobCancelled
	j.Status = JobCancelled
	return j, nil
}

func taskEnv(t *testing.T) (*env, *fakeJobs) {
	jobs := newFakeJobs()
	e := newEnv(t, func(o *Options) { o.Jobs = jobs; o.ConfirmPoll = 10 * time.Millisecond })
	return e, jobs
}

func resultOf(t *testing.T, r rawResp) map[string]any {
	t.Helper()
	res, ok := r.rpc["result"].(map[string]any)
	if !ok {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	return res
}

func errCode(r rawResp) float64 {
	if e, ok := r.rpc["error"].(map[string]any); ok {
		return e["code"].(float64)
	}
	return 0
}

func TestTasks_Capability(t *testing.T) {
	e, _ := taskEnv(t)
	r := e.raw(t, "/mcp/apps/crm", "t-read", v2026, "server/discover", nil, nil)
	caps, _ := json.Marshal(resultOf(t, r)["capabilities"].(map[string]any)["extensions"].(map[string]any)[extTasks])
	if string(caps) != `{"cancel":{},"requests":{"tools":{"call":{}}}}` {
		t.Fatalf("tasks capability = %s", caps)
	}
	r = e.raw(t, "/mcp/platform", "t-read", v2026, "server/discover", nil, nil)
	if strings.Contains(r.body, extTasks) {
		t.Fatalf("platform = %s", r.body)
	}
	e2 := newEnv(t)
	if r := e2.raw(t, "/mcp/apps/crm", "t-read", v2026, "server/discover", nil, nil); strings.Contains(r.body, extTasks) {
		t.Fatalf("without Jobs = %s", r.body)
	}
	// job 工具在 _meta 中声明 taskSupport
	r = e.raw(t, "/mcp/apps/full", "t-read", v2026, "tools/list", nil, nil)
	for _, x := range resultOf(t, r)["tools"].([]any) {
		tool := x.(map[string]any)
		meta, _ := json.Marshal(tool["_meta"])
		isJob := tool["name"] == "opportunity_export" || tool["name"] == "opportunity_import"
		if has := strings.Contains(string(meta), `"io.modelcontextprotocol/tasks":{"taskSupport":"optional"}`); has != isJob {
			t.Errorf("%s: _meta = %s", tool["name"], meta)
		}
	}
}

func TestTasks_CreateDirectAndViaCatalog(t *testing.T) {
	e, _ := taskEnv(t)
	r := e.raw(t, "/mcp/apps/full", "t-write", v2026, "tools/call",
		map[string]any{"name": "opportunity_export", "arguments": map[string]any{"id": "x"}, "task": map[string]any{"ttl": 60000}}, nil)
	task := resultOf(t, r)["task"].(map[string]any)
	if task["taskId"] != "job-1" || task["status"] != "working" || task["createdAt"] != "2026-12-11T08:00:00Z" ||
		task["lastUpdatedAt"] != "2026-12-11T08:00:01Z" || task["pollInterval"] != float64(2000) || task["ttl"] != float64(taskTTL.Milliseconds()) {
		t.Fatalf("task = %v", task)
	}
	if c := e.reg.called(); c[len(c)-1] != "full.opportunity.export" || e.reg.args[len(e.reg.args)-1] != `{"id":"x"}` {
		t.Fatalf("calls = %v %v", c, e.reg.args)
	}
	// 渐进式：经 catalog_invoke
	r = e.raw(t, "/mcp/apps/crm", "t-write", v2026, "tools/call",
		map[string]any{"name": "catalog_invoke", "arguments": map[string]any{"name": "opportunity_export", "arguments": map[string]any{}}, "task": map[string]any{}}, nil)
	if resultOf(t, r)["task"].(map[string]any)["taskId"] != "job-1" {
		t.Fatalf("catalog_invoke task: %s", r.body)
	}
	// 不带 task 参数：普通结果（jobId），由 SDK 处理
	r = e.raw(t, "/mcp/apps/full", "t-write", v2026, "tools/call", map[string]any{"name": "opportunity_export", "arguments": map[string]any{}}, nil)
	if sc, _ := json.Marshal(resultOf(t, r)["structuredContent"]); string(sc) != `{"jobId":"job-1","status":"queued"}` {
		t.Fatalf("plain call = %s", r.body)
	}
	// 非 job 工具带 task 参数：忽略，按普通调用
	r = e.raw(t, "/mcp/apps/full", "t-write", v2026, "tools/call", map[string]any{"name": "opportunity_query", "arguments": map[string]any{}, "task": map[string]any{}}, nil)
	if _, ok := resultOf(t, r)["content"]; !ok {
		t.Fatalf("non-job = %s", r.body)
	}
	// 调用失败：普通 isError 结果
	r = e.raw(t, "/mcp/apps/full", "t-write", v2026, "tools/call", map[string]any{"name": "opportunity_import", "arguments": map[string]any{}, "task": map[string]any{}}, nil)
	if res := resultOf(t, r); res["isError"] != true || !strings.Contains(r.body, "validation_failed") {
		t.Fatalf("failed create = %s", r.body)
	}
	// scope 不足：403 step-up
	r = e.raw(t, "/mcp/apps/full", "t-read", v2026, "tools/call", map[string]any{"name": "opportunity_export", "arguments": map[string]any{}, "task": map[string]any{}}, nil)
	if r.status != 403 {
		t.Fatalf("scope: %d %s", r.status, r.body)
	}
	// Mcp-Name 与请求体不一致：400 + -32020
	r = e.raw(t, "/mcp/apps/full", "t-write", v2026, "tools/call", map[string]any{"name": "opportunity_export", "arguments": map[string]any{}, "task": map[string]any{}},
		map[string]string{"Mcp-Name": "opportunity_query"})
	if r.status != 400 || errCode(r) != -32020 {
		t.Fatalf("mismatch: %d %s", r.status, r.body)
	}
}

func TestTasks_Get(t *testing.T) {
	e, jobs := taskEnv(t)
	jobs.put("job-2", testUser, &Job{Status: JobRunning, Progress: &JobProgress{Done: 3, Total: 10, Message: "导出中"}})
	r := e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tasks/get", map[string]any{"taskId": "job-2"}, nil)
	res := resultOf(t, r)
	if res["taskId"] != "job-2" || res["status"] != "working" || res["statusMessage"] != "导出中（3/10）" {
		t.Fatalf("task = %v", res)
	}
	p, _ := json.Marshal(res["_meta"].(map[string]any)["com.example.paas/progress"])
	if string(p) != `{"done":3,"message":"导出中","total":10}` {
		t.Fatalf("progress meta = %s", p)
	}
	for st, want := range map[JobStatus]string{JobQueued: "working", JobSucceeded: "completed", JobFailed: "failed", JobCancelled: "cancelled"} {
		jobs.put("job-3", testUser, &Job{Status: st})
		if got := resultOf(t, e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tasks/get", map[string]any{"taskId": "job-3"}, nil))["status"]; got != want {
			t.Errorf("%s → %v", st, got)
		}
	}
	jobs.mu.Lock()
	if jobs.gets[0] != "crm/job-2" {
		t.Errorf("gets = %v", jobs.gets)
	}
	jobs.mu.Unlock()
	// 他人的任务、不存在的任务、缺少 taskId：-32602
	jobs.put("job-x", otherUser, &Job{Status: JobRunning})
	for _, params := range []map[string]any{{"taskId": "job-x"}, {"taskId": "nope"}, {}} {
		if r := e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tasks/get", params, nil); errCode(r) != -32602 {
			t.Errorf("%v: %s", params, r.body)
		}
	}
	// 2025-11-25 无状态请求同样支持
	if res := resultOf(t, e.raw(t, "/mcp/apps/crm", "t-read", v2025, "tasks/get", map[string]any{"taskId": "job-2"}, nil)); res["taskId"] != "job-2" {
		t.Fatalf("2025: %v", res)
	}
}

func TestTasks_Result(t *testing.T) {
	e, jobs := taskEnv(t)
	jobs.put("job-ok", testUser, &Job{Status: JobSucceeded, Result: &contract.Result{Value: map[string]any{"fileId": "f9"}}})
	res := resultOf(t, e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tasks/result", map[string]any{"taskId": "job-ok"}, nil))
	sc, _ := json.Marshal(res["structuredContent"])
	rel, _ := json.Marshal(res["_meta"].(map[string]any)["io.modelcontextprotocol/related-task"])
	if string(sc) != `{"fileId":"f9"}` || string(rel) != `{"taskId":"job-ok"}` || res["isError"] == true {
		t.Fatalf("result = %v", res)
	}
	jobs.put("job-bad", testUser, &Job{Status: JobFailed, Error: contract.Errorf(contract.CodeValidationFailed, "第 3 行格式错误")})
	res = resultOf(t, e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tasks/result", map[string]any{"taskId": "job-bad"}, nil))
	if res["isError"] != true || !strings.Contains(res["content"].([]any)[0].(map[string]any)["text"].(string), "第 3 行格式错误") {
		t.Fatalf("failed = %v", res)
	}
	jobs.put("job-c", testUser, &Job{Status: JobCancelled})
	res = resultOf(t, e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tasks/result", map[string]any{"taskId": "job-c"}, nil))
	if res["isError"] != true || !strings.Contains(res["content"].([]any)[0].(map[string]any)["text"].(string), "已取消") {
		t.Fatalf("cancelled = %v", res)
	}
	// 未结束时阻塞到结束
	jobs.put("job-w", testUser, &Job{Status: JobRunning})
	time.AfterFunc(80*time.Millisecond, func() {
		jobs.put("job-w", testUser, &Job{Status: JobSucceeded, Result: &contract.Result{Value: map[string]any{"n": 1}}})
	})
	start := time.Now()
	res = resultOf(t, e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tasks/result", map[string]any{"taskId": "job-w"}, nil))
	if sc, _ := json.Marshal(res["structuredContent"]); string(sc) != `{"n":1}` || time.Since(start) < 70*time.Millisecond {
		t.Fatalf("blocking result = %v", res)
	}
}

func TestTasks_Cancel(t *testing.T) {
	e, jobs := taskEnv(t)
	jobs.put("job-r", testUser, &Job{Status: JobRunning})
	// 取消需要写 scope
	r := e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tasks/cancel", map[string]any{"taskId": "job-r"}, nil)
	if r.status != 403 || !strings.Contains(r.header.Get("WWW-Authenticate"), `scope="app:crm:write"`) {
		t.Fatalf("scope: %d %q", r.status, r.header.Get("WWW-Authenticate"))
	}
	res := resultOf(t, e.raw(t, "/mcp/apps/crm", "t-write", v2026, "tasks/cancel", map[string]any{"taskId": "job-r"}, nil))
	if res["status"] != "cancelled" || res["taskId"] != "job-r" {
		t.Fatalf("cancel = %v", res)
	}
	// 已结束的任务：-32602
	if r := e.raw(t, "/mcp/apps/crm", "t-write", v2026, "tasks/cancel", map[string]any{"taskId": "job-r"}, nil); errCode(r) != -32602 {
		t.Fatalf("terminal: %s", r.body)
	}
}

func TestTasks_UnsupportedMethodsAndHeaders(t *testing.T) {
	e, _ := taskEnv(t)
	if r := e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tasks/list", nil, nil); errCode(r) != -32601 {
		t.Fatalf("tasks/list: %s", r.body)
	}
	r := e.raw(t, "/mcp/apps/crm", "t-read", v2026, "tasks/get", map[string]any{"taskId": "job-1"}, map[string]string{"Mcp-Method": "tasks/result"})
	if r.status != 400 || errCode(r) != -32020 {
		t.Fatalf("mismatch: %d %s", r.status, r.body)
	}
	// 平台端点与未配置 Jobs 时不支持
	if r := e.raw(t, "/mcp/platform", "t-read", v2026, "tasks/get", map[string]any{"taskId": "job-1"}, nil); errCode(r) != -32601 {
		t.Fatalf("platform: %s", r.body)
	}
	e2 := newEnv(t)
	if r := e2.raw(t, "/mcp/apps/crm", "t-read", v2026, "tasks/get", map[string]any{"taskId": "job-1"}, nil); errCode(r) != -32601 {
		t.Fatalf("no jobs: %s", r.body)
	}
	r = e2.raw(t, "/mcp/apps/full", "t-write", v2026, "tools/call", map[string]any{"name": "opportunity_export", "arguments": map[string]any{}, "task": map[string]any{}}, nil)
	if _, ok := resultOf(t, r)["task"]; ok {
		t.Fatalf("no jobs created task: %s", r.body)
	}
}
