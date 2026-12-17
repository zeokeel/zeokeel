package platform

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// kbScriptModel 按脚本依次返回模型回复（整理任务测试用）；记录收到的请求。
type kbScriptModel struct {
	mu    sync.Mutex
	steps []func(req AgentModelRequest) *AgentModelResponse
	reqs  []AgentModelRequest
}

func (m *kbScriptModel) Stream(_ context.Context, req AgentModelRequest, _ func(string)) (*AgentModelResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reqs = append(m.reqs, req)
	if len(m.steps) == 0 {
		return &AgentModelResponse{Content: []AgentContentBlock{{Type: AgentBlockText, Text: "整理完成。"}}, StopReason: "end_turn"}, nil
	}
	f := m.steps[0]
	m.steps = m.steps[1:]
	return f(req), nil
}

func kbToolUse(calls ...AgentContentBlock) func(AgentModelRequest) *AgentModelResponse {
	return func(AgentModelRequest) *AgentModelResponse {
		return &AgentModelResponse{Content: calls, StopReason: "tool_use", Usage: AgentUsage{InputTokens: 100, OutputTokens: 50}}
	}
}

func kbUse(id, name string, in map[string]any) AgentContentBlock {
	b, _ := json.Marshal(in)
	return AgentContentBlock{Type: AgentBlockToolUse, ID: id, Name: name, Input: b}
}

// lastToolResults 返回请求末尾一条消息中的工具结果（按调用 id）。
func kbLastToolResults(req AgentModelRequest) map[string]AgentContentBlock {
	out := map[string]AgentContentBlock{}
	if n := len(req.Messages); n > 0 {
		for _, b := range req.Messages[n-1].Content {
			if b.Type == AgentBlockToolResult {
				out[b.ToolUseID] = b
			}
		}
	}
	return out
}

type kbFixture struct {
	e       *testEnv
	kbID    uuid.UUID
	kbAdmin uuid.UUID // 知识库管理员（非平台管理员）
	reader  uuid.UUID // 部门授权的员工
	other   uuid.UUID // 没有授权的员工
	deptID  uuid.UUID
}

