package platform

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第六轮文件能力（ADR-347～350）集成测试：预览、内联查看、改动标记、历史版本与恢复、差异、导出 Word。

func TestAssistantFileR6Specs(t *testing.T) {
	e := newTestEnv(t)
	for id, kind := range map[string]contract.Kind{
		"platform.assistant.file.preview": contract.KindQuery, "platform.assistant.file.diff": contract.KindQuery,
		"platform.assistant.file.versions": contract.KindQuery, "platform.assistant.file.restore": contract.KindMutation,
		"platform.assistant.file.export": contract.KindMutation,
	} {
		sp, ok := e.svc.Spec(id)
		if !ok || sp.Kind != kind || !sp.Expose.UI || sp.Expose.MCP {
			t.Errorf("%s spec = %+v", id, sp)
		}
		if RequirementFor(id) != RequireLoggedIn {
			t.Errorf("%s 授权要求应为 RequireLoggedIn", id)
		}
		if kind == contract.KindMutation && (sp.Risk != contract.RiskLow || !sp.Idempotent) {
			t.Errorf("%s 应为 low + 幂等", id)
		}
	}
}

func TestAssistantFilePreviewCapability(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	e.useAssistantFiles(t, nil, nil, 1<<20)
	alice, bob := e.seedUser(t, uniq("pv_alice")), e.seedUser(t, uniq("pv_bob"))
	pa := principal(alice)
	ws := userWorkspace(usersDir, alice)
	wsWrite(t, ws, "reports/周报.md", "# 周报\n", time.Time{})
	wsWrite(t, ws, "reports/合同.pdf", "%PDF-1.7 合同", time.Time{})
	wsWrite(t, ws, "pic.png", string(tinyPNG), time.Time{})
	wsWrite(t, ws, "坏.docx", "not zip", time.Time{})

	out := e.mustInvoke(t, pa, "platform.assistant.file.preview", map[string]any{"path": "reports/周报.md"})
	if out["kind"] != "markdown" || out["text"] != "# 周报\n" || out["name"] != "周报.md" || out["path"] != "reports/周报.md" {
		t.Fatalf("md 预览 = %v", out)
	}
	// 损坏文件：给出原因而不是报错
	out = e.mustInvoke(t, pa, "platform.assistant.file.preview", map[string]any{"path": "坏.docx"})
	if out["kind"] != "unsupported" || !strings.Contains(out["reason"].(string), "损坏") {
		t.Fatalf("损坏 = %v", out)
	}
	// 他人看不到（各自的工作区）
	_, err := e.invoke(t, principal(bob), "platform.assistant.file.preview", map[string]any{"path": "reports/周报.md"})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, pa, "platform.assistant.file.preview", map[string]any{"path": "../x"})
	wantCode(t, err, contract.CodeValidationFailed)

	h := e.svc.AgentFilesHandler()
	get := func(u string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, u, nil))
		return rec
	}
	out = e.mustInvoke(t, pa, "platform.assistant.file.preview", map[string]any{"path": "reports/合同.pdf"})
	u, _ := out["url"].(string)
	if out["kind"] != "pdf" || !strings.HasPrefix(u, "/agent/files/") {
		t.Fatalf("pdf 预览 = %v", out)
	}
	rec := get(u)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline") ||
		strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") || rec.Header().Get("Content-Type") != "application/pdf" ||
		rec.Body.String() != "%PDF-1.7 合同" {
		t.Fatalf("内联 pdf = %d %v", rec.Code, rec.Header())
	}
	out = e.mustInvoke(t, pa, "platform.assistant.file.preview", map[string]any{"path": "pic.png"})
	rec = get(out["url"].(string))
	if out["kind"] != "image" || rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline") {
		t.Fatalf("内联图片 = %v %d", out, rec.Code)
	}
	// 普通下载令牌仍为 attachment
	d := e.mustInvoke(t, pa, "platform.assistant.file.download", map[string]any{"path": "reports/合同.pdf"})
	if rec := get(d["url"].(string)); !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("下载应为 attachment: %v", rec.Header())
	}
}

