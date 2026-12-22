package platform

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"unicode/utf8"
)

// 结构化浏览器工具（第 21.8.1、21.10.2 节，ADR-471）：插件用 chrome.debugger（CDP）读取页面、截图、等待、点击、输入、
// 选择、按键、滚动、后退与关闭。与 browser_run_script 一样是运行时元工具（不是能力、不进 MCP）。
//
//   - 只读（browser_read / screenshot / wait / scroll / back / close）不需要站点授权；
//   - 写操作（browser_click / type / select / press，类别 browser_act）首次在某站点使用前先问员工（ADR-293，与脚本共用授权），
//     动作引发的提交/修改请求再按第 20.6.5 节逐次确认（第二道闸，插件 Fetch 拦截）；
//   - 结果属外部内容（任务 source 追加 browser_page）；长文本截断并把完整内容写入任务归档区；截图写入归档区，
//     支持看图的模型在紧随的那次请求中收到图片（与 read_file 读图相同，ADR-311）。

const (
	AgentToolBrowserRead       = "browser_read"
	AgentToolBrowserScreenshot = "browser_screenshot"
	AgentToolBrowserWait       = "browser_wait"
	AgentToolBrowserClick      = "browser_click"
	AgentToolBrowserType       = "browser_type"
	AgentToolBrowserSelect     = "browser_select"
	AgentToolBrowserPress      = "browser_press"
	AgentToolBrowserScroll     = "browser_scroll"
	AgentToolBrowserBack       = "browser_back"
	AgentToolBrowserClose      = "browser_close"

	agentBrowserScreenshotMaxBytes = 1572864 // 1.5 MB（第 21.10.2 节）
)

const (
	agentBrowserTabIDProp   = `"tabId":{"type":"integer","minimum":1,"description":"browser_tabs 或 browser_open 返回的标签页 id"}`
	agentBrowserRefProp     = `"ref":{"type":"string","pattern":"^e[1-9][0-9]{0,4}$","description":"browser_read（outline）返回的元素引用，如 e12；页面变化后需重新读取"}`
	agentBrowserPurposeProp = `"purpose":{"type":"string","minLength":1,"maxLength":200,"description":"给员工看的业务说明，如「提交报销单」"}`

	agentBrowserReadSchema       = `{"type":"object","properties":{` + agentBrowserTabIDProp + `,"mode":{"type":"string","enum":["text","outline"],"description":"text：页面可见文字；outline：可交互元素列表（按钮、链接、输入框、下拉框等，每个带引用 e1、e2…）与标题"},"maxChars":{"type":"integer","minimum":1,"maximum":100000,"description":"text 模式最多返回的字数，默认 20000"}},"required":["tabId","mode"],"additionalProperties":false}`
	agentBrowserScreenshotSchema = `{"type":"object","properties":{` + agentBrowserTabIDProp + `,"fullPage":{"type":"boolean","description":"截整个页面（默认只截当前可见区域）"}},"required":["tabId"],"additionalProperties":false}`
	agentBrowserWaitSchema       = `{"type":"object","properties":{` + agentBrowserTabIDProp + `,"for":{"type":"string","enum":["load","text","ref"],"description":"load：页面加载完成；text：页面出现某段文字；ref：某个元素可见"},"text":{"type":"string","minLength":1,"maxLength":500},` + agentBrowserRefProp + `,"timeoutMs":{"type":"integer","minimum":1,"maximum":30000,"description":"最长等待毫秒数，默认 10000"}},"required":["tabId","for"],"additionalProperties":false}`
	agentBrowserClickSchema      = `{"type":"object","properties":{` + agentBrowserTabIDProp + `,` + agentBrowserRefProp + `,` + agentBrowserPurposeProp + `},"required":["tabId","ref","purpose"],"additionalProperties":false}`
	agentBrowserTypeSchema       = `{"type":"object","properties":{` + agentBrowserTabIDProp + `,` + agentBrowserRefProp + `,"text":{"type":"string","maxLength":2000,"description":"要输入的文字（替换输入框原有内容；换行按回车）"},` + agentBrowserPurposeProp + `},"required":["tabId","ref","text","purpose"],"additionalProperties":false}`
	agentBrowserSelectSchema     = `{"type":"object","properties":{` + agentBrowserTabIDProp + `,` + agentBrowserRefProp + `,"value":{"type":"string","minLength":1,"maxLength":500,"description":"选项的值或显示文字"},` + agentBrowserPurposeProp + `},"required":["tabId","ref","value","purpose"],"additionalProperties":false}`
	agentBrowserPressSchema      = `{"type":"object","properties":{` + agentBrowserTabIDProp + `,"key":{"type":"string","enum":["Enter","Tab","Escape","Backspace","Delete","Space","ArrowUp","ArrowDown","ArrowLeft","ArrowRight","PageUp","PageDown","Home","End"]},` + agentBrowserRefProp + `,` + agentBrowserPurposeProp + `},"required":["tabId","key","purpose"],"additionalProperties":false}`
	agentBrowserScrollSchema     = `{"type":"object","properties":{` + agentBrowserTabIDProp + `,"direction":{"type":"string","enum":["down","up"],"description":"滚动一屏的方向，默认 down"},` + agentBrowserRefProp + `},"required":["tabId"],"additionalProperties":false}`
	agentBrowserTabOnlySchema    = `{"type":"object","properties":{` + agentBrowserTabIDProp + `},"required":["tabId"],"additionalProperties":false}`
)

