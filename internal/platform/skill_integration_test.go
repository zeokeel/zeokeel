package platform

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ---- 测试辅助 ----

// basicSkillYAML 生成一份合法的 Skill YAML（apiGroup 取部署的 dsl.api_group；测试环境为 paas.example.com）。
func basicSkillYAML(apiGroup, name, title string) string {
	return "apiVersion: " + apiGroup + "/v1\n" +
		"kind: Skill\n" +
		"metadata:\n" +
		"  name: " + name + "\n" +
		"  title:\n" +
		"    zh: " + title + "\n" +
		"    en: Contract Review\n" +
		"spec:\n" +
		"  when: 用户要求审核合同\n" +
		"  capabilities: [crm.contract.get, crm.contract.update, file.read]\n" +
		"  prompt: |\n" +
		"    你是合同审核专家。\n" +
		"  resources: [checklist.pdf]\n"
}

// skillYAMLWithCaps 生成指定 capabilities 的合法 Skill YAML。
func skillYAMLWithCaps(apiGroup, name, title string, caps []string) string {
	return "apiVersion: " + apiGroup + "/v1\n" +
		"kind: Skill\n" +
		"metadata:\n" +
		"  name: " + name + "\n" +
		"  title:\n" +
		"    zh: " + title + "\n" +
		"spec:\n" +
		"  when: 用户要求审核合同\n" +
		"  capabilities: [" + strings.Join(caps, ", ") + "]\n" +
		"  prompt: |\n" +
		"    你是合同审核专家。\n" +
		"  resources: [checklist.pdf]\n"
}

func (e *testEnv) skillYAML(name, title string) string {
	return basicSkillYAML(e.env.APIGroup, name, title)
}

// mustSkillCall 直接以 skillSpecs() 调用能力（不依赖 specs.go / authz.go 的接入，由 lead 接入后再走完整管道）。
func (e *testEnv) mustSkillCall(t *testing.T, p *contract.Principal, id string, args any) map[string]any {
	t.Helper()
	res, err := e.invokeSpec(t, e.svc.skillSpecs(), p, id, args)
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	return mustJSON(t, res.Value)
}

// skillWantErr 要求调用失败并返回指定错误码。
func (e *testEnv) skillWantErr(t *testing.T, p *contract.Principal, id string, args any, code contract.Code) *contract.Error {
	t.Helper()
	_, err := e.invokeSpec(t, e.svc.skillSpecs(), p, id, args)
	wantCode(t, err, code)
	return err.(*contract.Error)
}

// grantSubjects 返回 grants 中的 subjectType:subjectId 列表（按原顺序）。
func grantSubjects(t *testing.T, out map[string]any) []string {
	t.Helper()
	gs, ok := out["grants"].([]any)
	if !ok {
		t.Fatalf("输出缺少 grants 数组: %v", out)
	}
	var got []string
	for _, g := range gs {
		m := g.(map[string]any)
		got = append(got, fmt.Sprintf("%s:%s:%v", m["subjectType"], m["subjectId"], m["includeSubDepartments"]))
	}
	return got
}

func skillNames(items []any) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.(map[string]any)["name"].(string))
	}
	return out
}

// ---- CRUD / 版本 / 启停 ----

