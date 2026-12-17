package platform

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 工作区整理（方案 A，ADR-359～362）的集成测试：草稿区 cwd 与环境变量、present_files、产物分类、"我的文件"隐藏过程文件、
// 对话删除清理草稿区、到期清理与存量迁移。

func wsExists(ws, rel string) bool {
	_, err := os.Lstat(filepath.Join(ws, filepath.FromSlash(rel)))
	return err == nil
}

func TestAgentShellEnvScratch(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	user := e.seedUser(t, uniq("ws_env"))
	taskID := e.seedRuntimeTask(t, user, "running")
	task, err := e.svc.GetTask(context.Background(), taskID)
	require.NoError(t, err)
	ws := userWorkspace(usersDir, user)

	wd, env := e.svc.AgentShellEnv(context.Background(), task)
	require.Equal(t, "/mnt/workspace/.zeokeel/work/"+task.ConversationID.String(), wd)
	require.Contains(t, env, "WORK="+wd)
	require.Contains(t, env, "OUTPUTS=/mnt/workspace/outputs")
	require.Contains(t, env, "UPLOADS=/mnt/workspace/uploads")
	for _, rel := range []string{agentScratchRel(task.ConversationID), "outputs", "uploads"} {
		fi, err := os.Stat(filepath.Join(ws, filepath.FromSlash(rel)))
		require.NoError(t, err, rel)
		require.True(t, fi.IsDir())
	}
	// 草稿区不出现在"我的文件"里
	require.NoError(t, os.WriteFile(filepath.Join(ws, ".zeokeel", "work", task.ConversationID.String(), "tmp.py"), []byte("x"), 0o644))
	list := e.mustInvoke(t, principal(user), "platform.assistant.file.list", nil)
	require.Empty(t, fileItems(t, list))

	// 工作区不可用：不改工作目录（沙箱默认 /mnt/workspace）
	e.svc.SetRuntimeEngine(nil)
	wd, env = e.svc.AgentShellEnv(context.Background(), task)
	require.Empty(t, wd)
	require.Empty(t, env)
}

func presentFilesModel(t *testing.T, ws string, conv func() uuid.UUID, args string) *agentFakeModel {
	return &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			// 模型在草稿区（bash 当前目录）生成了文件
			writeWS(t, ws, agentScratchRel(conv())+"/月度汇总.xlsx", "表格")
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("p1", AgentToolPresentFiles, args)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("月度汇总已经做好了"), nil
		},
	}}
}