// agentBrowserPageTools 是结构化浏览器工具：名称 → 页面动作、是否写操作、定义。
// bounded: 只读常量表，初始化后不再写入。
var agentBrowserPageTools = map[string]struct {
	action string
	write  bool
	title  string
	desc   string
	schema string
}{
	AgentToolBrowserRead: {action: "read", title: "读取网页", schema: agentBrowserReadSchema,
		desc: "读取员工浏览器中某个标签页的内容。mode=text 返回页面可见文字；mode=outline 返回可交互元素列表（role、名称、当前值），每个元素带短引用（如 e12），供 browser_click / browser_type / browser_select 使用。引用在下一次 outline 读取或页面跳转后失效。"},
	AgentToolBrowserScreenshot: {action: "screenshot", title: "网页截图", schema: agentBrowserScreenshotSchema,
		desc: "给标签页截图（JPEG，长边不超过 1600 像素），保存到工作区；支持看图的模型会直接看到截图。用于确认页面布局、图表或 browser_read 读不出的内容。"},
	AgentToolBrowserWait: {action: "wait", title: "等待网页", schema: agentBrowserWaitSchema,
		desc: "等待标签页加载完成、出现某段文字或某个元素可见（最长 30 秒）。点击提交或翻页后用它确认结果，而不是反复读取。"},
	AgentToolBrowserClick: {action: "click", write: true, title: "点击网页元素", schema: agentBrowserClickSchema,
		desc: "点击 browser_read（outline）返回的元素（在元素中心模拟鼠标点击）。首次在某网站操作需员工允许；点击引发的提交/修改请求会逐次请员工确认，结果里的 confirmations 说明哪些请求被允许或拒绝。"},
	AgentToolBrowserType: {action: "type", write: true, title: "在网页中输入", schema: agentBrowserTypeSchema,
		desc: "在输入框、文本框或可编辑区域中逐字输入文字（先清空原有内容）。首次在某网站操作需员工允许。不要输入员工没有提供的密码或验证码。"},
	AgentToolBrowserSelect: {action: "select", write: true, title: "选择下拉选项", schema: agentBrowserSelectSchema,
		desc: "在下拉框（<select>）中选择选项（按值或显示文字）。自定义下拉组件请先 browser_click 打开，再点击其中的选项。"},
	AgentToolBrowserPress: {action: "press", write: true, title: "在网页中按键", schema: agentBrowserPressSchema,
		desc: "按一个键（如 Enter 提交搜索、Tab 切换焦点、Escape 关闭弹窗）；给 ref 时先聚焦该元素。按键引发的提交请求同样逐次确认。"},
	AgentToolBrowserScroll: {action: "scroll", title: "滚动网页", schema: agentBrowserScrollSchema,
		desc: "向下或向上滚动一屏（滚动指针下的区域），或把某个元素滚动到可见位置；返回滚动位置与是否到底。"},
	AgentToolBrowserBack: {action: "back", title: "网页后退", schema: agentBrowserTabOnlySchema,
		desc: "让标签页后退到上一个页面并等待加载。"},
	AgentToolBrowserClose: {action: "close", title: "关闭网页", schema: agentBrowserTabOnlySchema,
		desc: "关闭助理用 browser_open 打开的标签页（员工自己打开的标签页不能关闭）。"},
}

