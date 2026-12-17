package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 我的技能（ADR-335～338）集成测试：本人归属、团队技能本人开关、可用集合、提升、草稿、运行时注入与成功记录。

func (e *testEnv) mineCall(t *testing.T, p *contract.Principal, id string, args any) map[string]any {
	t.Helper()
	res, err := e.invokeSpec(t, e.svc.skillMineSpecs(), p, id, args)
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	return mustJSON(t, res.Value)
}

func (e *testEnv) mineErr(t *testing.T, p *contract.Principal, id string, args any, code contract.Code) *contract.Error {
	t.Helper()
	_, err := e.invokeSpec(t, e.svc.skillMineSpecs(), p, id, args)
	wantCode(t, err, code)
	return err.(*contract.Error)
}

func mineItems(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	raw, _ := out["items"].([]any)
	items := make([]map[string]any, 0, len(raw))
	for _, it := range raw {
		items = append(items, it.(map[string]any))
	}
	return items
}

func findMine(items []map[string]any, id string) map[string]any {
	for _, it := range items {
		if it["id"] == id {
			return it
		}
	}
	return nil
}

func TestSkillMineCRUDAndOwnership(t *testing.T) {
	e := newTestEnv(t)
	alice := principal(e.seedUser(t, uniq("alice")))
	bob := principal(e.seedUser(t, uniq("bob")))

	// 空态
	if items := mineItems(t, e.mineCall(t, alice, "platform.skill.mine.list", map[string]any{})); len(items) != 0 {
		t.Fatalf("新员工应没有技能: %v", items)
	}
	out := e.mineCall(t, alice, "platform.skill.mine.save", map[string]any{
		"title": "月度报销汇总", "description": "整理报销", "when": "每月初整理上月报销",
		"instructions": "金额对不上先停下来",
		"steps":        []map[string]any{{"title": "导出上月报销单"}, {"title": "把汇总表发给财务", "gate": "confirm"}},
		"inputs":       []map[string]any{{"name": "月份", "required": true}},
		"outputs":      []map[string]any{{"kind": "file", "description": "汇总表"}},
		"files":        []map[string]any{{"name": "sum.py", "content": "print(1)\n"}},
		"notes":        []map[string]any{{"text": "导出前先刷新报表", "verified": "2026-11"}},
	})
	id, _ := out["id"].(string)
	if id == "" || out["source"] != "mine" || out["status"] != "enabled" || out["title"] != "月度报销汇总" || out["stale"] != false {
		t.Fatalf("save = %v", out)
	}
	if steps := out["steps"].([]any); len(steps) != 2 || steps[0].(map[string]any)["gate"] != "auto" || steps[1].(map[string]any)["gate"] != "confirm" {
		t.Fatalf("steps = %v", out["steps"])
	}
	if len(out["files"].([]any)) != 1 || len(out["notes"].([]any)) != 1 || out["instructions"] != "金额对不上先停下来" {
		t.Fatalf("files/notes/instructions = %v", out)
	}
	// 内部名由平台生成，定义同构（personal- 前缀，YAML 可被平台解析）
	var name, spec, level string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT name, spec #>> '{}', scope_level FROM platform.skill WHERE id = $1`, id).Scan(&name, &spec, &level)
	})
	if !strings.HasPrefix(name, personalSkillNamePrefix) || level != "personal" {
		t.Fatalf("name=%s level=%s", name, level)
	}
	if ps, cerr := parseAndValidateSkill(e.env.APIGroup, name, spec); cerr != nil || len(ps.Capabilities) != 1 || ps.Capabilities[0] != SkillStepConfirmCap {
		t.Fatalf("生成的定义 = %v %+v", cerr, ps)
	}

	// 列表：本人可见；他人不可见、不可读、不可改
	items := mineItems(t, e.mineCall(t, alice, "platform.skill.mine.list", map[string]any{}))
	if it := findMine(items, id); it == nil || it["fileCount"] != float64(1) || it["stepCount"] != float64(2) || it["noteCount"] != float64(1) {
		t.Fatalf("list = %v", items)
	}
	// 技能标识（输入框 / 引用技能用；界面不显示）
	if n, _ := findMine(items, id)["name"].(string); !strings.HasPrefix(n, "personal-") {
		t.Fatalf("个人技能应带平台生成的标识: %v", findMine(items, id)["name"])
	}
	if items := mineItems(t, e.mineCall(t, bob, "platform.skill.mine.list", map[string]any{})); findMine(items, id) != nil {
		t.Fatal("他人不应看到")
	}
	e.mineErr(t, bob, "platform.skill.mine.get", map[string]any{"id": id}, contract.CodeNotFound)
	e.mineErr(t, bob, "platform.skill.mine.save", map[string]any{"id": id, "title": "x", "when": "y", "instructions": "z"}, contract.CodeNotFound)
	e.mineErr(t, bob, "platform.skill.mine.set_status", map[string]any{"id": id, "status": "disabled"}, contract.CodeNotFound)
	e.mineErr(t, bob, "platform.skill.mine.delete", map[string]any{"id": id}, contract.CodeNotFound)
	e.mineErr(t, bob, "platform.skill.mine.share", map[string]any{"id": id}, contract.CodeNotFound)

	// 修改：原地更新、版本 +1、未给 status 时保持原状态
	e.mineCall(t, alice, "platform.skill.mine.set_status", map[string]any{"id": id, "status": "trial"})
	upd := e.mineCall(t, alice, "platform.skill.mine.save", map[string]any{"id": id, "title": "月度报销汇总 v2", "when": "每月初", "instructions": "新的说明"})
	if upd["status"] != "trial" || upd["title"] != "月度报销汇总 v2" || len(upd["files"].([]any)) != 0 {
		t.Fatalf("update = %v", upd)
	}
	if n := e.count(t, `SELECT version FROM platform.skill WHERE id = $1`, id); n != 2 {
		t.Fatalf("version = %d", n)
	}
	// 校验失败
	e.mineErr(t, alice, "platform.skill.mine.save", map[string]any{"title": "x", "when": "y"}, contract.CodeValidationFailed)
	e.mineErr(t, alice, "platform.skill.mine.set_status", map[string]any{"id": id, "status": "paused"}, contract.CodeInvalidInput)

	// 申请分享 / 撤回
	if sh := e.mineCall(t, alice, "platform.skill.mine.share", map[string]any{"id": id}); sh["shareRequested"] != true {
		t.Fatalf("share = %v", sh)
	}
	if sh := e.mineCall(t, alice, "platform.skill.mine.share", map[string]any{"id": id, "cancel": true}); sh["shareRequested"] != false {
		t.Fatalf("cancel = %v", sh)
	}

	// 管理接口隔离：admin 的 skill.list 不含个人技能；未申请分享时 get 不可读；不能启停 / 分发 / 删除
	adminList := e.mustSkillCall(t, e.admin, "platform.skill.list", map[string]any{})
	for _, it := range adminList["items"].([]any) {
		if it.(map[string]any)["id"] == id {
			t.Fatal("管理员列表不应包含个人技能")
		}
	}
	e.skillWantErr(t, e.admin, "platform.skill.get", map[string]any{"id": id}, contract.CodeNotFound)
	e.skillWantErr(t, e.admin, "platform.skill.disable", map[string]any{"id": id}, contract.CodeNotFound)
	e.skillWantErr(t, e.admin, "platform.skill.delete", map[string]any{"id": id}, contract.CodeNotFound)
	e.skillWantErr(t, e.admin, "platform.skill.grant", map[string]any{"skillId": id, "subjectType": "user", "subjectId": bob.UserID.String()}, contract.CodeNotFound)
	e.mineCall(t, alice, "platform.skill.mine.share", map[string]any{"id": id})
	if got := e.mustSkillCall(t, e.admin, "platform.skill.get", map[string]any{"id": id}); got["id"] != id {
		t.Fatalf("已申请分享的个人技能管理员应可预览: %v", got)
	}
	// 管理员不能新建 personal- 前缀的技能
	pn := "personal-" + strings.ReplaceAll(uniq("x"), "_", "")
	e.skillWantErr(t, e.admin, "platform.skill.create", map[string]any{"name": pn, "spec": e.skillYAML(pn, "x")}, contract.CodeValidationFailed)

	// 删除
	if d := e.mineCall(t, alice, "platform.skill.mine.delete", map[string]any{"id": id}); d["deleted"] != true {
		t.Fatalf("delete = %v", d)
	}
	e.mineErr(t, alice, "platform.skill.mine.get", map[string]any{"id": id}, contract.CodeNotFound)
}