func TestSkillCRUDAndVersioning(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	dept := e.seedDept(t, uniq("技能部"), nil)
	name := uniq("contract-review")
	yaml1 := e.skillYAML(name, "合同审核")

	// create：默认 scope = org（平台管理员）。
	out := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": name, "spec": yaml1})
	id1, _ := out["id"].(string)
	if id1 == "" || out["version"] != float64(1) || out["title"] != "合同审核" || out["scopeLevel"] != "org" ||
		out["ownerDeptId"] != nil || out["enabled"] != true || out["spec"] != yaml1 {
		t.Fatalf("create: %v", out)
	}
	if out["createdBy"] != e.admin.UserID.String() {
		t.Fatalf("createdBy = %v", out["createdBy"])
	}
	if _, err := time.Parse(time.RFC3339, out["updatedAt"].(string)); err != nil {
		t.Fatalf("updatedAt 不是 RFC3339: %v（%v）", out["updatedAt"], err)
	}
	if gs := grantSubjects(t, out); len(gs) != 0 {
		t.Fatalf("create 不应有 grants: %v", gs)
	}

	// get：另加 spec 原文与 grants。
	got := e.mustSkillCall(t, e.admin, "platform.skill.get", map[string]any{"id": id1})
	if got["id"] != id1 || got["spec"] != yaml1 || len(got["grants"].([]any)) != 0 {
		t.Fatalf("get: %v", got)
	}

	// list：项不含 spec / grants；支持 name 过滤。
	list := e.mustSkillCall(t, e.admin, "platform.skill.list", map[string]any{"name": name})
	items := list["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("list: %v", list)
	}
	it := items[0].(map[string]any)
	if it["id"] != id1 || it["version"] != float64(1) || it["title"] != "合同审核" || it["scopeLevel"] != "org" || it["enabled"] != true {
		t.Fatalf("list item: %v", it)
	}
	if _, ok := it["spec"]; ok {
		t.Fatal("list 项不应包含 spec")
	}
	if _, ok := it["grants"]; ok {
		t.Fatal("list 项不应包含 grants")
	}

	// 同名且已有启用版本：拒绝并指向 name 字段。
	dupErr := e.skillWantErr(t, e.admin, "platform.skill.create", map[string]any{"name": name, "spec": yaml1}, contract.CodeValidationFailed)
	if len(dupErr.FieldErrors) == 0 || dupErr.FieldErrors[0].Field != "name" {
		t.Fatalf("同名错误应指向 name 字段: %+v", dupErr)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.skill WHERE name = $1`, name); n != 1 {
		t.Fatalf("同名创建失败后不应插入新行: %d", n)
	}

	// 写能力自动写平台审计（结果摘要带标识）。
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.skill.create' AND result_summary->>'id' = $1`, id1); n != 1 {
		t.Fatalf("审计记录 = %d", n)
	}

	// 分发后更新：update 生成新版本（新 id），旧版本停用，有效分发复制到新版本。
	u := e.seedUser(t, uniq("skill-u"))
	g := e.mustSkillCall(t, e.admin, "platform.skill.grant", map[string]any{"skillId": id1, "subjectType": "user", "subjectId": u.String()})
	if gs := grantSubjects(t, g); !slices.Equal(gs, []string{"user:" + u.String() + ":false"}) {
		t.Fatalf("grant: %v", gs)
	}

	yaml2 := e.skillYAML(name, "合同审核 v2")
	up := e.mustSkillCall(t, e.admin, "platform.skill.update", map[string]any{
		"name": name, "spec": yaml2, "scope": map[string]any{"level": "department", "ownerDeptId": dept.String()},
	})
	id2, _ := up["id"].(string)
	if id2 == "" || id2 == id1 || up["version"] != float64(2) || up["title"] != "合同审核 v2" ||
		up["scopeLevel"] != "department" || up["ownerDeptId"] != dept.String() || up["enabled"] != true || up["spec"] != yaml2 {
		t.Fatalf("update: %v", up)
	}
	if gs := grantSubjects(t, up); !slices.Equal(gs, []string{"user:" + u.String() + ":false"}) {
		t.Fatalf("update 应把有效分发复制到新版本: %v", gs)
	}
	old := e.mustSkillCall(t, e.admin, "platform.skill.get", map[string]any{"id": id1})
	if old["enabled"] != false || old["version"] != float64(1) {
		t.Fatalf("旧版本应停用: %v", old)
	}
	list = e.mustSkillCall(t, e.admin, "platform.skill.list", map[string]any{"name": name})
	items = list["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("更新后应有 2 个版本: %v", items)
	}
	first, second := items[0].(map[string]any), items[1].(map[string]any)
	if first["version"] != float64(2) || first["enabled"] != true || first["id"] != id2 ||
		second["version"] != float64(1) || second["enabled"] != false || second["id"] != id1 {
		t.Fatalf("版本列表应按版本倒序: %v", items)
	}
	// list 筛选：enabled / scopeLevel / ownerDeptId。
	onlyEnabled := e.mustSkillCall(t, e.admin, "platform.skill.list", map[string]any{"name": name, "enabled": true})
	if its := onlyEnabled["items"].([]any); len(its) != 1 || its[0].(map[string]any)["id"] != id2 {
		t.Fatalf("enabled=true 筛选: %v", onlyEnabled)
	}
	onlyDisabled := e.mustSkillCall(t, e.admin, "platform.skill.list", map[string]any{"name": name, "enabled": false})
	if its := onlyDisabled["items"].([]any); len(its) != 1 || its[0].(map[string]any)["id"] != id1 {
		t.Fatalf("enabled=false 筛选: %v", onlyDisabled)
	}
	// 新版本是 department 级（归属 dept），旧版本保留创建时的 org 级。
	deptList := e.mustSkillCall(t, e.admin, "platform.skill.list", map[string]any{"name": name, "scopeLevel": "department", "ownerDeptId": dept.String()})
	if its := deptList["items"].([]any); len(its) != 1 || its[0].(map[string]any)["id"] != id2 {
		t.Fatalf("scopeLevel + ownerDeptId 筛选: %v", deptList)
	}
	if its := e.mustSkillCall(t, e.admin, "platform.skill.list", map[string]any{"name": name, "scopeLevel": "org"})["items"].([]any); len(its) != 1 || its[0].(map[string]any)["id"] != id1 {
		t.Fatalf("scopeLevel=org 筛选: %v", its)
	}

	// 懒加载查询：只看到启用版本；能力 / prompt / resources 来自解析后的 YAML。
	idx, err := e.svc.SkillsForUser(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx) != 1 || idx[0].Name != name || idx[0].Title != "合同审核 v2" || idx[0].When != "用户要求审核合同" {
		t.Fatalf("SkillsForUser: %+v", idx)
	}
	def, err := e.svc.SkillForUser(ctx, u, name)
	if err != nil {
		t.Fatal(err)
	}
	if def.ID.String() != id2 || def.Name != name || def.Version != 2 || def.Title != "合同审核 v2" ||
		!slices.Equal(def.Capabilities, []string{"crm.contract.get", "crm.contract.update", "file.read"}) ||
		!strings.Contains(def.Prompt, "你是合同审核专家") || !slices.Equal(def.Resources, []string{"checklist.pdf"}) {
		t.Fatalf("SkillForUser: %+v", def)
	}

	// 省略 scope 时沿用原范围。
	up2 := e.mustSkillCall(t, e.admin, "platform.skill.update", map[string]any{"name": name, "spec": e.skillYAML(name, "合同审核 v3")})
	if up2["version"] != float64(3) || up2["scopeLevel"] != "department" || up2["ownerDeptId"] != dept.String() {
		t.Fatalf("省略 scope 应沿用原范围: %v", up2)
	}

	// 非法 spec 的 update 不应产生新版本。
	bad := strings.Replace(e.skillYAML(name, "坏"), "kind: Skill", "kind: Workflow", 1)
	e.skillWantErr(t, e.admin, "platform.skill.update", map[string]any{"name": name, "spec": bad}, contract.CodeValidationFailed)
	if n := e.count(t, `SELECT count(*) FROM platform.skill WHERE name = $1`, name); n != 3 {
		t.Fatalf("校验失败不应新建版本: %d", n)
	}

	// 显式改为 org 级。
	up3 := e.mustSkillCall(t, e.admin, "platform.skill.update", map[string]any{
		"name": name, "spec": e.skillYAML(name, "合同审核 v4"), "scope": map[string]any{"level": "org"},
	})
	id4 := up3["id"].(string)
	if up3["version"] != float64(4) || up3["scopeLevel"] != "org" || up3["ownerDeptId"] != nil {
		t.Fatalf("scope 改为 org: %v", up3)
	}

	// update 不存在的 Skill。
	missing := uniq("no-such")
	e.skillWantErr(t, e.admin, "platform.skill.update", map[string]any{"name": missing, "spec": e.skillYAML(missing, "x")}, contract.CodeNotFound)

	// delete：软删除；输出同 get（enabled=false）；之后 get 为 not_found；旧版本仍在 list 中。
	del := e.mustSkillCall(t, e.admin, "platform.skill.delete", map[string]any{"id": id4})
	if del["enabled"] != false || del["id"] != id4 || del["spec"] != up3["spec"] {
		t.Fatalf("delete: %v", del)
	}
	e.skillWantErr(t, e.admin, "platform.skill.get", map[string]any{"id": id4}, contract.CodeNotFound)
	e.skillWantErr(t, e.admin, "platform.skill.delete", map[string]any{"id": id4}, contract.CodeNotFound)
	list = e.mustSkillCall(t, e.admin, "platform.skill.list", map[string]any{"name": name})
	if len(list["items"].([]any)) != 3 {
		t.Fatalf("删除启用版本后应剩 3 个旧版本: %v", list)
	}
	if idx, err := e.svc.SkillsForUser(ctx, u); err != nil || len(idx) != 0 {
		t.Fatalf("删除启用版本后 skillsForUser 应为空: %+v %v", idx, err)
	}

	// 删除启用版本后可按同名重建：版本号在全部历史行（含已删除）上递增，新版本不带旧分发。
	re := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": name, "spec": e.skillYAML(name, "合同审核 v5")})
	if re["version"] != float64(5) || re["enabled"] != true || re["id"] == id4 {
		t.Fatalf("删除启用版本后重建: %v", re)
	}
	if gs := grantSubjects(t, re); len(gs) != 0 {
		t.Fatalf("重建的新版本不应继承旧分发: %v", gs)
	}
}