func TestAssistantFileVersionsRestoreDiff(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	e.useAssistantFiles(t, nil, nil, 1<<20)
	alice, bob := e.seedUser(t, uniq("ver_alice")), e.seedUser(t, uniq("ver_bob"))
	pa := principal(alice)
	ws := userWorkspace(usersDir, alice)
	ctx := t.Context()
	wsWrite(t, ws, "reports/周报.md", "第一版\n共同\n", time.Time{})
	task := uuid.Must(uuid.NewV7())
	if ok, err := e.svc.captureFileVersion(ctx, alice, ws, "reports/周报.md", FileVersionTask, &task); err != nil || !ok {
		t.Fatalf("保存第一版: %v %v", ok, err)
	}
	// 内容未变：不重复保存
	if ok, _ := e.svc.captureFileVersion(ctx, alice, ws, "reports/周报.md", FileVersionTask, &task); ok {
		t.Fatal("内容相同不应重复保存")
	}
	wsWrite(t, ws, "reports/周报.md", "第二版\n共同\n", time.Time{})
	if ok, _ := e.svc.captureFileVersion(ctx, alice, ws, "reports/周报.md", FileVersionAIWrite, nil); !ok {
		t.Fatal("第二版应保存")
	}
	// 非报告类与 .zeokeel/ 下的草稿不留版本（outputs/ 是交付区，保留版本；工作区整理方案 A）
	wsWrite(t, ws, ".zeokeel/work/c1/x.md", "x", time.Time{})
	wsWrite(t, ws, "a.py", "x", time.Time{})
	for _, p := range []string{".zeokeel/work/c1/x.md", "a.py"} {
		if ok, _ := e.svc.captureFileVersion(ctx, alice, ws, p, FileVersionTask, nil); ok {
			t.Fatalf("%s 不应保留版本", p)
		}
	}
	vs := e.mustInvoke(t, pa, "platform.assistant.file.versions", map[string]any{"path": "reports/周报.md"})
	items := vs["items"].([]any)
	if vs["exists"] != true || len(items) != 2 {
		t.Fatalf("versions = %v", vs)
	}
	newest, oldest := items[0].(map[string]any), items[1].(map[string]any)
	if newest["current"] != true || oldest["current"] != false || oldest["source"] != "task" || oldest["taskId"] != task.String() {
		t.Fatalf("版本标记 = %v / %v", newest, oldest)
	}
	// 版本内容存在隐藏目录，不出现在文件列表
	list := e.mustInvoke(t, pa, "platform.assistant.file.list", nil)
	for _, it := range fileItems(t, list) {
		if strings.Contains(it["path"].(string), ".zeokeel-versions") {
			t.Fatalf("版本内容不应列出: %v", it)
		}
	}
	// 预览旧版本
	pv := e.mustInvoke(t, pa, "platform.assistant.file.preview", map[string]any{"path": "reports/周报.md", "versionId": oldest["id"]})
	if pv["text"] != "第一版\n共同\n" || pv["versionId"] != oldest["id"] {
		t.Fatalf("旧版本预览 = %v", pv)
	}
	// 差异：默认与上一个不同内容的版本比较
	df := e.mustInvoke(t, pa, "platform.assistant.file.diff", map[string]any{"path": "reports/周报.md"})
	if !strings.Contains(df["diff"].(string), "-第一版") || !strings.Contains(df["diff"].(string), "+第二版") || df["added"].(float64) != 1 {
		t.Fatalf("diff = %v", df)
	}
	// bob 不能读 alice 的版本
	_, err := e.invoke(t, principal(bob), "platform.assistant.file.preview", map[string]any{"path": "reports/周报.md", "versionId": oldest["id"]})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, principal(bob), "platform.assistant.file.restore", map[string]any{"path": "reports/周报.md", "versionId": oldest["id"]})
	wantCode(t, err, contract.CodeNotFound)
	// 版本与路径不匹配
	_, err = e.invoke(t, pa, "platform.assistant.file.restore", map[string]any{"path": "reports/别的.md", "versionId": oldest["id"]})
	wantCode(t, err, contract.CodeNotFound)

	// 恢复：当前内容先存版本，再写回旧内容并记 restore
	wsWrite(t, ws, "reports/周报.md", "员工手改\n", time.Time{})
	r := e.mustInvoke(t, pa, "platform.assistant.file.restore", map[string]any{"path": "reports/周报.md", "versionId": oldest["id"]})
	if r["path"] != "reports/周报.md" {
		t.Fatalf("restore = %v", r)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "reports", "周报.md")); string(b) != "第一版\n共同\n" {
		t.Fatalf("恢复后内容 = %q", b)
	}
	vs = e.mustInvoke(t, pa, "platform.assistant.file.versions", map[string]any{"path": "reports/周报.md"})
	items = vs["items"].([]any)
	if len(items) != 4 || items[0].(map[string]any)["source"] != "restore" || items[1].(map[string]any)["source"] != "before_edit" {
		t.Fatalf("恢复后版本 = %v", items)
	}
	// 文件被删后仍可从版本恢复
	_ = os.Remove(filepath.Join(ws, "reports", "周报.md"))
	vs = e.mustInvoke(t, pa, "platform.assistant.file.versions", map[string]any{"path": "reports/周报.md"})
	if vs["exists"] != false || len(vs["items"].([]any)) != 4 {
		t.Fatalf("删除后版本 = %v", vs)
	}
	e.mustInvoke(t, pa, "platform.assistant.file.restore", map[string]any{"path": "reports/周报.md", "versionId": oldest["id"]})
	if b, _ := os.ReadFile(filepath.Join(ws, "reports", "周报.md")); string(b) != "第一版\n共同\n" {
		t.Fatalf("删除后恢复 = %q", b)
	}
}

