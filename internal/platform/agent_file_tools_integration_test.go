package platform

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// 助理文件工具接入运行时（第 21.8.7 节，ADR-311～314）：工具出现条件、53KB YAML 一次读完、先读后改、审计与事件、
// 大输出落盘、员工提到的文件概况、看图。

func ftFixtureYAML() (string, int) {
	var b strings.Builder
	b.WriteString("# 固定资产应用源码\napp: fixed_assets\nobjects:\n")
	lines := 3
	for i := 1; b.Len() < 53*1024; i++ {
		fmt.Fprintf(&b, "  - name: asset_field_%04d\n    label: 资产字段%d\n    type: text\n", i, i)
		lines += 3
	}
	b.WriteString("# 文件结束标记 END-OF-YAML\n")
	return b.String(), lines + 1
}

func ftSetupWorkspace(t *testing.T, e *testEnv, task *Task, files map[string][]byte) string {
	t.Helper()
	usersDir := e.useTempWorkspaces(t)
	ws := userWorkspace(usersDir, task.UserID)
	for rel, data := range files {
		ftWrite(t, ws, rel, data)
	}
	return ws
}

func ftToolResultPayloads(t *testing.T, e *testEnv, task *Task) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, ev := range agentEventsOfType(mustEvents(t, e, task.ID), TaskEventToolResult) {
		pl := mustEventPayload(t, ev)
		if f, ok := pl["file"].(map[string]any); ok {
			out = append(out, f)
		}
	}
	return out
}

func TestAgentFileToolsReadUploadedYAML(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	yaml, totalLines := ftFixtureYAML()
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("r1", AgentToolReadFile, `{"path":"uploads/固定资产源码.yaml"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) { // 按 nextOffset 读第二段
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("r2", AgentToolReadFile, `{"path":"uploads/固定资产源码.yaml","offset":2001}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("这个应用定义了资产字段。"), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.Goal = "请处理我上传的文件 uploads/固定资产源码.yaml，帮我分析一下"
	})
	ftSetupWorkspace(t, e, task, map[string][]byte{"uploads/固定资产源码.yaml": []byte(yaml)})
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone || model.callCount() != 3 {
		t.Fatalf("两次 read_file 后完成：state=%s calls=%d", res.Task.State, model.callCount())
	}
	req0 := model.request(t, 0)
	names := agentToolNames(req0.Tools)
	for _, n := range []string{AgentToolReadFile, AgentToolListFiles, AgentToolSearchFiles, AgentToolEditFile, AgentToolWriteFile} {
		if !slices.Contains(names, n) {
			t.Fatalf("工具集缺少 %s: %v", n, names)
		}
	}
	if !strings.Contains(req0.System, "【文件】") || !strings.Contains(req0.System, "不要用 bash 的 cat") {
		t.Fatalf("系统提示应有【文件】段: %s", req0.System)
	}
	if !strings.Contains(req0.System, "【员工提到的文件】") || !strings.Contains(req0.System, "uploads/固定资产源码.yaml（YAML，") || !strings.Contains(req0.System, fmt.Sprintf("%d 行", totalLines)) {
		t.Fatalf("应列出提到的文件概况: %s", req0.System)
	}
	first := agentHistoryJSON(t, model.request(t, 1).Messages[len(model.request(t, 1).Messages)-1])
	if !strings.Contains(first, "asset_field_0001") || !strings.Contains(first, "offset=2001") || !strings.Contains(first, fmt.Sprintf("共 %d 行", totalLines)) {
		t.Fatalf("第一段应为前 2000 行并说明总行数与下一段: %.300s", first)
	}
	second := agentHistoryJSON(t, model.request(t, 2).Messages[len(model.request(t, 2).Messages)-1])
	if !strings.Contains(second, "END-OF-YAML") || strings.Contains(second, "nextOffset") {
		t.Fatalf("第二段应读到文件末尾: %.300s", second)
	}
	files := ftToolResultPayloads(t, e, task)
	if len(files) != 2 || files[0]["op"] != "read" || files[0]["name"] != "固定资产源码.yaml" || files[0]["startLine"] != float64(1) || files[0]["endLine"] != float64(2000) ||
		files[0]["totalLines"] != float64(totalLines) || files[1]["startLine"] != float64(2001) || files[1]["endLine"] != float64(totalLines) {
		t.Fatalf("tool_result.file: %v", files)
	}
	var started []string
	for _, ev := range agentEventsOfType(mustEvents(t, e, task.ID), TaskEventToolStarted) {
		started = append(started, mustEventPayload(t, ev)["title"].(string))
	}
	if !slices.Contains(started, "读取 固定资产源码.yaml") {
		t.Fatalf("步骤标题: %v", started)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.Origin != TaskOriginUserDirective {
		t.Fatalf("读本地文件不应标记外部内容: %s %v", cur.Origin, cur.Source)
	}
}