// TestSkillCreateIdempotentReplay 校验写能力的幂等键：相同 key 与参数重放第一次的标识性结果，不重复建版本。
func TestSkillCreateIdempotentReplay(t *testing.T) {
	e := newTestEnv(t)
	name := uniq("idem")
	args := map[string]any{"name": name, "spec": e.skillYAML(name, "幂等技能"), "idempotency_key": uniq("idem-key")}
	res1, err := e.invokeSpec(t, e.svc.skillSpecs(), e.admin, "platform.skill.create", args)
	if err != nil {
		t.Fatal(err)
	}
	res2, err := e.invokeSpec(t, e.svc.skillSpecs(), e.admin, "platform.skill.create", args)
	if err != nil {
		t.Fatal(err)
	}
	if !res2.Replayed || res2.Text == "" {
		t.Fatalf("相同幂等键应重放: %+v", res2)
	}
	if mustJSON(t, res2.Value)["id"] != mustJSON(t, res1.Value)["id"] {
		t.Fatalf("重放结果应返回第一次的 id: %v vs %v", res1.Value, res2.Value)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.skill WHERE name = $1`, name); n != 1 {
		t.Fatalf("幂等重放不应创建新版本: %d", n)
	}
}

func TestSkillEnableDisableUniqueness(t *testing.T) {
	e := newTestEnv(t)
	name := uniq("toggle")
	v1 := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": name, "spec": e.skillYAML(name, "开关 v1")})
	v1id := v1["id"].(string)
	v2 := e.mustSkillCall(t, e.admin, "platform.skill.update", map[string]any{"name": name, "spec": e.skillYAML(name, "开关 v2")})
	v2id := v2["id"].(string)

	// 迁移 0015 的唯一索引存在（同名只允许一个启用版本）。
	if n := e.count(t, `SELECT count(*) FROM pg_indexes WHERE schemaname = 'platform' AND indexname = 'ux_skill_enabled'`); n != 1 {
		t.Fatalf("ux_skill_enabled 索引应存在: %d", n)
	}
	enabledCount := func() int {
		return e.count(t, `SELECT count(*) FROM platform.skill WHERE name = $1 AND enabled AND deleted_at IS NULL`, name)
	}
	if enabledCount() != 1 {
		t.Fatalf("update 后应只有一个启用版本: %d", enabledCount())
	}

	// 启用旧版本而新版本仍启用 → conflict，状态不变。
	err := e.skillWantErr(t, e.admin, "platform.skill.enable", map[string]any{"id": v1id}, contract.CodeConflict)
	if !strings.Contains(err.Message, "启用") {
		t.Fatalf("conflict 消息: %q", err.Message)
	}
	if got := e.mustSkillCall(t, e.admin, "platform.skill.get", map[string]any{"id": v1id}); got["enabled"] != false {
		t.Fatalf("冲突后 v1 应仍停用: %v", got)
	}
	if got := e.mustSkillCall(t, e.admin, "platform.skill.get", map[string]any{"id": v2id}); got["enabled"] != true {
		t.Fatalf("冲突后 v2 应仍启用: %v", got)
	}
	if enabledCount() != 1 {
		t.Fatalf("冲突后启用版本数 = %d", enabledCount())
	}

	// 停用 v2（已停用再停用幂等）→ 启用 v1 → 唯一启用。
	if got := e.mustSkillCall(t, e.admin, "platform.skill.disable", map[string]any{"id": v2id}); got["enabled"] != false {
		t.Fatalf("disable v2: %v", got)
	}
	if enabledCount() != 0 {
		t.Fatalf("停用后启用版本数 = %d", enabledCount())
	}
	if got := e.mustSkillCall(t, e.admin, "platform.skill.disable", map[string]any{"id": v2id}); got["enabled"] != false {
		t.Fatalf("重复 disable 应幂等: %v", got)
	}
	if got := e.mustSkillCall(t, e.admin, "platform.skill.enable", map[string]any{"id": v1id}); got["enabled"] != true || got["id"] != v1id {
		t.Fatalf("enable v1: %v", got)
	}
	if enabledCount() != 1 {
		t.Fatalf("启用 v1 后启用版本数 = %d", enabledCount())
	}
	// 已启用再启用幂等。
	if got := e.mustSkillCall(t, e.admin, "platform.skill.enable", map[string]any{"id": v1id}); got["enabled"] != true {
		t.Fatalf("重复 enable 应幂等: %v", got)
	}
	// 反向：v1 启用时启用 v2 → conflict。
	e.skillWantErr(t, e.admin, "platform.skill.enable", map[string]any{"id": v2id}, contract.CodeConflict)
	if enabledCount() != 1 {
		t.Fatalf("反向冲突后启用版本数 = %d", enabledCount())
	}
	// 停用 v1 后可启用 v2。
	e.mustSkillCall(t, e.admin, "platform.skill.disable", map[string]any{"id": v1id})
	if got := e.mustSkillCall(t, e.admin, "platform.skill.enable", map[string]any{"id": v2id}); got["enabled"] != true {
		t.Fatalf("enable v2: %v", got)
	}
	if enabledCount() != 1 {
		t.Fatalf("启用 v2 后启用版本数 = %d", enabledCount())
	}

	// 不存在 / 已删除的 id。
	e.skillWantErr(t, e.admin, "platform.skill.enable", map[string]any{"id": uuid.NewString()}, contract.CodeNotFound)
	e.skillWantErr(t, e.admin, "platform.skill.disable", map[string]any{"id": uuid.NewString()}, contract.CodeNotFound)
	e.mustSkillCall(t, e.admin, "platform.skill.delete", map[string]any{"id": v2id})
	e.skillWantErr(t, e.admin, "platform.skill.enable", map[string]any{"id": v2id}, contract.CodeNotFound)
	e.skillWantErr(t, e.admin, "platform.skill.disable", map[string]any{"id": v2id}, contract.CodeNotFound)
}

// ---- 作用域 / 分级管理员 ----

func TestSkillScopeAndOrgAdmin(t *testing.T) {
	f := newOrgFixture(t)
	e := f.e
	aID, a1ID := uuid.MustParse(f.a), uuid.MustParse(f.a1)
	mk := func(n string) string { return e.skillYAML(n, "范围测试") }

	// 平台管理员：org（默认）/ builtin / department。
	orgName := uniq("org-skill")
	orgSkill := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": orgName, "spec": mk(orgName)})
	if orgSkill["scopeLevel"] != "org" || orgSkill["ownerDeptId"] != nil {
		t.Fatalf("默认 scope 应为 org: %v", orgSkill)
	}
	builtinName := uniq("builtin-skill")
	bs := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{
		"name": builtinName, "spec": mk(builtinName), "scope": map[string]any{"level": "builtin"},
	})
	if bs["scopeLevel"] != "builtin" || bs["ownerDeptId"] != nil {
		t.Fatalf("builtin: %v", bs)
	}
	deptName := uniq("admin-dept")
	ds := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{
		"name": deptName, "spec": mk(deptName), "scope": map[string]any{"level": "department", "ownerDeptId": aID.String()},
	})
	if ds["scopeLevel"] != "department" || ds["ownerDeptId"] != aID.String() {
		t.Fatalf("department: %v", ds)
	}
	// scope 省略 level 时按 ownerDeptId 推导为 department。
	derivedName := uniq("admin-derived")
	derived := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{
		"name": derivedName, "spec": mk(derivedName), "scope": map[string]any{"ownerDeptId": f.a1},
	})
	if derived["scopeLevel"] != "department" || derived["ownerDeptId"] != a1ID.String() {
		t.Fatalf("推导 department: %v", derived)
	}

	// scope 校验（平台管理员）。
	badName := uniq("bad-scope")
	e.skillWantErr(t, e.admin, "platform.skill.create", map[string]any{
		"name": badName, "spec": mk(badName), "scope": map[string]any{"level": "department"},
	}, contract.CodeValidationFailed)
	e.skillWantErr(t, e.admin, "platform.skill.create", map[string]any{
		"name": badName, "spec": mk(badName), "scope": map[string]any{"level": "org", "ownerDeptId": f.b},
	}, contract.CodeValidationFailed)
	e.skillWantErr(t, e.admin, "platform.skill.create", map[string]any{
		"name": badName, "spec": mk(badName), "scope": map[string]any{"level": "department", "ownerDeptId": uuid.NewString()},
	}, contract.CodeValidationFailed)
	e.skillWantErr(t, e.admin, "platform.skill.create", map[string]any{
		"name": badName, "spec": mk(badName), "scope": map[string]any{"level": "bogus"},
	}, contract.CodeInvalidInput) // scope.level 枚举由 inputSchema 拦截

	// 分级管理员（orgA，范围 = A ⊃ A1 ⊃ A1S）：省略 scope 默认归属范围根 A。
	ownName := uniq("dept-own")
	own := e.mustSkillCall(t, f.pOrgA, "platform.skill.create", map[string]any{"name": ownName, "spec": mk(ownName)})
	if own["scopeLevel"] != "department" || own["ownerDeptId"] != f.a || own["createdBy"] != f.orgA.String() {
		t.Fatalf("org_admin 默认 scope 应为范围根 A: %v", own)
	}
	// 可显式归属下级部门 A1。
	subName := uniq("dept-sub")
	sub := e.mustSkillCall(t, f.pOrgA, "platform.skill.create", map[string]any{
		"name": subName, "spec": mk(subName), "scope": map[string]any{"level": "department", "ownerDeptId": f.a1},
	})
	if sub["ownerDeptId"] != a1ID.String() {
		t.Fatalf("org_admin 下级部门: %v", sub)
	}
	// 不能创建 org / builtin，也不能归属范围外部门 B。
	for _, scope := range []map[string]any{
		{"level": "org"},
		{"level": "builtin"},
		{"level": "department", "ownerDeptId": f.b},
	} {
		n := uniq("org-denied")
		e.skillWantErr(t, f.pOrgA, "platform.skill.create", map[string]any{"name": n, "spec": mk(n), "scope": scope}, contract.CodeForbidden)
		if n2 := e.count(t, `SELECT count(*) FROM platform.skill WHERE name = $1`, n); n2 != 0 {
			t.Fatalf("越权创建不应落库: %d", n2)
		}
	}

	// 平台管理员创建的 B 部门技能：orgA 无权更新 / 启停 / 删除 / 查看。
	bName := uniq("dept-b")
	bSkill := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{
		"name": bName, "spec": mk(bName), "scope": map[string]any{"level": "department", "ownerDeptId": f.b},
	})
	bid := bSkill["id"].(string)
	e.skillWantErr(t, f.pOrgA, "platform.skill.update", map[string]any{"name": bName, "spec": mk(bName)}, contract.CodeForbidden)
	e.skillWantErr(t, f.pOrgA, "platform.skill.enable", map[string]any{"id": bid}, contract.CodeForbidden)
	e.skillWantErr(t, f.pOrgA, "platform.skill.disable", map[string]any{"id": bid}, contract.CodeForbidden)
	e.skillWantErr(t, f.pOrgA, "platform.skill.delete", map[string]any{"id": bid}, contract.CodeForbidden)
	e.skillWantErr(t, f.pOrgA, "platform.skill.get", map[string]any{"id": bid}, contract.CodeForbidden)
	// org 级技能同样不在 orgA 的管理范围。
	e.skillWantErr(t, f.pOrgA, "platform.skill.update", map[string]any{"name": orgName, "spec": mk(orgName)}, contract.CodeForbidden)
	e.skillWantErr(t, f.pOrgA, "platform.skill.get", map[string]any{"id": orgSkill["id"]}, contract.CodeForbidden)
	e.skillWantErr(t, f.pOrgA, "platform.skill.enable", map[string]any{"id": orgSkill["id"]}, contract.CodeForbidden)

	// orgA 可更新本部门技能（生成新版本，createdBy 为操作者），但不能把范围改到 B 或 org。
	up := e.mustSkillCall(t, f.pOrgA, "platform.skill.update", map[string]any{"name": ownName, "spec": e.skillYAML(ownName, "范围测试 v2")})
	if up["version"] != float64(2) || up["ownerDeptId"] != f.a || up["createdBy"] != f.orgA.String() || up["enabled"] != true {
		t.Fatalf("org_admin 更新本部门技能: %v", up)
	}
	ownID := up["id"].(string)
	e.skillWantErr(t, f.pOrgA, "platform.skill.update", map[string]any{
		"name": ownName, "spec": mk(ownName), "scope": map[string]any{"level": "department", "ownerDeptId": f.b},
	}, contract.CodeForbidden)
	e.skillWantErr(t, f.pOrgA, "platform.skill.update", map[string]any{
		"name": ownName, "spec": mk(ownName), "scope": map[string]any{"level": "org"},
	}, contract.CodeForbidden)
	// 范围内移动（A → A1）允许。
	moved := e.mustSkillCall(t, f.pOrgA, "platform.skill.update", map[string]any{
		"name": ownName, "spec": e.skillYAML(ownName, "范围测试 v3"), "scope": map[string]any{"level": "department", "ownerDeptId": f.a1},
	})
	if moved["version"] != float64(3) || moved["ownerDeptId"] != a1ID.String() {
		t.Fatalf("org_admin 范围内移动: %v", moved)
	}
	_ = ownID

	// 普通用户（uA1）：管理类能力一律 forbidden；未分发的技能不可见。
	uP := principal(f.uA1)
	e.skillWantErr(t, uP, "platform.skill.create", map[string]any{"name": uniq("u-skill"), "spec": mk(uniq("u-skill"))}, contract.CodeForbidden)
	e.skillWantErr(t, uP, "platform.skill.update", map[string]any{"name": ownName, "spec": mk(ownName)}, contract.CodeForbidden)
	e.skillWantErr(t, uP, "platform.skill.enable", map[string]any{"id": moved["id"]}, contract.CodeForbidden)
	e.skillWantErr(t, uP, "platform.skill.disable", map[string]any{"id": moved["id"]}, contract.CodeForbidden)
	e.skillWantErr(t, uP, "platform.skill.delete", map[string]any{"id": moved["id"]}, contract.CodeForbidden)
	e.skillWantErr(t, uP, "platform.skill.grant", map[string]any{"skillId": moved["id"], "subjectType": "user", "subjectId": f.uA1.String()}, contract.CodeForbidden)
	e.skillWantErr(t, uP, "platform.skill.revoke", map[string]any{"skillId": moved["id"], "subjectType": "user", "subjectId": f.uA1.String()}, contract.CodeForbidden)
	e.skillWantErr(t, uP, "platform.skill.get", map[string]any{"id": moved["id"]}, contract.CodeForbidden)

	// 列表可见性：orgA 看到本部门（A 及下级）的全部版本，不含 org 级与 B 部门技能。
	orgAList := e.mustSkillCall(t, f.pOrgA, "platform.skill.list", map[string]any{"limit": 500})
	names := skillNames(orgAList["items"].([]any))
	if !slices.Contains(names, ownName) || !slices.Contains(names, subName) || !slices.Contains(names, deptName) {
		t.Fatalf("org_admin 应看到范围内部门技能: %v", names)
	}
	if slices.Contains(names, orgName) || slices.Contains(names, bName) || slices.Contains(names, builtinName) {
		t.Fatalf("org_admin 不应看到范围外或 org 级技能: %v", names)
	}
	// 普通用户列表为空（未分发）。
	uList := e.mustSkillCall(t, uP, "platform.skill.list", map[string]any{"limit": 500})
	if got := skillNames(uList["items"].([]any)); len(got) != 0 {
		t.Fatalf("未分发用户不应看到技能: %v", got)
	}
	// 平台管理员列表能看到全部（含 org / builtin / 部门级）。
	adminList := e.mustSkillCall(t, e.admin, "platform.skill.list", map[string]any{"limit": 500})
	adminNames := skillNames(adminList["items"].([]any))
	for _, n := range []string{orgName, builtinName, deptName, bName, ownName} {
		if !slices.Contains(adminNames, n) {
			t.Fatalf("平台管理员应看到 %s: %v", n, adminNames)
		}
	}

	// 范围内的旧版本（已停用）：orgA 可 get（管理可见）。
	oldOwn := e.mustSkillCall(t, f.pOrgA, "platform.skill.get", map[string]any{"id": own["id"]})
	if oldOwn["enabled"] != false || oldOwn["version"] != float64(1) {
		t.Fatalf("org_admin 应能查看范围内已停用旧版本: %v", oldOwn)
	}

	// 已分发给 orgA 的 org 级技能：可 list / get 看到，但仍不可管理（update / delete 仍 forbidden）。
	e.mustSkillCall(t, e.admin, "platform.skill.grant", map[string]any{"skillId": orgSkill["id"], "subjectType": "user", "subjectId": f.orgA.String()})
	grantedList := e.mustSkillCall(t, f.pOrgA, "platform.skill.list", map[string]any{"limit": 500})
	if got := skillNames(grantedList["items"].([]any)); !slices.Contains(got, orgName) {
		t.Fatalf("已分发给 orgA 的 org 级技能应在 list 中可见: %v", got)
	}
	if got := e.mustSkillCall(t, f.pOrgA, "platform.skill.get", map[string]any{"id": orgSkill["id"]}); got["id"] != orgSkill["id"] {
		t.Fatalf("已分发的 org 级技能应可 get: %v", got)
	}
	e.skillWantErr(t, f.pOrgA, "platform.skill.update", map[string]any{"name": orgName, "spec": mk(orgName)}, contract.CodeForbidden)
	e.skillWantErr(t, f.pOrgA, "platform.skill.delete", map[string]any{"id": orgSkill["id"]}, contract.CodeForbidden)
}

// ---- 分发 / 撤回 / 越权 ----

func TestSkillGrantRevokeScope(t *testing.T) {
	f := newOrgFixture(t)
	e := f.e
	mk := func(n string) string { return e.skillYAML(n, "分发测试") }

	// 组：gA 归属 A（成员 uA1 在范围内）；gB 归属 B（成员 uB）；gMix 归属 A 但含范围外成员 uB。
	gA := e.seedGroup(t, uniq("gA"), f.uA1)
	e.exec(t, `UPDATE platform.groups SET owner_dept_id = $1 WHERE id = $2`, f.a, gA)
	gB := e.seedGroup(t, uniq("gB"), f.uB)
	e.exec(t, `UPDATE platform.groups SET owner_dept_id = $1 WHERE id = $2`, f.b, gB)
	gMix := e.seedGroup(t, uniq("gMix"), f.uA1, f.uB)
	e.exec(t, `UPDATE platform.groups SET owner_dept_id = $1 WHERE id = $2`, f.a, gMix)

	// 平台管理员创建 org 级技能；orgA 创建 A 部门级技能（默认归属范围根 A）。
	orgName := uniq("grant-org")
	orgSkill := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": orgName, "spec": mk(orgName)})
	aName := uniq("grant-dept")
	aSkill := e.mustSkillCall(t, f.pOrgA, "platform.skill.create", map[string]any{"name": aName, "spec": mk(aName)})
	aid := aSkill["id"].(string)

	// orgA 授予范围内用户 / 下级部门（含下级展开）/ 范围内的组。
	r1 := e.mustSkillCall(t, f.pOrgA, "platform.skill.grant", map[string]any{"skillId": aid, "subjectType": "user", "subjectId": f.uA1.String()})
	if gs := grantSubjects(t, r1); !slices.Equal(gs, []string{"user:" + f.uA1.String() + ":false"}) {
		t.Fatalf("授予范围内用户: %v", gs)
	}
	r2 := e.mustSkillCall(t, f.pOrgA, "platform.skill.grant", map[string]any{
		"skillId": aid, "subjectType": "department", "subjectId": f.a1, "includeSubDepartments": true,
	})
	if gs := grantSubjects(t, r2); len(gs) != 2 || !slices.Contains(gs, "department:"+f.a1+":true") {
		t.Fatalf("授予下级部门: %v", gs)
	}
	r3 := e.mustSkillCall(t, f.pOrgA, "platform.skill.grant", map[string]any{"skillId": aid, "subjectType": "group", "subjectId": gA.String()})
	if gs := grantSubjects(t, r3); len(gs) != 3 || !slices.Contains(gs, "group:"+gA.String()+":false") {
		t.Fatalf("授予范围内用户组: %v", gs)
	}
	// 重复 grant 幂等（不产生重复行）。
	e.mustSkillCall(t, f.pOrgA, "platform.skill.grant", map[string]any{"skillId": aid, "subjectType": "user", "subjectId": f.uA1.String()})
	got := e.mustSkillCall(t, e.admin, "platform.skill.get", map[string]any{"id": aid})
	if gs := grantSubjects(t, got); len(gs) != 3 {
		t.Fatalf("重复 grant 后 grants: %v", gs)
	}

	// orgA 越权分发：范围外用户 / 范围外部门 / 范围外组 / 含范围外成员的组 / org 级技能。
	for _, args := range []map[string]any{
		{"skillId": aid, "subjectType": "user", "subjectId": f.uB.String()},
		{"skillId": aid, "subjectType": "department", "subjectId": f.b},
		{"skillId": aid, "subjectType": "group", "subjectId": gB.String()},
		{"skillId": aid, "subjectType": "group", "subjectId": gMix.String()},
		{"skillId": orgSkill["id"], "subjectType": "user", "subjectId": f.uA1.String()},
	} {
		e.skillWantErr(t, f.pOrgA, "platform.skill.grant", args, contract.CodeForbidden)
	}
	if gs := grantSubjects(t, e.mustSkillCall(t, e.admin, "platform.skill.get", map[string]any{"id": aid})); len(gs) != 3 {
		t.Fatalf("越权 grant 不应改变分发: %v", gs)
	}
	if gs := grantSubjects(t, e.mustSkillCall(t, e.admin, "platform.skill.get", map[string]any{"id": orgSkill["id"]})); len(gs) != 0 {
		t.Fatalf("越权 grant org 技能不应生效: %v", gs)
	}

	// 平台管理员可跨范围分发；orgA 不能撤回范围外主体的分发（先有平台管理员授予 uB）。
	e.mustSkillCall(t, e.admin, "platform.skill.grant", map[string]any{"skillId": aid, "subjectType": "user", "subjectId": f.uB.String()})
	e.skillWantErr(t, f.pOrgA, "platform.skill.revoke", map[string]any{"skillId": aid, "subjectType": "user", "subjectId": f.uB.String()}, contract.CodeForbidden)
	e.skillWantErr(t, f.pOrgA, "platform.skill.revoke", map[string]any{"skillId": orgSkill["id"], "subjectType": "user", "subjectId": f.uB.String()}, contract.CodeForbidden)

	// 被授予的普通用户可 list / get 到该 Skill（get 含分发明细）；未授予的看不到。
	uP := principal(f.uA1)
	if got := skillNames(e.mustSkillCall(t, uP, "platform.skill.list", map[string]any{"limit": 500})["items"].([]any)); !slices.Contains(got, aName) {
		t.Fatalf("被授予用户应能在 list 看到 Skill: %v", got)
	}
	if g := e.mustSkillCall(t, uP, "platform.skill.get", map[string]any{"id": aid}); g["id"] != aid || len(g["grants"].([]any)) != 4 {
		t.Fatalf("被授予用户 get: %v", g)
	}
	// 无部门、未获任何分发的普通用户不可见。
	uNobody := e.seedUser(t, uniq("grant-nobody"))
	e.skillWantErr(t, principal(uNobody), "platform.skill.get", map[string]any{"id": aid}, contract.CodeForbidden)

	// orgA 撤回范围内主体：成功且幂等。
	r4 := e.mustSkillCall(t, f.pOrgA, "platform.skill.revoke", map[string]any{"skillId": aid, "subjectType": "user", "subjectId": f.uA1.String()})
	if gs := grantSubjects(t, r4); slices.Contains(gs, "user:"+f.uA1.String()+":false") || len(gs) != 3 {
		t.Fatalf("撤回后 grants: %v", gs)
	}
	r5 := e.mustSkillCall(t, f.pOrgA, "platform.skill.revoke", map[string]any{"skillId": aid, "subjectType": "user", "subjectId": f.uA1.String()})
	if gs := grantSubjects(t, r5); len(gs) != 3 {
		t.Fatalf("重复撤回应幂等: %v", gs)
	}
	if gs := grantSubjects(t, e.mustSkillCall(t, e.admin, "platform.skill.get", map[string]any{"id": aid})); len(gs) != 3 || slices.Contains(gs, "user:"+f.uA1.String()+":false") {
		t.Fatalf("撤回后 grants: %v", gs)
	}
	// 撤回从未授予的主体：幂等空操作。
	r6 := e.mustSkillCall(t, e.admin, "platform.skill.revoke", map[string]any{"skillId": aid, "subjectType": "user", "subjectId": f.multi.String()})
	if gs := grantSubjects(t, r6); len(gs) != 3 {
		t.Fatalf("撤回未授予主体应幂等: %v", gs)
	}
	// 撤回部门授权（includeSubDepartments 不影响定位）。
	r7 := e.mustSkillCall(t, f.pOrgA, "platform.skill.revoke", map[string]any{"skillId": aid, "subjectType": "department", "subjectId": f.a1})
	if gs := grantSubjects(t, r7); slices.Contains(gs, "department:"+f.a1+":true") || len(gs) != 2 {
		t.Fatalf("撤回部门后 grants: %v", gs)
	}

	// 参数校验。
	e.skillWantErr(t, e.admin, "platform.skill.grant", map[string]any{
		"skillId": aid, "subjectType": "user", "subjectId": f.uA1.String(), "includeSubDepartments": true,
	}, contract.CodeValidationFailed)
	e.skillWantErr(t, e.admin, "platform.skill.grant", map[string]any{"skillId": aid, "subjectType": "user", "subjectId": uuid.NewString()}, contract.CodeValidationFailed)
	e.skillWantErr(t, e.admin, "platform.skill.grant", map[string]any{"skillId": aid, "subjectType": "department", "subjectId": uuid.NewString()}, contract.CodeValidationFailed)
	e.skillWantErr(t, e.admin, "platform.skill.grant", map[string]any{"skillId": aid, "subjectType": "group", "subjectId": uuid.NewString()}, contract.CodeValidationFailed)
	e.skillWantErr(t, e.admin, "platform.skill.grant", map[string]any{"skillId": uuid.NewString(), "subjectType": "user", "subjectId": f.uA1.String()}, contract.CodeNotFound)
	e.skillWantErr(t, e.admin, "platform.skill.revoke", map[string]any{"skillId": uuid.NewString(), "subjectType": "user", "subjectId": f.uA1.String()}, contract.CodeNotFound)
	// 已删除的技能不可分发 / 撤回。
	e.mustSkillCall(t, e.admin, "platform.skill.delete", map[string]any{"id": orgSkill["id"]})
	e.skillWantErr(t, e.admin, "platform.skill.grant", map[string]any{"skillId": orgSkill["id"], "subjectType": "user", "subjectId": f.uA1.String()}, contract.CodeNotFound)
	e.skillWantErr(t, e.admin, "platform.skill.revoke", map[string]any{"skillId": orgSkill["id"], "subjectType": "user", "subjectId": f.uA1.String()}, contract.CodeNotFound)
}

// TestSkillsForUserUnion 校验用户经多部门 / 多用户组 / 直接授予匹配时取并集，以及停用、删除、撤回、上下级展开。
func TestSkillsForUserUnion(t *testing.T) {
	f := newOrgFixture(t)
	e := f.e
	ctx := context.Background()
	mk := func(n string) string { return e.skillYAML(n, "并集测试") }
	create := func(label string) (name, id string) {
		n := uniq(label)
		out := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": n, "spec": mk(n)})
		return n, out["id"].(string)
	}
	grant := func(skillID, subjectType string, subjectID uuid.UUID, includeSub bool) {
		t.Helper()
		args := map[string]any{"skillId": skillID, "subjectType": subjectType, "subjectId": subjectID.String()}
		if includeSub {
			args["includeSubDepartments"] = true
		}
		e.mustSkillCall(t, e.admin, "platform.skill.grant", args)
	}

	// 用户 uA 只属于部门 A；uNone 不属于任何部门。
	uA := e.seedUser(t, uniq("union-ua"))
	e.exec(t, `INSERT INTO platform.user_department (user_id, dept_id, is_primary) VALUES ($1, $2, true)`, uA, uuid.MustParse(f.a))
	uNone := e.seedUser(t, uniq("union-none"))
	// 组：gUser 含 multi；gOther 含 uB。
	gUser := e.seedGroup(t, uniq("gUser"), f.multi)
	gOther := e.seedGroup(t, uniq("gOther"), f.uB)
	_ = gOther

	// f.multi 属于 A1S 与 B；f.uA1 属于 A1S；f.uB 属于 B。
	sUser, sUserID := create("s-user")
	grant(sUserID, "user", f.multi, false)

	sGroup, sGroupID := create("s-group")
	grant(sGroupID, "group", gUser, false)

	sDeptDirect, sDeptDirectID := create("s-direct")
	grant(sDeptDirectID, "department", uuid.MustParse(f.a1s), false)

	sDeptSub, sDeptSubID := create("s-sub")
	grant(sDeptSubID, "department", uuid.MustParse(f.a), true)

	sDeptNoSub, sDeptNoSubID := create("s-nosub")
	grant(sDeptNoSubID, "department", uuid.MustParse(f.a), false)

	sDeptB, sDeptBID := create("s-deptb")
	grant(sDeptBID, "department", uuid.MustParse(f.b), false)

	sMulti, sMultiID := create("s-multi")
	grant(sMultiID, "user", f.multi, false)
	grant(sMultiID, "group", gUser, false)
	grant(sMultiID, "department", uuid.MustParse(f.a1s), false)

	sDisabled, sDisabledID := create("s-disabled")
	grant(sDisabledID, "user", f.multi, false)
	e.mustSkillCall(t, e.admin, "platform.skill.disable", map[string]any{"id": sDisabledID})

	sDeleted, sDeletedID := create("s-deleted")
	grant(sDeletedID, "user", f.multi, false)
	e.mustSkillCall(t, e.admin, "platform.skill.delete", map[string]any{"id": sDeletedID})

	sRevoked, sRevokedID := create("s-revoked")
	grant(sRevokedID, "user", f.multi, false)
	e.mustSkillCall(t, e.admin, "platform.skill.revoke", map[string]any{"skillId": sRevokedID, "subjectType": "user", "subjectId": f.multi.String()})

	sNothing, sNothingID := create("s-nothing")
	_ = sNothing

	skillsFor := func(u uuid.UUID) []string {
		t.Helper()
		idx, err := e.svc.SkillsForUser(ctx, u)
		if err != nil {
			t.Fatalf("SkillsForUser(%s): %v", u, err)
		}
		out := make([]string, 0, len(idx))
		for _, it := range idx {
			out = append(out, it.Name)
		}
		sort.Strings(out)
		return out
	}
	want := func(names ...string) []string { sort.Strings(names); return names }

	// multi：直接用户 + 用户组 + 所在部门（A1S 直接、A 含下级、B 直接）并集；停用/删除/撤回/未授予不可见；多重匹配只出现一次。
	gotMulti := skillsFor(f.multi)
	if exp := want(sUser, sGroup, sDeptDirect, sDeptSub, sDeptB, sMulti); !slices.Equal(gotMulti, exp) {
		t.Fatalf("multi 可见 Skill = %v，want %v", gotMulti, exp)
	}
	// uA1（A1S）：直接部门 + A 含下级 + sMulti 的 A1S 部门授权（即使它也有用户 / 组授权）；
	// 看不到 A 不含下级的授权、B、组（gUser 只含 multi）、直接用户授予。
	gotA1 := skillsFor(f.uA1)
	if exp := want(sDeptDirect, sDeptSub, sMulti); !slices.Equal(gotA1, exp) {
		t.Fatalf("uA1 可见 Skill = %v，want %v", gotA1, exp)
	}
	// uB（B）：只有 B 部门直接授权。
	gotB := skillsFor(f.uB)
	if exp := want(sDeptB); !slices.Equal(gotB, exp) {
		t.Fatalf("uB 可见 Skill = %v，want %v", gotB, exp)
	}
	// uA（A）：A 直接成员即使 includeSubDepartments=false 也能命中；含下级的 A 授权同样命中。
	gotA := skillsFor(uA)
	if exp := want(sDeptSub, sDeptNoSub); !slices.Equal(gotA, exp) {
		t.Fatalf("uA 可见 Skill = %v，want %v", gotA, exp)
	}
	// uNone：无部门、无组，空。
	if got := skillsFor(uNone); len(got) != 0 {
		t.Fatalf("uNone 不应看到任何 Skill: %v", got)
	}

	// 普通用户 list 与 SkillsForUser 使用同一并集匹配；disable 之前 multi 的 list 应含 6 条。
	multiList := e.mustSkillCall(t, principal(f.multi), "platform.skill.list", map[string]any{"limit": 500})
	gotList := skillNames(multiList["items"].([]any))
	sort.Strings(gotList)
	if exp := want(sUser, sGroup, sDeptDirect, sDeptSub, sDeptB, sMulti); !slices.Equal(gotList, exp) {
		t.Fatalf("multi list 可见 Skill = %v，want %v", gotList, exp)
	}
	// 普通用户 get：已分发且启用的可读（含 grants）；未分发 / 已停用 / 已删除 / 已撤回为 forbidden。
	if g := e.mustSkillCall(t, principal(f.multi), "platform.skill.get", map[string]any{"id": sGroupID}); g["id"] != sGroupID || len(g["grants"].([]any)) != 1 {
		t.Fatalf("multi get sGroup: %v", g)
	}
	for _, id := range []string{sNothingID, sDisabledID, sRevokedID} {
		e.skillWantErr(t, principal(f.multi), "platform.skill.get", map[string]any{"id": id}, contract.CodeForbidden)
	}
	e.skillWantErr(t, principal(f.multi), "platform.skill.get", map[string]any{"id": sDeletedID}, contract.CodeNotFound)

	// SkillForUser：按名加载已启用且已分发的 Skill；不可见 / 停用 / 删除 / 撤回 / 未授予都返回 not_found。
	def, err := e.svc.SkillForUser(ctx, f.multi, sGroup)
	if err != nil {
		t.Fatalf("SkillForUser(sGroup): %v", err)
	}
	if def.Name != sGroup || def.Version != 1 || def.Title != "并集测试" || def.When != "用户要求审核合同" ||
		!slices.Equal(def.Capabilities, []string{"crm.contract.get", "crm.contract.update", "file.read"}) ||
		!strings.Contains(def.Prompt, "你是合同审核专家") || !slices.Equal(def.Resources, []string{"checklist.pdf"}) {
		t.Fatalf("SkillForUser 定义: %+v", def)
	}
	if _, err := e.svc.SkillForUser(ctx, f.uA1, sGroup); err == nil {
		t.Fatal("uA1 不应能加载仅授予 multi 的 Skill")
	} else {
		wantCode(t, err, contract.CodeNotFound)
	}
	for _, n := range []string{sNothing, sDisabled, sDeleted, sRevoked, sDeptNoSub} {
		if _, err := e.svc.SkillForUser(ctx, f.multi, n); err == nil {
			t.Fatalf("multi 不应能加载 %s", n)
		} else {
			wantCode(t, err, contract.CodeNotFound)
		}
	}
	if _, err := e.svc.SkillForUser(ctx, uNone, sUser); err == nil {
		t.Fatal("uNone 不应能加载任何 Skill")
	} else {
		wantCode(t, err, contract.CodeNotFound)
	}

	// 每次加载重算：新分发立即生效；新停用立即失效。
	grant(sNothingID, "department", uuid.MustParse(f.a), true)
	if idx, err := e.svc.SkillsForUser(ctx, f.multi); err != nil || !slices.Contains(skillIndexNames(idx), sNothing) {
		t.Fatalf("新分发 A（含下级）后 multi 应看到 %s: %v %v", sNothing, idx, err)
	}
	e.mustSkillCall(t, e.admin, "platform.skill.disable", map[string]any{"id": sUserID})
	if idx, err := e.svc.SkillsForUser(ctx, f.multi); err != nil || slices.Contains(skillIndexNames(idx), sUser) {
		t.Fatalf("停用后 multi 不应再看到 %s: %v %v", sUser, idx, err)
	}
}

func skillIndexNames(idx []SkillIndex) []string {
	out := make([]string, 0, len(idx))
	for _, it := range idx {
		out = append(out, it.Name)
	}
	return out
}

// TestSkillsForUserLimit 校验索引上限 50 条与稳定排序；懒加载按名加载不受索引上限影响。
func TestSkillsForUserLimit(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("limit-u"))
	prefix := uniq("limit")
	now := time.Now().UTC()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		for i := 0; i < 55; i++ {
			name := fmt.Sprintf("%s-%02d", prefix, i)
			spec := basicSkillYAML(e.env.APIGroup, name, fmt.Sprintf("技能 %02d", i))
			id := uuid.Must(uuid.NewV7())
			if _, err := tx.Exec(ctx, `INSERT INTO platform.skill (id, name, version, scope_level, spec, enabled, created_by, created_at, updated_at)
VALUES ($1, $2, 1, 'org', to_jsonb($3::text), true, $4, $5, $5)`, id, name, spec, e.admin.UserID, now); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO platform.skill_grant (skill_id, subject_type, subject_id, include_sub_departments, granted_by, created_at)
VALUES ($1, 'user', $2, false, $3, $4)`, id, u, e.admin.UserID, now); err != nil {
				return err
			}
		}
		return nil
	})
	idx, err := e.svc.SkillsForUser(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx) != MaxSkillIndex {
		t.Fatalf("索引应截断到 %d 条，实际 %d", MaxSkillIndex, len(idx))
	}
	for i, it := range idx {
		wantName := fmt.Sprintf("%s-%02d", prefix, i)
		if it.Name != wantName || it.Title != fmt.Sprintf("技能 %02d", i) || it.When != "用户要求审核合同" {
			t.Fatalf("索引[%d] = %+v，want name=%s", i, it, wantName)
		}
	}
	// 第 51 条以后仍可按名加载。
	last := fmt.Sprintf("%s-54", prefix)
	def, err := e.svc.SkillForUser(ctx, u, last)
	if err != nil {
		t.Fatalf("SkillForUser(%s): %v", last, err)
	}
	if def.Name != last || def.Version != 1 || def.Title != "技能 54" {
		t.Fatalf("def: %+v", def)
	}
}