func TestAgentPresentFilesTool(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	model := &agentFakeModel{}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) { in.Goal = "做一份月度汇总" })
	ws := ftSetupWorkspace(t, e, task, map[string][]byte{"outputs/月度汇总.xlsx": []byte("旧的")})
	// 相对路径按草稿区解析（bash 当前目录），也接受 $WORK 绝对路径
	model.steps = presentFilesModel(t, ws, func() uuid.UUID { return task.ConversationID }, `{"paths":["月度汇总.xlsx"],"note":"本月汇总"}`).steps
	_, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)

	// 移动到 outputs/，同名自动改名，不覆盖员工已有文件
	require.False(t, wsExists(ws, agentScratchRel(task.ConversationID)+"/月度汇总.xlsx"), "移动而不是复制")
	got, err := os.ReadFile(filepath.Join(ws, "outputs", "月度汇总 (1).xlsx"))
	require.NoError(t, err)
	require.Equal(t, "表格", string(got))
	old, _ := os.ReadFile(filepath.Join(ws, "outputs", "月度汇总.xlsx"))
	require.Equal(t, "旧的", string(old))

	// 工具结果告诉模型最终路径
	res := agentHistoryJSON(t, model.request(t, 1).Messages[len(model.request(t, 1).Messages)-1])
	require.Contains(t, res, "/mnt/workspace/outputs/月度汇总 (1).xlsx")

	// files_presented 事件（对话里立即出现文件卡片）
	evs := agentEventsOfType(mustEvents(t, e, task.ID), TaskEventFilesPresented)
	require.Len(t, evs, 1)
	pl := mustEventPayload(t, evs[0])
	files := pl["files"].([]any)
	require.Len(t, files, 1)
	require.Equal(t, "outputs/月度汇总 (1).xlsx", files[0].(map[string]any)["path"])
	require.Equal(t, "本月汇总", pl["note"])

	// 审计
	require.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.assistant.file.present' AND args->>'taskId' = $1`, task.ID.String()))

	// 任务结束登记为交付物；"我的文件"里带 role
	reloaded, err := e.svc.GetTask(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, TaskDone, reloaded.State)
	var arts []TaskArtifact
	require.NoError(t, json.Unmarshal(reloaded.Artifacts, &arts))
	roles := map[string]string{}
	for _, a := range arts {
		roles[a.WorkspacePath] = a.Role
	}
	require.Equal(t, FileRoleDeliverable, roles["outputs/月度汇总 (1).xlsx"], "%v", roles)
	list := e.mustInvoke(t, principal(task.UserID), "platform.assistant.file.list", map[string]any{"taskId": task.ID.String()})
	found := false
	for _, it := range fileItems(t, list) {
		if it["path"] == "outputs/月度汇总 (1).xlsx" {
			found = true
			require.Equal(t, FileRoleDeliverable, it["role"])
		}
	}
	require.True(t, found)
}

