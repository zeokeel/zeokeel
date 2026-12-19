package platform

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 个人助理工作区文件 platform.assistant.file.*（workbench 契约）集成测试：本人校验、降级、按任务过滤、幂等与审计。

// useTempWorkspaces 把 fake 运行时引擎的 UsersDir 指到临时目录（真实文件系统），返回 UsersDir。
func (e *testEnv) useTempWorkspaces(t *testing.T) string {
	t.Helper()
	eng, ok := e.svc.runtimeEngine().(*fakeRuntimeEngine)
	if !ok {
		t.Fatal("测试环境未注入 fake 运行时引擎")
	}
	dir := filepath.Join(t.TempDir(), "users")
	eng.withSettings(func(s *RuntimeSettings) { s.UsersDir = dir })
	return dir
}

func userWorkspace(usersDir string, u uuid.UUID) string {
	return filepath.Join(usersDir, u.String(), "workspace")
}

// insertFileTask 直接插入一个任务（带 personal 会话），返回任务 ID。
func (e *testEnv) insertFileTask(t *testing.T, user uuid.UUID, state string, created, updated time.Time, artifacts string) uuid.UUID {
	t.Helper()
	conv, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	e.exec(t, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at, kind)
VALUES ($1, NULL, $2, '文件测试', 0, $3, $3, 'personal')`, conv, user, created)
	var arts any
	if artifacts != "" {
		arts = artifacts
	}
	e.exec(t, `INSERT INTO platform.agent_task
(id, conversation_id, user_id, goal, origin, source, allowed_caps, budget, state, session_id, created_at, updated_at, artifacts)
VALUES ($1, $2, $3, '文件测试', 'user_directive', '["console_input"]'::jsonb, '[]'::jsonb, '{}'::jsonb, $4, $5, $6, $7, $8::jsonb)`,
		id, conv, user, state, uuid.Must(uuid.NewV7()), created, updated, arts)
	return id
}

func fileItems(t *testing.T, res map[string]any) []map[string]any {
	t.Helper()
	raw, _ := res["items"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		out = append(out, r.(map[string]any))
	}
	return out
}

func itemPaths(items []map[string]any) []string {
	var p []string
	for _, it := range items {
		p = append(p, it["path"].(string))
	}
	return p
}

func TestAssistantFileSpecs(t *testing.T) {
	e := newTestEnv(t)
	for _, id := range []string{"platform.assistant.file.list", "platform.assistant.file.get", "platform.assistant.file.upload", "platform.assistant.file.delete"} {
		sp, ok := e.svc.Spec(id)
		if !ok {
			t.Fatalf("Specs() 缺少 %s", id)
		}
		if sp.Tier != contract.TierHidden || !sp.Expose.UI || sp.Expose.MCP {
			t.Errorf("%s 应仅界面：tier=%s expose=%+v", id, sp.Tier, sp.Expose)
		}
		if RequirementFor(id) != RequireLoggedIn {
			t.Errorf("%s 授权要求 = %v", id, RequirementFor(id))
		}
		if err := sp.Authorize(context.Background(), &contract.Principal{UserID: uuid.New(), Channel: contract.ChannelAPI}, nil); contract.AsError(err) == nil || contract.AsError(err).Code != contract.CodeNotFound {
			t.Errorf("%s 非界面通道应 not_found：%v", id, err)
		}
	}
	up, _ := e.svc.Spec("platform.assistant.file.upload")
	del, _ := e.svc.Spec("platform.assistant.file.delete")
	if up.Risk != contract.RiskLow || !up.Idempotent || del.Risk != contract.RiskMedium || !del.Annotations.Destructive {
		t.Fatalf("upload risk=%s / delete risk=%s destructive=%v", up.Risk, del.Risk, del.Annotations.Destructive)
	}
}

func TestAssistantFileWorkspaceFlow(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	alice, bob := e.seedUser(t, uniq("file_alice")), e.seedUser(t, uniq("file_bob"))
	pa, pb := principal(alice), principal(bob)
	ctx := context.Background()

	// 工作区目录尚不存在：可用但为空
	res := e.mustInvoke(t, pa, "platform.assistant.file.list", nil)
	if ws := res["workspace"].(map[string]any); ws["available"] != true || ws["reason"] != nil {
		t.Fatalf("workspace = %v", ws)
	}
	if len(fileItems(t, res)) != 0 || res["truncated"] != false {
		t.Fatalf("空工作区 = %v", res)
	}

	// 上传（幂等键重放不重复写文件）
	spec, _ := e.svc.Spec("platform.assistant.file.upload")
	content := []byte("报价内容")
	args := map[string]any{"name": "报价单.xlsx", "contentBase64": base64.StdEncoding.EncodeToString(content)}
	r, err := spec.Handler(ctx, call(pa, spec.ID, args, "up-1"))
	if err != nil {
		t.Fatal(err)
	}
	item := mustJSON(t, r.Value)
	if item["path"] != "uploads/报价单.xlsx" || item["source"] != "workspace" || item["bytes"].(float64) != float64(len(content)) {
		t.Fatalf("上传结果 = %v", item)
	}
	r2, err := spec.Handler(ctx, call(pa, spec.ID, args, "up-1"))
	if err != nil || !r2.Replayed {
		t.Fatalf("幂等重放 = %+v %v", r2, err)
	}
	// 再次上传同名（新幂等键）：不覆盖
	item2 := e.mustInvoke(t, pa, "platform.assistant.file.upload", args)
	if item2["path"] != "uploads/报价单 (1).xlsx" {
		t.Fatalf("同名上传 = %v", item2)
	}
	entries, _ := os.ReadDir(filepath.Join(userWorkspace(usersDir, alice), "uploads"))
	if len(entries) != 2 {
		t.Fatalf("uploads 文件数 = %d，want 2（重放不得重复写）", len(entries))
	}
	if fi, err := os.Stat(userWorkspace(usersDir, alice)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("workspace 权限 = %v %v", fi, err)
	}
	// 审计只记 {path, bytes}，不记内容
	var auditArgs []byte
	personalChatScan(t, e, `SELECT args FROM platform.audit WHERE capability_id = 'platform.assistant.file.upload' AND user_id = $1 ORDER BY at, id LIMIT 1`,
		[]any{alice}, &auditArgs)
	var am map[string]any
	_ = json.Unmarshal(auditArgs, &am)
	if am["path"] != "uploads/报价单.xlsx" || am["bytes"] == nil || len(am) != 2 {
		t.Fatalf("审计参数 = %s，want 只有 path 与 bytes", auditArgs)
	}

	// 上传校验：超过 2 MiB、非法 Base64、非法文件名
	big := base64.StdEncoding.EncodeToString(make([]byte, workspaceUploadMaxBytes+1))
	_, err = e.invoke(t, pa, "platform.assistant.file.upload", map[string]any{"name": "big.bin", "contentBase64": big})
	if ce := asErr(t, err); ce.Code != contract.CodeValidationFailed && ce.Code != contract.CodeInvalidInput {
		t.Fatalf("超限上传 = %v", ce)
	}
	_, err = e.invoke(t, pa, "platform.assistant.file.upload", map[string]any{"name": "a.txt", "contentBase64": "@@@"})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, pa, "platform.assistant.file.upload", map[string]any{"name": "../a.txt", "contentBase64": "YQ=="})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, pa, "platform.assistant.file.upload", map[string]any{"name": "a.txt", "contentBase64": "YQ==", "dir": "../../" + bob.String()})
	wantCode(t, err, contract.CodeValidationFailed)

	// list 与 get
	wsDir := userWorkspace(usersDir, alice)
	if err := os.WriteFile(filepath.Join(wsDir, ".env"), []byte("SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	res = e.mustInvoke(t, pa, "platform.assistant.file.list", map[string]any{})
	if paths := itemPaths(fileItems(t, res)); len(paths) != 2 || strings.Contains(strings.Join(paths, ","), ".env") {
		t.Fatalf("列出 = %v", paths)
	}
	got := e.mustInvoke(t, pa, "platform.assistant.file.get", map[string]any{"path": "uploads/报价单.xlsx"})
	if dec, _ := base64.StdEncoding.DecodeString(got["contentBase64"].(string)); string(dec) != string(content) || got["name"] != "报价单.xlsx" {
		t.Fatalf("get = %v", got)
	}
	_, err = e.invoke(t, pa, "platform.assistant.file.get", map[string]any{"path": ".env"})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, pa, "platform.assistant.file.get", map[string]any{"path": "../" + bob.String() + "/workspace/x"})
	wantCode(t, err, contract.CodeValidationFailed)
	// > 20 MiB（稀疏文件）
	f, _ := os.Create(filepath.Join(wsDir, "huge.bin"))
	_ = f.Truncate(workspaceDownloadMaxBytes + 1)
	_ = f.Close()
	_, err = e.invoke(t, pa, "platform.assistant.file.get", map[string]any{"path": "huge.bin"})
	if ce := asErr(t, err); ce.Code != contract.CodeValidationFailed || ce.Message != "文件超过 20 MB，暂不支持在线下载" {
		t.Fatalf("超大文件 = %v", ce)
	}

	// 本人校验：bob 看不到也读不到 alice 的文件
	res = e.mustInvoke(t, pb, "platform.assistant.file.list", nil)
	if len(fileItems(t, res)) != 0 {
		t.Fatalf("bob 不应看到 alice 的文件：%v", res)
	}
	_, err = e.invoke(t, pb, "platform.assistant.file.get", map[string]any{"path": "uploads/报价单.xlsx"})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, pb, "platform.assistant.file.delete", map[string]any{"path": "uploads/报价单.xlsx"})
	wantCode(t, err, contract.CodeNotFound)

	// delete
	d := e.mustInvoke(t, pa, "platform.assistant.file.delete", map[string]any{"path": "uploads/报价单 (1).xlsx"})
	if d["deleted"] != true || d["path"] != "uploads/报价单 (1).xlsx" {
		t.Fatalf("delete = %v", d)
	}
	_, err = e.invoke(t, pa, "platform.assistant.file.get", map[string]any{"path": "uploads/报价单 (1).xlsx"})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, pa, "platform.assistant.file.delete", map[string]any{"path": "uploads"})
	wantCode(t, err, contract.CodeNotFound)
	if _, err := os.Stat(filepath.Join(wsDir, "uploads", "报价单.xlsx")); err != nil {
		t.Fatal("其他文件不应被删除")
	}
}

func TestAssistantFileListByTask(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	alice, bob := e.seedUser(t, uniq("file_task_a")), e.seedUser(t, uniq("file_task_b"))
	pa := principal(alice)
	ws := userWorkspace(usersDir, alice)
	created := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Second)
	updated := created.Add(30 * time.Minute)
	write := func(rel string, mod time.Time) {
		p := filepath.Join(ws, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(rel), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	write("artifacts/合同汇总.xlsx", created.Add(-time.Hour)) // 产物：时间窗外也要列出
	write("during.md", created.Add(10*time.Minute))       // 时间窗内
	write("grace.md", updated.Add(5*time.Second))         // 终态 updatedAt+10s 宽限内
	write("before.md", created.Add(-time.Minute))         // 时间窗外
	write("after.md", updated.Add(time.Minute))           // 时间窗外
	arts := `[{"kind":"file","name":"合同汇总.xlsx","bytes":20,"sha256":"x","workspace_path":"artifacts/合同汇总.xlsx"},
{"kind":"file","name":"during.md","bytes":9,"sha256":"y","workspace_path":"during.md"},
{"kind":"file","name":"报表.pdf","bytes":100,"sha256":"z","app_key":"crm","file_id":"f-1"}]`
	task := e.insertFileTask(t, alice, "done", created, updated, arts)

	res := e.mustInvoke(t, pa, "platform.assistant.file.list", map[string]any{"taskId": task.String()})
	items := fileItems(t, res)
	byPath := map[string]map[string]any{}
	for _, it := range items {
		if it["taskId"] != task.String() {
			t.Fatalf("item.taskId = %v", it["taskId"])
		}
		if _, dup := byPath[it["path"].(string)]; dup {
			t.Fatalf("按 path 去重失败：%v", itemPaths(items))
		}
		byPath[it["path"].(string)] = it
	}
	for _, p := range []string{"artifacts/合同汇总.xlsx", "during.md", "grace.md", "报表.pdf"} {
		if byPath[p] == nil {
			t.Fatalf("缺少 %s：%v", p, itemPaths(items))
		}
	}
	for _, p := range []string{"before.md", "after.md"} {
		if byPath[p] != nil {
			t.Fatalf("不应包含时间窗外的 %s：%v", p, itemPaths(items))
		}
	}
	if byPath["artifacts/合同汇总.xlsx"]["source"] != "workspace" {
		t.Fatalf("工作区产物 source = %v", byPath["artifacts/合同汇总.xlsx"])
	}
	appItem := byPath["报表.pdf"]
	if appItem["source"] != "artifact" || appItem["appFile"].(map[string]any)["app"] != "crm" || appItem["appFile"].(map[string]any)["fileId"] != "f-1" {
		t.Fatalf("应用文件产物 = %v", appItem)
	}

	// 非终态任务：时间窗到现在
	running := e.insertFileTask(t, alice, "running", created, created, "")
	res = e.mustInvoke(t, pa, "platform.assistant.file.list", map[string]any{"taskId": running.String()})
	if p := itemPaths(fileItems(t, res)); !strings.Contains(strings.Join(p, ","), "after.md") || strings.Contains(strings.Join(p, ","), "before.md") {
		t.Fatalf("运行中任务的文件 = %v", p)
	}

	// 他人任务与不存在任务：not_found
	bobTask := e.insertFileTask(t, bob, "done", created, updated, arts)
	for _, id := range []uuid.UUID{bobTask, uuid.New()} {
		_, err := e.invoke(t, pa, "platform.assistant.file.list", map[string]any{"taskId": id.String()})
		wantCode(t, err, contract.CodeNotFound)
	}

	// limit 截断
	res = e.mustInvoke(t, pa, "platform.assistant.file.list", map[string]any{"limit": 2})
	if len(fileItems(t, res)) != 2 || res["truncated"] != true {
		t.Fatalf("limit=2 = %v", res)
	}
}

func TestAssistantFileDegraded(t *testing.T) {
	e := newTestEnv(t)
	alice, bob := e.seedUser(t, uniq("file_deg_a")), e.seedUser(t, uniq("file_deg_b"))
	pa := principal(alice)
	now := time.Now().UTC()
	task := e.insertFileTask(t, alice, "done", now.Add(-time.Hour), now.Add(-30*time.Minute),
		`[{"kind":"file","name":"合同汇总.xlsx","bytes":20,"workspace_path":"artifacts/合同汇总.xlsx"},{"kind":"file","name":"报表.pdf","bytes":100,"app_key":"crm","file_id":"f-9"}]`)
	e.insertFileTask(t, bob, "done", now.Add(-time.Hour), now, `[{"kind":"file","name":"bob.xlsx","bytes":1}]`)

	check := func(name string) {
		t.Helper()
		res := e.mustInvoke(t, pa, "platform.assistant.file.list", nil)
		ws := res["workspace"].(map[string]any)
		if ws["available"] != false || ws["reason"] != "runtime_disabled" {
			t.Fatalf("%s: workspace = %v", name, ws)
		}
		items := fileItems(t, res)
		if len(items) != 2 {
			t.Fatalf("%s: 只应列出本人任务产物：%v", name, itemPaths(items))
		}
		for _, it := range items {
			if it["source"] != "artifact" || it["taskId"] != task.String() || it["previewable"] != false {
				t.Fatalf("%s: item = %v", name, it)
			}
		}
		res = e.mustInvoke(t, pa, "platform.assistant.file.list", map[string]any{"taskId": task.String()})
		if len(fileItems(t, res)) != 2 {
			t.Fatalf("%s: 按任务列出产物 = %v", name, res)
		}
		for id, msg := range map[string]string{
			"platform.assistant.file.get":    "助理电脑未启用，暂时无法读取工作区文件",
			"platform.assistant.file.upload": "助理电脑未启用，暂时无法上传文件",
			"platform.assistant.file.delete": "助理电脑未启用，暂时无法删除工作区文件",
		} {
			args := map[string]any{"path": "a.txt"}
			if id == "platform.assistant.file.upload" {
				args = map[string]any{"name": "a.txt", "contentBase64": "YQ=="}
			}
			_, err := e.invoke(t, pa, id, args)
			if ce := asErr(t, err); ce.Code != contract.CodeUnavailable || ce.Message != msg {
				t.Fatalf("%s: %s = %v", name, id, ce)
			}
		}
	}
	// Enabled=false
	e.svc.runtimeEngine().(*fakeRuntimeEngine).setEnabled(false, "doctor 未通过")
	check("Enabled=false")
	// 未注入引擎
	e.svc.SetRuntimeEngine(nil)
	check("无引擎")
}

// seedAssistantFileExamples 为契约测试准备 platform.assistant.file.* 示例：把 fake 引擎的 UsersDir 指到临时目录，
// 在示例用户（exAdminUser）的工作区放入 get / delete 示例文件。由 contract_integration_test.go 的 seedExamples 调用。
func (e *testEnv) seedAssistantFileExamples(t *testing.T) {
	t.Helper()
	usersDir := e.useTempWorkspaces(t)
	ws := userWorkspace(usersDir, uuid.MustParse(exAdminUser))
	// 第五轮（ADR-299～301）：下载 / 打包 / 保存到记录示例需要签名器、导入器与记录能力（假实现）
	e.useAssistantFiles(t, &fakeAttachmentImporter{}, &fakeRecordInvoker{
		record: map[string]any{"id": "0193a5c0-0000-7000-8000-0000000c0001", "row_version": 7, "name": "华东精密采购合同"},
	}, 0)
	for rel, body := range map[string]string{assistantFileExampleGet: "# 示例报告\n", assistantFileExampleDelete: "待删除",
		"reports/合同.pdf": "%PDF-1.7 示例", assistantFileExampleRename: "# 周报\n", assistantFileExampleMove: "待整理"} {
		p := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e.seedAssistantFileR6Examples(t, ws) // 第六轮：历史版本示例（agent_files_r6_integration_test.go）
}