func newKBFixture(t *testing.T) *kbFixture {
	t.Helper()
	e := newTestEnv(t)
	f := &kbFixture{e: e, kbAdmin: e.seedUser(t, uniq("kbadm")), reader: e.seedUser(t, uniq("kbread")), other: e.seedUser(t, uniq("kbother")), deptID: uuid.Must(uuid.NewV7())}
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.department (id, name, status, sort) VALUES ($1, $2, 'active', 1)`, f.deptID, uniq("销售部")); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.department_closure (ancestor_id, descendant_id, depth) VALUES ($1, $1, 0)`, f.deptID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.user_department (user_id, dept_id, is_primary) VALUES ($1, $2, true)`, f.reader, f.deptID)
		return err
	})
	got := e.mustInvoke(t, e.admin, "platform.kb.create", map[string]any{"name": uniq("销售手册"), "description": "报价与合同", "adminIds": []string{f.kbAdmin.String()}})
	f.kbID = uuid.MustParse(got["id"].(string))
	return f
}

func kbErrCode(err error) contract.Code {
	if ce := contract.AsError(err); ce != nil {
		return ce.Code
	}
	return ""
}

// 权限：平台管理员建库与指定管理员；库管理员管理授权与内容；被授权员工只读；其他人看不到。
func TestKBPermissions(t *testing.T) {
	f := newKBFixture(t)
	e := f.e
	adm, reader, other := principal(f.kbAdmin), principal(f.reader), principal(f.other)

	// 授权前：员工看不到库。
	if got := e.mustInvoke(t, reader, "platform.kb.list", map[string]any{}); len(got["items"].([]any)) != 0 || got["canCreate"] != false {
		t.Fatalf("授权前员工的知识库: %v", got)
	}
	if _, err := e.invoke(t, reader, "platform.kb.get", map[string]any{"id": f.kbID}); kbErrCode(err) != contract.CodeNotFound {
		t.Fatalf("未授权读取应 not_found: %v", err)
	}
	// 库管理员：不能建库、删库、指定管理员；可以设置授权。
	if _, err := e.invoke(t, adm, "platform.kb.create", map[string]any{"name": uniq("x")}); kbErrCode(err) != contract.CodeForbidden {
		t.Fatalf("库管理员建库应 forbidden: %v", err)
	}
	if _, err := e.invoke(t, adm, "platform.kb.delete", map[string]any{"id": f.kbID}); kbErrCode(err) != contract.CodeForbidden {
		t.Fatalf("库管理员删库应 forbidden: %v", err)
	}
	if _, err := e.invoke(t, adm, "platform.kb.admins.set", map[string]any{"id": f.kbID, "userIds": []string{f.other.String()}}); kbErrCode(err) != contract.CodeForbidden {
		t.Fatalf("库管理员指定管理员应 forbidden: %v", err)
	}
	g := e.mustInvoke(t, adm, "platform.kb.grants.set", map[string]any{"id": f.kbID, "grants": []any{map[string]any{"type": "department", "id": f.deptID}}})
	if gs := g["grants"].([]any); len(gs) != 1 || gs[0].(map[string]any)["name"] == "" {
		t.Fatalf("授权结果应带部门名称: %v", g)
	}
	if _, err := e.invoke(t, adm, "platform.kb.grants.set", map[string]any{"id": f.kbID, "grants": []any{map[string]any{"type": "user", "id": uuid.New()}}}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf("授权给不存在的员工应校验失败: %v", err)
	}
	if _, err := e.invoke(t, adm, "platform.kb.grants.set", map[string]any{"id": f.kbID, "grants": []any{map[string]any{"type": "all", "id": f.deptID}}}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf("全员授权带 id 应校验失败: %v", err)
	}
	// 库管理员写一页；员工能读不能写。
	e.mustInvoke(t, adm, "platform.kb.page.save", map[string]any{"kbId": f.kbID, "path": "报价/标准报价", "title": "标准报价", "content": "标准版每年 2 万元。"})
	lst := e.mustInvoke(t, reader, "platform.kb.list", map[string]any{})
	items := lst["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["role"] != "reader" || items[0].(map[string]any)["pages"] != float64(1) {
		t.Fatalf("员工看到的知识库: %v", lst)
	}
	got := e.mustInvoke(t, reader, "platform.kb.get", map[string]any{"id": f.kbID})
	if _, ok := got["grants"]; ok {
		t.Fatalf("只读员工不应看到授权名单: %v", got)
	}
	page := e.mustInvoke(t, reader, "platform.kb.page.get", map[string]any{"kbId": f.kbID, "path": "报价/标准报价"})
	if page["editedBy"] != "human" || page["content"] != "标准版每年 2 万元。" {
		t.Fatalf("员工阅读页面: %v", page)
	}
	if _, err := e.invoke(t, reader, "platform.kb.page.save", map[string]any{"kbId": f.kbID, "path": "x", "content": "y"}); kbErrCode(err) != contract.CodeForbidden {
		t.Fatalf("员工编辑应 forbidden: %v", err)
	}
	if _, err := e.invoke(t, reader, "platform.kb.source.import", map[string]any{"kbId": f.kbID, "title": "x", "text": "y"}); kbErrCode(err) != contract.CodeForbidden {
		t.Fatalf("员工导入应 forbidden: %v", err)
	}
	if _, err := e.invoke(t, reader, "platform.kb.source.list", map[string]any{"kbId": f.kbID}); kbErrCode(err) != contract.CodeForbidden {
		t.Fatalf("员工看资料列表应 forbidden: %v", err)
	}
	// 搜索：员工能搜到授权库；未授权员工搜不到。
	hits := e.mustInvoke(t, reader, "platform.kb.search", map[string]any{"query": "标准报价"})
	if len(hits["items"].([]any)) != 1 {
		t.Fatalf("员工搜索: %v", hits)
	}
	if hits := e.mustInvoke(t, other, "platform.kb.search", map[string]any{"query": "标准报价"}); len(hits["items"].([]any)) != 0 {
		t.Fatalf("未授权员工不应搜到: %v", hits)
	}
	if _, err := e.invoke(t, other, "platform.kb.page.get", map[string]any{"kbId": f.kbID, "path": "报价/标准报价"}); kbErrCode(err) != contract.CodeNotFound {
		t.Fatalf("未授权员工读页面应 not_found: %v", err)
	}
	// 全员授权 + 用户组授权。
	e.mustInvoke(t, adm, "platform.kb.grants.set", map[string]any{"id": f.kbID, "grants": []any{map[string]any{"type": "all"}}})
	if lst := e.mustInvoke(t, other, "platform.kb.list", map[string]any{}); len(lst["items"].([]any)) != 1 {
		t.Fatalf("全员授权后: %v", lst)
	}
	// 平台管理员删库：页面、授权随之删除；员工立即看不到。
	e.mustInvoke(t, e.admin, "platform.kb.delete", map[string]any{"id": f.kbID})
	if lst := e.mustInvoke(t, other, "platform.kb.list", map[string]any{}); len(lst["items"].([]any)) != 0 {
		t.Fatalf("删库后: %v", lst)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.kb_page WHERE kb_id = $1`, f.kbID); n != 0 {
		t.Fatalf("删库后页面应删除: %d", n)
	}
}

