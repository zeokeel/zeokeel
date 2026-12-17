package platform

import (
	"archive/zip"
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
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第五轮文件能力（ADR-299～302）集成测试：下载令牌与 HTTP 下载、打包、保存为记录附件、上传 / 删除一致性、孤儿清理。

// fakeAttachmentImporter 记录导入请求并返回固定文件 ID。
type fakeAttachmentImporter struct {
	mu       sync.Mutex
	calls    []AttachmentImport
	contents []string
	multiple bool
	err      error
}

func (f *fakeAttachmentImporter) ImportAttachment(ctx context.Context, p *contract.Principal, in AttachmentImport) (*AttachmentImported, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	b, err := io.ReadAll(in.Body)
	if err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	f.contents = append(f.contents, string(b))
	return &AttachmentImported{FileID: "0193a5c0-0000-7000-8000-0000000f11e1", Multiple: f.multiple}, nil
}

// fakeRecordInvoker 模拟 <app>.<obj>.get / update。
type fakeRecordInvoker struct {
	mu        sync.Mutex
	record    map[string]any
	updates   []map[string]any
	ids       []string
	updateRes *contract.Result
}

func (f *fakeRecordInvoker) Invoke(ctx context.Context, p *contract.Principal, id string, raw json.RawMessage) (*contract.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids = append(f.ids, id)
	switch {
	case strings.HasSuffix(id, ".get"):
		if f.record == nil {
			return nil, contract.Errorf(contract.CodeNotFound, "记录不存在")
		}
		return &contract.Result{Value: f.record}, nil
	case strings.HasSuffix(id, ".update"):
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		f.updates = append(f.updates, m)
		if f.updateRes != nil {
			return f.updateRes, nil
		}
		return &contract.Result{Value: map[string]any{"id": m["id"], "row_version": 8}}, nil
	}
	return nil, contract.Errorf(contract.CodeNotFound, "能力不存在")
}

func (e *testEnv) useAssistantFiles(t *testing.T, imp AttachmentImporter, inv contract.Invoker, zipMax int64) {
	t.Helper()
	e.svc.SetAssistantFiles(AssistantFilesOptions{Signer: testFileSigner(t), Importer: imp, Invoker: inv, ZipMaxBytes: zipMax})
}

func TestAssistantFileR5Specs(t *testing.T) {
	e := newTestEnv(t)
	dl, ok := e.svc.Spec("platform.assistant.file.download")
	if !ok || dl.Kind != contract.KindQuery || !dl.Expose.UI || dl.Expose.MCP {
		t.Fatalf("download spec = %+v", dl)
	}
	at, ok := e.svc.Spec("platform.assistant.file.attach")
	if !ok || at.Kind != contract.KindMutation || at.Risk != contract.RiskLow || !at.Idempotent {
		t.Fatalf("attach spec = %+v", at)
	}
	for _, ch := range []contract.Channel{contract.ChannelUI, contract.ChannelAgent} {
		if err := at.Authorize(context.Background(), &contract.Principal{UserID: uuid.New(), Channel: ch}, nil); err != nil {
			t.Errorf("attach %s 通道应允许：%v", ch, err)
		}
	}
	if err := at.Authorize(context.Background(), &contract.Principal{UserID: uuid.New(), Channel: contract.ChannelMCP}, nil); err == nil {
		t.Error("attach 外部 MCP 通道应拒绝")
	}
	if RequirementFor("platform.assistant.file.download") != RequireLoggedIn || RequirementFor("platform.assistant.file.attach") != RequireLoggedIn {
		t.Error("授权要求应为 RequireLoggedIn")
	}
}

func TestAssistantFileDownloadTokenAndHTTP(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	e.useAssistantFiles(t, nil, nil, 1<<20)
	alice, bob := e.seedUser(t, uniq("dl_alice")), e.seedUser(t, uniq("dl_bob"))
	pa := principal(alice)
	ws := userWorkspace(usersDir, alice)
	big := strings.Repeat("x", 25<<20) // 25 MB：超过原 get 的 20 MB 上限
	wsWrite(t, ws, "reports/大表.csv", big, time.Time{})
	wsWrite(t, ws, "reports/周报.md", "周报", time.Time{})
	wsWrite(t, ws, "uploads/a.txt", "a", time.Time{})
	h := e.svc.AgentFilesHandler()

	out := e.mustInvoke(t, pa, "platform.assistant.file.download", map[string]any{"path": "reports/大表.csv"})
	u, _ := out["url"].(string)
	if !strings.HasPrefix(u, "/agent/files/") || out["zip"] != false || out["name"] != "大表.csv" || out["bytes"].(float64) != float64(len(big)) {
		t.Fatalf("download = %v", out)
	}
	get := func(url, rng string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, url, nil)
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	rec := get(u, "")
	if rec.Code != http.StatusOK || rec.Body.Len() != len(big) {
		t.Fatalf("GET = %d %d", rec.Code, rec.Body.Len())
	}
	if rec := get(u, "bytes=0-9"); rec.Code != http.StatusPartialContent || rec.Body.String() != big[:10] {
		t.Fatalf("Range = %d", rec.Code)
	}
	// 签发写审计
	var n int
	personalChatScan(t, e, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.assistant.file.download' AND user_id = $1`, []any{alice}, &n)
	if n != 1 {
		t.Fatalf("下载审计 = %d", n)
	}
	// 伪造 / 篡改令牌 → 401；文件被删后 → 404
	if rec := get("/agent/files/bad.token", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("坏令牌 = %d", rec.Code)
	}
	if rec := get(u+"x", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("篡改令牌 = %d", rec.Code)
	}
	// bob 的令牌读不到 alice 的文件（令牌绑定签发人的工作区）
	outB, err := e.invoke(t, principal(bob), "platform.assistant.file.download", map[string]any{"path": "reports/周报.md"})
	wantCode(t, err, contract.CodeNotFound)
	_ = outB

	// 打包：目录
	z := e.mustInvoke(t, pa, "platform.assistant.file.download", map[string]any{"dir": "uploads"})
	if z["zip"] != true || z["name"] != "uploads.zip" || z["files"].(float64) != 1 {
		t.Fatalf("目录打包 = %v", z)
	}
	rec = get(z["url"].(string), "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/zip" ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), "uploads.zip") {
		t.Fatalf("zip 响应 = %d %v", rec.Code, rec.Header())
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil || len(zr.File) != 1 || zr.File[0].Name != "uploads/a.txt" {
		t.Fatalf("zip 内容 = %v %v", zr, err)
	}
	// 打包超过上限（1 MB）→ validation_failed
	_, err = e.invoke(t, pa, "platform.assistant.file.download", map[string]any{"paths": []string{"reports"}})
	wantCode(t, err, contract.CodeValidationFailed)
	// 多选
	z = e.mustInvoke(t, pa, "platform.assistant.file.download", map[string]any{"paths": []string{"reports/周报.md", "uploads/a.txt"}})
	if z["zip"] != true || !strings.HasPrefix(z["name"].(string), "我的文件-") || z["files"].(float64) != 2 {
		t.Fatalf("多选打包 = %v", z)
	}
	// 参数：三选一
	_, err = e.invoke(t, pa, "platform.assistant.file.download", map[string]any{})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, pa, "platform.assistant.file.download", map[string]any{"path": "a", "dir": "b"})
	wantCode(t, err, contract.CodeValidationFailed)

	// 文件被删 → 404
	if err := os.Remove(filepath.Join(ws, "reports", "大表.csv")); err != nil {
		t.Fatal(err)
	}
	if rec := get(u, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("删除后 = %d", rec.Code)
	}
}

func TestAssistantFileDownloadUnconfigured(t *testing.T) {
	e := newTestEnv(t)
	e.useTempWorkspaces(t)
	alice := e.seedUser(t, uniq("dl_none"))
	_, err := e.invoke(t, principal(alice), "platform.assistant.file.download", map[string]any{"path": "a.txt"})
	wantCode(t, err, contract.CodeUnavailable)
}

func TestAssistantFileAttach(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	imp := &fakeAttachmentImporter{multiple: true}
	inv := &fakeRecordInvoker{record: map[string]any{"id": "r1", "row_version": 7, "title": "华东项目合同", "files": []any{"f0"}}}
	e.useAssistantFiles(t, imp, inv, 1<<30)
	alice := e.seedUser(t, uniq("att_alice"))
	pa := principal(alice)
	ws := userWorkspace(usersDir, alice)
	wsWrite(t, ws, "reports/合同.pdf", "%PDF-1.4 合同", time.Time{})
	recID := "0193a5c0-0000-7000-8000-0000000c0001"
	args := map[string]any{"path": "reports/合同.pdf", "app": "crm", "object": "contract", "recordId": recID, "field": "files"}
	out := e.mustInvoke(t, pa, "platform.assistant.file.attach", args)
	if out["fileId"] != "0193a5c0-0000-7000-8000-0000000f11e1" || out["name"] != "合同.pdf" || out["recordTitle"] != "华东项目合同" {
		t.Fatalf("attach = %v", out)
	}
	if len(imp.calls) != 1 || imp.calls[0].App != "crm" || imp.calls[0].Object != "contract" || imp.calls[0].Field != "files" ||
		imp.calls[0].Name != "合同.pdf" || imp.calls[0].Size != int64(len("%PDF-1.4 合同")) || imp.contents[0] != "%PDF-1.4 合同" {
		t.Fatalf("导入 = %+v %v", imp.calls, imp.contents)
	}
	if strings.Join(inv.ids, ",") != "crm.contract.get,crm.contract.update" || len(inv.updates) != 1 {
		t.Fatalf("调用 = %v", inv.ids)
	}
	up := inv.updates[0]
	if up["id"] != recID || up["row_version"].(float64) != 7 {
		t.Fatalf("update = %v", up)
	}
	if arr, _ := up["files"].([]any); len(arr) != 2 || arr[0] != "f0" || arr[1] != "0193a5c0-0000-7000-8000-0000000f11e1" {
		t.Fatalf("多文件追加 = %v", up["files"])
	}
	var n int
	personalChatScan(t, e, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.assistant.file.attach' AND user_id = $1`, []any{alice}, &n)
	if n != 1 {
		t.Fatalf("审计 = %d", n)
	}

	// 单文件字段：替换
	imp.multiple = false
	inv.updates = nil
	e.mustInvoke(t, pa, "platform.assistant.file.attach", map[string]any{"path": "reports/合同.pdf", "app": "crm", "object": "contract", "recordId": recID, "field": "cover"})
	if inv.updates[0]["cover"] != "0193a5c0-0000-7000-8000-0000000f11e1" {
		t.Fatalf("单文件替换 = %v", inv.updates[0])
	}

	// update 需要确认 → conflict
	inv.updateRes = &contract.Result{Value: map[string]any{"status": "pending_confirmation", "confirmationId": uuid.NewString()}}
	_, err := e.invoke(t, pa, "platform.assistant.file.attach", args)
	wantCode(t, err, contract.CodeConflict)
	inv.updateRes = nil

	// 导入被拒（字段不可写）→ 原样返回 forbidden
	imp.err = contract.Errorf(contract.CodeForbidden, "无权向合同的附件上传附件")
	_, err = e.invoke(t, pa, "platform.assistant.file.attach", args)
	wantCode(t, err, contract.CodeForbidden)
	imp.err = nil

	// 文件不存在、隐藏 → not_found
	_, err = e.invoke(t, pa, "platform.assistant.file.attach", map[string]any{"path": "none.pdf", "app": "crm", "object": "contract", "recordId": recID, "field": "files"})
	wantCode(t, err, contract.CodeNotFound)

	// 助理通道可调用
	pAgent := &contract.Principal{UserID: alice, ClientID: contract.ClientWebConsole, Channel: contract.ChannelAgent, AuthTime: time.Now()}
	if _, err := e.invoke(t, pAgent, "platform.assistant.file.attach", args); err != nil {
		t.Fatalf("助理通道 attach: %v", err)
	}
}

func TestAssistantFileUploadUsesTmpAndDeleteAfterCommit(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	alice := e.seedUser(t, uniq("cons_alice"))
	pa := principal(alice)
	ws := userWorkspace(usersDir, alice)

	item := e.mustInvoke(t, pa, "platform.assistant.file.upload", map[string]any{"name": "a.txt", "contentBase64": "YQ=="})
	if item["path"] != "uploads/a.txt" {
		t.Fatalf("上传 = %v", item)
	}
	if ents, _ := os.ReadDir(filepath.Join(ws, workspaceTmpDir)); len(ents) != 0 {
		t.Fatalf("提交后不应残留临时文件：%v", ents)
	}

	// 删除失败（模拟：把目标换成不可删除的情形——父目录只读）→ 行保留、列表隐藏，维护任务重试成功
	wsWrite(t, ws, "locked/b.txt", "b", time.Time{})
	if err := os.Chmod(filepath.Join(ws, "locked"), 0o500); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		// root 可忽略目录权限：改用注入的删除失败钩子
		workspaceRemoveHook = func(rel string) error {
			if rel == "locked/b.txt" {
				return errors.New("模拟删除失败")
			}
			return nil
		}
		t.Cleanup(func() { workspaceRemoveHook = nil })
	}
	d := e.mustInvoke(t, pa, "platform.assistant.file.delete", map[string]any{"path": "locked/b.txt"})
	if d["deleted"] != true {
		t.Fatalf("delete = %v", d)
	}
	var pending int
	personalChatScan(t, e, `SELECT count(*) FROM platform.agent_file_cleanup WHERE user_id = $1 AND path = 'locked/b.txt'`, []any{alice}, &pending)
	if pending != 1 {
		t.Fatalf("待删除行 = %d", pending)
	}
	res := e.mustInvoke(t, pa, "platform.assistant.file.list", nil)
	if strings.Contains(strings.Join(itemPaths(fileItems(t, res)), ","), "locked/b.txt") {
		t.Fatal("待删除的文件不应出现在列表中")
	}
	_ = os.Chmod(filepath.Join(ws, "locked"), 0o700)
	workspaceRemoveHook = nil
	// 孤儿临时文件
	wsWrite(t, ws, workspaceTmpDir+"/stale", "x", time.Now().Add(-2*time.Hour))
	r := e.svc.RuntimeMaintenance(context.Background())
	if r.Files.Cleaned < 2 {
		t.Fatalf("维护结果 = %+v", r.Files)
	}
	personalChatScan(t, e, `SELECT count(*) FROM platform.agent_file_cleanup WHERE user_id = $1`, []any{alice}, &pending)
	if pending != 0 {
		t.Fatalf("重试后待删除行 = %d", pending)
	}
	if _, err := os.Stat(filepath.Join(ws, "locked", "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("重试后文件应删除：%v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, workspaceTmpDir, "stale")); !os.IsNotExist(err) {
		t.Fatalf("孤儿临时文件应删除：%v", err)
	}
}

func TestAssistantFileWritesRequireMount(t *testing.T) {
	e := newTestEnv(t)
	e.useTempWorkspaces(t)
	eng := e.svc.runtimeEngine().(*fakeRuntimeEngine)
	alice := e.seedUser(t, uniq("mount_alice"))
	pa := principal(alice)
	e.mustInvoke(t, pa, "platform.assistant.file.list", nil)
	if eng.mountCount(alice.String()) == 0 {
		t.Fatal("文件操作前应确保磁盘镜像已挂载")
	}
	eng.setMountErr(errors.New("镜像已在别处挂载"))
	_, err := e.invoke(t, pa, "platform.assistant.file.upload", map[string]any{"name": "a.txt", "contentBase64": "YQ=="})
	wantCode(t, err, contract.CodeUnavailable)
	// 只读操作照常
	e.mustInvoke(t, pa, "platform.assistant.file.list", nil)
}
