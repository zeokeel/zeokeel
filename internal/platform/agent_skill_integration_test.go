package platform

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 任务级 Skill 加载（第 20.4.4、20.4.7 节）：used.skills 落库、三者求交、tools_version 递增、
// 最多 3 个、重复加载幂等、撤回/停用后 reconcile 移除并写事件。
func TestAgentTaskSkillLoadingAndReconcile(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	cat := &fakeSkillCatalog{caps: map[uuid.UUID][]string{}}
	e := newTestEnv(t, func(d *Deps) {
		d.Now = func() time.Time { return fixed }
		d.Catalog = cat
	})
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_skill_u"))
	conv := e.seedAgentConversation(t, user)
	// 接收者可调：crm.contract.get、file.read、other.cap；任务卡允许：crm.contract.get、crm.contract.update、file.read。
	// Skill 声明：get / update / file.read。求交后应为 get + file.read（update 未被接收者允许）。
	cat.caps[user] = []string{"crm.contract.get", "file.read", "other.cap"}
	// 创建 Skill 时校验创建者（platform_admin）可调能力子集，故给 admin 同样的集合。
	cat.caps[e.admin.UserID] = []string{"crm.contract.get", "crm.contract.update", "file.read"}
	allowed := []string{"crm.contract.get", "crm.contract.update", "file.read"}

	skillName := uniq("contract-review")
	spec := skillYAMLWithCaps(e.env.APIGroup, skillName, "合同审核", []string{"crm.contract.get", "crm.contract.update", "file.read"})
	created := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": skillName, "spec": spec})
	skillID := created["id"].(string)
	e.mustSkillCall(t, e.admin, "platform.skill.grant", map[string]any{"skillId": skillID, "subjectType": "user", "subjectId": user.String()})

	task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.AllowedCaps = append([]string(nil), allowed...) })
	// queued 任务不能加载 Skill
	if _, err := e.svc.LoadTaskSkill(ctx, task.ID, skillName, 1); err == nil || contract.AsError(err).Code != contract.CodeConflict {
		t.Fatalf("queued 任务加载 Skill 应 conflict: %v", err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}

	// 1) 加载：有效能力 = Skill ∩ 接收者可调 ∩ allowedCaps
	load, err := e.svc.LoadTaskSkill(ctx, task.ID, skillName, 1)
	if err != nil {
		t.Fatalf("LoadTaskSkill: %v", err)
	}
	if load.Replayed || load.Skill == nil || load.Skill.Version != 1 {
		t.Fatalf("加载结果 = %+v", load)
	}
	if got := load.EffectiveCaps; len(got) != 2 || got[0] != "crm.contract.get" || got[1] != "file.read" {
		t.Fatalf("有效能力 = %v，want [crm.contract.get file.read]", got)
	}
	updated, err := e.svc.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ToolsVersion != 2 {
		t.Fatalf("tools_version = %d，want 2", updated.ToolsVersion)
	}
	var used struct {
		Skills []TaskLoadedSkill `json:"skills"`
	}
	if err := json.Unmarshal(updated.Used, &used); err != nil || len(used.Skills) != 1 || used.Skills[0].Name != skillName || used.Skills[0].Version != 1 || used.Skills[0].LoadedAtTurn != 1 {
		t.Fatalf("used.skills = %s（%v）", updated.Used, err)
	}

	// 2) 幂等重复加载：不递增 tools_version、不重复写事件
	again, err := e.svc.LoadTaskSkill(ctx, task.ID, skillName, 2)
	if err != nil || !again.Replayed {
		t.Fatalf("重复加载 = %+v, %v", again, err)
	}
	if cur, _ := e.svc.GetTask(ctx, task.ID); cur.ToolsVersion != 2 {
		t.Fatalf("重复加载不应递增 tools_version，当前 %d", cur.ToolsVersion)
	}
	evs, _ := e.svc.ListTaskEvents(ctx, task.ID, 0, 100)
	loadedEvents := 0
	for _, ev := range evs {
		if ev.Type == TaskEventSkillLoaded {
			loadedEvents++
		}
	}
	if loadedEvents != 1 {
		t.Fatalf("skill_loaded 事件数 = %d，want 1", loadedEvents)
	}

	// 3) 未分发的 Skill 不可加载（按 not_found）
	otherName := uniq("not-granted")
	otherSpec := skillYAMLWithCaps(e.env.APIGroup, otherName, "未分发", []string{"crm.contract.get"})
	e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": otherName, "spec": otherSpec})
	if _, err := e.svc.LoadTaskSkill(ctx, task.ID, otherName, 1); err == nil || contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("未分发 Skill 应 not_found: %v", err)
	}

	// 4) 最多 3 个：再创建 2 个并加载，第 4 个返回 conflict
	for i := 0; i < 3; i++ {
		nm := uniq("extra-skill")
		sp := skillYAMLWithCaps(e.env.APIGroup, nm, "额外", []string{"crm.contract.get"})
		id := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": nm, "spec": sp})["id"].(string)
		e.mustSkillCall(t, e.admin, "platform.skill.grant", map[string]any{"skillId": id, "subjectType": "user", "subjectId": user.String()})
		if i < 2 {
			if _, err := e.svc.LoadTaskSkill(ctx, task.ID, nm, 2); err != nil {
				t.Fatalf("加载第 %d 个额外 Skill: %v", i+2, err)
			}
			continue
		}
		if _, err := e.svc.LoadTaskSkill(ctx, task.ID, nm, 2); err == nil || contract.AsError(err).Code != contract.CodeConflict {
			t.Fatalf("第 4 个 Skill 应 conflict: %v", err)
		}
	}

	// 5) 停用已加载 Skill → reconcile 移除、tools_version 递增、写 skill_revoked 事件
	e.mustSkillCall(t, e.admin, "platform.skill.disable", map[string]any{"id": skillID})
	rec, err := e.svc.ReconcileTaskSkills(ctx, task.ID, 3)
	if err != nil {
		t.Fatalf("ReconcileTaskSkills: %v", err)
	}
	if len(rec.Revoked) != 1 || rec.Revoked[0] != skillName {
		t.Fatalf("revoked = %v，want [%s]", rec.Revoked, skillName)
	}
	if rec.Task.ToolsVersion != 5 {
		t.Fatalf("reconcile 后 tools_version = %d，want 5", rec.Task.ToolsVersion)
	}
	evs, _ = e.svc.ListTaskEvents(ctx, task.ID, 0, 100)
	revokedEvents := 0
	for _, ev := range evs {
		if ev.Type == TaskEventSkillRevoked {
			revokedEvents++
			var payload map[string]any
			_ = json.Unmarshal(ev.Payload, &payload)
			if names, _ := payload["names"].([]any); len(names) != 1 || names[0] != skillName {
				t.Fatalf("skill_revoked 负载 = %v", payload)
			}
		}
	}
	if revokedEvents != 1 {
		t.Fatalf("skill_revoked 事件数 = %d，want 1", revokedEvents)
	}
	// 再次 reconcile 无变化：不再递增
	againRec, err := e.svc.ReconcileTaskSkills(ctx, task.ID, 4)
	if err != nil || len(againRec.Revoked) != 0 || againRec.Task.ToolsVersion != 5 {
		t.Fatalf("无变化 reconcile = %+v, %v", againRec, err)
	}
	// 已停用的 Skill 不能再加载
	if _, err := e.svc.LoadTaskSkill(ctx, task.ID, skillName, 4); err == nil || contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("停用 Skill 应 not_found: %v", err)
	}
}