// 页面：人工编辑、乐观锁冲突、改路径、锁定、版本与回滚、总览页不能删。
func TestKBPageEditAndVersions(t *testing.T) {
	f := newKBFixture(t)
	e := f.e
	adm := principal(f.kbAdmin)
	p := e.mustInvoke(t, adm, "platform.kb.page.save", map[string]any{"kbId": f.kbID, "path": " 制度 / 报销 ", "content": "v1", "summary": "报销制度"})
	if p["path"] != "制度/报销" || p["title"] != "报销" || p["version"] != float64(1) {
		t.Fatalf("新建页面: %v", p)
	}
	p = e.mustInvoke(t, adm, "platform.kb.page.save", map[string]any{"kbId": f.kbID, "path": "制度/报销", "content": "v2", "baseVersion": 1})
	if p["version"] != float64(2) || p["summary"] != "报销制度" {
		t.Fatalf("第二版（未传 summary 时保留）: %v", p)
	}
	if _, err := e.invoke(t, adm, "platform.kb.page.save", map[string]any{"kbId": f.kbID, "path": "制度/报销", "content": "v3", "baseVersion": 1}); kbErrCode(err) != contract.CodeConflict {
		t.Fatalf("旧版本基础上保存应冲突: %v", err)
	}
	// 内容不变不新增版本。
	if p = e.mustInvoke(t, adm, "platform.kb.page.save", map[string]any{"kbId": f.kbID, "path": "制度/报销", "content": "v2"}); p["version"] != float64(2) {
		t.Fatalf("内容不变不应新增版本: %v", p["version"])
	}
	vs := e.mustInvoke(t, adm, "platform.kb.page.versions", map[string]any{"kbId": f.kbID, "path": "制度/报销", "version": 1})
	if len(vs["items"].([]any)) != 2 || vs["content"] != "v1" {
		t.Fatalf("版本历史: %v", vs)
	}
	p = e.mustInvoke(t, adm, "platform.kb.page.rollback", map[string]any{"kbId": f.kbID, "path": "制度/报销", "version": 1})
	if p["content"] != "v1" || p["version"] != float64(3) {
		t.Fatalf("回滚: %v", p)
	}
	p = e.mustInvoke(t, adm, "platform.kb.page.save", map[string]any{"kbId": f.kbID, "path": "制度/报销", "newPath": "制度/差旅报销", "content": "v1", "locked": true})
	if p["path"] != "制度/差旅报销" || p["locked"] != true {
		t.Fatalf("改路径与锁定: %v", p)
	}
	if _, err := e.invoke(t, adm, "platform.kb.page.get", map[string]any{"kbId": f.kbID, "path": "制度/报销"}); kbErrCode(err) != contract.CodeNotFound {
		t.Fatalf("旧路径应不存在: %v", err)
	}
	if _, err := e.invoke(t, adm, "platform.kb.page.delete", map[string]any{"kbId": f.kbID, "path": "index"}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf("总览页不能删: %v", err)
	}
	e.mustInvoke(t, adm, "platform.kb.page.delete", map[string]any{"kbId": f.kbID, "path": "制度/差旅报销"})
	if _, err := e.invoke(t, adm, "platform.kb.page.save", map[string]any{"kbId": f.kbID, "path": "a/../b", "content": "x"}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf("非法路径: %v", err)
	}
}