func TestAgentPresentFilesErrors(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1},
				agentToolUseBlock("p1", AgentToolPresentFiles, `{"paths":["不存在.xlsx", ".home/.bashrc", "outputs/ok.md"]}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好了"), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{})
	ftSetupWorkspace(t, e, task, map[string][]byte{"outputs/ok.md": []byte("# ok"), ".home/.bashrc": []byte("x")})
	_, err := e.svc.RunTask(context.Background(), task.ID)
	require.NoError(t, err)
	res := agentHistoryJSON(t, model.request(t, 1).Messages[len(model.request(t, 1).Messages)-1])
	// 部分成功：成功的照常提交，失败的逐个说明原因
	require.Contains(t, res, "outputs/ok.md")
	require.Contains(t, res, "不存在")
	require.Contains(t, res, "隐藏目录")
}

func TestAgentArtifactRoles(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	usersDir := e.useTempWorkspaces(t)
	// 任务开始前员工已有的文件
	pre := func(ws string) {
		writeWS(t, ws, "uploads/报价单.xlsx", "v1")
		writeWS(t, ws, "notes.py", "print(1)")
	}
	model := &agentFakeModel{}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) { in.Goal = "整理报价" })
	ws := userWorkspace(usersDir, task.UserID)
	pre(ws)
	if workspaceChange(ws, "notes.py", time.Now().Add(time.Hour)) == "" {
		t.Skip("文件系统不提供创建时间")
	}
	time.Sleep(1100 * time.Millisecond)
	e.exec(t, `UPDATE platform.agent_task SET created_at = now() WHERE id = $1`, task.ID)
	model.steps = []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			// 模型（像用 bash 那样）在可见区乱写了中间文件，也改了员工的文件
			writeWS(t, ws, "sum.txt", "42")
			writeWS(t, ws, "tmp/清洗.py", "x")
			writeWS(t, ws, "uploads/报价单.xlsx", "v2")
			writeWS(t, ws, "notes.py", "print(2)")
			writeWS(t, ws, "分析报告.docx", "doc")
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1},
				agentToolUseBlock("w1", AgentToolWriteFile, `{"path":"outputs/月报.md","content":"# 月报"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("做完了"), nil
		},
	}
	_, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)

	reloaded, err := e.svc.GetTask(ctx, task.ID)
	require.NoError(t, err)
	var arts []TaskArtifact
	require.NoError(t, json.Unmarshal(reloaded.Artifacts, &arts))
	roles := map[string]string{}
	for _, a := range arts {
		roles[a.WorkspacePath] = a.Role
	}
	require.Equal(t, map[string]string{
		"outputs/月报.md":    FileRoleDeliverable,
		"分析报告.docx":        FileRoleDeliverable,
		"uploads/报价单.xlsx": FileRoleEdited,
		"notes.py":         FileRoleEdited,
		"sum.txt":          FileRoleProcess,
		"tmp/清洗.py":        FileRoleProcess,
	}, roles)
	// artifacts_registered 事件带 role（对话卡片据此折叠过程文件）
	evs := agentEventsOfType(mustEvents(t, e, task.ID), TaskEventArtifactsRegistered)
	require.Len(t, evs, 1)
	require.Contains(t, strings.ReplaceAll(string(evs[0].Payload), " ", ""), `"role":"process"`)

	pa := principal(task.UserID)
	// "我的文件"默认隐藏过程文件，告诉界面藏了几个
	list := e.mustInvoke(t, pa, "platform.assistant.file.list", nil)
	paths := itemPaths(fileItems(t, list))
	require.NotContains(t, paths, "sum.txt")
	require.NotContains(t, paths, "tmp/清洗.py")
	require.Contains(t, paths, "outputs/月报.md")
	require.Contains(t, paths, "notes.py")
	require.EqualValues(t, 2, list["hiddenCount"])
	// 显示全部：过程文件带 role=process
	all := e.mustInvoke(t, pa, "platform.assistant.file.list", map[string]any{"all": true})
	got := map[string]any{}
	for _, it := range fileItems(t, all) {
		got[it["path"].(string)] = it["role"]
	}
	require.Equal(t, FileRoleProcess, got["sum.txt"])
	require.Equal(t, FileRoleEdited, got["uploads/报价单.xlsx"])
	require.EqualValues(t, 0, all["hiddenCount"])
	// 本对话的文件（taskId）：同样只列交付与改动，另报过程文件数
	tl := e.mustInvoke(t, pa, "platform.assistant.file.list", map[string]any{"taskId": task.ID.String()})
	tp := itemPaths(fileItems(t, tl))
	require.NotContains(t, tp, "sum.txt")
	require.Contains(t, tp, "outputs/月报.md")
	require.EqualValues(t, 2, tl["hiddenCount"])
	tla := e.mustInvoke(t, pa, "platform.assistant.file.list", map[string]any{"taskId": task.ID.String(), "all": true})
	require.Contains(t, itemPaths(fileItems(t, tla)), "sum.txt")

	// 员工之后改过的过程文件：不再隐藏（当作员工自己的文件）
	time.Sleep(10 * time.Millisecond)
	writeWS(t, ws, "sum.txt", "员工改过")
	list = e.mustInvoke(t, pa, "platform.assistant.file.list", nil)
	require.Contains(t, itemPaths(fileItems(t, list)), "sum.txt")
	require.EqualValues(t, 1, list["hiddenCount"])
}

func TestConversationDeleteRemovesScratch(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	user := e.seedUser(t, uniq("ws_del"))
	conv := e.seedAgentConversation(t, user)
	ws := userWorkspace(usersDir, user)
	writeWS(t, ws, agentScratchRel(conv)+"/tmp.py", "x")
	writeWS(t, ws, "outputs/保留.md", "x")
	e.mustInvoke(t, principal(user), "platform.assistant.conversation.delete", map[string]any{"conversationId": conv.String()})
	require.False(t, wsExists(ws, agentScratchRel(conv)), "删除对话同步删除其草稿区")
	require.True(t, wsExists(ws, "outputs/保留.md"), "交付物保留")
}