func TestSkillMineLimit(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("limit"))
	now := time.Now()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		for i := 0; i < personalSkillMaxPerUser; i++ {
			n := fmt.Sprintf("personal-%012x", uint64(now.UnixNano())+uint64(i))
			if _, err := tx.Exec(ctx, `INSERT INTO platform.skill (id, name, version, scope_level, owner_user_id, spec, enabled, created_by, created_at, updated_at)
VALUES ($1, $2, 1, 'personal', $3, to_jsonb('x'::text), false, $3, $4, $4)`, uuid.Must(uuid.NewV7()), n, u, now); err != nil {
				return err
			}
		}
		return nil
	})
	e.mineErr(t, principal(u), "platform.skill.mine.save", map[string]any{"title": "x", "when": "y", "instructions": "z"}, contract.CodeConflict)
}

func TestSkillMineTeamSkillToggleAndUsable(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("team"))
	other := e.seedUser(t, uniq("other"))
	p := principal(u)
	teamName := uniq("team-skill")
	teamID := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": teamName, "spec": e.skillYAML(teamName, "合同审核")})["id"].(string)
	e.mustSkillCall(t, e.admin, "platform.skill.grant", map[string]any{"skillId": teamID, "subjectType": "user", "subjectId": u.String()})
	mine := e.mineCall(t, p, "platform.skill.mine.save", map[string]any{"title": "我的周报", "when": "写周报", "instructions": "汇总本周事项"})["id"].(string)
	e.mineCall(t, principal(other), "platform.skill.mine.save", map[string]any{"title": "别人的", "when": "x", "instructions": "y"})

	items := mineItems(t, e.mineCall(t, p, "platform.skill.mine.list", map[string]any{}))
	if len(items) != 2 || items[0]["source"] != "mine" || items[1]["source"] != "team" || items[1]["status"] != "enabled" {
		t.Fatalf("list = %v", items)
	}
	team := e.mineCall(t, p, "platform.skill.mine.get", map[string]any{"id": teamID})
	if team["instructions"] != "" || len(team["capabilities"].([]any)) != 3 || len(team["files"].([]any)) != 0 {
		t.Fatalf("团队技能详情 = %v", team)
	}
	idx, err := e.svc.SkillsForUser(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx) != 2 || !idx[0].Personal || idx[0].Title != "我的周报" || idx[1].Name != teamName || idx[1].Personal {
		t.Fatalf("可用索引（个人在前，他人的不含）= %+v", idx)
	}
	// 本人关闭团队技能：只影响本人
	e.mineErr(t, p, "platform.skill.mine.set_status", map[string]any{"id": teamID, "status": "trial"}, contract.CodeValidationFailed)
	if got := e.mineCall(t, p, "platform.skill.mine.set_status", map[string]any{"id": teamID, "status": "disabled"}); got["status"] != "disabled" {
		t.Fatalf("set_status = %v", got)
	}
	idx, _ = e.svc.SkillsForUser(ctx, u)
	if len(idx) != 1 || idx[0].Name == teamName {
		t.Fatalf("关闭后不应可用: %+v", idx)
	}
	if _, err := e.svc.SkillForUser(ctx, u, teamName); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("关闭后 SkillForUser 应 not_found: %v", err)
	}
	e.mineErr(t, p, "platform.skill.mine.delete", map[string]any{"id": teamID}, contract.CodeValidationFailed)
	e.mineErr(t, p, "platform.skill.mine.share", map[string]any{"id": teamID}, contract.CodeValidationFailed)
	e.mineCall(t, p, "platform.skill.mine.set_status", map[string]any{"id": teamID, "status": "enabled"})
	// 停用个人技能：不可用；试用中：可用并标注
	e.mineCall(t, p, "platform.skill.mine.set_status", map[string]any{"id": mine, "status": "disabled"})
	idx, _ = e.svc.SkillsForUser(ctx, u)
	if len(idx) != 1 || idx[0].Name != teamName {
		t.Fatalf("停用的个人技能不应可用: %+v", idx)
	}
	e.mineCall(t, p, "platform.skill.mine.set_status", map[string]any{"id": mine, "status": "trial"})
	idx, _ = e.svc.SkillsForUser(ctx, u)
	if len(idx) != 2 || !idx[0].Trial {
		t.Fatalf("试用中应可用并标注: %+v", idx)
	}
	// 他人的个人技能不能被加载
	var otherName string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT name FROM platform.skill WHERE owner_user_id = $1`, other).Scan(&otherName)
	})
	if _, err := e.svc.SkillForUser(ctx, u, otherName); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("他人的个人技能应 not_found: %v", err)
	}
}

func TestSkillMineStaleAndLastSuccess(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	u := e.seedUser(t, uniq("stale"))
	p := principal(u)
	id := e.mineCall(t, p, "platform.skill.mine.save", map[string]any{"title": "旧技能", "when": "x", "instructions": "y"})["id"].(string)
	e.exec(t, `UPDATE platform.skill SET created_at = $2 WHERE id = $1`, id, now.Add(-100*24*time.Hour))
	it := findMine(mineItems(t, e.mineCall(t, p, "platform.skill.mine.list", map[string]any{})), id)
	if it["stale"] != true || it["lastSuccessAt"] != nil {
		t.Fatalf("从未使用且创建超过 90 天应提示: %v", it)
	}
	var name string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT name FROM platform.skill WHERE id = $1`, id).Scan(&name)
	})
	used, _ := json.Marshal(map[string]any{"skills": []map[string]any{{"name": name, "version": 1, "loadedAtTurn": 1}}})
	e.svc.recordSkillSuccess(context.Background(), &Task{ID: uuid.Must(uuid.NewV7()), UserID: u, Used: used})
	it = findMine(mineItems(t, e.mineCall(t, p, "platform.skill.mine.list", map[string]any{})), id)
	if it["stale"] != false || it["lastSuccessAt"] == nil {
		t.Fatalf("成功使用后不再提示: %v", it)
	}
	// 停用的不提示
	e.exec(t, `UPDATE platform.skill_user_pref SET last_success_at = $3 WHERE user_id = $1 AND skill_name = $2`, u, name, now.Add(-200*24*time.Hour))
	e.mineCall(t, p, "platform.skill.mine.set_status", map[string]any{"id": id, "status": "disabled"})
	if it = findMine(mineItems(t, e.mineCall(t, p, "platform.skill.mine.list", map[string]any{})), id); it["stale"] != false {
		t.Fatalf("停用的不提示: %v", it)
	}
}

