package platform

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// TestResumeStaleApprovalsNoNestedConnection（审计 6.2-7）：扫描待补偿审批结果时不得在读事务的 rows 循环里
// 再开写事务（占两条连接）。连接池只有 1 条连接时也要能清理陈旧标记。
func TestResumeStaleApprovalsNoNestedConnection(t *testing.T) {
	e := newTestEnv(t)
	clearAgentTasks(t, e)
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_stale_ap"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	lease := time.Now().Add(5 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: "approval-now"}}); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE platform.agent_task SET used = used || '{"approvalOutcome":{"status":"rejected","approvalId":"approval-old"}}'::jsonb WHERE id = $1`, task.ID)
	small := newTestEnv(t, smallPoolDeps(t, 1))
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	small.svc.ResumeStaleAgentApprovals(cctx, 10)
	if n := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE id = $1 AND used ? 'approvalOutcome'`, task.ID); n != 0 {
		t.Fatal("陈旧的审批结果标记应被清理（单连接池下不能嵌套取连接）")
	}
}

// TestFileCleanupSkipsReplacedFile（审计 6.2-4）：删除失败留下的待删除行重试时，若同路径已经是新写入的文件
// （助理或员工重新生成了同名文件），不得把新文件删掉；新文件在列表中可见。超过重试上限的行不再隐藏文件。
func TestFileCleanupSkipsReplacedFile(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	u := e.seedUser(t, uniq("fc_replace"))
	p := principal(u)
	ws := userWorkspace(usersDir, u)
	wsWrite(t, ws, "docs/c.txt", "旧内容", time.Now().Add(-time.Hour))
	workspaceRemoveHook = func(rel string) error {
		if rel == "docs/c.txt" {
			return errors.New("模拟删除失败")
		}
		return nil
	}
	t.Cleanup(func() { workspaceRemoveHook = nil })
	e.mustInvoke(t, p, "platform.assistant.file.delete", map[string]any{"path": "docs/c.txt"})
	workspaceRemoveHook = nil
	// 同名新文件（新 inode、新内容）
	if err := os.Remove(filepath.Join(ws, "docs", "c.txt")); err != nil {
		t.Fatal(err)
	}
	wsWrite(t, ws, "docs/c.txt", "新内容，长度也不一样", time.Time{})
	e.svc.RuntimeMaintenance(context.Background())
	data, err := os.ReadFile(filepath.Join(ws, "docs", "c.txt"))
	if err != nil || string(data) != "新内容，长度也不一样" {
		t.Fatalf("新写入的同名文件被删除了: %v %q", err, data)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_file_cleanup WHERE user_id = $1`, u); n != 0 {
		t.Fatalf("待删除行应清除，剩 %d", n)
	}
	// 超过重试上限：文件不再被隐藏
	wsWrite(t, ws, "docs/d.txt", "d", time.Time{})
	e.exec(t, `INSERT INTO platform.agent_file_cleanup (id, user_id, path, attempts) VALUES ($1, $2, 'docs/d.txt', $3)`, uuid.Must(uuid.NewV7()), u, workspaceCleanupMaxTry)
	res := e.mustInvoke(t, p, "platform.assistant.file.list", nil)
	if !strings.Contains(strings.Join(itemPaths(fileItems(t, res)), ","), "docs/d.txt") {
		t.Fatal("放弃删除的文件应重新出现在列表中")
	}
}

