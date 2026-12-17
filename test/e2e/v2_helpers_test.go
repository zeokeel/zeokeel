package e2e

// v2 端到端（第 17.3 节 9–15）的夹具与辅助函数。
//
// 约定：
//   - 每个用例一个部署（setupV2）；需要模型的用例启动 test/e2e/fakellm，并把 assistant.base_url 指向它
//     （出站请求默认允许回环 / 内网地址，第 16.6 节、ADR-027）。外部 HTTP 假服务（test/e2e/extsink）总是启动，
//     且可被访问——这样测试环境中 "零请求" 只能来自拦截（第 6.20.4 节），而不是出站规则拒绝。
//   - 依赖其他工作包（WP1–WP8）的步骤先用 needCaps / needInput / needRoute 探测接口是否就绪，未就绪时
//     t.Skip("等待 WPx：…")。接口就绪后这些步骤自动生效，无需修改用例。
//   - 浏览器层面的断言（无控制台错误、无 CSP 违规、四个预览标签可见、实时预览等）在 Playwright 用例中
//     （test/e2e/playwright/tests/real），本目录覆盖同一路径的后端与 HTTP 层断言。

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/test/e2e/extsink"
	"github.com/zeokeel/zeokeel/test/e2e/fakellm"
)

const (
	fakeAPIKey   = "sk-e2e-fakellm"
	builderPass  = "e2e-builder-password"
	endUserPass  = "e2e-enduser-password"
	mobileUA     = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148"
	desktopUA    = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/150.0 Safari/537.36"
	headerEnv    = "ZeoKeel-Env"
	headerActAs  = "ZeoKeel-Act-As"
	envTest      = "test"
	settingModel = "assistant.model"
)

// v2Options 选择用例需要的外部假服务。
type v2Options struct {
	// AI 为 true 时开启助手（assistant.enabled）并把模型接入参数指向 fakellm。
	AI bool
	// Script 是 fakellm 的用例脚本（AI 为 true 时使用）。
	Script fakellm.Script
	// ChunkSize 是 fakellm 流式输出每个分片的字符数（0 为默认 8）。
	ChunkSize int
}

// v2env 是一次 v2 端到端运行的部署与假服务。
type v2env struct {
	*env
	llm   *fakellm.Server // AI 为 false 时为 nil
	sink  *extsink.Sink
	admin string // 平台管理员会话
}

// forT 返回以子测试 t 断言的同一部署：子测试中必须用它调用 e 的辅助方法。辅助方法内部用 e.t 做 require / Fatalf，
// 若 e.t 是父测试，子测试失败会在子测试的 goroutine 里对父测试调用 FailNow（runtime.Goexit），整个测试进程提前结束。
func (e *v2env) forT(t *testing.T) *v2env {
	c := *e.env
	c.t = t
	return &v2env{env: &c, llm: e.llm, sink: e.sink, admin: e.admin}
}

func setupV2(t *testing.T, o v2Options) *v2env {
	if testing.Short() {
		t.Skip("端到端测试")
	}
	sink := extsink.Start(t, extsink.Options{})
	var llm *fakellm.Server
	// security.outbound_allowlist 已废弃（ADR-027，出站默认允许内网地址）：仍设置它，验证旧配置不报错（向后兼容）。
	t.Setenv("ZEOKEEL_SECURITY__OUTBOUND_ALLOWLIST", "127.0.0.1")
	if o.AI {
		t.Setenv("ZEOKEEL_ASSISTANT__ENABLED", "true")
		llm = fakellm.Start(t, fakellm.Options{APIKey: fakeAPIKey, Script: o.Script, ChunkSize: o.ChunkSize})
	}
	e := &v2env{env: setup(t), llm: llm, sink: sink}
	e.admin = e.login("admin", adminPass)
	for _, k := range []string{"ratelimit.write_rps", "ratelimit.read_rps"} {
		e.confirm(e.admin, "platform.settings.update", map[string]any{"key": k, "value": 1000})
	}
	if o.AI {
		for k, v := range map[string]any{
			"assistant.provider": "openai_compatible", "assistant.base_url": llm.URL + "/v1",
			"assistant.api_key": fakeAPIKey, settingModel: "fakellm",
		} {
			e.confirm(e.admin, "platform.settings.update", map[string]any{"key": k, "value": v})
		}
		// 计费默认只计量不拦截（ADR-196）：无需预置价目与计费账户。
	}
	t.Cleanup(func() {
		if llm != nil && t.Failed() {
			b, _ := json.MarshalIndent(llm.Requests(), "", "  ")
			t.Logf("fakellm 请求记录：\n%s", b)
		}
	})
	return e
}