// ---- capabilities 子集校验 ----

// fakeSkillCatalog 同时实现 CapabilityCatalog 与 SkillCapabilityCatalog（最小注入接口）。
type fakeSkillCatalog struct {
	caps map[uuid.UUID][]string
	err  error
}

func (f *fakeSkillCatalog) CapabilityInfo(string) (CapabilityInfo, bool) {
	return CapabilityInfo{}, false
}

func (f *fakeSkillCatalog) CallableCapabilities(_ context.Context, p *contract.Principal) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	if p == nil {
		return nil, nil
	}
	return f.caps[p.UserID], nil
}

func TestSkillCapabilitiesSubset(t *testing.T) {
	cat := &fakeSkillCatalog{caps: map[uuid.UUID][]string{}}
	e := newTestEnv(t, func(d *Deps) { d.Catalog = cat })
	uOrg := e.seedUser(t, uniq("caps-org"))
	dept := e.seedDept(t, uniq("caps-dept"), nil)
	e.mustInvoke(t, e.admin, "platform.role.bind", map[string]any{
		"role": "org_admin", "subjectType": "user", "subjectId": uOrg.String(), "scopeDepartmentId": dept.String(),
	})
	cat.caps[e.admin.UserID] = []string{"crm.contract.get", "crm.contract.update", "platform.user.me"}
	cat.caps[uOrg] = []string{"crm.contract.get"}
	pOrg := principal(uOrg)
	capsYAML := func(name string, caps ...string) string {
		return skillYAMLWithCaps(e.env.APIGroup, name, "能力测试", caps)
	}

	// 平台管理员：子集通过；含不可调能力 → forbidden。
	n1 := uniq("caps-ok")
	out := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{
		"name": n1, "spec": capsYAML(n1, "crm.contract.get", "platform.user.me"),
	})
	id1 := out["id"].(string)
	nBad := uniq("caps-bad")
	err := e.skillWantErr(t, e.admin, "platform.skill.create", map[string]any{
		"name": nBad, "spec": capsYAML(nBad, "crm.contract.get", "crm.contract.delete"),
	}, contract.CodeForbidden)
	if !strings.Contains(err.Message, "crm.contract.delete") {
		t.Fatalf("应指出无权能力: %q", err.Message)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.skill WHERE name = $1`, nBad); n != 0 {
		t.Fatalf("越权能力不应落库: %d", n)
	}
	// 更新同样校验：越权 → forbidden 且不产生新版本；子集 → 成功。
	e.skillWantErr(t, e.admin, "platform.skill.update", map[string]any{
		"name": n1, "spec": capsYAML(n1, "platform.user.me", "crm.contract.delete"),
	}, contract.CodeForbidden)
	if n := e.count(t, `SELECT count(*) FROM platform.skill WHERE name = $1`, n1); n != 1 {
		t.Fatalf("越权更新不应新建版本: %d", n)
	}
	up := e.mustSkillCall(t, e.admin, "platform.skill.update", map[string]any{
		"name": n1, "spec": capsYAML(n1, "crm.contract.update"),
	})
	if up["version"] != float64(2) {
		t.Fatalf("子集更新应成功: %v", up)
	}
	_ = id1

	// 分级管理员：按操作者（而非原创建者）的可调能力校验。
	on := uniq("caps-org")
	own := e.mustSkillCall(t, pOrg, "platform.skill.create", map[string]any{
		"name": on, "spec": capsYAML(on, "crm.contract.get"),
	})
	_ = own
	onBad := uniq("caps-org-bad")
	e.skillWantErr(t, pOrg, "platform.skill.create", map[string]any{
		"name": onBad, "spec": capsYAML(onBad, "crm.contract.get", "platform.user.me"),
	}, contract.CodeForbidden)
	e.skillWantErr(t, pOrg, "platform.skill.update", map[string]any{
		"name": on, "spec": capsYAML(on, "platform.user.me"),
	}, contract.CodeForbidden)
	moved := e.mustSkillCall(t, pOrg, "platform.skill.update", map[string]any{
		"name": on, "spec": capsYAML(on, "crm.contract.get"),
	})
	if moved["version"] != float64(2) {
		t.Fatalf("org_admin 子集更新: %v", moved)
	}

	// 能力目录读取失败：内部错误，不落库。
	cat.err = errors.New("registry down")
	nErr := uniq("caps-err")
	_, capErr := e.invokeSpec(t, e.svc.skillSpecs(), e.admin, "platform.skill.create", map[string]any{
		"name": nErr, "spec": capsYAML(nErr, "crm.contract.get"),
	})
	if capErr == nil {
		t.Fatal("能力目录读取失败应报错")
	}
	if ce := contract.AsError(capErr); ce.Code != contract.CodeInternal {
		t.Fatalf("错误码 = %s，want internal（%v）", ce.Code, capErr)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.skill WHERE name = $1`, nErr); n != 0 {
		t.Fatalf("能力目录失败不应落库: %d", n)
	}
}

