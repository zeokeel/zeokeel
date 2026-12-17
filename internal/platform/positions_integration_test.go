package platform

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// M3（ADR-070）：岗位 CRUD、用户岗位与职级、部门分管领导、停用时记录离职时间。

func TestPositionLifecycle(t *testing.T) {
	e := newTestEnv(t)
	code := uniq("CFO")
	cfo := e.mustInvoke(t, e.admin, "platform.position.create", map[string]any{"code": code, "name": "财务总监", "level": 8})
	if cfo["code"] != code || cfo["level"] != float64(8) || cfo["status"] != "active" || cfo["holderCount"] != float64(0) {
		t.Fatalf("create: %v", cfo)
	}
	_, err := e.invoke(t, e.admin, "platform.position.create", map[string]any{"code": code, "name": "重复", "level": 1})
	if ce := asErr(t, err); ce.Code != contract.CodeValidationFailed || ce.FieldErrors[0].Field != "code" {
		t.Fatalf("重复编码：%v", err)
	}
	mgrCode := uniq("MGR")
	mgr := e.mustInvoke(t, e.admin, "platform.position.create", map[string]any{"code": mgrCode, "name": "部门经理", "level": 5})
	cfoID, mgrID := cfo["id"].(string), mgr["id"].(string)

	u := e.seedUser(t, uniq("pos"))
	dept := e.seedDept(t, uniq("财务部"), nil)
	out := e.mustInvoke(t, e.admin, "platform.user.set_positions", map[string]any{"userId": u.String(), "positions": []map[string]any{
		{"positionId": mgrID, "departmentId": dept.String()},
		{"positionId": cfoID, "isPrimary": true},
	}})
	if out["level"] != float64(8) {
		t.Fatalf("setPositions: %v", out)
	}
	got := e.mustInvoke(t, e.admin, "platform.user.get", map[string]any{"id": u.String()})
	ps := got["positions"].([]any)
	if got["level"] != float64(8) || len(ps) != 2 {
		t.Fatalf("user.get: %v", got)
	}
	first := ps[0].(map[string]any)
	if first["positionId"] != cfoID || first["isPrimary"] != true || first["code"] != code || first["name"] != "财务总监" || first["level"] != float64(8) {
		t.Fatalf("主岗位应排在前面：%v", ps)
	}
	if ps[1].(map[string]any)["departmentId"] != dept.String() {
		t.Fatalf("任职部门：%v", ps)
	}
	// 改主岗位职级：同步任职者的职级
	e.mustInvoke(t, e.admin, "platform.position.update", map[string]any{"id": cfoID, "level": 9})
	if n := e.count(t, `SELECT level FROM platform.users WHERE id = $1`, u); n != 9 {
		t.Fatalf("职级应同步为 9：%d", n)
	}
	list := e.mustInvoke(t, e.admin, "platform.position.list", nil)
	var found map[string]any
	for _, it := range list["items"].([]any) {
		if it.(map[string]any)["id"] == cfoID {
			found = it.(map[string]any)
		}
	}
	if found == nil || found["holderCount"] != float64(1) || found["level"] != float64(9) {
		t.Fatalf("list: %v", found)
	}
	// 校验：两个主岗位、岗位不存在、部门不存在
	for _, bad := range [][]map[string]any{
		{{"positionId": cfoID, "isPrimary": true}, {"positionId": mgrID, "isPrimary": true}},
		{{"positionId": uuid.NewString()}},
		{{"positionId": mgrID, "departmentId": uuid.NewString()}},
	} {
		_, err := e.invoke(t, e.admin, "platform.user.set_positions", map[string]any{"userId": u.String(), "positions": bad})
		wantCode(t, err, contract.CodeValidationFailed)
	}
	// 未指定主岗位时第一个为主岗位
	out = e.mustInvoke(t, e.admin, "platform.user.set_positions", map[string]any{"userId": u.String(), "positions": []map[string]any{{"positionId": mgrID}}})
	if out["level"] != float64(5) {
		t.Fatalf("第一个为主岗位：%v", out)
	}
	// 归档：列表默认不含；不能再任职
	e.mustInvoke(t, e.admin, "platform.position.archive", map[string]any{"id": cfoID})
	for _, it := range e.mustInvoke(t, e.admin, "platform.position.list", nil)["items"].([]any) {
		if it.(map[string]any)["id"] == cfoID {
			t.Fatal("已归档岗位默认不列出")
		}
	}
	arch := e.mustInvoke(t, e.admin, "platform.position.list", map[string]any{"includeArchived": true})
	seen := false
	for _, it := range arch["items"].([]any) {
		seen = seen || (it.(map[string]any)["id"] == cfoID && it.(map[string]any)["status"] == "archived")
	}
	if !seen {
		t.Fatalf("includeArchived：%v", arch)
	}
	_, err = e.invoke(t, e.admin, "platform.user.set_positions", map[string]any{"userId": u.String(), "positions": []map[string]any{{"positionId": cfoID}}})
	wantCode(t, err, contract.CodeValidationFailed)
	// 清空岗位：职级为 0
	if out := e.mustInvoke(t, e.admin, "platform.user.set_positions", map[string]any{"userId": u.String(), "positions": []any{}}); out["level"] != float64(0) {
		t.Fatalf("清空：%v", out)
	}
	// 维护岗位只限平台管理员；岗位列表应用构建者与应用管理员也可读（设计审批时选择岗位）
	if RequirementFor("platform.position.create") != RequirePlatformAdmin || RequirementFor("platform.user.set_positions") != RequirePlatformAdmin ||
		RequirementFor("platform.position.list") != RequireAdminOrCreatorOrAppDeveloper {
		t.Fatal("岗位能力的授权要求不对")
	}
}