func TestSkillPromoteAndOverview(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("promo"))
	p := principal(u)
	before := e.mustCallOverview(t)
	id := e.mineCall(t, p, "platform.skill.mine.save", map[string]any{"title": "报销汇总", "when": "每月初", "instructions": "汇总",
		"files": []map[string]any{{"name": "a.py", "content": "print(1)"}}, "notes": []map[string]any{{"text": "先刷新"}}})["id"].(string)
	name := uniq("org-reimburse")
	_, err := e.invokeSpec(t, e.svc.skillMineSpecs(), e.admin, "platform.skill.promote", map[string]any{"id": id, "name": name})
	wantCode(t, err, contract.CodeNotFound) // 未申请分享
	e.mineCall(t, p, "platform.skill.mine.share", map[string]any{"id": id})
	ov := e.mustCallOverview(t)
	if int(ov["total"].(float64)) != int(before["total"].(float64))+1 {
		t.Fatalf("overview = %v", ov)
	}
	var req map[string]any
	for _, r := range ov["shareRequests"].([]any) {
		if r.(map[string]any)["id"] == id {
			req = r.(map[string]any)
		}
	}
	if req == nil || req["title"] != "报销汇总" || req["ownerId"] != u.String() {
		t.Fatalf("shareRequests = %v", ov["shareRequests"])
	}
	_, err = e.invokeSpec(t, e.svc.skillMineSpecs(), e.admin, "platform.skill.promote", map[string]any{"id": id, "name": "personal-abc"})
	wantCode(t, err, contract.CodeValidationFailed)
	res, err := e.invokeSpec(t, e.svc.skillMineSpecs(), e.admin, "platform.skill.promote", map[string]any{"id": id, "name": name})
	if err != nil {
		t.Fatal(err)
	}
	org := mustJSON(t, res.Value)
	if org["name"] != name || org["scopeLevel"] != "org" || org["enabled"] != false || len(org["grants"].([]any)) != 0 {
		t.Fatalf("promote = %v", org)
	}
	if n := e.count(t, `SELECT jsonb_array_length(files) + jsonb_array_length(notes) FROM platform.skill WHERE name = $1`, name); n != 2 {
		t.Fatalf("附件与笔记应复制: %d", n)
	}
	if got := e.mineCall(t, p, "platform.skill.mine.get", map[string]any{"id": id}); got["shareRequested"] != false || got["source"] != "mine" {
		t.Fatalf("提升后员工的个人技能保留、申请标记清除: %v", got)
	}
	// 组织技能可按既有流程启用、更新（附件与笔记跟随新版本）
	e.mustSkillCall(t, e.admin, "platform.skill.enable", map[string]any{"id": org["id"]})
	var spec string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT spec #>> '{}' FROM platform.skill WHERE name = $1`, name).Scan(&spec)
	})
	e.mustSkillCall(t, e.admin, "platform.skill.update", map[string]any{"name": name, "spec": spec})
	if n := e.count(t, `SELECT jsonb_array_length(files) FROM platform.skill WHERE name = $1 AND enabled`, name); n != 1 {
		t.Fatalf("新版本应保留附件: %d", n)
	}
}