// agentBrowserPageToolOrder 是工具下发顺序（读 → 操作 → 导航）。
var agentBrowserPageToolOrder = []string{
	AgentToolBrowserRead, AgentToolBrowserScreenshot, AgentToolBrowserWait,
	AgentToolBrowserClick, AgentToolBrowserType, AgentToolBrowserSelect, AgentToolBrowserPress, AgentToolBrowserScroll,
	AgentToolBrowserBack, AgentToolBrowserClose,
}

func isAgentBrowserPageTool(name string) bool {
	_, ok := agentBrowserPageTools[name]
	return ok
}

// agentBrowserToolSideEffect 报告浏览器工具在时间线上是否按有副作用显示。
func agentBrowserToolSideEffect(name string) bool {
	switch name {
	case AgentToolBrowserOpen, AgentToolBrowserRun, AgentToolBrowserBack, AgentToolBrowserClose:
		return true
	}
	return agentBrowserPageTools[name].write
}

func (s *Service) browserPageActor() BrowserPageActor {
	if s.d.Browser == nil {
		return nil
	}
	a, _ := s.d.Browser.(BrowserPageActor)
	return a
}

func agentBrowserPageDefs() []AgentToolDef {
	out := make([]AgentToolDef, 0, len(agentBrowserPageToolOrder))
	for _, name := range agentBrowserPageToolOrder {
		t := agentBrowserPageTools[name]
		out = append(out, AgentToolDef{Name: name, Title: t.title, Description: "仅用于平台之外的网站/系统：" + t.desc, InputSchema: json.RawMessage(t.schema)})
	}
	return out
}

// agentBrowserPagePrompt 是结构化浏览器工具的系统提示片段。
const agentBrowserPagePrompt = "- 操作网页的推荐流程：browser_read（mode=outline）拿到元素引用（如 e12）→ browser_type / browser_select 填写 → browser_click 提交 → browser_wait 等待结果 → 需要时再 browser_read 或 browser_screenshot 确认；页面变化后旧引用失效，需重新读取。browser_run_script 只在这些工具做不到时使用。\n" +
	"- 浏览器顶部会显示「正在调试此浏览器」提示条，这是正常的工作提示；员工点了上面的「取消」时操作会停止，请说明原因并征得同意后再试。\n"

// agentBrowserPageErr 把页面动作错误翻成给助理的说明：插件给出的说明已经业务化，直接使用。
func agentBrowserPageErr(name string, err error) (string, string) {
	var ae *BrowserActionError
	if errors.As(err, &ae) {
		switch ae.Code {
		case "invalid_request":
			if strings.Contains(ae.Message, "不支持的指令类型") || strings.Contains(ae.Message, "未知消息类型") {
				return "extension_outdated", "员工的浏览器插件版本过旧，不支持该操作。请提醒员工在「我的浏览器」页面重新下载安装插件；在此之前可以改用 browser_run_script。"
			}
		case "timeout", "ref_not_found", "element_not_interactable", "option_not_found", "debugger_detached", "attach_failed",
			"screenshot_failed", "navigation_failed", "result_too_large", "tab_busy", "action_failed":
			if ae.Message != "" {
				return ae.Code, ae.Message
			}
		case "site_forbidden":
			if name == AgentToolBrowserClose && ae.Message != "" {
				return ae.Code, ae.Message
			}
		}
	}
	return agentBrowserActionMessage(err)
}

