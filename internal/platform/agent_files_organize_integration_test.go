package platform

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 工作区整理：新建文件夹、重命名、移动（第 21.11.1 节，ADR-477）集成测试。

func TestAssistantFileOrganizeSpecs(t *testing.T) {
	e := newTestEnv(t)
	for _, id := range []string{assistantFileMkdirID, assistantFileRenameID, assistantFileMoveID} {
		sp, ok := e.svc.Spec(id)
		if !ok {
			t.Fatalf("Specs() 缺少 %s", id)
		}
		if sp.Kind != contract.KindMutation || !sp.Idempotent || !sp.Expose.UI || sp.Expose.MCP {
			t.Errorf("%s 应为仅界面、幂等的写操作：%+v", id, sp)
		}
		if RequirementFor(id) != RequireLoggedIn {
			t.Errorf("%s 授权要求 = %v", id, RequirementFor(id))
		}
	}
}

func TestAssistantFileOrganizeFlow(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	alice, bob := e.seedUser(t, uniq("org_alice")), e.seedUser(t, uniq("org_bob"))
	pa, pb := principal(alice), principal(bob)
	ws := userWorkspace(usersDir, alice)
	ctx := context.Background()

	// 新建文件夹（逐级创建；已存在时 created=false；幂等重放不报错）
	mk, _ := e.svc.Spec(assistantFileMkdirID)
	r, err := mk.Handler(ctx, call(pa, mk.ID, map[string]any{"path": "reports/2026"}, "mk-1"))
	if err != nil {
		t.Fatal(err)
	}
	if v := mustJSON(t, r.Value); v["path"] != "reports/2026" || v["created"] != true {
		t.Fatalf("mkdir = %v", v)
	}
	if fi, err := os.Stat(filepath.Join(ws, "reports", "2026")); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("目录 = %v %v", fi, err)
	}
	if r2, err := mk.Handler(ctx, call(pa, mk.ID, map[string]any{"path": "reports/2026"}, "mk-1")); err != nil || !r2.Replayed {
		t.Fatalf("幂等重放 = %+v %v", r2, err)
	}
	if v := e.mustInvoke(t, pa, assistantFileMkdirID, map[string]any{"path": "reports/2026"}); v["created"] != false {
		t.Fatalf("已存在的目录 = %v", v)
	}
	for _, bad := range []string{".secret", "../x", "a/../b", "/abs", "reports/.git"} {
		_, err := e.invoke(t, pa, assistantFileMkdirID, map[string]any{"path": bad})
		wantCode(t, err, contract.CodeValidationFailed)
	}
	wsWrite(t, ws, "uploads/a.md", "# 报告\n", time.Time{})
	_, err = e.invoke(t, pa, assistantFileMkdirID, map[string]any{"path": "uploads/a.md/sub"})
	wantCode(t, err, contract.CodeValidationFailed)

	// 版本与来源记录跟随路径
	if _, err := e.svc.captureFileVersion(ctx, alice, ws, "uploads/a.md", "ai_write", nil); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `INSERT INTO platform.agent_file_origin (user_id, path, role) VALUES ($1, 'uploads/a.md', 'deliverable')`, alice)

	// 重命名
	rn := e.mustInvoke(t, pa, assistantFileRenameID, map[string]any{"path": "uploads/a.md", "name": "b.md"})
	if rn["path"] != "uploads/b.md" || rn["from"] != "uploads/a.md" || rn["kind"] != "file" {
		t.Fatalf("rename = %v", rn)
	}
	if _, err := os.Stat(filepath.Join(ws, "uploads", "a.md")); !os.IsNotExist(err) {
		t.Fatal("原文件应已不存在")
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "uploads", "b.md")); string(b) != "# 报告\n" {
		t.Fatalf("新文件内容 = %q", b)
	}
	e.assertOrganizePaths(t, alice, "uploads/b.md")
	// 审计只记路径
	var auditArgs []byte
	personalChatScan(t, e, `SELECT args FROM platform.audit WHERE capability_id = $2 AND user_id = $1 ORDER BY at DESC, id DESC LIMIT 1`,
		[]any{alice, assistantFileRenameID}, &auditArgs)
	var am map[string]any
	_ = json.Unmarshal(auditArgs, &am)
	if am["path"] != "uploads/a.md" || am["to"] != "uploads/b.md" {
		t.Fatalf("审计参数 = %s", auditArgs)
	}

	// 重命名校验：同名冲突、非法名称、不存在
	wsWrite(t, ws, "uploads/c.md", "c", time.Time{})
	_, err = e.invoke(t, pa, assistantFileRenameID, map[string]any{"path": "uploads/c.md", "name": "b.md"})
	wantCode(t, err, contract.CodeConflict)
	if b, _ := os.ReadFile(filepath.Join(ws, "uploads", "b.md")); string(b) != "# 报告\n" {
		t.Fatal("冲突时不得覆盖已有文件")
	}
	for _, bad := range []string{"x/y.md", ".hidden", ""} {
		_, err = e.invoke(t, pa, assistantFileRenameID, map[string]any{"path": "uploads/c.md", "name": bad})
		if ce := asErr(t, err); ce.Code != contract.CodeValidationFailed && ce.Code != contract.CodeInvalidInput {
			t.Fatalf("非法名称 %q = %v", bad, ce)
		}
	}
	_, err = e.invoke(t, pa, assistantFileRenameID, map[string]any{"path": "uploads/none.md", "name": "x.md"})
	wantCode(t, err, contract.CodeNotFound)

	// 移动文件到文件夹
	mv := e.mustInvoke(t, pa, assistantFileMoveID, map[string]any{"path": "uploads/b.md", "dir": "reports/2026"})
	if mv["path"] != "reports/2026/b.md" {
		t.Fatalf("move = %v", mv)
	}
	e.assertOrganizePaths(t, alice, "reports/2026/b.md")
	// 移到工作区根
	if v := e.mustInvoke(t, pa, assistantFileMoveID, map[string]any{"path": "uploads/c.md", "dir": ""}); v["path"] != "c.md" {
		t.Fatalf("move 到根 = %v", v)
	}
	// 目标目录不存在、移到自己里面、目标同名
	_, err = e.invoke(t, pa, assistantFileMoveID, map[string]any{"path": "c.md", "dir": "nowhere"})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, pa, assistantFileMoveID, map[string]any{"path": "reports", "dir": "reports/2026"})
	wantCode(t, err, contract.CodeValidationFailed)
	wsWrite(t, ws, "archive/reports/x.txt", "x", time.Time{})
	_, err = e.invoke(t, pa, assistantFileMoveID, map[string]any{"path": "reports", "dir": "archive"})
	wantCode(t, err, contract.CodeConflict)
	if err := os.RemoveAll(filepath.Join(ws, "archive", "reports")); err != nil {
		t.Fatal(err)
	}

	// 移动文件夹：其中文件的版本与来源一起跟随
	mvd := e.mustInvoke(t, pa, assistantFileMoveID, map[string]any{"path": "reports", "dir": "archive"})
	if mvd["path"] != "archive/reports" || mvd["kind"] != "dir" {
		t.Fatalf("move dir = %v", mvd)
	}
	e.assertOrganizePaths(t, alice, "archive/reports/2026/b.md")
	// 重命名文件夹
	if v := e.mustInvoke(t, pa, assistantFileRenameID, map[string]any{"path": "archive/reports", "name": "旧报告"}); v["path"] != "archive/旧报告" {
		t.Fatalf("rename dir = %v", v)
	}
	e.assertOrganizePaths(t, alice, "archive/旧报告/2026/b.md")

	// 符号链接与越界
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(ws, "link")); err != nil {
		t.Fatal(err)
	}
	_, err = e.invoke(t, pa, assistantFileRenameID, map[string]any{"path": "link", "name": "link2"})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, pa, assistantFileMoveID, map[string]any{"path": "c.md", "dir": "link"})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, pa, assistantFileMkdirID, map[string]any{"path": "link/sub"})
	wantCode(t, err, contract.CodeValidationFailed)
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Fatalf("不得写到工作区之外：%v", ents)
	}
	_, err = e.invoke(t, pa, assistantFileMoveID, map[string]any{"path": "c.md", "dir": "../" + bob.String()})
	wantCode(t, err, contract.CodeValidationFailed)

	// 隐藏路径不可作为来源（按不存在处理）
	wsWrite(t, ws, ".zeokeel/work/x.txt", "x", time.Time{})
	_, err = e.invoke(t, pa, assistantFileMoveID, map[string]any{"path": ".zeokeel/work/x.txt", "dir": ""})
	wantCode(t, err, contract.CodeNotFound)

	// 正在删除的文件不能移动
	e.exec(t, `INSERT INTO platform.agent_file_cleanup (id, user_id, path) VALUES ($1, $2, 'c.md')`, uuid.Must(uuid.NewV7()), alice)
	_, err = e.invoke(t, pa, assistantFileRenameID, map[string]any{"path": "c.md", "name": "d.md"})
	wantCode(t, err, contract.CodeNotFound)

	// 本人校验：bob 动不了 alice 的文件
	_, err = e.invoke(t, pb, assistantFileRenameID, map[string]any{"path": "archive/旧报告/2026/b.md", "name": "x.md"})
	wantCode(t, err, contract.CodeNotFound)
}