func (e *testEnv) mustCallOverview(t *testing.T) map[string]any {
	t.Helper()
	res, err := e.invokeSpec(t, e.svc.skillMineSpecs(), e.admin, "platform.skill.personal.overview", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	return mustJSON(t, res.Value)
}

func (e *testEnv) seedDraftConversation(t *testing.T, user uuid.UUID) (uuid.UUID, uuid.UUID) {
	t.Helper()
	conv := e.seedAgentConversation(t, user)
	e.exec(t, `UPDATE platform.assistant_conversation SET title = '整理上月报销' WHERE id = $1`, conv)
	e.exec(t, `INSERT INTO platform.assistant_message (conversation_id, seq, role, content, created_at) VALUES
($1, 1, 'user', '[{"type":"text","text":"帮我把上月报销整理成表"}]'::jsonb, now()),
($1, 2, 'assistant', '[{"type":"text","text":"已生成汇总表"}]'::jsonb, now()),
($1, 3, 'user', '[{"type":"text","text":"再发给财务"}]'::jsonb, now())`, conv)
	task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Goal = "整理上月报销" })
	resp, _ := json.Marshal(AgentModelResponse{Content: []AgentContentBlock{
		agentToolUseBlock("c1", AgentToolBash, `{"command":"python3 sum.py --month 2026-11"}`),
	}})
	e.exec(t, `INSERT INTO platform.agent_turn_record (id, task_id, seq, state, request, response, started_at) VALUES ($1, $2, 1, 'done', '{}'::jsonb, $3::jsonb, now())`,
		uuid.Must(uuid.NewV7()), task.ID, string(resp))
	return conv, task.ID
}