// ---- YAML 校验落库 / 原文保留 ----

func TestSkillSpecPreservesRawYAML(t *testing.T) {
	e := newTestEnv(t)
	name := uniq("raw-yaml")
	raw := "# 合同审核技能（保留注释与格式）\n" + e.skillYAML(name, "原文技能") + "\n# 尾注释\n"
	out := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": name, "spec": raw})
	if out["spec"] != raw || out["title"] != "原文技能" {
		t.Fatalf("create 应保留 YAML 原文: spec=%q title=%v", out["spec"], out["title"])
	}
	got := e.mustSkillCall(t, e.admin, "platform.skill.get", map[string]any{"id": out["id"]})
	if got["spec"] != raw {
		t.Fatalf("get 应返回 YAML 原文:\n%q\nwant:\n%q", got["spec"], raw)
	}
}

func TestSkillYAMLValidationAtCreate(t *testing.T) {
	e := newTestEnv(t)
	// YAML 不合法 / 资源头不合法：validation_failed，且不落库。
	cases := []struct {
		name string
		spec func(n string) string
		msg  string
	}{
		{"kind 错误", func(n string) string { return strings.Replace(e.skillYAML(n, "x"), "kind: Skill", "kind: Workflow", 1) }, "kind 必须是 Skill"},
		{"apiVersion 硬编码", func(n string) string {
			return strings.Replace(e.skillYAML(n, "x"), e.env.APIGroup+"/v1", "zeokeel.io/v1", 1)
		}, "apiVersion"},
		{"metadata.name 与 name 不一致", func(n string) string { return e.skillYAML(n+"-other", "x") }, "metadata.name"},
		{"prompt 与 steps 都缺失", func(n string) string {
			return strings.Replace(e.skillYAML(n, "x"), "  prompt: |\n    你是合同审核专家。\n", "", 1)
		}, "spec.prompt"},
		{"非 YAML", func(n string) string { return "{\"not\":\"yaml" }, "spec"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := uniq("bad-yaml")
			err := e.skillWantErr(t, e.admin, "platform.skill.create", map[string]any{"name": n, "spec": c.spec(n)}, contract.CodeValidationFailed)
			if !strings.Contains(err.Message, c.msg) {
				t.Fatalf("错误消息 %q 应包含 %q", err.Message, c.msg)
			}
			if cnt := e.count(t, `SELECT count(*) FROM platform.skill WHERE name = $1`, n); cnt != 0 {
				t.Fatalf("校验失败不应落库: %d", cnt)
			}
		})
	}
	// name 格式错误（输入 schema 只限制长度）。
	n := uniq("Bad-Name")
	err := e.skillWantErr(t, e.admin, "platform.skill.create", map[string]any{"name": n, "spec": e.skillYAML(n, "x")}, contract.CodeValidationFailed)
	if len(err.FieldErrors) == 0 || err.FieldErrors[0].Field != "name" {
		t.Fatalf("name 错误应指向 name 字段: %+v", err)
	}
	// name 为空由 inputSchema 拦截。
	e.skillWantErr(t, e.admin, "platform.skill.create", map[string]any{"name": "", "spec": "x"}, contract.CodeInvalidInput)
}

