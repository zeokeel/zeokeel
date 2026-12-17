package platform

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

// fix5 N11（ADR-372）：同名文件被助理删掉重写（新的 inode，创建时间在任务之后），但工作区里早先已有这个文件
// （版本历史里有任务开始前的版本）——文件卡标"修改"，不标"新建"。
func TestAssistantFileListReplacedMarkedModified(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	alice := e.seedUser(t, uniq("chg_rep"))
	ws := userWorkspace(usersDir, alice)
	wsWrite(t, ws, "outputs/周例会纪要.docx", "旧", time.Time{})
	e.exec(t, `INSERT INTO platform.agent_file_version (id, user_id, path, sha256, bytes, source, created_at)
VALUES ($1, $2, 'outputs/周例会纪要.docx', 'x', 3, 'task', now() - interval '1 hour')`, uuid.Must(uuid.NewV7()), alice)
	time.Sleep(1100 * time.Millisecond)
	start := time.Now()
	task := e.insertFileTask(t, alice, "done", start, start.Add(time.Minute), "")
	time.Sleep(50 * time.Millisecond)
	if err := os.Remove(filepath.Join(ws, "outputs", "周例会纪要.docx")); err != nil {
		t.Fatal(err)
	}
	wsWrite(t, ws, "outputs/周例会纪要.docx", "新", time.Time{})
	wsWrite(t, ws, "outputs/新报告.docx", "新", time.Time{})
	if workspaceChange(ws, "outputs/新报告.docx", start) == "" {
		t.Skip("文件系统不提供创建时间")
	}
	res := e.mustInvoke(t, principal(alice), "platform.assistant.file.list", map[string]any{"taskId": task.String()})
	got := map[string]any{}
	for _, it := range fileItems(t, res) {
		got[it["path"].(string)] = it["change"]
	}
	if got["outputs/周例会纪要.docx"] != "modified" || got["outputs/新报告.docx"] != "created" {
		t.Fatalf("改动标记 = %v", got)
	}
}

// fix8 N11：旧内容的版本是在本任务覆盖前一刻才保存的（task_id = 本任务、内容与当前文件不同），
// 也说明员工原本就有这个文件 → 标"修改"。本任务自己写出的版本（助理写入、或与当前内容相同）不算。
func TestAssistantFileListReplacedSameTaskVersionMarkedModified(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	alice := e.seedUser(t, uniq("chg_rep2"))
	ws := userWorkspace(usersDir, alice)
	start := time.Now().Add(-time.Second)
	task := e.insertFileTask(t, alice, "done", start, start.Add(time.Minute), "")
	time.Sleep(1100 * time.Millisecond)
	insertVer := func(p, sha, source string) {
		e.exec(t, `INSERT INTO platform.agent_file_version (id, user_id, path, sha256, bytes, source, task_id, created_at)
VALUES ($1, $2, $3, $4, 3, $5, $6, now())`, uuid.Must(uuid.NewV7()), alice, p, sha, source, task)
	}
	// 覆盖前一刻保存的旧内容
	wsWrite(t, ws, "outputs/周例会纪要.docx", "新内容", time.Time{})
	insertVer("outputs/周例会纪要.docx", "旧内容的摘要", "before_edit")
	// 本任务新建、只留了与当前内容相同的版本
	wsWrite(t, ws, "outputs/新报告.docx", "新", time.Time{})
	insertVer("outputs/新报告.docx", sha256Hex([]byte("新")), "task")
	// 本任务新建后助理又改写一次：第一次写入的版本内容不同，但它是助理自己写的
	wsWrite(t, ws, "outputs/两次写.md", "第二次", time.Time{})
	insertVer("outputs/两次写.md", sha256Hex([]byte("第一次")), "ai_write")
	insertVer("outputs/两次写.md", sha256Hex([]byte("第二次")), "ai_write")
	if workspaceChange(ws, "outputs/新报告.docx", start) == "" {
		t.Skip("文件系统不提供创建时间")
	}
	res := e.mustInvoke(t, principal(alice), "platform.assistant.file.list", map[string]any{"taskId": task.String()})
	got := map[string]any{}
	for _, it := range fileItems(t, res) {
		got[it["path"].(string)] = it["change"]
	}
	if got["outputs/周例会纪要.docx"] != "modified" || got["outputs/新报告.docx"] != "created" || got["outputs/两次写.md"] != "created" {
		t.Fatalf("改动标记 = %v", got)
	}
}