// agentBrowserPageInput 是结构化工具共有的参数。
type agentBrowserPageInput struct {
	TabID     int    `json:"tabId"`
	Ref       string `json:"ref"`
	Purpose   string `json:"purpose"`
	Text      string `json:"text"`
	Value     string `json:"value"`
	Key       string `json:"key"`
	For       string `json:"for"`
	Mode      string `json:"mode"`
	TimeoutMS int    `json:"timeoutMs"`
}

// validateAgentBrowserPageInput 是运行时兜底校验（模型侧按 Schema 校验，这里只防缺少关键参数）。
func validateAgentBrowserPageInput(name string, in agentBrowserPageInput) string {
	if in.TabID <= 0 {
		return "tabId 必填"
	}
	switch name {
	case AgentToolBrowserRead:
		if in.Mode != "text" && in.Mode != "outline" {
			return "mode 必须是 text 或 outline"
		}
	case AgentToolBrowserClick, AgentToolBrowserType, AgentToolBrowserSelect:
		if in.Ref == "" {
			return "ref 必填（先用 browser_read 的 outline 模式取得元素引用）"
		}
	case AgentToolBrowserPress:
		if in.Key == "" {
			return "key 必填"
		}
	case AgentToolBrowserWait:
		if in.For == "" {
			return "for 必填"
		}
	}
	if agentBrowserPageTools[name].write && strings.TrimSpace(in.Purpose) == "" {
		return "purpose 必填（给员工看的业务说明）"
	}
	return ""
}

// agentBrowserPageTitle 是时间线上的业务化标题。
func agentBrowserPageTitle(call agentToolCall) string {
	t := agentBrowserPageTools[call.Name]
	var in agentBrowserPageInput
	_ = json.Unmarshal(call.Input, &in)
	if p := strings.TrimSpace(in.Purpose); p != "" && t.write {
		return "在浏览器中" + truncateAgentRunes(p, 60)
	}
	return t.title
}