func TestAgentAreaCleanupSchedule(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	eng := e.svc.runtimeEngine().(*fakeRuntimeEngine)
	eng.withSettings(func(s *RuntimeSettings) {
		s.ScratchRetention = 3 * 24 * time.Hour
		s.RunRetention = 10 * 24 * time.Hour
	})
	user := e.seedUser(t, uniq("ws_sweep"))
	ws := userWorkspace(usersDir, user)
	idle := e.seedAgentConversation(t, user)
	active := e.seedAgentConversation(t, user)
	old := time.Now().Add(-4 * 24 * time.Hour)
	e.exec(t, `UPDATE platform.assistant_conversation SET updated_at = $2 WHERE id = $1`, idle, old)
	gone := uuid.Must(uuid.NewV7()) // 对话已不存在
	for _, c := range []uuid.UUID{idle, active, gone} {
		writeWS(t, ws, agentScratchRel(c)+"/tmp.py", "x")
		setMtime(t, filepath.Join(ws, filepath.FromSlash(agentScratchRel(c)), "tmp.py"), old)
		setMtime(t, filepath.Join(ws, filepath.FromSlash(agentScratchRel(c))), old)
	}
	oldRun, newRun := uuid.New(), uuid.New()
	writeWS(t, ws, agentRunsRel(oldRun)+"/a.log", "x")
	writeWS(t, ws, agentRunsRel(newRun)+"/a.log", "x")
	runOld := time.Now().Add(-11 * 24 * time.Hour)
	setMtime(t, filepath.Join(ws, filepath.FromSlash(agentRunsRel(oldRun)), "a.log"), runOld)
	setMtime(t, filepath.Join(ws, filepath.FromSlash(agentRunsRel(oldRun))), runOld)

	res, err := e.svc.cleanupAgentAreas(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2, res.Scratch)
	require.Equal(t, 1, res.Runs)
	require.False(t, wsExists(ws, agentScratchRel(idle)))
	require.False(t, wsExists(ws, agentScratchRel(gone)))
	require.True(t, wsExists(ws, agentScratchRel(active)+"/tmp.py"))
	require.False(t, wsExists(ws, agentRunsRel(oldRun)))
	require.True(t, wsExists(ws, agentRunsRel(newRun)+"/a.log"))
}