// assertOrganizePaths 断言版本与来源记录都已改为新路径。
func (e *testEnv) assertOrganizePaths(t *testing.T, user uuid.UUID, want string) {
	t.Helper()
	var vp, op string
	personalChatScan(t, e, `SELECT path FROM platform.agent_file_version WHERE user_id = $1`, []any{user}, &vp)
	personalChatScan(t, e, `SELECT path FROM platform.agent_file_origin WHERE user_id = $1`, []any{user}, &op)
	if vp != want || op != want {
		t.Fatalf("版本路径 = %q，来源路径 = %q，want %q", vp, op, want)
	}
}

// 移动 / 重命名后任务产物（agent_task.artifacts）里的旧路径改为新路径（同一事务，ADR-481）：
// 文件按整路径、文件夹按前缀；与路径同名的产物名称跟随新文件名；其他用户与无关路径不变。
func TestAssistantFileOrganizeUpdatesArtifacts(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	alice, bob := e.seedUser(t, uniq("orgart_alice")), e.seedUser(t, uniq("orgart_bob"))
	pa := principal(alice)
	ws := userWorkspace(usersDir, alice)
	wsWrite(t, ws, "uploads/a.md", "a", time.Time{})
	wsWrite(t, ws, "reports/q1/x.csv", "x", time.Time{})
	wsWrite(t, ws, "notes.txt", "n", time.Time{})
	conv := e.seedAgentConversation(t, alice)
	task := e.createAgentTask(t, alice, conv)
	e.exec(t, `UPDATE platform.agent_task SET artifacts = $2::jsonb WHERE id = $1`, task.ID,
		`[{"kind":"file","name":"a.md","bytes":1,"workspace_path":"uploads/a.md"},
		  {"kind":"file","name":"季度表","bytes":1,"workspacePath":"reports/q1/x.csv"},
		  {"kind":"file","name":"notes.txt","bytes":1,"workspace_path":"notes.txt"},
		  {"kind":"record","name":"客户","app_key":"crm"}]`)
	bconv := e.seedAgentConversation(t, bob)
	btask := e.createAgentTask(t, bob, bconv)
	e.exec(t, `UPDATE platform.agent_task SET artifacts = $2::jsonb WHERE id = $1`, btask.ID,
		`[{"kind":"file","name":"a.md","workspace_path":"uploads/a.md"}]`)

	e.mustInvoke(t, pa, assistantFileRenameID, map[string]any{"path": "uploads/a.md", "name": "b.md"})
	e.mustInvoke(t, pa, assistantFileMoveID, map[string]any{"path": "reports", "dir": "uploads"})

	var raw []byte
	personalChatScan(t, e, `SELECT artifacts FROM platform.agent_task WHERE id = $1`, []any{task.ID}, &raw)
	var arts []map[string]any
	if err := json.Unmarshal(raw, &arts); err != nil {
		t.Fatal(err)
	}
	if len(arts) != 4 || arts[0]["workspace_path"] != "uploads/b.md" || arts[0]["name"] != "b.md" ||
		arts[1]["workspacePath"] != "uploads/reports/q1/x.csv" || arts[1]["name"] != "季度表" ||
		arts[2]["workspace_path"] != "notes.txt" || arts[3]["kind"] != "record" {
		t.Fatalf("产物路径未跟随: %s", raw)
	}
	personalChatScan(t, e, `SELECT artifacts FROM platform.agent_task WHERE id = $1`, []any{btask.ID}, &raw)
	if !strings.Contains(string(raw), `"uploads/a.md"`) {
		t.Fatalf("他人的产物不应改动: %s", raw)
	}
}