// 导入：粘贴文本、分片上传、扫描件 PDF、不支持的格式；每次导入排队整理（排队中的合并为一次）。
func TestKBSourceImport(t *testing.T) {
	f := newKBFixture(t)
	e := f.e
	e.svc.SetKBExtractor(func(_ context.Context, mime string, data []byte) (string, error) {
		switch mime {
		case kbMimePDF:
			return "", nil // 扫描件：没有文字
		case kbMimeDocx:
			return "docx 文字：" + string(data), nil
		}
		return string(data), nil
	})
	adm := principal(f.kbAdmin)
	s1 := e.mustInvoke(t, adm, "platform.kb.source.import", map[string]any{"kbId": f.kbID, "title": "报价说明", "text": "标准版 2 万。"})
	s2 := e.mustInvoke(t, adm, "platform.kb.source.import", map[string]any{"kbId": f.kbID, "title": "折扣说明", "text": "年付 9 折。"})
	if s1["status"] != "pending" || s1["compileId"] == nil || s1["compileId"] != s2["compileId"] {
		t.Fatalf("两次导入应合并到同一次排队中的整理: %v %v", s1, s2)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.job WHERE kind = $1 AND unique_key = $2`, JobKindKBCompile, "kb_compile:"+s1["compileId"].(string)); n != 1 {
		t.Fatalf("应只排队一个整理任务: %d", n)
	}
	// 分片上传 Markdown（两片），最后一片抽取文字。
	content := []byte("# 常见问题\n\n退款多久到账？3 个工作日。")
	up := e.mustInvoke(t, adm, "platform.kb.source.upload", map[string]any{"kbId": f.kbID, "name": "FAQ.md", "contentBase64": base64.StdEncoding.EncodeToString(content[:10])})
	if up["status"] != "uploading" {
		t.Fatalf("第一片: %v", up)
	}
	up = e.mustInvoke(t, adm, "platform.kb.source.upload", map[string]any{"kbId": f.kbID, "name": "FAQ.md", "uploadId": up["id"],
		"contentBase64": base64.StdEncoding.EncodeToString(content[10:]), "final": true})
	if up["status"] != "pending" || up["title"] != "FAQ" || int(up["bytes"].(float64)) != len(content) || up["compileId"] != s1["compileId"] {
		t.Fatalf("上传完成: %v", up)
	}
	src := e.mustInvoke(t, adm, "platform.kb.source.get", map[string]any{"id": up["id"], "withFile": true})
	if src["text"] != string(content) || src["contentBase64"] != base64.StdEncoding.EncodeToString(content) {
		t.Fatalf("资料原文与原文件: %v", src)
	}
	// 扫描件 PDF：失败并提示不支持 OCR；不排队整理。
	pdf := e.mustInvoke(t, adm, "platform.kb.source.upload", map[string]any{"kbId": f.kbID, "name": "扫描.pdf", "contentBase64": base64.StdEncoding.EncodeToString([]byte("%PDF-1.4")), "final": true})
	if pdf["status"] != "failed" || !strings.Contains(pdf["error"].(string), "OCR") {
		t.Fatalf("扫描件: %v", pdf)
	}
	if _, err := e.invoke(t, adm, "platform.kb.source.upload", map[string]any{"kbId": f.kbID, "name": "旧.doc", "contentBase64": "AA==", "final": true}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf(".doc 应提示不支持: %v", err)
	}
	if _, err := e.invoke(t, adm, "platform.kb.source.upload", map[string]any{"kbId": f.kbID, "name": "FAQ.md", "uploadId": uuid.New(), "contentBase64": "AA==", "final": true}); kbErrCode(err) != contract.CodeNotFound {
		t.Fatalf("过期上传应 not_found: %v", err)
	}
	list := e.mustInvoke(t, adm, "platform.kb.source.list", map[string]any{"kbId": f.kbID})
	if n := len(list["items"].([]any)); n != 4 {
		t.Fatalf("资料列表（不含上传中）应有 4 份: %d %v", n, list)
	}
	e.mustInvoke(t, adm, "platform.kb.source.delete", map[string]any{"id": pdf["id"]})
	// 员工（被授权后）可以看页面引用的资料文字，但不能下载原文件。
	e.mustInvoke(t, adm, "platform.kb.grants.set", map[string]any{"id": f.kbID, "grants": []any{map[string]any{"type": "user", "id": f.reader}}})
	if got := e.mustInvoke(t, principal(f.reader), "platform.kb.source.get", map[string]any{"id": s1["id"]}); got["text"] != "标准版 2 万。" {
		t.Fatalf("员工查看资料: %v", got)
	}
	if _, err := e.invoke(t, principal(f.reader), "platform.kb.source.get", map[string]any{"id": s1["id"], "withFile": true}); kbErrCode(err) != contract.CodeForbidden {
		t.Fatalf("员工下载原文件应 forbidden: %v", err)
	}
}

func kbRunJob(t *testing.T, e *testEnv, compileID any) (json.RawMessage, error) {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{"compileId": compileID})
	res, wait, err := e.svc.HandleKBCompileJob(context.Background(), payload)
	if wait > 0 {
		t.Fatalf("不应等待: %v", wait)
	}
	return res, err
}

// 整理（LLM Wiki 编译）：AI 读资料、写主题页与总览，资料标为已整理；人工编辑优先、锁定页不改、人工页不删。
func TestKBCompileRun(t *testing.T) {
	f := newKBFixture(t)
	e := f.e
	adm := principal(f.kbAdmin)
	// 管理员先人工写了一页并锁定另一页。
	e.mustInvoke(t, adm, "platform.kb.page.save", map[string]any{"kbId": f.kbID, "path": "合同/流程", "content": "合同须法务审核（人工）。"})
	e.mustInvoke(t, adm, "platform.kb.page.save", map[string]any{"kbId": f.kbID, "path": "合同/模板", "content": "模板 A", "locked": true})
	src := e.mustInvoke(t, adm, "platform.kb.source.import", map[string]any{"kbId": f.kbID, "title": "报价说明", "text": "标准版每年 2 万元；专业版每年 5 万元。"})
	sid := src["id"].(string)

	m := &kbScriptModel{}
	m.steps = []func(AgentModelRequest) *AgentModelResponse{
		func(req AgentModelRequest) *AgentModelResponse {
			first := req.Messages[0].Content[0].Text
			if !strings.Contains(first, sid) || !strings.Contains(first, "合同/流程") || !strings.Contains(first, "人工编辑过") || !strings.Contains(first, "已锁定") {
				t.Errorf("首条消息应列出资料与带状态的目录: %s", first)
			}
			if !strings.Contains(req.System, "人工编辑优先") {
				t.Errorf("系统提示缺少人工优先约定")
			}
			return kbToolUse(kbUse("c1", kbToolReadSource, map[string]any{"sourceId": sid}), kbUse("c2", kbToolReadPage, map[string]any{"path": "合同/流程"}))(req)
		},
		func(req AgentModelRequest) *AgentModelResponse {
			r := kbLastToolResults(req)
			if !strings.Contains(r["c1"].Content, "专业版每年 5 万元") || !strings.Contains(r["c2"].Content, "人工") {
				t.Errorf("工具结果: %v", r)
			}
			return kbToolUse(
				kbUse("c3", kbToolWritePage, map[string]any{"path": "报价/标准报价", "title": "标准报价", "summary": "各版本年费", "content": "- 标准版 2 万（来源：报价说明）\n- 专业版 5 万\n\n相关：[[合同/流程]]", "sources": []string{sid, uuid.NewString()}}),
				kbUse("c4", kbToolWritePage, map[string]any{"path": "合同/模板", "title": "模板", "summary": "x", "content": "AI 改写"}),
				kbUse("c5", kbToolWritePage, map[string]any{"path": "合同/流程", "title": "流程", "summary": "合同流程", "content": "合同须法务审核（人工）。\n\n> 待核实：报价单需附在合同后", "sources": []string{sid}}),
				kbUse("c6", kbToolDeletePage, map[string]any{"path": "合同/流程", "mergedInto": "报价/标准报价"}),
			)(req)
		},
		func(req AgentModelRequest) *AgentModelResponse {
			r := kbLastToolResults(req)
			if !r["c4"].IsError || !strings.Contains(r["c4"].Content, "锁定") {
				t.Errorf("锁定页应拒绝 AI 修改: %v", r["c4"])
			}
			if r["c3"].IsError || r["c5"].IsError {
				t.Errorf("正常写入失败: %v %v", r["c3"], r["c5"])
			}
			if !r["c6"].IsError || !strings.Contains(r["c6"].Content, "人工") {
				t.Errorf("人工页不能被 AI 删除: %v", r["c6"])
			}
			return kbToolUse(kbUse("c7", kbToolWritePage, map[string]any{"path": "index", "title": "总览", "summary": "本库目录", "content": "# 总览\n\n- [[报价/标准报价]]"}))(req)
		},
		func(AgentModelRequest) *AgentModelResponse {
			return &AgentModelResponse{Content: []AgentContentBlock{{Type: AgentBlockText, Text: "新增报价主题，修订合同流程（含 1 处待核实）。"}}, StopReason: "end_turn",
				Usage: AgentUsage{InputTokens: 10, OutputTokens: 5}}
		},
	}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: m})
	if _, err := kbRunJob(t, e, src["compileId"]); err != nil {
		t.Fatal(err)
	}
	cl := e.mustInvoke(t, adm, "platform.kb.compile.list", map[string]any{"kbId": f.kbID})
	c := cl["items"].([]any)[0].(map[string]any)
	if c["status"] != "done" || c["summary"] != "新增报价主题，修订合同流程（含 1 处待核实）。" || c["modelCalls"] != float64(4) || c["inputTokens"] != float64(310) {
		t.Fatalf("整理记录: %v", c)
	}
	changes, _ := json.Marshal(c["changes"])
	for _, want := range []string{`{"op":"create","path":"报价/标准报价","title":"标准报价"}`, `{"humanEdited":true,"op":"update","path":"合同/流程","title":"流程"}`, `"path":"index"`} {
		if !strings.Contains(string(changes), want) {
			t.Errorf("改动清单缺少 %s: %s", want, changes)
		}
	}
	logs, _ := json.Marshal(c["log"])
	if !strings.Contains(string(logs), "阅读资料《报价说明》") || !strings.Contains(string(logs), "请复核") {
		t.Errorf("步骤日志: %s", logs)
	}
	p := e.mustInvoke(t, adm, "platform.kb.page.get", map[string]any{"kbId": f.kbID, "path": "报价/标准报价"})
	if p["editedBy"] != "ai" || len(p["sources"].([]any)) != 1 || p["sources"].([]any)[0].(map[string]any)["title"] != "报价说明" {
		t.Fatalf("AI 页面与来源（无效资料 id 被丢弃）: %v", p)
	}
	tpl := e.mustInvoke(t, adm, "platform.kb.page.get", map[string]any{"kbId": f.kbID, "path": "合同/模板"})
	if tpl["content"] != "模板 A" {
		t.Fatalf("锁定页不应被改: %v", tpl)
	}
	flow := e.mustInvoke(t, adm, "platform.kb.page.get", map[string]any{"kbId": f.kbID, "path": "合同/流程"})
	if flow["editedBy"] != "ai" || flow["humanEditedAt"] == nil {
		t.Fatalf("人工编辑时间应保留: %v", flow)
	}
	srcs := e.mustInvoke(t, adm, "platform.kb.source.list", map[string]any{"kbId": f.kbID})
	if srcs["items"].([]any)[0].(map[string]any)["status"] != "compiled" {
		t.Fatalf("资料应标为已整理: %v", srcs)
	}
	// 重复执行同一任务：已完成，不再调用模型。
	before := len(m.reqs)
	if _, err := kbRunJob(t, e, src["compileId"]); err != nil || len(m.reqs) != before {
		t.Fatalf("重复执行: %v %d", err, len(m.reqs)-before)
	}
	// 再次手动重建：没有新资料时也会重读全部资料（rebuild）。
	cp := e.mustInvoke(t, adm, "platform.kb.compile.start", map[string]any{"kbId": f.kbID, "mode": "rebuild"})
	m.steps = nil
	if _, err := kbRunJob(t, e, cp["id"]); err != nil {
		t.Fatal(err)
	}
	cl = e.mustInvoke(t, adm, "platform.kb.compile.list", map[string]any{"kbId": f.kbID})
	if c := cl["items"].([]any)[0].(map[string]any); c["status"] != "done" || len(c["sourceIds"].([]any)) != 1 {
		t.Fatalf("重建: %v", c)
	}
}

// 整理失败：模型未配置时标为失败并给出业务化原因；资料保持待整理。没有 AI 写总览时自动生成目录。
func TestKBCompileFailureAndIndexFallback(t *testing.T) {
	f := newKBFixture(t)
	e := f.e
	adm := principal(f.kbAdmin)
	src := e.mustInvoke(t, adm, "platform.kb.source.import", map[string]any{"kbId": f.kbID, "title": "制度", "text": "出差住宿每晚 600 元。"})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{})
	if _, err := kbRunJob(t, e, src["compileId"]); err == nil {
		t.Fatal("模型未配置应失败")
	}
	cl := e.mustInvoke(t, adm, "platform.kb.compile.list", map[string]any{"kbId": f.kbID})
	c := cl["items"].([]any)[0].(map[string]any)
	if c["status"] != "failed" || !strings.Contains(c["error"].(string), "AI 模型") {
		t.Fatalf("失败记录: %v", c)
	}
	if st := e.mustInvoke(t, adm, "platform.kb.source.list", map[string]any{"kbId": f.kbID})["items"].([]any)[0].(map[string]any)["status"]; st != "pending" {
		t.Fatalf("失败后资料应仍待整理: %v", st)
	}
	// 重新整理：AI 只写主题页，系统补总览。
	cp := e.mustInvoke(t, adm, "platform.kb.compile.start", map[string]any{"kbId": f.kbID, "mode": "incremental"})
	m := &kbScriptModel{steps: []func(AgentModelRequest) *AgentModelResponse{
		kbToolUse(kbUse("a", kbToolWritePage, map[string]any{"path": "差旅/住宿", "title": "住宿标准", "summary": "每晚上限", "content": "每晚 600 元"})),
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: m})
	if _, err := kbRunJob(t, e, cp["id"]); err != nil {
		t.Fatal(err)
	}
	idx := e.mustInvoke(t, adm, "platform.kb.page.get", map[string]any{"kbId": f.kbID, "path": "index"})
	if !strings.Contains(idx["content"].(string), "[[差旅/住宿|住宿标准]]") {
		t.Fatalf("自动总览: %v", idx["content"])
	}
}

// 同一库已有整理进行中：后一次稍后再试。
func TestKBCompileWaitsForRunning(t *testing.T) {
	f := newKBFixture(t)
	e := f.e
	adm := principal(f.kbAdmin)
	a := e.mustInvoke(t, adm, "platform.kb.compile.start", map[string]any{"kbId": f.kbID})
	e.exec(t, `UPDATE platform.kb_compile SET status = 'running', started_at = now() WHERE id = $1`, uuid.MustParse(a["id"].(string)))
	b := e.mustInvoke(t, adm, "platform.kb.compile.start", map[string]any{"kbId": f.kbID})
	if a["id"] == b["id"] {
		t.Fatal("进行中的整理不应被合并")
	}
	payload, _ := json.Marshal(map[string]any{"compileId": b["id"]})
	_, wait, err := e.svc.HandleKBCompileJob(context.Background(), payload)
	if err != nil || wait <= 0 {
		t.Fatalf("应稍后再试: %v %v", wait, err)
	}
}

// 员工助理的知识库工具：只读、按授权；系统提示只放名称、简介与顶层目录。
func TestKBAgentTools(t *testing.T) {
	f := newKBFixture(t)
	e := f.e
	adm := principal(f.kbAdmin)
	e.mustInvoke(t, adm, "platform.kb.page.save", map[string]any{"kbId": f.kbID, "path": "差旅/住宿标准", "summary": "各城市住宿上限", "content": "一线城市每晚 600 元。"})
	task := &Task{ID: uuid.New(), UserID: f.reader}
	if sys, defs := e.svc.agentKBTurn(context.Background(), task); sys != "" || defs != nil {
		t.Fatalf("未授权时不注入: %q", sys)
	}
	e.mustInvoke(t, adm, "platform.kb.grants.set", map[string]any{"id": f.kbID, "grants": []any{map[string]any{"type": "department", "id": f.deptID}}})
	sys, defs := e.svc.agentKBTurn(context.Background(), task)
	if !strings.Contains(sys, "报价与合同（1 页；目录：差旅）") || len(defs) != 3 {
		t.Fatalf("知识库段: %q %d", sys, len(defs))
	}
	if strings.Contains(sys, "600") {
		t.Fatal("系统提示不应包含正文")
	}
	run := func(name string, in map[string]any) (map[string]any, kbAgentOutcome) {
		b, _ := json.Marshal(in)
		o := e.svc.runAgentKBTool(context.Background(), task, agentToolCall{ID: "x", Name: name, Input: b})
		var v map[string]any
		_ = json.Unmarshal(o.Raw, &v)
		return v, o
	}
	v, o := run(AgentToolKBSearch, map[string]any{"query": "住宿"})
	res := v["results"].([]any)
	if o.IsError || len(res) != 1 || !strings.HasPrefix(res[0].(map[string]any)["link"].(string), "/assistant/knowledge/"+f.kbID.String()+"?page=") {
		t.Fatalf("kb_search: %v", v)
	}
	var kbName string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT name FROM platform.kb WHERE id = $1`, f.kbID).Scan(&kbName)
	})
	v, o = run(AgentToolKBReadPage, map[string]any{"kb": kbName, "path": "差旅/住宿标准"})
	if o.IsError || v["content"] != "一线城市每晚 600 元。" || o.Extra["kb"].(map[string]any)["op"] != "read" {
		t.Fatalf("kb_read_page: %v", v)
	}
	if _, o = run(AgentToolKBReadPage, map[string]any{"kb": kbName, "path": "没有/这页"}); !o.IsError {
		t.Fatal("不存在的页面应报错")
	}
	if v, o = run(AgentToolKBList, map[string]any{}); o.IsError || v["total"] != float64(1) {
		t.Fatalf("kb_list（只有一个库时直接列目录）: %v", v)
	}
	if _, o = run(AgentToolKBReadPage, map[string]any{"kb": "不存在的库", "path": "x"}); !o.IsError || !strings.Contains(string(o.Raw), kbName) {
		t.Fatalf("找不到库时列出可查阅的库: %s", o.Raw)
	}
	// 撤销授权后立即失效。
	e.mustInvoke(t, adm, "platform.kb.grants.set", map[string]any{"id": f.kbID, "grants": []any{}})
	if _, o = run(AgentToolKBSearch, map[string]any{"query": "住宿"}); !o.IsError {
		t.Fatal("撤销授权后不能再查阅")
	}
	_ = fmt.Sprint
}