func TestSkillMineDraft(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("draft"))
	other := e.seedUser(t, uniq("draft-other"))
	p := principal(u)
	conv, taskID := e.seedDraftConversation(t, u)
	otherConv := e.seedAgentConversation(t, other)

	e.mineErr(t, p, "platform.skill.mine.draft", map[string]any{}, contract.CodeValidationFailed)
	e.mineErr(t, p, "platform.skill.mine.draft", map[string]any{"conversationIds": []string{otherConv.String()}}, contract.CodeNotFound)

	// 模型未配置：基础草稿（请求成为步骤，命令合成 steps.sh，发送类标为需确认）
	d := e.mineCall(t, p, "platform.skill.mine.draft", map[string]any{"conversationIds": []string{conv.String()}})
	if d["generated"] != "basic" || d["title"] != "整理上月报销" {
		t.Fatalf("basic draft = %v", d)
	}
	steps := d["steps"].([]any)
	if len(steps) < 2 || steps[len(steps)-1].(map[string]any)["gate"] != "confirm" {
		t.Fatalf("steps = %v", steps)
	}
	files := d["files"].([]any)
	if len(files) != 1 || !strings.Contains(files[0].(map[string]any)["content"].(string), "python3 sum.py") {
		t.Fatalf("files = %v", files)
	}
	if ids := d["sourceConversationIds"].([]any); len(ids) != 1 || ids[0] != conv.String() {
		t.Fatalf("source = %v", ids)
	}

	// 模型可用：把素材发给模型，返回模型草稿
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse(`{"title":"月度报销汇总","when":"每月初","instructions":"注意金额",
"steps":[{"title":"导出报销单","gate":"auto"},{"title":"把汇总表发送给财务","gate":"auto"}],
"inputs":[{"name":"月份","required":true}],"outputs":[{"kind":"file","description":"汇总表"}],
"files":[{"name":"sum.py","content":"print(1)"}]}`), nil
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model})
	d = e.mineCall(t, p, "platform.skill.mine.draft", map[string]any{"taskIds": []string{taskID.String()}})
	if d["generated"] != "model" || d["title"] != "月度报销汇总" {
		t.Fatalf("model draft = %v", d)
	}
	if st := d["steps"].([]any); st[1].(map[string]any)["gate"] != "confirm" {
		t.Fatalf("对外发送应兜底为需人工确认: %v", st)
	}
	req := model.request(t, 0)
	text := req.Messages[0].Content[0].Text
	for _, want := range []string{"整理上月报销", "python3 sum.py --month 2026-11"} {
		if !strings.Contains(text, want) {
			t.Fatalf("素材应包含 %q:\n%s", want, text)
		}
	}
	// 草稿不落库
	if n := e.count(t, `SELECT count(*) FROM platform.skill WHERE owner_user_id = $1`, u); n != 0 {
		t.Fatalf("草稿不应落库: %d", n)
	}
	// 模型回复无法解析 → 基础草稿
	model2 := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("抱歉"), nil
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model2})
	if d = e.mineCall(t, p, "platform.skill.mine.draft", map[string]any{"conversationIds": []string{conv.String()}}); d["generated"] != "basic" {
		t.Fatalf("无法解析应退回基础草稿: %v", d)
	}
}