func TestAgentFileToolsUnavailableWithoutWorkspace(t *testing.T) {
	e := newTestEnv(t)
	eng, ok := e.svc.runtimeEngine().(*fakeRuntimeEngine)
	if !ok {
		t.Fatal("测试环境未注入 fake 运行时引擎")
	}
	eng.withSettings(func(s *RuntimeSettings) { s.Enabled = false })
	model := &agentFakeModel{}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) { in.Goal = "你好" })
	if _, err := e.svc.RunTask(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	req := model.request(t, 0)
	if slices.Contains(agentToolNames(req.Tools), AgentToolReadFile) || strings.Contains(req.System, "【文件】") {
		t.Fatalf("工作区不可用时不应下发文件工具: %v", agentToolNames(req.Tools))
	}
}

func TestAgentFileToolsEditFlow(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) { // 未读先改：拒绝
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("e0", AgentToolEditFile, `{"path":"reports/报告.md","old_text":"2025","new_text":"2026"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("r1", AgentToolReadFile, `{"path":"reports/报告.md"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) { // 同回合：多处匹配报错 + replace_all 成功 + 新建文件
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1},
				agentToolUseBlock("e1", AgentToolEditFile, `{"path":"reports/报告.md","old_text":"2025","new_text":"2026"}`),
				agentToolUseBlock("e2", AgentToolEditFile, `{"path":"/mnt/workspace/reports/报告.md","old_text":"2025","new_text":"2026","replace_all":true}`),
				agentToolUseBlock("w1", AgentToolWriteFile, `{"path":"reports/周报.md","content":"# 周报\n本周完成\n"}`),
				agentToolUseBlock("e3", AgentToolEditFile, `{"path":"reports/周报.md","old_text":"本周完成","new_text":"本周完成 3 项"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已改好。"), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) { in.Goal = "把报告里的 2025 改成 2026" })
	ws := ftSetupWorkspace(t, e, task, map[string][]byte{"reports/报告.md": []byte("# 2025 年报告\n收入 2025\n结尾\n")})
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if s := agentHistoryJSON(t, model.request(t, 1).Messages[len(model.request(t, 1).Messages)-1]); !strings.Contains(s, "先用 read_file") {
		t.Fatalf("未读先改应报错: %s", s)
	}
	s3 := agentHistoryJSON(t, model.request(t, 3).Messages[len(model.request(t, 3).Messages)-1])
	if !strings.Contains(s3, "找到 2 处匹配") {
		t.Fatalf("多处匹配应报出数量: %s", s3)
	}
	got, _ := os.ReadFile(filepath.Join(ws, "reports/报告.md"))
	if string(got) != "# 2026 年报告\n收入 2026\n结尾\n" {
		t.Fatalf("报告内容: %q", got)
	}
	got, _ = os.ReadFile(filepath.Join(ws, "reports/周报.md"))
	if string(got) != "# 周报\n本周完成 3 项\n" {
		t.Fatalf("新建后可直接再改（本任务写过）: %q", got)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.assistant.file.edit' AND user_id = $1 AND args->>'path' = 'reports/报告.md' AND result_summary->>'added' = '2'`, task.UserID); n != 1 {
		t.Fatalf("修改审计: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.assistant.file.write' AND user_id = $1 AND result_summary->>'created' = 'true'`, task.UserID); n != 1 {
		t.Fatalf("写入审计: %d", n)
	}
	var edit map[string]any
	for _, f := range ftToolResultPayloads(t, e, task) {
		if f["op"] == "edit" && f["added"] == float64(2) {
			edit = f
		}
	}
	if edit == nil || !strings.Contains(edit["diff"].(string), "-# 2025 年报告") || edit["removed"] != float64(2) {
		t.Fatalf("修改事件应带差异: %v", edit)
	}
	turns, _ := e.svc.ListTurns(ctx, task.ID)
	for _, tr := range turns {
		for _, c := range tr.ToolCalls {
			if isAgentFileTool(c.CapabilityID) && c.SideEffect {
				t.Fatalf("文件工具按无副作用记录: %+v", c)
			}
		}
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskDone {
		t.Fatalf("任务应完成: %s", cur.State)
	}
}

// ftVisionModel 包装 fake 模型并声明支持看图。
type ftVisionModel struct{ *agentFakeModel }

func (ftVisionModel) SupportsImages(context.Context, string) bool { return true }

func TestAgentFileToolsImage(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 4, 3)))
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("i1", AgentToolReadFile, `{"path":"uploads/截图.png"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("l1", AgentToolListFiles, `{}`)), nil
		},
	}}
	task, cat := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) { in.Goal = "看看这张截图" })
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: ftVisionModel{model}, Invoker: &agentFakeInvoker{}, Tools: cat})
	ftSetupWorkspace(t, e, task, map[string][]byte{"uploads/截图.png": pngBuf.Bytes()})
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	msgs := model.request(t, 1).Messages
	var img *AgentContentBlock
	for i := range msgs[len(msgs)-1].Content {
		if b := msgs[len(msgs)-1].Content[i]; b.Type == AgentBlockToolResult {
			img = &msgs[len(msgs)-1].Content[i]
		}
	}
	if img == nil || len(img.Images) != 1 || img.Images[0].MediaType != "image/png" || !bytes.Equal(img.Images[0].Data, pngBuf.Bytes()) || !strings.Contains(img.Content, `"width":4`) {
		t.Fatalf("支持看图的模型应在紧随的请求中收到图片: %+v", img)
	}
	// 之后的请求不再重复带图片；回合记录 / 检查点里不存图片字节
	msgs2 := model.request(t, 2).Messages
	for _, m := range msgs2 {
		for _, b := range m.Content {
			if len(b.Images) > 0 {
				t.Fatal("图片只在紧随的一次请求中发送")
			}
		}
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_checkpoint WHERE task_id = $1 AND messages::text LIKE '%iVBOR%'`, task.ID); n != 0 {
		t.Fatalf("检查点不应保存图片字节: %d", n)
	}
}

