package platform

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func (f *fakeBrowserBridge) PageActionBrowser(_ context.Context, in BrowserPageAction) (BrowserPageActionResult, error) {
	f.mu.Lock()
	f.pageReqs = append(f.pageReqs, in)
	fn := f.pageFn
	f.mu.Unlock()
	if fn != nil {
		return fn(in)
	}
	return BrowserPageActionResult{Data: json.RawMessage(`{}`), URL: in.ExpectedOrigin + "/", Title: "页面"}, nil
}

var _ BrowserPageActor = (*fakeBrowserBridge)(nil)

func (f *fakeBrowserBridge) lastPage(t *testing.T) BrowserPageAction {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.pageReqs) == 0 {
		t.Fatal("没有下发页面动作")
	}
	return f.pageReqs[len(f.pageReqs)-1]
}

func testJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(1, 1, color.RGBA{R: 200, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// 结构化浏览器工具（第 21.10.2 节，ADR-471）：在线且桥支持页面动作时下发；都是元工具、结果属网页内容；子任务只能用只读的几个。
func TestAgentBrowserPageToolDefs(t *testing.T) {
	e, fake := newBrowserDeviceEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("agent_bpage"))
	task := &Task{ID: uuid.Must(uuid.NewV7()), UserID: u}
	fake.conns = []BrowserConnection{{SessionID: "s1", UserID: u, DeviceID: uuid.New(), DeviceName: "Chrome", Browser: "chrome", ConnectedAt: time.Now()}}
	defs, prompt := e.svc.agentBrowserTools(ctx, task)
	names := browserToolNames(defs)
	want := []string{AgentToolBrowserTabs, AgentToolBrowserOpen, AgentToolBrowserRead, AgentToolBrowserScreenshot, AgentToolBrowserWait,
		AgentToolBrowserClick, AgentToolBrowserType, AgentToolBrowserSelect, AgentToolBrowserPress, AgentToolBrowserScroll,
		AgentToolBrowserBack, AgentToolBrowserClose, AgentToolBrowserRun}
	if !slices.Equal(names, want) {
		t.Fatalf("在线工具 = %v", names)
	}
	if !strings.Contains(prompt, "browser_read") || !strings.Contains(prompt, "browser_click") || !strings.Contains(prompt, "e12") {
		t.Fatalf("系统提示应说明读取 → 引用 → 操作的流程: %s", prompt)
	}
	for _, d := range defs {
		var schema map[string]any
		if err := json.Unmarshal(d.InputSchema, &schema); err != nil || schema["type"] != "object" {
			t.Fatalf("%s 的参数 Schema 非法: %s", d.Name, d.InputSchema)
		}
		if !isAgentMetaTool(d.Name) || agentToolOutputTaint(d.Name) != SourceBrowserPage {
			t.Errorf("%s 应为元工具且结果属于网页内容", d.Name)
		}
	}
	for _, n := range []string{AgentToolBrowserTabs, AgentToolBrowserRead, AgentToolBrowserScreenshot, AgentToolBrowserWait} {
		if !agentSubtaskMetaTools[n] {
			t.Errorf("子任务应能用只读浏览器工具 %s", n)
		}
	}
	for _, n := range []string{AgentToolBrowserOpen, AgentToolBrowserRun, AgentToolBrowserClick, AgentToolBrowserType, AgentToolBrowserSelect,
		AgentToolBrowserPress, AgentToolBrowserScroll, AgentToolBrowserBack, AgentToolBrowserClose} {
		if agentSubtaskMetaTools[n] {
			t.Errorf("子任务不能用 %s", n)
		}
	}
	sub := agentFilterSubtaskTools(defs, nil)
	if got := browserToolNames(sub); !slices.Equal(got, []string{AgentToolBrowserTabs, AgentToolBrowserRead, AgentToolBrowserScreenshot, AgentToolBrowserWait}) {
		t.Fatalf("子任务的浏览器工具 = %v", got)
	}
}

func TestAgentBrowserPageToolRun(t *testing.T) {
	e, fake := newBrowserDeviceEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("agent_bpage_run"))
	task := &Task{ID: uuid.Must(uuid.NewV7()), UserID: u}
	call := func(id, name, input string) agentBrowserOutcome {
		return e.svc.runAgentBrowserTool(ctx, task, agentToolCall{ID: id, Name: name, Input: json.RawMessage(input)})
	}
	// 离线：提示连接。
	if r := call("c0", AgentToolBrowserRead, `{"tabId":3,"mode":"text"}`); !r.IsError || r.Extra["browserConnect"] != true {
		t.Fatalf("离线 browser_read 应提示连接: %+v", r)
	}
	fake.conns = []BrowserConnection{{SessionID: "s1", UserID: u, DeviceID: uuid.New(), DeviceName: "Chrome", Browser: "chrome", ConnectedAt: time.Now()}}

	// 读取（只读，不需要站点授权）：按标签页的来源下发。
	fake.pageFn = func(in BrowserPageAction) (BrowserPageActionResult, error) {
		return BrowserPageActionResult{Data: json.RawMessage(`{"mode":"outline","elements":[{"ref":"e1","role":"button","name":"提交"}]}`), URL: "https://crm.example.com/", Title: "CRM"}, nil
	}
	r := call("c1", AgentToolBrowserRead, `{"tabId":3,"mode":"outline"}`)
	if r.IsError || r.Wait != nil || !r.External || r.SideEffect || !strings.Contains(string(r.Raw), `"e1"`) {
		t.Fatalf("browser_read: %+v %s", r, r.Raw)
	}
	pa := fake.lastPage(t)
	if pa.Action != "read" || pa.TabID != 3 || pa.ExpectedOrigin != "https://crm.example.com" || pa.SessionID != "s1" || pa.TaskID != task.ID.String() ||
		!strings.Contains(string(pa.Args), `"mode":"outline"`) {
		t.Fatalf("PageAction 参数: %+v %s", pa, pa.Args)
	}
	// 不存在的标签页：不下发。
	n := len(fake.pageReqs)
	if r := call("c2", AgentToolBrowserRead, `{"tabId":99,"mode":"text"}`); !r.IsError || len(fake.pageReqs) != n || !strings.Contains(string(r.Raw), "browser_tabs") {
		t.Fatalf("未知标签页: %s", r.Raw)
	}
	// 参数不合法（Schema 由模型侧校验；运行时兜底）。
	if r := call("c3", AgentToolBrowserClick, `{"tabId":3}`); !r.IsError || len(fake.pageReqs) != n {
		t.Fatalf("缺 ref 应拒绝: %s", r.Raw)
	}

	// 写操作：未授权的站点先问员工（ADR-293），不下发。
	r = call("c4", AgentToolBrowserClick, `{"tabId":3,"ref":"e1","purpose":"提交报销单"}`)
	if r.Wait == nil || len(fake.pageReqs) != n || r.Wait.Questions[0]["kind"] != "browser_grant" {
		t.Fatalf("未授权的写操作应先问员工: %+v", r)
	}
	task.Used = json.RawMessage(`{"browserGrants":["https://crm.example.com"]}`)
	fake.pageFn = func(in BrowserPageAction) (BrowserPageActionResult, error) {
		return BrowserPageActionResult{Data: json.RawMessage(`{"clicked":{"ref":"e1","name":"提交"},"confirmations":[{"method":"POST","url":"https://crm.example.com/api","allow":true}]}`), URL: "https://crm.example.com/done", Title: "完成"}, nil
	}
	r = call("c5", AgentToolBrowserClick, `{"tabId":3,"ref":"e1","purpose":"提交报销单"}`)
	if r.IsError || !r.SideEffect || !r.External || !strings.Contains(string(r.Raw), "confirmations") {
		t.Fatalf("browser_click: %+v %s", r, r.Raw)
	}
	if pa = fake.lastPage(t); pa.Action != "click" || pa.Purpose != "提交报销单" {
		t.Fatalf("click 参数: %+v", pa)
	}
	b, _ := r.Extra["browser"].(map[string]any)
	if b["site"] != "crm.example.com" || b["purpose"] != "提交报销单" || b["outcome"] != "ok" {
		t.Fatalf("时间线详情: %v", r.Extra)
	}
	for _, in := range []struct{ name, input, action string }{
		{AgentToolBrowserType, `{"tabId":3,"ref":"e2","text":"张三","purpose":"填写姓名"}`, "type"},
		{AgentToolBrowserSelect, `{"tabId":3,"ref":"e3","value":"上海","purpose":"选择城市"}`, "select"},
		{AgentToolBrowserPress, `{"tabId":3,"key":"Enter","purpose":"提交搜索"}`, "press"},
		{AgentToolBrowserScroll, `{"tabId":3,"direction":"down"}`, "scroll"},
		{AgentToolBrowserWait, `{"tabId":3,"for":"text","text":"保存成功","timeoutMs":5000}`, "wait"},
		{AgentToolBrowserBack, `{"tabId":3}`, "back"},
		{AgentToolBrowserClose, `{"tabId":3}`, "close"},
	} {
		if r := call("c-"+in.action, in.name, in.input); r.IsError {
			t.Fatalf("%s: %s", in.name, r.Raw)
		}
		if pa := fake.lastPage(t); pa.Action != in.action {
			t.Fatalf("%s 应下发 %s: %+v", in.name, in.action, pa)
		}
	}

	// 插件错误码：业务化说明直接给助理（含调试提示条被关闭、插件版本过旧）。
	fake.pageFn = func(BrowserPageAction) (BrowserPageActionResult, error) {
		return BrowserPageActionResult{}, &BrowserActionError{Code: "debugger_detached", Message: "员工点了浏览器顶部「正在调试此浏览器」提示条上的「取消」"}
	}
	if r := call("c6", AgentToolBrowserRead, `{"tabId":3,"mode":"text"}`); !r.IsError || !strings.Contains(string(r.Raw), "正在调试此浏览器") || r.Extra["code"] != "debugger_detached" {
		t.Fatalf("调试断开: %s", r.Raw)
	}
	fake.pageFn = func(BrowserPageAction) (BrowserPageActionResult, error) {
		return BrowserPageActionResult{}, &BrowserActionError{Code: "invalid_request", Message: "不支持的指令类型: pageAction"}
	}
	if r := call("c7", AgentToolBrowserRead, `{"tabId":3,"mode":"text"}`); !r.IsError || r.Extra["code"] != "extension_outdated" || !strings.Contains(string(r.Raw), "browser_run_script") {
		t.Fatalf("旧版插件: %s", r.Raw)
	}
	fake.pageFn = func(BrowserPageAction) (BrowserPageActionResult, error) {
		return BrowserPageActionResult{}, &BrowserActionError{Code: "ref_not_found", Message: "元素引用 e1 已失效，请先用 browser_read（outline）重新读取页面再操作。"}
	}
	if r := call("c8", AgentToolBrowserClick, `{"tabId":3,"ref":"e1","purpose":"提交"}`); !r.IsError || !strings.Contains(string(r.Raw), "重新读取") {
		t.Fatalf("引用失效: %s", r.Raw)
	}
}

