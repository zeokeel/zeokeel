package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func browserToolNames(defs []AgentToolDef) []string {
	var out []string
	for _, d := range defs {
		out = append(out, d.Name)
	}
	return out
}

// Agent 浏览器工具（ADR-193、ADR-471）：在线下发 browser_tabs/open、结构化工具与 run_script；离线只下发 browser_connect；关闭时不下发。
func TestAgentBrowserToolDefs(t *testing.T) {
	e, fake := newBrowserDeviceEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("agent_browser"))
	task := &Task{ID: uuid.Must(uuid.NewV7()), UserID: u}

	defs, prompt := e.svc.agentBrowserTools(ctx, task)
	if got := strings.Join(browserToolNames(defs), ","); got != AgentToolBrowserConnect {
		t.Fatalf("离线工具 = %s", got)
	}
	if !strings.Contains(prompt, "browser_connect") || !strings.Contains(prompt, "本平台") || !strings.Contains(defs[0].Description, "本平台内的应用与数据") {
		t.Fatalf("离线提示应强调平台内数据用能力工具: %s / %s", prompt, defs[0].Description)
	}
	fake.conns = []BrowserConnection{{SessionID: "s1", UserID: u, DeviceID: uuid.New(), DeviceName: "Chrome · Windows", Browser: "chrome", ConnectedAt: time.Now()}}
	defs, prompt = e.svc.agentBrowserTools(ctx, task)
	// 桥支持页面动作（fake 实现 BrowserPageActor）：结构化工具排在 browser_run_script 之前（ADR-471）。
	if got := strings.Join(browserToolNames(defs), ","); got != "browser_tabs,browser_open,browser_read,browser_screenshot,browser_wait,browser_click,browser_type,browser_select,browser_press,browser_scroll,browser_back,browser_close,browser_run_script" {
		t.Fatalf("在线工具 = %s", got)
	}
	if !strings.Contains(prompt, "browser_run_script") || !strings.Contains(prompt, "本平台内的应用与数据一律用能力工具") {
		t.Fatalf("在线提示: %s", prompt)
	}
	for _, d := range defs {
		if d.Name != AgentToolBrowserTabs && !strings.Contains(d.Description, "平台之外") {
			t.Errorf("%s 描述应说明只用于平台之外的网站: %s", d.Name, d.Description)
		}
	}
	for _, n := range []string{AgentToolBrowserTabs, AgentToolBrowserOpen, AgentToolBrowserRun, AgentToolBrowserConnect} {
		if !isAgentMetaTool(n) || agentToolOutputTaint(n) == "" && n != AgentToolBrowserConnect {
			t.Errorf("%s 应为元工具且结果属于网页内容", n)
		}
	}
	e.mustBrowserInvoke(t, e.admin, "platform.browser.policy.set", map[string]any{"enabled": false})
	if defs, _ := e.svc.agentBrowserTools(ctx, task); len(defs) != 0 {
		t.Fatalf("关闭后不应下发浏览器工具: %v", browserToolNames(defs))
	}
}