// 运行时：加载本人的个人技能不降级来源、全文作为外部资料提供；save_skill_note 写经验笔记；任务完成记录最近成功使用。
func TestAgentRuntimePersonalSkill(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	cat := &agentFakeCatalog{infos: []AgentToolInfo{
		agentToolInfo("platform.agent.task.list", "我的任务", contract.KindQuery),
		agentToolInfo(SkillStepConfirmCap, "确认技能中的关键步骤", contract.KindMutation),
	}}
	e := newTestEnv(t, func(d *Deps) {
		d.Now = func() time.Time { return now }
		d.Catalog = cat
	})
	ctx := context.Background()
	user := e.seedUser(t, uniq("ps_rt"))
	p := principal(user)
	conv := e.seedAgentConversation(t, user)
	sid := e.mineCall(t, p, "platform.skill.mine.save", map[string]any{
		"title": "月度报销汇总", "when": "每月初整理报销", "instructions": "先核对金额",
		"steps": []map[string]any{{"title": "导出"}, {"title": "发邮件给财务", "gate": "confirm"}},
		"files": []map[string]any{{"name": "sum.py", "content": "print('sum')"}},
	})["id"].(string)
	var name string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT name FROM platform.skill WHERE id = $1`, sid).Scan(&name)
	})

	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("c1", AgentToolLoadSkill, fmt.Sprintf(`{"name":%q}`, name))), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("c2", AgentToolSaveSkillNote, fmt.Sprintf(`{"name":%q,"note":"导出前先刷新报表，文件在 /mnt/workspace/a.xlsx"}`, name))), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已完成"), nil
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat})
	task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) {
		in.Goal = "整理报销"
		in.AllowedCaps = []string{contract.AgentAllCaps}
		in.Source = []string{SourceConsoleInput}
	})
	lease := now.Add(2 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone {
		t.Fatalf("state = %s", res.Task.State)
	}
	// 系统提示只有索引（统一格式），不含全文
	req0 := model.request(t, 0)
	if !strings.Contains(req0.System, "【我的技能】") || !strings.Contains(req0.System, name+"：月度报销汇总 —— 每月初整理报销（我的）") || strings.Contains(req0.System, "先核对金额") {
		t.Fatalf("system = %s", req0.System)
	}
	// 加载后：全文作为外部资料；确认能力进入工具集；来源不降级
	req1 := model.request(t, 1)
	var ext string
	for _, m := range req1.Messages {
		if m.Role == AgentRoleExternal {
			ext += m.Content[0].Text
		}
	}
	if !strings.Contains(ext, "员工本人保存的技能「月度报销汇总」") || !strings.Contains(ext, "print('sum')") || !strings.Contains(ext, "需人工确认") {
		t.Fatalf("外部资料 = %s", ext)
	}
	found := false
	for _, tl := range req1.Tools {
		if tl.Name == agentModelToolNameBase(SkillStepConfirmCap) {
			found = true
		}
	}
	if !found {
		t.Fatalf("加载含需确认步骤的技能后，确认能力应在工具集: %v", agentToolNames(req1.Tools))
	}
	if !toolsContain(req1.Tools, AgentToolSaveSkillNote) {
		t.Fatalf("加载个人技能后应提供 save_skill_note: %v", agentToolNames(req1.Tools))
	}
	if res.Task.Origin == TaskOriginAutonomous {
		t.Fatal("加载本人的个人技能不应把任务置为 autonomous")
	}
	for _, src := range res.Task.Source {
		if src == SourceSkillPrompt {
			t.Fatal("加载本人的个人技能不应追加 skill_prompt 来源")
		}
	}
	// 经验笔记已写入（去掉路径，带验证年月）
	got := e.mineCall(t, p, "platform.skill.mine.get", map[string]any{"id": sid})
	notes := got["notes"].([]any)
	if len(notes) != 1 {
		t.Fatalf("notes = %v", notes)
	}
	n0 := notes[0].(map[string]any)
	if strings.Contains(n0["text"].(string), "/mnt/workspace") || n0["verified"] != "2026-12" {
		t.Fatalf("note = %v", n0)
	}
	// 完成后记录最近一次成功使用
	if got["lastSuccessAt"] == nil {
		t.Fatalf("应记录最近一次成功使用: %v", got)
	}
}

func toolsContain(tools []AgentToolDef, name string) bool {
	for _, t := range tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

// save_skill_note 只能写本人的、本任务已加载的个人技能。
func TestSaveSkillNoteOwnership(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("note"))
	other := e.seedUser(t, uniq("note-o"))
	oid := e.mineCall(t, principal(other), "platform.skill.mine.save", map[string]any{"title": "他人", "when": "x", "instructions": "y"})["id"].(string)
	var oname string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT name FROM platform.skill WHERE id = $1`, oid).Scan(&oname)
	})
	used, _ := json.Marshal(map[string]any{"skills": []map[string]any{{"name": oname, "version": 1}}})
	task := &Task{ID: uuid.Must(uuid.NewV7()), UserID: u, Used: used}
	out := e.svc.runSaveSkillNote(ctx, task, agentToolCall{Name: AgentToolSaveSkillNote, Input: json.RawMessage(fmt.Sprintf(`{"name":%q,"note":"x"}`, oname))})
	if !out.IsError {
		t.Fatal("他人的技能不能写笔记")
	}
	task.Used = json.RawMessage(`{}`)
	mid := e.mineCall(t, principal(u), "platform.skill.mine.save", map[string]any{"title": "我的", "when": "x", "instructions": "y"})["id"].(string)
	var mname string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT name FROM platform.skill WHERE id = $1`, mid).Scan(&mname)
	})
	if out := e.svc.runSaveSkillNote(ctx, task, agentToolCall{Name: AgentToolSaveSkillNote, Input: json.RawMessage(fmt.Sprintf(`{"name":%q,"note":"x"}`, mname))}); !out.IsError {
		t.Fatal("未加载的技能不能写笔记")
	}
}

func TestSkillMineExamples(t *testing.T) {
	e := newTestEnv(t)
	e.seedAgentTaskExamples(t)
	e.seedSkillMineExamples(t)
	p := &contract.Principal{UserID: uuid.MustParse(exAdminUser), ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI, AuthTime: time.Now()}
	for _, sp := range e.svc.skillMineSpecs() {
		t.Run(sp.ID, func(t *testing.T) { checkExamples(t, sp, p) })
		if sp.ID == SkillStepConfirmCap && sp.Confirm != contract.ConfirmHuman {
			t.Fatalf("%s 必须 Confirm=human", sp.ID)
		}
	}
}

// seedSkillMineExamples 准备 platform.skill.mine.* 示例数据（可重复运行）。
func (e *testEnv) seedSkillMineExamples(t *testing.T) {
	t.Helper()
	now := time.Now().UTC()
	e.exec(t, `INSERT INTO platform.users (id, username, display_name, status, created_at, updated_at)
VALUES ($1, 'exadmin', '平台管理员', 'active', now(), now()) ON CONFLICT (id) DO NOTHING`, exAdminUser)
	e.exec(t, `DELETE FROM platform.skill WHERE id = ANY($1::uuid[]) OR name = 'example-promoted'`,
		[]string{skillMineExID, skillMineExDeleteID, skillMineExShareID})
	for _, s := range []struct{ id, name string }{
		{skillMineExID, "personal-00000000e101"}, {skillMineExDeleteID, "personal-00000000e102"}, {skillMineExShareID, "personal-00000000e103"},
	} {
		spec := buildPersonalSkillYAML(e.env.APIGroup, s.name, personalSkillForm{Title: "示例技能", When: "示例", Instructions: "示例说明"})
		e.exec(t, `INSERT INTO platform.skill (id, name, version, scope_level, owner_user_id, spec, enabled, share_requested_at, created_by, created_at, updated_at)
VALUES ($1, $2, 1, 'personal', $3, to_jsonb($4::text), true, $5, $3, $5, $5)`, s.id, s.name, exAdminUser, spec, now)
	}
}