// ---- 示例契约测试 ----

func TestSkillExamples(t *testing.T) {
	e := newTestEnv(t)
	specs := e.svc.skillSpecs()
	// 9 个能力齐全；管理类为高风险 + 人工确认（第 10.1.2 节平台管理），查询为低风险。
	wantIDs := []string{
		"platform.skill.create", "platform.skill.delete", "platform.skill.disable", "platform.skill.enable", "platform.skill.get",
		"platform.skill.grant", "platform.skill.list", "platform.skill.revoke", "platform.skill.update",
	}
	var ids []string
	for _, sp := range specs {
		ids = append(ids, sp.ID)
		if sp.Kind == contract.KindMutation {
			if sp.Risk != contract.RiskHigh || sp.Confirm != contract.ConfirmHuman {
				t.Errorf("%s 应为 high + human（平台管理）: risk=%v confirm=%v", sp.ID, sp.Risk, sp.Confirm)
			}
		} else if sp.Risk != contract.RiskLow {
			t.Errorf("%s 查询应为 low: %v", sp.ID, sp.Risk)
		}
		if len(sp.Examples) == 0 {
			t.Errorf("%s 缺少示例", sp.ID)
		}
	}
	sort.Strings(ids)
	if !slices.Equal(ids, wantIDs) {
		t.Fatalf("能力清单 = %v，want %v", ids, wantIDs)
	}
	p := &contract.Principal{UserID: uuid.MustParse(exAdminUser), ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI, AuthTime: time.Now()}
	// 两轮：示例数据可重入（seedSkillExamples 会清理上一轮示例新建 / 更新 / 删除的数据）。
	for round := 0; round < 2; round++ {
		e.seedSkillExamples(t)
		for _, sp := range specs {
			sp := sp
			t.Run(fmt.Sprintf("round%d/%s", round, sp.ID), func(t *testing.T) { checkExamples(t, sp, p) })
		}
	}
}