func TestAssistantFileVersionsPrune(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	alice := e.seedUser(t, uniq("ver_prune"))
	ws := userWorkspace(usersDir, alice)
	for i := range fileVersionKeep + 3 {
		wsWrite(t, ws, "r.csv", strings.Repeat("x", i+1), time.Time{})
		if _, err := e.svc.captureFileVersion(t.Context(), alice, ws, "r.csv", FileVersionTask, nil); err != nil {
			t.Fatal(err)
		}
	}
	vs := e.mustInvoke(t, principal(alice), "platform.assistant.file.versions", map[string]any{"path": "r.csv"})
	if n := len(vs["items"].([]any)); n != fileVersionKeep {
		t.Fatalf("应只保留 %d 个，得到 %d", fileVersionKeep, n)
	}
	blobs, _ := os.ReadDir(filepath.Join(ws, fileVersionDir))
	n := 0
	for _, b := range blobs {
		if !strings.HasPrefix(b.Name(), ".") {
			n++
		}
	}
	if n != fileVersionKeep {
		t.Fatalf("版本内容文件应为 %d 个，得到 %d", fileVersionKeep, n)
	}
}

func TestAssistantFileExportDocx(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	alice := e.seedUser(t, uniq("exp_alice"))
	pa := principal(alice)
	ws := userWorkspace(usersDir, alice)
	wsWrite(t, ws, "reports/月报.md", "# 月报\n\n- 收入 **增长**\n", time.Time{})
	out := e.mustInvoke(t, pa, "platform.assistant.file.export", map[string]any{"path": "reports/月报.md", "format": "docx"})
	if out["path"] != "reports/月报.docx" || out["name"] != "月报.docx" {
		t.Fatalf("export = %v", out)
	}
	pv := e.mustInvoke(t, pa, "platform.assistant.file.preview", map[string]any{"path": "reports/月报.docx"})
	if pv["kind"] != "html" || !strings.Contains(pv["html"].(string), "<h1>月报</h1>") || !strings.Contains(pv["html"].(string), "<strong>增长</strong>") {
		t.Fatalf("导出后预览 = %v", pv)
	}
	// 再次导出：旧的 .docx 先存为版本
	wsWrite(t, ws, "reports/月报.md", "# 月报 v2\n", time.Time{})
	e.mustInvoke(t, pa, "platform.assistant.file.export", map[string]any{"path": "reports/月报.md", "format": "docx"})
	vs := e.mustInvoke(t, pa, "platform.assistant.file.versions", map[string]any{"path": "reports/月报.docx"})
	if len(vs["items"].([]any)) < 2 {
		t.Fatalf("覆盖导出应保留旧版本: %v", vs)
	}
	// 只能导出 Markdown
	wsWrite(t, ws, "a.txt", "x", time.Time{})
	_, err := e.invoke(t, pa, "platform.assistant.file.export", map[string]any{"path": "a.txt", "format": "docx"})
	wantCode(t, err, contract.CodeValidationFailed)
}