// seedKBExamples 准备契约示例用的知识库（第 22 章）：exKBID 含总览页与「示例/待删除」页、一份资料；exKBDeleteID 供删除示例。
// 重复运行时先删掉上次示例建的库（含按名称新建的「示例：产品手册」），再按固定 ID 重建。
func (e *testEnv) seedKBExamples(t *testing.T) {
	t.Helper()
	e.exec(t, `DELETE FROM platform.kb WHERE id IN ($1, $2) OR lower(name) = lower('示例：产品手册')`, exKBID, exKBDeleteID)
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		now := time.Now()
		for _, s := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO platform.kb (id, name, description, icon, created_by, created_at, updated_at) VALUES
 ($1, '示例：销售手册', '报价、折扣与合同流程', '', $3, $4, $4), ($2, '示例：待删除知识库', '', '', $3, $4, $4)`,
				[]any{exKBID, exKBDeleteID, exAdminUser, now}},
			{`INSERT INTO platform.kb_source (id, kb_id, title, kind, bytes, text, status, imported_by, imported_at)
 VALUES ($1, $2, '示例：报价规范', 'text', 0, '标准版每年 2 万元。', 'compiled', $3, $4),
 ($5, $2, '示例：旧版报价', 'text', 0, '标准版每年 1.8 万元。', 'compiled', $3, $4)`, []any{exKBSourceID, exKBID, exAdminUser, now, exKBSourceDelID}},
			{`INSERT INTO platform.kb_page (id, kb_id, path, title, summary, content, sources, locked, version, edited_by_kind, tokens, created_at, updated_at) VALUES
 ($1, $3, 'index', '总览', '', '# 总览\n\n见 [[报价/标准报价]]。', ARRAY[$4]::uuid[], false, 1, 'ai', to_tsvector('simple', '总览 报价'), $5, $5),
 ($2, $3, '示例/待删除', '待删除', '', '示例页面', '{}', false, 1, 'ai', to_tsvector('simple', '待删除'), $5, $5)`,
				[]any{uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), exKBID, exKBSourceID, now}},
			{`INSERT INTO platform.kb_page_version (page_id, version, path, title, summary, content, sources, edited_by_kind, created_at)
 SELECT id, 1, path, title, summary, content, sources, 'ai', $2 FROM platform.kb_page WHERE kb_id = $1`, []any{exKBID, now}},
		} {
			if _, err := tx.Exec(ctx, s.sql, s.args...); err != nil {
				return err
			}
		}
		return nil
	})
}

// B3（ADR-366）：平台管理员、库管理员、建库人的助理都能查阅（与能在界面浏览一致）；新建知识库时建库人自动成为库管理员。
func TestKBAgentVisibleToManagers(t *testing.T) {
	f := newKBFixture(t)
	e := f.e
	e.mustInvoke(t, principal(f.kbAdmin), "platform.kb.page.save", map[string]any{"kbId": f.kbID, "path": "差旅/住宿标准", "summary": "各城市住宿上限", "content": "上海每晚 600 元。"})
	var kbName string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT name FROM platform.kb WHERE id = $1`, f.kbID).Scan(&kbName)
	})
	// 建库人（平台管理员）自动成为该库的库管理员
	if n := e.count(t, `SELECT count(*) FROM platform.kb_admin WHERE kb_id = $1 AND user_id = $2`, f.kbID, e.admin.UserID); n != 1 {
		t.Fatalf("建库人应自动成为库管理员: %d", n)
	}
	got := e.mustInvoke(t, e.admin, "platform.kb.get", map[string]any{"id": f.kbID})
	if admins := got["admins"].([]any); len(admins) != 2 {
		t.Fatalf("库管理员应含建库人与指定的人: %v", admins)
	}
	for name, uid := range map[string]uuid.UUID{"平台管理员": e.admin.UserID, "库管理员": f.kbAdmin} {
		task := &Task{ID: uuid.New(), UserID: uid}
		sys, defs := e.svc.agentKBTurn(context.Background(), task)
		if !strings.Contains(sys, kbName) || len(defs) != 3 {
			t.Fatalf("%s的助理应看到知识库: %q %d", name, sys, len(defs))
		}
		b, _ := json.Marshal(map[string]any{"kb": kbName, "path": "差旅/住宿标准"})
		o := e.svc.runAgentKBTool(context.Background(), task, agentToolCall{ID: "x", Name: AgentToolKBReadPage, Input: b})
		if o.IsError || !strings.Contains(string(o.Raw), "600") {
			t.Fatalf("%s的助理应能阅读页面: %s", name, o.Raw)
		}
	}
	// 没有授权的员工仍然看不到
	if sys, defs := e.svc.agentKBTurn(context.Background(), &Task{ID: uuid.New(), UserID: f.other}); sys != "" || defs != nil {
		t.Fatalf("未授权员工不应看到: %q", sys)
	}
}