func TestAgentWorkspaceLegacyMigration(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	usersDir := e.useTempWorkspaces(t)
	user := e.seedUser(t, uniq("ws_legacy"))
	ws := userWorkspace(usersDir, user)
	writeWS(t, ws, "old.md", "员工早就有的")
	time.Sleep(1100 * time.Millisecond)
	start := time.Now()
	exec := uuid.New().String()
	writeWS(t, ws, "outputs/"+exec+".log", "log")
	writeWS(t, ws, "outputs/web-abc.txt", "page")
	writeWS(t, ws, "outputs/月报.xlsx", "x")
	writeWS(t, ws, "tmp.py", "x")
	writeWS(t, ws, "old.md", "AI 改过")
	if workspaceChange(ws, "tmp.py", start) != "created" {
		t.Skip("文件系统不提供创建时间")
	}
	arts := `[{"kind":"file","name":"` + exec + `.log","bytes":3,"workspace_path":"outputs/` + exec + `.log"},` +
		`{"kind":"file","name":"月报.xlsx","bytes":1,"workspace_path":"outputs/月报.xlsx"},` +
		`{"kind":"file","name":"tmp.py","bytes":1,"workspace_path":"tmp.py"},` +
		`{"kind":"file","name":"old.md","bytes":1,"workspace_path":"old.md"}]`
	task := e.insertFileTask(t, user, "done", start.Add(-100*time.Millisecond), start.Add(time.Minute), arts)

	pa := principal(user)
	// 升级前：历史中间文件照常显示
	before := itemPaths(fileItems(t, e.mustInvoke(t, pa, "platform.assistant.file.list", nil)))
	require.Contains(t, before, "tmp.py")

	_, err := e.svc.cleanupAgentAreas(ctx)
	require.NoError(t, err)
	// 机器产物移到归档区
	require.False(t, wsExists(ws, "outputs/"+exec+".log"))
	require.True(t, wsExists(ws, agentLegacyRunsRel+"/"+exec+".log"))
	require.True(t, wsExists(ws, agentLegacyRunsRel+"/web-abc.txt"))
	require.True(t, wsExists(ws, "outputs/月报.xlsx"))
	require.True(t, wsExists(ws, "tmp.py"), "历史中间文件不自动移动")
	// 历史产物补上 role，日志项移出产物清单
	var raw []byte
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT artifacts FROM platform.agent_task WHERE id = $1`, task).Scan(&raw)
	})
	var got []TaskArtifact
	require.NoError(t, json.Unmarshal(raw, &got))
	roles := map[string]string{}
	for _, a := range got {
		roles[a.WorkspacePath] = a.Role
	}
	require.Equal(t, map[string]string{"outputs/月报.xlsx": FileRoleDeliverable, "tmp.py": FileRoleProcess, "old.md": FileRoleEdited}, roles)
	// "我的文件"：历史过程文件默认收起，并给一次性整理提示
	list := e.mustInvoke(t, pa, "platform.assistant.file.list", nil)
	require.NotContains(t, itemPaths(fileItems(t, list)), "tmp.py")
	require.EqualValues(t, 1, list["legacyHiddenCount"])
	require.EqualValues(t, 1, list["hiddenCount"])
	require.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.assistant.file.migrate' AND args->>'userId' = $1 AND (result_summary->>'moved')::int = 2 AND (result_summary->>'legacyProcess')::int = 1`, user.String()))

	// 幂等：再跑不重复
	writeWS(t, ws, "outputs/web-new.txt", "后来员工自己放的同名模式文件")
	_, err = e.svc.cleanupAgentAreas(ctx)
	require.NoError(t, err)
	require.True(t, wsExists(ws, "outputs/web-new.txt"), "每个工作区只整理一次")
}

func TestAssistantFilePreviewRunsPath(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	e.useAssistantFiles(t, nil, nil, 1<<20)
	user := e.seedUser(t, uniq("ws_runs"))
	ws := userWorkspace(usersDir, user)
	run := uuid.New()
	writeWS(t, ws, agentRunsRel(run)+"/x.log", "完整输出第一行\n")
	writeWS(t, ws, agentScratchRel(run)+"/x.py", "x")
	pa := principal(user)
	// "查看完整输出"：归档区可按显式路径预览（只读、仅本人）
	pv := e.mustInvoke(t, pa, "platform.assistant.file.preview", map[string]any{"path": agentRunsRel(run) + "/x.log"})
	require.True(t, strings.Contains(mustJSONString(t, pv), "完整输出第一行"), "%v", pv)
	// 完整输出也可以下载
	dl := e.mustInvoke(t, pa, "platform.assistant.file.download", map[string]any{"path": agentRunsRel(run) + "/x.log"})
	require.Equal(t, "x.log", dl["name"])
	rec := httptest.NewRecorder()
	e.svc.AgentFilesHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, dl["url"].(string), nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "完整输出第一行")
	// 草稿区与其他隐藏目录仍不开放
	_, err := e.invoke(t, pa, "platform.assistant.file.preview", map[string]any{"path": agentScratchRel(run) + "/x.py"})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, pa, "platform.assistant.file.download", map[string]any{"path": agentScratchRel(run) + "/x.py"})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, pa, "platform.assistant.file.preview", map[string]any{"path": ".zeokeel/runs/../work/x"})
	require.Error(t, err)
	// 别人看不到
	other := e.seedUser(t, uniq("ws_runs_o"))
	_, err = e.invoke(t, principal(other), "platform.assistant.file.preview", map[string]any{"path": agentRunsRel(run) + "/x.log"})
	require.Error(t, err)
}

func mustJSONString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}