// requireNoLLMErrors 断言 fakellm 没有未命中、脚本用完或 ExpectLast 不满足的请求。
func (e *v2env) requireNoLLMErrors() {
	e.t.Helper()
	if e.llm != nil {
		require.Empty(e.t, e.llm.Errors(), "fakellm 脚本与实际模型调用不一致")
	}
}

// ---- 接口就绪探测 ----

type capView struct {
	ID          string          `json:"id"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// capabilities 返回 /api/capabilities（可按应用与环境过滤）中当前用户可用的能力。
func (e *env) capabilities(sid, app, environment string) map[string]capView {
	e.t.Helper()
	q := url.Values{}
	if app != "" {
		q.Set("app", app)
	}
	if environment != "" {
		q.Set("env", environment)
	}
	req, _ := http.NewRequest("GET", e.base+"/api/capabilities?"+q.Encode(), nil)
	req.AddCookie(&http.Cookie{Name: cookieName, Value: sid})
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	var out struct {
		Capabilities []capView `json:"capabilities"`
	}
	b, _ := io.ReadAll(resp.Body)
	require.Equal(e.t, 200, resp.StatusCode, string(b))
	require.NoError(e.t, json.Unmarshal(b, &out))
	m := make(map[string]capView, len(out.Capabilities))
	for _, c := range out.Capabilities {
		m[c.ID] = c
	}
	return m
}

// needCaps 在任一能力不可用时跳过（等待负责的工作包）。app 为空时查平台能力。
func (e *env) needCaps(t *testing.T, sid, wp, app string, ids ...string) {
	t.Helper()
	have := e.capabilities(sid, app, "")
	for _, id := range ids {
		if _, ok := have[id]; !ok {
			t.Skipf("等待 %s：能力 %s 尚未提供", wp, id)
		}
	}
}

// needInput 在能力的输入 Schema 没有某个属性时跳过（v2 对已有能力的输入扩展）。
func (e *env) needInput(t *testing.T, sid, wp, app, id string, props ...string) {
	t.Helper()
	c, ok := e.capabilities(sid, app, "")[id]
	if !ok {
		t.Skipf("等待 %s：能力 %s 尚未提供", wp, id)
	}
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(c.InputSchema, &s)
	for _, p := range props {
		if _, ok := s.Properties[p]; !ok {
			t.Skipf("等待 %s：能力 %s 的输入尚无 %s", wp, id, p)
		}
	}
}

// needRoute 在路由未注册（404）时跳过。
func (e *env) needRoute(t *testing.T, wp, path string) {
	t.Helper()
	resp := e.page("", path, desktopUA)
	if resp.StatusCode == http.StatusNotFound {
		t.Skipf("等待 %s：路由 %s 尚未提供", wp, path)
	}
}

// ---- 调用 ----

// callH 同 call，另带请求头（ZeoKeel-Env、ZeoKeel-Act-As 等）。
func (e *env) callH(sid, capability string, args any, hdr map[string]string) (int, map[string]any) {
	e.t.Helper()
	b, _ := json.Marshal(args)
	req, _ := http.NewRequest("POST", e.base+"/api/call/"+capability, strings.NewReader(string(b)))
	req.Header.Set("Origin", e.base)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	req.AddCookie(&http.Cookie{Name: cookieName, Value: sid})
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{"_raw": string(raw)}
	}
	return resp.StatusCode, out
}

// callTest 在测试环境中调用（ZeoKeel-Env: test，第 10.11 节）；actAs 非空时带 ZeoKeel-Act-As。
func (e *env) callTest(sid, capability string, args any, actAs string) (int, map[string]any) {
	e.t.Helper()
	h := map[string]string{headerEnv: envTest}
	if actAs != "" {
		h[headerActAs] = actAs
	}
	return e.callH(sid, capability, args, h)
}

func (e *env) callTestOK(sid, capability string, args any, actAs string) map[string]any {
	e.t.Helper()
	for i := 0; ; i++ {
		code, out := e.callTest(sid, capability, args, actAs)
		if code == http.StatusTooManyRequests && i < 50 {
			time.Sleep(200 * time.Millisecond)
			continue
		}
		require.Equal(e.t, 200, code, "测试环境 %s: %v", capability, out)
		return out
	}
}

// appNow 返回业务时区（e2e 应用固定配置 Asia/Shanghai）的当前时间。
// 模板默认的 $today / 业务日期校验按应用时区计算；CI 在 UTC 的 16:00–24:00 运行时 UTC 日期会早一天。
func appNow() time.Time {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.Now()
	}
	return time.Now().In(loc)
}

// sseEvent 是 SSE 流中的一个事件。
type sseEvent struct {
	Event string
	Data  map[string]any
}

// chat 以流式调用 <app>.assistant.chat（第 14.5.3 节），返回全部事件；响应不是事件流时返回状态码与 JSON。
func (e *env) chat(sid, app string, args map[string]any) (int, []sseEvent, map[string]any) {
	e.t.Helper()
	b, _ := json.Marshal(args)
	req, _ := http.NewRequest("POST", e.base+"/api/call/"+app+".assistant.chat", strings.NewReader(string(b)))
	req.Header.Set("Origin", e.base)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.AddCookie(&http.Cookie{Name: cookieName, Value: sid})
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		var out map[string]any
		raw, _ := io.ReadAll(resp.Body)
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, nil, out
	}
	var evs []sseEvent
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	var name string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			var d map[string]any
			require.NoError(e.t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &d), line)
			evs = append(evs, sseEvent{Event: name, Data: d})
			name = ""
		}
	}
	require.NoError(e.t, sc.Err())
	return resp.StatusCode, evs, nil
}

// lastEvent 返回最后一个名为 name 的事件数据（没有时为 nil）。
func lastEvent(evs []sseEvent, name string) map[string]any {
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Event == name {
			return evs[i].Data
		}
	}
	return nil
}

func countEvents(evs []sseEvent, name string) int {
	n := 0
	for _, ev := range evs {
		if ev.Event == name {
			n++
		}
	}
	return n
}

// page 以 GET 请求站点页面（不跟随重定向）。sid 为空时不带会话。
func (e *env) page(sid, path, ua string) *http.Response {
	e.t.Helper()
	req, _ := http.NewRequest("GET", e.base+path, nil)
	req.Header.Set("User-Agent", ua)
	if sid != "" {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: sid})
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirect.Do(req)
	require.NoError(e.t, err)
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

// ---- 测试环境 ----

// waitTestEnv 等待 <app>.testenv.get 满足 pred，返回最后一次输出（第 6.20.9 节）。
func (e *env) waitTestEnv(sid, app, what string, pred func(map[string]any) bool) map[string]any {
	e.t.Helper()
	var st map[string]any
	e.eventually(180*time.Second, "测试环境："+what, func() bool {
		code, out := e.call(sid, app+".testenv.get", map[string]any{})
		if code != 200 {
			return false
		}
		st = out
		if s, _ := out["status"].(string); s == "failed" && what != "failed" {
			e.t.Fatalf("测试环境同步失败：%v", out)
		}
		return pred(out)
	})
	return st
}

// testEnvReady：测试环境就绪且已同步到当前草稿。
func testEnvReady(st map[string]any) bool { return st["status"] == "ready" && st["inSync"] == true }

// runAppJob 调用返回 {jobId} 的 job 能力（如 testenv.seed / reset / clear）并等待任务结束，要求成功。
func (e *env) runAppJob(sid, capability string, args any) map[string]any {
	e.t.Helper()
	out := e.callOK(sid, capability, args)
	id, _ := out["jobId"].(string)
	require.NotEmpty(e.t, id, "%s: %v", capability, out)
	job := e.waitJob(sid, id)
	require.Equal(e.t, "succeeded", job["status"], "%s: %v", capability, job)
	return job
}

// ---- 应用与用户 ----

// createDraftApp 以 stage: draft 新建应用（第 6.19.1 节），等待应用 active 且测试环境就绪。
func (e *env) createDraftApp(sid, key, name, template, description string) {
	e.t.Helper()
	args := map[string]any{"key": key, "name": name, "stage": "draft"}
	if template != "" {
		args["template"] = template
	}
	if description != "" {
		args["description"] = description
	}
	e.confirm(sid, "platform.app.create", args)
	e.eventually(120*time.Second, "应用 "+key+" 变为 active", func() bool {
		_, out := e.call(sid, "platform.app.get", map[string]any{"key": key})
		return out["status"] == "active"
	})
	e.waitCapability(sid, key+".testenv.get", map[string]any{})
}

// publishDraft 发布当前草稿（第 6.20.7 节：发布到正式版就是 dsl.publish），等待迁移完成。
func (e *env) publishDraft(sid, app string) {
	e.t.Helper()
	draft := e.callOK(sid, app+".dsl.draft.get", map[string]any{})
	e.confirm(sid, app+".dsl.publish", map[string]any{"contentHash": draft["contentHash"]})
	migs := items(e.t, e.callOK(sid, app+".migration.list", map[string]any{"limit": 1}))
	require.Len(e.t, migs, 1)
	id := migs[0]["id"].(string)
	e.eventually(120*time.Second, "迁移完成", func() bool {
		_, m := e.call(sid, app+".migration.get", map[string]any{"id": id})
		if m["status"] == "failed" || m["status"] == "aborted" {
			e.t.Fatalf("迁移失败：%v", m)
		}
		return m["status"] == "completed"
	})
}

// makeBuilder 新建用户并授予平台角色 app_creator（第 8.11 节），返回用户 ID 与会话。
func (e *v2env) makeBuilder(username string) (string, string) {
	e.t.Helper()
	id := e.createUser(e.admin, username, "构建者 "+username, builderPass, "")
	e.confirm(e.admin, "platform.role.bind", map[string]any{"role": "app_creator", "subjectType": "user", "subjectId": id})
	return id, e.login(username, builderPass)
}

// makeEndUser 新建普通用户（没有任何平台角色），返回用户 ID 与会话。
func (e *v2env) makeEndUser(username string) (string, string) {
	e.t.Helper()
	id := e.createUser(e.admin, username, "用户 "+username, endUserPass, "")
	return id, e.login(username, endUserPass)
}

// proposalOf 取 SSE 事件中的提议（第 14.5.1 节 proposal）。
func proposalOf(t *testing.T, evs []sseEvent) map[string]any {
	t.Helper()
	ev := lastEvent(evs, "proposal")
	require.NotNil(t, ev, "本轮没有 proposal 事件：%v", evs)
	p, _ := ev["proposal"].(map[string]any)
	require.NotNil(t, p, "%v", ev)
	return p
}

// proposalItems 返回提议的变更项。
func proposalItems(t *testing.T, p map[string]any) []map[string]any {
	t.Helper()
	raw, _ := p["items"].([]any)
	var out []map[string]any
	for _, it := range raw {
		out = append(out, it.(map[string]any))
	}
	return out
}

// acceptItems 按界面的方式接受提议中的部分（或全部，ids 为空）变更项（第 14.3.3 节）：
// 以接受项的 after（resources）与 remove 调用 dsl.draft.save，ifContentHash = 提议的 baseContentHash
// （按资源保存的输入名为 resources，第 19 章 "按资源保存草稿与候选"）。
// 被选中的项连同 requires 依赖一并接受（与界面自动勾选依赖一致）。返回状态码与输出。
func (e *env) acceptItems(sid, app string, p map[string]any, ids ...string) (int, map[string]any) {
	e.t.Helper()
	all := proposalItems(e.t, p)
	byID := map[string]map[string]any{}
	for _, it := range all {
		byID[it["id"].(string)] = it
	}
	chosen := map[string]bool{}
	var add func(id string)
	add = func(id string) {
		if chosen[id] {
			return
		}
		chosen[id] = true
		for _, r := range asSlice(byID[id]["requires"]) {
			add(r.(string))
		}
	}
	if len(ids) == 0 {
		for id := range byID {
			add(id)
		}
	}
	for _, id := range ids {
		add(id)
	}
	var resources []string
	var remove []string
	for id := range chosen {
		it := byID[id]
		if it["change"] == "removed" {
			remove = append(remove, fmt.Sprintf("%s/%s", it["kind"], it["name"]))
			continue
		}
		resources = append(resources, it["after"].(string))
	}
	args := map[string]any{"resources": resources, "ifContentHash": p["baseContentHash"]}
	if len(remove) > 0 {
		args["remove"] = remove
	}
	return e.call(sid, app+".dsl.draft.save", args)
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

// itemByName 按 kind 与资源名找提议中的变更项。
func itemByName(t *testing.T, p map[string]any, kind, name string) map[string]any {
	t.Helper()
	for _, it := range proposalItems(t, p) {
		if it["kind"] == kind && it["name"] == name {
			return it
		}
	}
	t.Fatalf("提议中没有 %s/%s：%v", kind, name, p["items"])
	return nil
}