func TestAssistantFileListChangeMarks(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	alice := e.seedUser(t, uniq("chg_alice"))
	ws := userWorkspace(usersDir, alice)
	wsWrite(t, ws, "old.md", "旧", time.Time{})
	time.Sleep(1100 * time.Millisecond)
	start := time.Now()
	task := e.insertFileTask(t, alice, "done", start, start.Add(time.Minute), "")
	// 内核文件时间戳取粗粒度时钟（可能比 time.Now() 落后一个 tick），稍等再写，避免 mtime 早于任务开始
	time.Sleep(50 * time.Millisecond)
	wsWrite(t, ws, "old.md", "改", time.Time{})
	wsWrite(t, ws, "new.md", "新", time.Time{})
	if workspaceChange(ws, "new.md", start) == "" {
		t.Skip("文件系统不提供创建时间")
	}
	res := e.mustInvoke(t, principal(alice), "platform.assistant.file.list", map[string]any{"taskId": task.String()})
	got := map[string]any{}
	for _, it := range fileItems(t, res) {
		got[it["path"].(string)] = it["change"]
	}
	if got["new.md"] != "created" || got["old.md"] != "modified" {
		t.Fatalf("改动标记 = %v", got)
	}
}

// seedAssistantFileR6Examples 为契约示例写入示例报告的一个历史版本（固定 ID，重复执行时先删后建）。
func (e *testEnv) seedAssistantFileR6Examples(t *testing.T, ws string) {
	t.Helper()
	id := uuid.MustParse(assistantFileExampleVersion)
	e.exec(t, `DELETE FROM platform.agent_file_version WHERE id = $1`, id)
	if err := writeVersionBlob(t.Context(), ws, id, []byte("# 示例报告（早先的版本）\n")); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `INSERT INTO platform.agent_file_version (id, user_id, path, sha256, bytes, source, created_at)
VALUES ($1, $2, $3, 'x', 10, 'task', now())`, id, uuid.MustParse(exAdminUser), assistantFileExampleGet)
}

// B11（ADR-365）：导出为 Word 直接返回下载地址，一次点击只写一条审计（不再另调下载接口）。
func TestAssistantFileExportReturnsDownload(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	e.svc.SetAssistantFiles(AssistantFilesOptions{Signer: testFileSigner(t)})
	alice := e.seedUser(t, uniq("exp_dl"))
	pa := principal(alice)
	wsWrite(t, userWorkspace(usersDir, alice), "周报.md", "# 周报\n", time.Time{})
	out := e.mustInvoke(t, pa, "platform.assistant.file.export", map[string]any{"path": "周报.md", "format": "docx"})
	url, _ := out["downloadUrl"].(string)
	if !strings.HasPrefix(url, "/agent/files/") || out["downloadExpiresAt"] == nil {
		t.Fatalf("导出应直接带下载地址: %v", out)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE user_id = $1`, alice); n != 1 {
		t.Fatalf("一次导出只应写一条审计: %d", n)
	}
}