// runAgentBrowserPageTool 执行一次结构化浏览器工具调用（调用方已确认插件在线）。
func (s *Service) runAgentBrowserPageTool(ctx context.Context, task *Task, call agentToolCall, conn BrowserConnection, images bool) agentBrowserOutcome {
	spec := agentBrowserPageTools[call.Name]
	actor := s.browserPageActor()
	if actor == nil {
		return agentBrowserErr("browser_unavailable", "当前平台的浏览器连接不支持该操作，请改用 browser_run_script。", nil)
	}
	var in agentBrowserPageInput
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return agentBrowserErr("invalid_input", "参数不合法："+err.Error(), nil)
	}
	if msg := validateAgentBrowserPageInput(call.Name, in); msg != "" {
		return agentBrowserErr("invalid_input", msg, nil)
	}
	tabs, err := s.browserDevices().ListBrowserTabs(ctx, task.UserID, conn.SessionID)
	if err != nil {
		code, msg := agentBrowserActionMessage(err)
		return agentBrowserErr(code, msg, nil)
	}
	var tab *BrowserTab
	for i := range tabs {
		if tabs[i].TabID == in.TabID {
			tab = &tabs[i]
			break
		}
	}
	if tab == nil {
		return agentBrowserErr("tab_unavailable", "没有这个标签页（可能已关闭或属于禁止操作的网站），请先用 browser_tabs 查看。", nil)
	}
	if s.isPlatformURL(tab.URL) {
		return agentBrowserErr("site_forbidden", agentBrowserPlatformMessage, nil)
	}
	origin := agentBrowserOrigin(tab.URL)
	purpose := truncateAgentRunes(strings.TrimSpace(in.Purpose), 200)
	detail := map[string]any{"site": agentBrowserSite(tab.URL), "url": tab.URL, "title": tab.Title, "action": spec.action}
	if purpose != "" {
		detail["purpose"] = purpose
	}
	if spec.write && !taskBrowserGranted(task, origin) && !s.agentAutoApprove(ctx, task) { // 助理免确认时不问（ADR-500）
		// 首次在该站点操作：与 browser_run_script 共用站点授权（ADR-293），先问员工，动作未执行。
		w := agentBrowserGrantQuestion(origin, tab.Title, purpose)
		raw, _ := json.Marshal(map[string]any{"status": "waiting_user", "questionId": w.QuestionID,
			"reason": "首次在该网站操作需要员工允许；员工的回答会在下一条消息中给出，允许后请重新执行同一操作"})
		detail["outcome"] = "waiting_grant"
		return agentBrowserOutcome{Raw: raw, Wait: w, Extra: map[string]any{"browser": detail}}
	}
	res, err := actor.PageActionBrowser(ctx, BrowserPageAction{
		SessionID: conn.SessionID, UserID: task.UserID, TaskID: task.ID.String(), TabID: in.TabID,
		ExpectedOrigin: origin, Action: spec.action, Args: call.Input, Purpose: purpose,
	})
	sideEffect := agentBrowserToolSideEffect(call.Name)
	if err != nil {
		code, msg := agentBrowserPageErr(call.Name, err)
		detail["outcome"] = code
		return agentBrowserErr(code, msg, map[string]any{"browser": detail})
	}
	detail["outcome"] = "ok"
	if res.URL != "" {
		detail["url"] = res.URL
	}
	if res.Title != "" {
		detail["title"] = res.Title
	}
	if call.Name == AgentToolBrowserScreenshot {
		return s.agentBrowserScreenshotOutcome(ctx, task, call, res, detail, images)
	}
	data := res.Data
	out := map[string]any{"url": res.URL, "title": res.Title}
	if call.Name == AgentToolBrowserRead {
		data, out = s.agentBrowserReadData(ctx, task, call, data, out)
	} else if utf8.RuneCount(data) > agentBrowserResultMaxRunes {
		sv, _ := json.Marshal(truncateAgentRunes(string(data), agentBrowserResultMaxRunes))
		data, out["truncated"] = sv, true
	}
	out["result"] = data
	raw, _ := json.Marshal(out)
	return agentBrowserOutcome{Raw: raw, SideEffect: sideEffect, External: true, Extra: map[string]any{"browser": detail}}
}

// agentBrowserReadData 截断过长的读取结果：完整内容写入任务归档区，结果附路径（与 web_fetch 相同，ADR-313）。
func (s *Service) agentBrowserReadData(ctx context.Context, task *Task, call agentToolCall, data json.RawMessage, out map[string]any) (json.RawMessage, map[string]any) {
	if utf8.RuneCount(data) <= agentBrowserResultMaxRunes {
		return data, out
	}
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		sv, _ := json.Marshal(truncateAgentRunes(string(data), agentBrowserResultMaxRunes))
		out["truncated"] = true
		return sv, out
	}
	full := ""
	if text, ok := m["text"].(string); ok {
		full = text
		m["text"] = truncateAgentRunes(text, agentBrowserResultMaxRunes-2000)
	} else if els, ok := m["elements"].([]any); ok {
		pretty, _ := json.MarshalIndent(m, "", "  ")
		full = string(pretty)
		for len(els) > 0 {
			els = els[:len(els)*3/4]
			m["elements"] = els
			if b, _ := json.Marshal(m); utf8.RuneCount(b) <= agentBrowserResultMaxRunes-500 {
				break
			}
		}
		m["shownElements"] = len(els)
	}
	out["truncated"] = true
	if full != "" {
		if p, n := s.agentSpillText(ctx, task, "browser-"+agentSpillName(call.ID)+".txt", full); p != "" {
			out["fullContent"] = map[string]any{"path": p, "bytes": n, "hint": agentSpillHint}
		}
	}
	b, _ := json.Marshal(m)
	if utf8.RuneCount(b) > agentBrowserResultMaxRunes {
		b, _ = json.Marshal(truncateAgentRunes(string(b), agentBrowserResultMaxRunes))
	}
	return b, out
}