// seedSkillExamples 准备 platform.skill.* 示例契约测试所需的固定数据（可重复运行）。
// TestContractAllSpecs 接入时应在 seedExamples 末尾调用它。
func (e *testEnv) seedSkillExamples(t *testing.T) {
	t.Helper()
	now := time.Now().UTC()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		// 最小前置数据（独立运行本测试时也需要；seedExamples 已插入时无副作用）。
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO platform.users (id, username, display_name, status, created_at, updated_at) VALUES
 ($1, 'exadmin', '平台管理员', 'active', now(), now()), ($2, 'zhangsan', '张三', 'active', now(), now())
 ON CONFLICT (id) DO NOTHING`, []any{exAdminUser, exUserZhang}},
			{`INSERT INTO platform.department (id, name, parent_id, status, sort) VALUES ($1, '销售部', NULL, 'active', 1)
 ON CONFLICT (id) DO NOTHING`, []any{exDeptSales}},
			{`INSERT INTO platform.department_closure (ancestor_id, descendant_id, depth) VALUES ($1, $1, 0) ON CONFLICT DO NOTHING`, []any{exDeptSales}},
			{`INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('platform_admin', 'user', $1) ON CONFLICT DO NOTHING`, []any{exAdminUser}},
			// 清理示例会新建 / 更新 / 删除的 Skill 与分发（CASCADE）。
			{`DELETE FROM platform.skill WHERE name IN ('contract-review', 'contract-review-copy', 'example-created', 'example-temp', 'example-disable', 'example-enable')`, nil},
		} {
			if _, err := tx.Exec(ctx, q.sql, q.args...); err != nil {
				return err
			}
		}
		salesDept := uuid.MustParse(exDeptSales)
		for _, s := range []struct {
			id, name, level string
			owner           *uuid.UUID
			enabled         bool
			spec            string
		}{
			{skillExContractID, "contract-review", "org", nil, true, skillExSpecContract},
			{skillExCopyID, "contract-review-copy", "department", &salesDept, true, skillExSpecCopy},
			{skillExDeleteID, "example-temp", "org", nil, true, skillExSpecTemp},
			{skillExDisableID, "example-disable", "org", nil, true, skillExSpecDisable},
			{skillExEnableID, "example-enable", "org", nil, false, skillExSpecEnable},
		} {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.skill (id, name, version, scope_level, owner_dept_id, spec, enabled, created_by, created_at, updated_at)
VALUES ($1, $2, 1, $3, $4, to_jsonb($5::text), $6, $7, $8, $8)`,
				s.id, s.name, s.level, s.owner, s.spec, s.enabled, exAdminUser, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// 编辑已停用的 Skill 不应意外重新上线：update 生成的新版本保持停用，分发关系保留到显式 enable。
func TestSkillUpdateKeepsDisabledState(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	name := uniq("disabled-edit")
	u := e.seedUser(t, uniq("skill-disabled-u"))
	yaml1 := e.skillYAML(name, "停用编辑")
	created := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": name, "spec": yaml1})
	id1 := created["id"].(string)
	e.mustSkillCall(t, e.admin, "platform.skill.grant", map[string]any{"skillId": id1, "subjectType": "user", "subjectId": u.String()})
	e.mustSkillCall(t, e.admin, "platform.skill.disable", map[string]any{"id": id1})

	yaml2 := e.skillYAML(name, "停用编辑 v2")
	up := e.mustSkillCall(t, e.admin, "platform.skill.update", map[string]any{"name": name, "spec": yaml2})
	id2 := up["id"].(string)
	if id2 == id1 || up["version"] != float64(2) || up["enabled"] != false {
		t.Fatalf("update 已停用 Skill 应生成停用的新版本: %v", up)
	}
	if gs := grantSubjects(t, up); !slices.Equal(gs, []string{"user:" + u.String() + ":false"}) {
		t.Fatalf("update 应保留分发关系: %v", gs)
	}
	if idx, err := e.svc.SkillsForUser(ctx, u); err != nil || len(idx) != 0 {
		t.Fatalf("停用版本不应下发给用户: %+v %v", idx, err)
	}
	en := e.mustSkillCall(t, e.admin, "platform.skill.enable", map[string]any{"id": id2})
	if en["enabled"] != true {
		t.Fatalf("显式 enable 后应启用: %v", en)
	}
	if idx, err := e.svc.SkillsForUser(ctx, u); err != nil || len(idx) != 1 || idx[0].Title != "停用编辑 v2" {
		t.Fatalf("enable 后应下发给用户: %+v %v", idx, err)
	}
}