// 长文本：结果截断，完整内容写入任务归档区（ADR-313 / 360）。截图：存入归档区，支持看图的模型在紧随的请求中收到图片。
func TestAgentBrowserReadSpillAndScreenshotImage(t *testing.T) {
	e, fake := newBrowserDeviceEnv(t)
	ctx := context.Background()
	jpg := testJPEG(t, 64, 40)
	long := strings.Repeat("差旅制度第一条。", 4000) + "页尾标记"
	fake.pageFn = func(in BrowserPageAction) (BrowserPageActionResult, error) {
		if in.Action == "screenshot" {
			data, _ := json.Marshal(map[string]any{"mediaType": "image/jpeg", "data": base64.StdEncoding.EncodeToString(jpg), "width": 64, "height": 40, "bytes": len(jpg)})
			return BrowserPageActionResult{Data: data, URL: "https://crm.example.com/", Title: "CRM"}, nil
		}
		data, _ := json.Marshal(map[string]any{"mode": "text", "text": long, "totalChars": len([]rune(long))})
		return BrowserPageActionResult{Data: data, URL: "https://crm.example.com/", Title: "CRM"}, nil
	}
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("r1", AgentToolBrowserRead, `{"tabId":3,"mode":"text","maxChars":100000}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("s1", AgentToolBrowserScreenshot, `{"tabId":3}`)), nil
		},
	}}
	task, cat := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) { in.Goal = "看看 CRM 页面" })
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: ftVisionModel{model}, Invoker: &agentFakeInvoker{}, Tools: cat})
	fake.conns = []BrowserConnection{{SessionID: "s1", UserID: task.UserID, DeviceID: uuid.New(), DeviceName: "Chrome", Browser: "chrome", ConnectedAt: time.Now()}}
	ws := ftSetupWorkspace(t, e, task, nil)
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	// 第 1 次结果：截断 + 完整内容路径
	msgs := model.request(t, 1).Messages
	s1 := agentHistoryJSON(t, msgs[len(msgs)-1])
	rel := ".zeokeel/runs/" + task.ID.String() + "/browser-r1.txt"
	if data, err := os.ReadFile(filepath.Join(ws, filepath.FromSlash(rel))); err != nil || !strings.HasSuffix(string(data), "页尾标记") {
		t.Fatalf("长页面应完整落盘: %v", err)
	}
	if !strings.Contains(s1, rel) || !strings.Contains(s1, "truncated") || strings.Contains(s1, "页尾标记") {
		t.Fatalf("browser_read 结果应截断并附完整内容路径: %.300s", s1)
	}
	// 第 2 次结果：截图存档，图片随紧随的请求发给看图模型
	msgs = model.request(t, 2).Messages
	var blk *AgentContentBlock
	for i := range msgs[len(msgs)-1].Content {
		if b := msgs[len(msgs)-1].Content[i]; b.Type == AgentBlockToolResult {
			blk = &msgs[len(msgs)-1].Content[i]
		}
	}
	shot := ".zeokeel/runs/" + task.ID.String() + "/browser-s1.jpg"
	if blk == nil || len(blk.Images) != 1 || blk.Images[0].MediaType != "image/jpeg" || !bytes.Equal(blk.Images[0].Data, jpg) || !strings.Contains(blk.Content, shot) {
		t.Fatalf("截图应作为图片交给模型: %+v", blk)
	}
	if strings.Contains(blk.Content, base64.StdEncoding.EncodeToString(jpg)[:40]) {
		t.Fatal("工具结果文本不应包含截图的 base64")
	}
	if data, err := os.ReadFile(filepath.Join(ws, filepath.FromSlash(shot))); err != nil || !bytes.Equal(data, jpg) {
		t.Fatalf("截图应保存到任务归档区: %v", err)
	}
}

// 不支持看图的模型：截图仍保存，结果说明模型看不到图片。
func TestAgentBrowserScreenshotWithoutVision(t *testing.T) {
	e, fake := newBrowserDeviceEnv(t)
	ctx := context.Background()
	jpg := testJPEG(t, 32, 20)
	fake.pageFn = func(in BrowserPageAction) (BrowserPageActionResult, error) {
		data, _ := json.Marshal(map[string]any{"mediaType": "image/jpeg", "data": base64.StdEncoding.EncodeToString(jpg), "width": 32, "height": 20})
		return BrowserPageActionResult{Data: data, URL: "https://crm.example.com/", Title: "CRM"}, nil
	}
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("s1", AgentToolBrowserScreenshot, `{"tabId":3}`)), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) { in.Goal = "截个图" })
	fake.conns = []BrowserConnection{{SessionID: "s1", UserID: task.UserID, DeviceID: uuid.New(), DeviceName: "Chrome", Browser: "chrome", ConnectedAt: time.Now()}}
	ftSetupWorkspace(t, e, task, nil)
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	msgs := model.request(t, 1).Messages
	last := msgs[len(msgs)-1]
	for _, b := range last.Content {
		if len(b.Images) > 0 {
			t.Fatal("不支持看图的模型不应收到图片")
		}
	}
	if s := agentHistoryJSON(t, last); !strings.Contains(s, "不能看图") || !strings.Contains(s, "browser-s1.jpg") {
		t.Fatalf("应说明模型看不到截图: %.300s", s)
	}
}