func TestAgentFileToolsSpillLongWebPage(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	long := strings.Repeat("一段说明文字，介绍差旅制度的细节。\n", 1500) + "页尾标记"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(long))
	}))
	t.Cleanup(srv.Close)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("f1", AgentToolWebFetch, `{"url":"`+srv.URL+`/doc","length":1000}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("f2", AgentToolWebFetch, `{"url":"`+srv.URL+`/doc","length":50000}`)), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) { in.Goal = "读一下这个网页" })
	ws := ftSetupWorkspace(t, e, task, nil)
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	s1 := agentHistoryJSON(t, model.request(t, 1).Messages[len(model.request(t, 1).Messages)-1])
	// 落在任务归档区（ADR-360）：按任务分目录，不同任务的同一调用 ID（如回退的 call_1_0）不会互相覆盖（审计 6.2-6）。
	f1 := ".zeokeel/runs/" + task.ID.String() + "/web-f1.txt"
	spill := filepath.Join(ws, filepath.FromSlash(f1))
	if data, err := os.ReadFile(spill); err != nil || !strings.HasSuffix(string(data), "页尾标记") {
		t.Fatalf("长网页应完整落盘到任务归档区: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, "outputs")); err == nil {
		t.Fatal("网页全文不应再写进员工可见的 outputs/")
	}
	if !strings.Contains(s1, "/mnt/workspace/"+f1) || !strings.Contains(s1, "read_file") {
		t.Fatalf("web_fetch 结果应附完整内容路径与提示: %.400s", s1)
	}
	// 一页读完时不落盘
	s2 := agentHistoryJSON(t, model.request(t, 2).Messages[len(model.request(t, 2).Messages)-1])
	if _, err := os.Stat(filepath.Join(ws, ".zeokeel", "runs", task.ID.String(), "web-f2.txt")); err == nil || strings.Contains(s2, "fullOutput") {
		t.Fatal("一次读完的网页不应落盘")
	}
	// 落盘的完整内容可直接用 read_file / search_files 查看
	out, err := agentReadFile(ctx, ws, agentReadFileIn{Path: "/mnt/workspace/" + f1})
	if err != nil || !strings.Contains(out.Content, "页尾标记") {
		t.Fatalf("read_file 读取落盘内容: %v %+v", err, out.agentFileMeta)
	}
}

// 命令完整输出（ADR-297 落盘到工作区 outputs/）：结果附路径并提示用 read_file / search_files 查看（ADR-313）。
func TestAgentFileToolsBashFullOutputHint(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("b1", AgentToolBash, `{"command":"cat big.log"}`)), nil
		},
	}}
	shell := &agentHookShell{hook: func(context.Context, *Task) (*AgentShellResult, error) {
		return &AgentShellResult{ExitCode: 0, Stdout: "头…尾", FullOutput: "/mnt/workspace/outputs/x.log"}, nil
	}}
	task, cat := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) { in.Goal = "看一下日志" })
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: shell})
	if _, err := e.svc.RunTask(context.Background(), task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	s := agentHistoryJSON(t, model.request(t, 1).Messages[len(model.request(t, 1).Messages)-1])
	if !strings.Contains(s, "/mnt/workspace/outputs/x.log") || !strings.Contains(s, "read_file") {
		t.Fatalf("命令结果应附完整输出路径与查看提示: %s", s)
	}
}