func TestAgentBrowserToolRun(t *testing.T) {
	e, fake := newBrowserDeviceEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("agent_browser_run"))
	task := &Task{ID: uuid.Must(uuid.NewV7()), UserID: u}

	// 离线调用任意浏览器工具：返回 not_connected 并带「去连接浏览器」标记。
	r := e.svc.runAgentBrowserTool(ctx, task, agentToolCall{ID: "c0", Name: AgentToolBrowserConnect, Input: json.RawMessage(`{"reason":"需要读取 CRM 客户列表"}`)})
	if r.IsError || r.Extra["browserConnect"] != true || !strings.Contains(string(r.Raw), "not_connected") {
		t.Fatalf("browser_connect: %+v %s", r, r.Raw)
	}
	r = e.svc.runAgentBrowserTool(ctx, task, agentToolCall{ID: "c1", Name: AgentToolBrowserTabs, Input: json.RawMessage(`{}`)})
	if !r.IsError || r.Extra["browserConnect"] != true {
		t.Fatalf("离线 browser_tabs 应提示连接: %+v", r)
	}

	fake.conns = []BrowserConnection{{SessionID: "s1", UserID: u, DeviceID: uuid.New(), DeviceName: "Chrome", Browser: "chrome", ConnectedAt: time.Now()}}
	r = e.svc.runAgentBrowserTool(ctx, task, agentToolCall{ID: "c2", Name: AgentToolBrowserTabs, Input: json.RawMessage(`{}`)})
	if r.IsError || !strings.Contains(string(r.Raw), "crm.example.com") || !r.External {
		t.Fatalf("browser_tabs: %+v %s", r, r.Raw)
	}
	// 未授权的站点先问员工（ADR-293）；员工允许后（授权记在任务 used 中）才执行。
	r = e.svc.runAgentBrowserTool(ctx, task, agentToolCall{ID: "c3a", Name: AgentToolBrowserRun,
		Input: json.RawMessage(`{"tabId":3,"script":"return document.title","purpose":"读取客户列表"}`)})
	if r.Wait == nil || len(fake.evalReqs) != 0 {
		t.Fatalf("未授权应返回等待: %+v", r)
	}
	task.Used = json.RawMessage(`{"browserGrants":["https://crm.example.com"]}`)
	r = e.svc.runAgentBrowserTool(ctx, task, agentToolCall{ID: "c3", Name: AgentToolBrowserRun,
		Input: json.RawMessage(`{"tabId":3,"script":"return document.title","purpose":"读取客户列表"}`)})
	if r.IsError || !r.External || len(fake.evalReqs) != 1 {
		t.Fatalf("browser_run_script: %+v %s", r, r.Raw)
	}
	ev := fake.evalReqs[0]
	if ev.SessionID != "s1" || ev.ExpectedOrigin != "https://crm.example.com" || ev.TaskID != task.ID.String() || ev.Purpose != "读取客户列表" || ev.TabID != 3 || !ev.Granted {
		t.Fatalf("Evaluate 参数: %+v", ev)
	}
	b, _ := r.Extra["browser"].(map[string]any)
	if b["site"] != "crm.example.com" || b["purpose"] != "读取客户列表" {
		t.Fatalf("时间线详情: %v", r.Extra)
	}
	// 不存在的标签页。
	r = e.svc.runAgentBrowserTool(ctx, task, agentToolCall{ID: "c4", Name: AgentToolBrowserRun, Input: json.RawMessage(`{"tabId":99,"script":"1","purpose":"x"}`)})
	if !r.IsError || !strings.Contains(string(r.Raw), "browser_tabs") {
		t.Fatalf("未知标签页: %s", r.Raw)
	}
	// 打开网页：只允许 http(s)。
	r = e.svc.runAgentBrowserTool(ctx, task, agentToolCall{ID: "c5", Name: AgentToolBrowserOpen, Input: json.RawMessage(`{"url":"https://erp.example.com/orders"}`)})
	if r.IsError || len(fake.openReqs) != 1 {
		t.Fatalf("browser_open: %+v %s", r, r.Raw)
	}
	// 平台自身地址：不打开，引导改用能力工具。
	r = e.svc.runAgentBrowserTool(ctx, task, agentToolCall{ID: "c5b", Name: AgentToolBrowserOpen, Input: json.RawMessage(`{"url":"https://paas.example.com/a/crm/objects/customer"}`)})
	if !r.IsError || len(fake.openReqs) != 1 || !strings.Contains(string(r.Raw), "能力工具") {
		t.Fatalf("平台地址应被拒并引导用能力工具: %s", r.Raw)
	}
	r = e.svc.runAgentBrowserTool(ctx, task, agentToolCall{ID: "c6", Name: AgentToolBrowserOpen, Input: json.RawMessage(`{"url":"file:///etc/passwd"}`)})
	if !r.IsError || len(fake.openReqs) != 1 {
		t.Fatalf("file:// 应拒绝: %s", r.Raw)
	}
	// 桥错误：员工拒绝授权 → 业务化说明。
	fake.evalErr = &BrowserActionError{Code: "domain_not_granted", Message: "域级授权被拒绝"}
	r = e.svc.runAgentBrowserTool(ctx, task, agentToolCall{ID: "c7", Name: AgentToolBrowserRun, Input: json.RawMessage(`{"tabId":3,"script":"1","purpose":"读取"}`)})
	if !r.IsError || !strings.Contains(string(r.Raw), "没有允许") {
		t.Fatalf("拒绝授权: %s", r.Raw)
	}
}