func TestDepartmentSupervisor(t *testing.T) {
	e := newTestEnv(t)
	vp := e.seedUser(t, uniq("vp"))
	dept := e.seedDept(t, uniq("销售部"), nil)
	d := e.mustInvoke(t, e.admin, "platform.department.update", map[string]any{"id": dept.String(), "supervisorId": vp.String()})
	if d["supervisorId"] != vp.String() {
		t.Fatalf("update: %v", d)
	}
	tree := e.mustInvoke(t, e.admin, "platform.org.tree", map[string]any{"rootId": dept.String()})
	if tree["departments"].([]any)[0].(map[string]any)["supervisorId"] != vp.String() {
		t.Fatalf("tree: %v", tree)
	}
	_, err := e.invoke(t, e.admin, "platform.department.update", map[string]any{"id": dept.String(), "supervisorId": uuid.NewString()})
	wantCode(t, err, contract.CodeValidationFailed)
	if d := e.mustInvoke(t, e.admin, "platform.department.update", map[string]any{"id": dept.String(), "supervisorId": nil}); d["supervisorId"] != nil {
		t.Fatalf("清空：%v", d)
	}
}

func TestUserDisableLeftAt(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("leave"))
	out := e.mustInvoke(t, e.admin, "platform.user.disable", map[string]any{"id": u.String()})
	if out["handoverSuggested"] != true {
		t.Fatalf("disable: %v", out)
	}
	got := e.mustInvoke(t, e.admin, "platform.user.get", map[string]any{"id": u.String()})
	if got["leftAt"] == nil || got["positions"] == nil {
		t.Fatalf("停用后应有 leftAt：%v", got)
	}
	e.mustInvoke(t, e.admin, "platform.user.enable", map[string]any{"id": u.String()})
	if got := e.mustInvoke(t, e.admin, "platform.user.get", map[string]any{"id": u.String()}); got["leftAt"] != nil {
		t.Fatalf("重新启用后应清空 leftAt：%v", got)
	}
}

// seedOrgExamples 准备岗位能力示例引用的数据（契约测试，TestContractAllSpecs）：两个固定岗位；清掉上次示例新建的 HRBP。
func (e *testEnv) seedOrgExamples(t *testing.T) {
	t.Helper()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		for _, q := range []string{
			`DELETE FROM platform.user_position WHERE position_id IN (SELECT id FROM platform.position WHERE code = 'HRBP')`,
			`DELETE FROM platform.position WHERE code = 'HRBP'`,
			`INSERT INTO platform.position (id, code, name, level, status, created_at, updated_at) VALUES
 ('` + exPositionCFO + `', 'EX-CFO', '财务总监', 8, 'active', now(), now()), ('` + exPositionMgr + `', 'EX-MGR', '部门经理', 5, 'active', now(), now())
 ON CONFLICT (id) DO UPDATE SET status = 'active', level = EXCLUDED.level`,
		} {
			if _, err := tx.Exec(ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
}

// 组织同步写入岗位（ADR-070、ADR-078）：按编码找岗位，不存在则新建（名称取编码、职级 0）；整体替换用户岗位并维护职级；
// 已归档的岗位跳过；未变化时不写审计。
func TestSyncSetUserPositions(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("syncpos"))
	dept := e.seedDept(t, uniq("研发部"), nil)
	cto := uniq("CTO")
	e.mustInvoke(t, e.admin, "platform.position.create", map[string]any{"code": cto, "name": "技术总监", "level": 7})
	old := uniq("OLD")
	oldOut := e.mustInvoke(t, e.admin, "platform.position.create", map[string]any{"code": old, "name": "旧岗位", "level": 9})
	e.mustInvoke(t, e.admin, "platform.position.archive", map[string]any{"id": oldOut["id"]})
	dev := uniq("DEV")

	if err := e.svc.SyncSetUserPositions(ctx, u, []SyncPosition{{Code: dev, DeptID: &dept}, {Code: cto, Primary: true}, {Code: old}}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.position WHERE code = $1 AND name = $1 AND level = 0 AND status = 'active'`, dev); n != 1 {
		t.Fatal("不存在的岗位编码应新建")
	}
	if n := e.count(t, `SELECT level FROM platform.users WHERE id = $1`, u); n != 7 {
		t.Fatalf("职级应取主岗位 7：%d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.user_position WHERE user_id = $1`, u); n != 2 {
		t.Fatalf("应有 2 个岗位（已归档的跳过）：%d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.user_position up JOIN platform.position p ON p.id = up.position_id
WHERE up.user_id = $1 AND p.code = $2 AND up.department_id = $3 AND NOT up.is_primary`, u, dev, dept); n != 1 {
		t.Fatal("任职部门未写入")
	}
	if n := e.syncAudits(t, "platform.user.set_positions", u); n != 1 {
		t.Fatalf("审计 = %d", n)
	}
	// 未变化：不写
	if err := e.svc.SyncSetUserPositions(ctx, u, []SyncPosition{{Code: cto, Primary: true}, {Code: dev, DeptID: &dept}}); err != nil {
		t.Fatal(err)
	}
	if n := e.syncAudits(t, "platform.user.set_positions", u); n != 1 {
		t.Fatalf("未变化不应再写审计：%d", n)
	}
	// 清空：职级归 0
	if err := e.svc.SyncSetUserPositions(ctx, u, nil); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.user_position WHERE user_id = $1`, u); n != 0 {
		t.Fatal("清空后不应有岗位")
	}
	if n := e.count(t, `SELECT level FROM platform.users WHERE id = $1`, u); n != 0 {
		t.Fatalf("清空后职级应为 0：%d", n)
	}
}