// Skill 版本升级后：已加载的旧版本不能按 name 幂等返回新版本；必须先 reconcile 移除旧版本，再加载新版本。
func TestAgentTaskSkillVersionChange(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	cat := &fakeSkillCatalog{caps: map[uuid.UUID][]string{}}
	e := newTestEnv(t, func(d *Deps) {
		d.Now = func() time.Time { return fixed }
		d.Catalog = cat
	})
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_skillv_u"))
	conv := e.seedAgentConversation(t, user)
	allowed := []string{"crm.contract.get", "crm.contract.update", "file.read"}
	cat.caps[user] = append([]string(nil), allowed...)
	cat.caps[e.admin.UserID] = append([]string(nil), allowed...)

	name := uniq("versioned")
	spec1 := skillYAMLWithCaps(e.env.APIGroup, name, "版本一", []string{"crm.contract.get", "file.read"})
	created := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": name, "spec": spec1})
	id1 := created["id"].(string)
	e.mustSkillCall(t, e.admin, "platform.skill.grant", map[string]any{"skillId": id1, "subjectType": "user", "subjectId": user.String()})

	task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.AllowedCaps = append([]string(nil), allowed...) })
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	load, err := e.svc.LoadTaskSkill(ctx, task.ID, name, 1)
	if err != nil || load.Skill.Version != 1 || load.Replayed {
		t.Fatalf("加载 v1: %+v %v", load, err)
	}
	if cur, _ := e.svc.GetTask(ctx, task.ID); cur.ToolsVersion != 2 {
		t.Fatalf("加载 v1 后 tools_version = %d，want 2", cur.ToolsVersion)
	}

	// 管理员更新为 v2（旧版本停用、新版本启用、分发复制）；此时任务仍加载着 v1。
	spec2 := skillYAMLWithCaps(e.env.APIGroup, name, "版本二", []string{"crm.contract.get", "crm.contract.update"})
	up := e.mustSkillCall(t, e.admin, "platform.skill.update", map[string]any{"name": name, "spec": spec2})
	if up["version"] != float64(2) {
		t.Fatalf("update = %v", up)
	}
	// 不能按 name 幂等返回 v2：必须 conflict，要求先 reconcile。
	if _, err := e.svc.LoadTaskSkill(ctx, task.ID, name, 2); err == nil || contract.AsError(err).Code != contract.CodeConflict {
		t.Fatalf("v1 已加载时再次按 name 加载 v2 应 conflict: %v", err)
	}
	if cur, _ := e.svc.GetTask(ctx, task.ID); cur.ToolsVersion != 2 {
		t.Fatalf("冲突加载不应改 tools_version: %d", cur.ToolsVersion)
	}
	// reconcile：v1 已停用 → 移除 + tools_version 递增 + skill_revoked 事件。
	rec, err := e.svc.ReconcileTaskSkills(ctx, task.ID, 2)
	if err != nil || len(rec.Revoked) != 1 || rec.Revoked[0] != name || rec.Task.ToolsVersion != 3 {
		t.Fatalf("reconcile 旧版本 = %+v, %v", rec, err)
	}
	// 移除后可加载 v2：非 Replayed、tools_version 递增、有效能力来自 v2 的求交。
	load2, err := e.svc.LoadTaskSkill(ctx, task.ID, name, 2)
	if err != nil || load2.Replayed || load2.Skill.Version != 2 || load2.Task.ToolsVersion != 4 {
		t.Fatalf("加载 v2 = %+v, %v", load2, err)
	}
	if got := load2.EffectiveCaps; len(got) != 2 || got[0] != "crm.contract.get" || got[1] != "crm.contract.update" {
		t.Fatalf("v2 有效能力 = %v", got)
	}
	var used struct {
		Skills []TaskLoadedSkill `json:"skills"`
	}
	if err := json.Unmarshal(load2.Task.Used, &used); err != nil || len(used.Skills) != 1 || used.Skills[0].Version != 2 {
		t.Fatalf("used.skills = %s (%v)", load2.Task.Used, err)
	}
}