// agentBrowserScreenshotOutcome 把截图写入任务归档区；支持看图的模型经 ImageRef 在紧随的请求中收到图片。
func (s *Service) agentBrowserScreenshotOutcome(ctx context.Context, task *Task, call agentToolCall, res BrowserPageActionResult, detail map[string]any, images bool) agentBrowserOutcome {
	var shot struct {
		MediaType string `json:"mediaType"`
		Data      string `json:"data"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		FullPage  bool   `json:"fullPage"`
	}
	if err := json.Unmarshal(res.Data, &shot); err != nil || shot.Data == "" {
		return agentBrowserErr("screenshot_failed", "浏览器没有返回截图。", map[string]any{"browser": detail})
	}
	img, err := base64.StdEncoding.DecodeString(shot.Data)
	if err != nil || len(img) == 0 || len(img) > agentBrowserScreenshotMaxBytes || !strings.HasPrefix(shot.MediaType, "image/") {
		return agentBrowserErr("screenshot_failed", "截图格式不正确或超过 1.5 MB。", map[string]any{"browser": detail})
	}
	ext := ".jpg"
	if shot.MediaType == "image/png" {
		ext = ".png"
	}
	display, rel, err := s.agentSaveRunFile(ctx, task, "browser-"+agentSpillName(call.ID)+ext, img)
	if err != nil {
		return agentBrowserErr("workspace_unavailable", "截图无法保存（员工工作区暂不可用），请改用 browser_read 读取页面文字。", map[string]any{"browser": detail})
	}
	out := map[string]any{"url": res.URL, "title": res.Title, "path": display, "width": shot.Width, "height": shot.Height, "bytes": len(img)}
	if shot.FullPage {
		out["fullPage"] = true
	}
	o := agentBrowserOutcome{SideEffect: false, External: true, Extra: map[string]any{"browser": detail}}
	if images {
		out["image"] = "截图已附在本条结果中"
		o.ImageRef = rel
	} else {
		out["note"] = "当前模型不能看图，截图已保存到工作区（员工可在文件中查看）；需要页面内容时请用 browser_read。"
	}
	o.Raw, _ = json.Marshal(out)
	detail["path"] = display
	return o
}

// agentSaveRunFile 把二进制内容写入任务归档区 .zeokeel/runs/<任务 ID>/<name>；返回沙箱内显示路径与工作区相对路径。
func (s *Service) agentSaveRunFile(ctx context.Context, task *Task, name string, data []byte) (string, string, error) {
	if task == nil {
		return "", "", errors.New("缺少任务")
	}
	ws, ok, err := s.assistantWorkspaceFor(ctx, task.UserID, true)
	if err != nil {
		return "", "", fmt.Errorf("打开员工工作区: %w", err)
	}
	if !ok {
		return "", "", errors.New("员工工作区不可用")
	}
	dir := agentRunsRel(task.ID)
	if err := ensureWorkspaceSubdirs(ws, dir); err != nil {
		return "", "", fmt.Errorf("创建任务归档目录: %w", err)
	}
	root, err := agentOpenWorkspace(ws)
	if err != nil {
		return "", "", fmt.Errorf("打开员工工作区: %w", err)
	}
	defer root.Close()
	rel := path.Join(dir, name)
	if _, err := agentAtomicWrite(ctx, root, rel, data, fs.FileMode(0o600)); err != nil {
		return "", "", fmt.Errorf("写入 %s: %w", rel, err)
	}
	if uid, gid := workspaceOwner(root); uid >= 0 {
		_ = root.Lchown(rel, uid, gid)
	}
	return agentDisplayPath(rel), rel, nil
}