// TestWorkspaceZipHonorsLimitAndPendingDelete（审计 6.2-10）：打包下载在真正下载时复核大小上限，并排除待删除文件。
func TestWorkspaceZipHonorsLimitAndPendingDelete(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	e.useAssistantFiles(t, nil, nil, 1<<20)
	u := e.seedUser(t, uniq("zip_chk"))
	p := principal(u)
	ws := userWorkspace(usersDir, u)
	wsWrite(t, ws, "out/a.txt", "a", time.Time{})
	wsWrite(t, ws, "out/b.txt", "b", time.Time{})
	z := e.mustInvoke(t, p, "platform.assistant.file.download", map[string]any{"dir": "out"})
	h := e.svc.AgentFilesHandler()
	get := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, z["url"].(string), nil))
		return rec
	}
	// b.txt 进入待删除：打包里不应出现
	e.exec(t, `INSERT INTO platform.agent_file_cleanup (id, user_id, path) VALUES ($1, $2, 'out/b.txt')`, uuid.Must(uuid.NewV7()), u)
	rec := get()
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if rec.Code != http.StatusOK || err != nil || len(zr.File) != 1 || zr.File[0].Name != "out/a.txt" {
		t.Fatalf("打包应排除待删除文件: %d %v %v", rec.Code, err, zr)
	}
	// 签发后文件变大，超过上限 → 下载时拒绝
	wsWrite(t, ws, "out/a.txt", strings.Repeat("x", 2<<20), time.Time{})
	if rec := get(); rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("超过上限应拒绝，得到 %d", rec.Code)
	}
}

// TestSweepWorkspaceEditTmp：崩溃遗留的原子写临时文件（.zeokeel-edit-*，与目标同目录）超过时限后被清理。
func TestSweepWorkspaceEditTmp(t *testing.T) {
	ctx := context.Background()
	root := wsTempDir(t)
	now := time.Now()
	wsWrite(t, root, "docs/.zeokeel-edit-0a0b0c", "x", now.Add(-2*time.Hour))
	wsWrite(t, root, "docs/.zeokeel-edit-new", "y", now.Add(-time.Minute))
	wsWrite(t, root, "docs/正文.md", "k", now.Add(-48*time.Hour))
	n, err := sweepWorkspaceEditTmp(ctx, root, now, time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("清理 = %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(root, "docs", ".zeokeel-edit-0a0b0c")); !os.IsNotExist(err) {
		t.Fatal("过期的编辑临时文件应删除")
	}
	for _, p := range []string{"docs/.zeokeel-edit-new", "docs/正文.md"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); err != nil {
			t.Fatalf("%s 不应删除: %v", p, err)
		}
	}
}

// dbTouchingInvoker 模拟真实能力调用：每次调用都要从连接池取一条连接执行自己的事务。
type dbTouchingInvoker struct {
	inner *fakeRecordInvoker
	svc   *Service
}

func (d *dbTouchingInvoker) Invoke(ctx context.Context, p *contract.Principal, id string, raw json.RawMessage) (*contract.Result, error) {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := d.svc.platformRead(cctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `SELECT 1`)
		return err
	}); err != nil {
		return nil, fmt.Errorf("能力调用取不到连接: %w", err)
	}
	return d.inner.Invoke(ctx, p, id, raw)
}

// TestAssistantFileAttachOutsideTx（审计 6.2-5）：保存到记录附件时，导入与记录读写（各自是能力调用、各用一个事务）
// 不得在平台写事务里进行。连接池只有 1 条连接时也能完成。
func TestAssistantFileAttachOutsideTx(t *testing.T) {
	e := newTestEnv(t, smallPoolDeps(t, 1))
	usersDir := e.useTempWorkspaces(t)
	imp := &fakeAttachmentImporter{multiple: true}
	inv := &dbTouchingInvoker{inner: &fakeRecordInvoker{record: map[string]any{"id": "r1", "row_version": 7, "title": "合同", "files": []any{}}}, svc: e.svc}
	e.useAssistantFiles(t, imp, inv, 1<<30)
	u := e.seedUser(t, uniq("att_tx"))
	ws := userWorkspace(usersDir, u)
	wsWrite(t, ws, "reports/a.pdf", "%PDF a", time.Time{})
	args := map[string]any{"path": "reports/a.pdf", "app": "crm", "object": "contract", "recordId": "0193a5c0-0000-7000-8000-0000000c0009", "field": "files"}
	if _, err := e.invoke(t, principal(u), "platform.assistant.file.attach", args); err != nil {
		t.Fatalf("单连接池下 attach 失败（在事务里调用了能力）: %v", err)
	}
}
