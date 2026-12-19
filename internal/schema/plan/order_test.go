package plan_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/ddl"
	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/store"
)

// mapPolicies 是按对象名给出 RLS USING 的测试 PolicyCompiler（ADR-466 的排序用例）：
// 值中的 {s} 替换为应用业务 schema（已引用），未列出的对象为 "true"。
type mapPolicies map[string]string

func (m mapPolicies) RowPolicyUsing(appKey string, _ json.RawMessage, objectName string) (string, error) {
	u, ok := m[objectName]
	if !ok {
		return "true", nil
	}
	n, err := store.AppNamesFor(appKey)
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(u, "{s}", ddl.Ident(n.Schema)), nil
}

// orderCase 是一个排序用例：当前与目标 DSL（应用名为 crm，集成测试中换成测试应用的 key）及各自的策略。
type orderCase struct {
	old, new       string
	oldPol, newPol mapPolicies
	opts           plan.Options
}

// childOf 返回组成明细形状的 RLS USING（第 8.10 节，ADR-060）：父记录可见即可见。
// 外层列写成 PG 反解析后的带表名形式，使集成测试中实际结构与模型的比较不因写法不同而误报。
func childOf(child, parent, fk string) string {
	return `EXISTS (SELECT 1 FROM {s}."` + parent + `" p WHERE p."id" = "` + child + `"."` + fk + `")`
}

var (
	// salesOrder 把 customer 改名为 sales_order（引用它的字段同步改为新名字）。
	salesOrder = func(src string) string {
		src = strings.Replace(src, "  name: customer\n", "  name: sales_order\n", 1)
		return strings.ReplaceAll(src, "{object: customer}", "{object: sales_order}")
	}
	bLine = `apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: b_line
  id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E601
  title: 明细
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E602}
      parent: {type: string, format: uuid, title: 父, x-zeokeel-ref: {object: sales_order}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E603}
`
	custBuddy = st.Customer + "      buddy: {type: string, format: uuid, title: 关联, x-zeokeel-ref: {object: customer}, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	amountPol = `("amount" IS NULL OR "amount" >= 0)`

	orderCases = map[string]orderCase{
		// 缺陷 1：已有对象改名，同时新建引用它的明细（明细的策略引用父表的新名字）。
		"new_child_of_renamed": {
			old: st.Join(st.Application, st.Customer, st.Opportunity), new: st.Join(st.Application, salesOrder(st.Customer), salesOrder(st.Opportunity), bLine),
			newPol: mapPolicies{"b_line": childOf("b_line", "sales_order", "parent")},
		},
		// 缺陷 2：已有明细（opportunity 排在 sales_order 之前）的策略随父表改名而变化。
		"child_policy_parent_renamed": {
			old: st.Join(st.Application, st.Customer, st.Opportunity), new: st.Join(st.Application, salesOrder(st.Customer), salesOrder(st.Opportunity)),
			oldPol: mapPolicies{"opportunity": childOf("opportunity", "customer", "customer")}, newPol: mapPolicies{"opportunity": childOf("opportunity", "sales_order", "customer")},
		},
		// 缺陷 3：已有引用字段改为指向本次新建的对象。
		"ref_to_new_object": {
			old: st.Join(st.Application, custBuddy), new: st.Join(st.Application, strings.Replace(custBuddy, "{object: customer}", "{object: project}", 1), project),
		},
		// 缺陷 4：改类型的列被 RLS 行策略引用。
		"alter_type_policy_column": {
			old:    st.Join(st.Application, st.Customer, st.Opportunity),
			new:    st.Join(st.Application, st.Customer, strings.Replace(st.Opportunity, "x-zeokeel-type: money,", "x-zeokeel-type: money, x-zeokeel-precision: 20,", 1)),
			oldPol: mapPolicies{"opportunity": amountPol}, newPol: mapPolicies{"opportunity": amountPol},
			opts: plan.Options{NoBackup: true},
		},
	}
)

// compileFor 编译 src（应用 key 为 key）；prev 为当前模型。
func compileFor(t *testing.T, key, src string, pol mapPolicies, prev *physical.Model) (*physical.Model, *dsl.App) {
	t.Helper()
	src = st.ForKey(src, key)
	app := st.AppKey(t, src, key)
	m, err := physical.Compile(app, physical.Options{Key: key, Content: st.Content(t, src), Policies: pol, Prev: prev})
	if err != nil {
		t.Fatal(err)
	}
	return m, app
}

// buildOrder 生成用例从 old 到 new 的计划（应用 key 为 key）。
func buildOrder(t *testing.T, key string, c orderCase) *plan.Plan {
	t.Helper()
	cur, curApp := compileFor(t, key, c.old, c.oldPol, nil)
	tm, tApp := compileFor(t, key, c.new, c.newPol, cur)
	opts := c.opts
	opts.Key, opts.Timezone = key, "Asia/Shanghai"
	if opts.MigrationID == "" {
		opts.MigrationID = "mig_01JG2K8M4N6P8R0T2V4X6Z8B1C"
	}
	p, err := plan.Build(diff.Diff(diff.Input{Cur: cur, Target: tm, CurApp: curApp, TargetApp: tApp}), tm, opts)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// seqOf 返回第一个满足 f 的步骤序号；没有时测试失败。
func seqOf(t *testing.T, p *plan.Plan, what string, f func(s plan.Step) bool) plan.Step {
	t.Helper()
	for _, s := range p.Steps {
		if f(s) {
			return s
		}
	}
	t.Fatalf("计划中没有%s:\n%s", what, p.Text())
	return plan.Step{}
}

func stmtHas(s plan.Step, sub string) bool {
	return strings.Contains(strings.Join(s.Statements, "\n"), sub)
}

// 缺陷 1（ADR-466）：新建表的 RLS 策略在 switch 中、全部改名之后创建；expand 中不出现目标表名 sales_order。
func TestOrderNewChildOfRenamedParent(t *testing.T) {
	p := buildOrder(t, st.Key, orderCases["new_child_of_renamed"])
	for _, s := range p.Steps {
		if s.Phase != plan.PhaseSwitch && stmtHas(s, `"sales_order"`) {
			t.Fatalf("改名之前的阶段引用了目标表名 sales_order：#%d %s\n%s", s.Seq, s.Kind, p.Text())
		}
	}
	ct := seqOf(t, p, "b_line 建表", func(s plan.Step) bool { return s.Kind == plan.StepCreateTable && s.Table == "b_line" })
	if stmtHas(ct, "CREATE POLICY") || !stmtHas(ct, "FORCE ROW LEVEL SECURITY") {
		t.Fatalf("建表步骤应启用 RLS、不含策略：%v", ct.Statements)
	}
	rn := seqOf(t, p, "改名", func(s plan.Step) bool { return s.Kind == plan.StepRename })
	pol := seqOf(t, p, "b_line 的策略", func(s plan.Step) bool { return stmtHas(s, `CREATE POLICY`) && stmtHas(s, `ON "app_crm"."b_line"`) })
	if pol.Phase != plan.PhaseSwitch || pol.Seq < rn.Seq || pol.Kind != plan.StepCreatePolicy {
		t.Fatalf("b_line 的策略应在 switch 中改名之后创建：rename #%d，policy #%d %s %s\n%s", rn.Seq, pol.Seq, pol.Phase, pol.Kind, p.Text())
	}
}

// 缺陷 2（ADR-466）：已有明细的策略变更排在父表改名之后。
func TestOrderChildPolicyAfterParentRename(t *testing.T) {
	p := buildOrder(t, st.Key, orderCases["child_policy_parent_renamed"])
	rn := seqOf(t, p, "改名", func(s plan.Step) bool { return s.Kind == plan.StepRename })
	ap := seqOf(t, p, "opportunity 的策略变更", func(s plan.Step) bool { return s.Kind == plan.StepAlterPolicy && s.Table == "opportunity" })
	if ap.Seq < rn.Seq || !stmtHas(ap, `"sales_order"`) {
		t.Fatalf("策略变更应在父表改名之后：rename #%d，alter_policy #%d\n%s", rn.Seq, ap.Seq, p.Text())
	}
}

// 缺陷 5（ADR-466）：表改名不使引用它的外键被判为变化（外键引用随 PG 改名自动跟随）。
func TestOrderRenameKeepsIncomingForeignKeys(t *testing.T) {
	for _, name := range []string{"new_child_of_renamed", "child_policy_parent_renamed"} {
		p := buildOrder(t, st.Key, orderCases[name])
		for _, op := range p.Ops {
			if (op.Kind == diff.AddForeignKey || op.Kind == diff.DropForeignKey) && op.Table == "opportunity" {
				t.Fatalf("%s：改名不应重建 opportunity 的外键：%+v\n%s", name, op, p.Text())
			}
		}
	}
}

// 缺陷 3（ADR-466）：已有引用字段改为指向本次新建的对象：预检不连接尚不存在的表，已有非空值即阻止；外键在建表之后添加。
func TestOrderRefToNewObject(t *testing.T) {
	p := buildOrder(t, st.Key, orderCases["ref_to_new_object"])
	ck := seqOf(t, p, "预检", func(s plan.Step) bool { return s.Kind == plan.StepCheckDangling })
	if stmtHas(ck, "JOIN") || stmtHas(ck, `"project"`) || !stmtHas(ck, `"buddy" IS NOT NULL`) {
		t.Fatalf("预检不应连接本次新建的表：%v", ck.Statements)
	}
	mustContain(t, "预检说明", ck.Message, "customer.buddy", "project", "本次新建")
	ct := seqOf(t, p, "project 建表", func(s plan.Step) bool { return s.Kind == plan.StepCreateTable && s.Table == "project" })
	fk := seqOf(t, p, "外键", func(s plan.Step) bool { return s.Kind == plan.StepAddForeignKey && s.Table == "customer" })
	if fk.Seq < ct.Seq {
		t.Fatalf("外键应在建表之后：\n%s", p.Text())
	}
}

// 缺陷 4（ADR-466）：改类型的列被策略引用时，switch 中先删除策略、改类型，再按目标定义重建策略。
func TestOrderAlterTypeColumnInPolicy(t *testing.T) {
	p := buildOrder(t, st.Key, orderCases["alter_type_policy_column"])
	dp := seqOf(t, p, "删除策略", func(s plan.Step) bool { return s.Kind == plan.StepDropPolicy })
	at := seqOf(t, p, "改类型", func(s plan.Step) bool { return s.Kind == plan.StepAlterType })
	cp := seqOf(t, p, "重建策略", func(s plan.Step) bool { return s.Kind == plan.StepCreatePolicy && s.Table == "opportunity" })
	if !(dp.Seq < at.Seq && at.Seq < cp.Seq) || dp.Phase != plan.PhaseSwitch || cp.Phase != plan.PhaseSwitch || *dp.TxnGroup != *cp.TxnGroup {
		t.Fatalf("顺序应为 drop_policy → alter_type → create_policy（同一 switch 事务）：\n%s", p.Text())
	}
	mustContain(t, "删除策略", strings.Join(dp.Statements, "\n"), `DROP POLICY IF EXISTS "rls_t9q2w7e410" ON "app_crm"."opportunity"`)
	mustContain(t, "重建策略", strings.Join(cp.Statements, "\n"), `CREATE POLICY "rls_t9q2w7e410" ON "app_crm"."opportunity"`, `"amount" >= 0`)
	// 不引用该列的策略（customer）不受影响。
	for _, s := range p.Steps {
		if (s.Kind == plan.StepDropPolicy || s.Kind == plan.StepCreatePolicy) && s.Table == "customer" {
			t.Fatalf("customer 的策略不应重建：\n%s", p.Text())
		}
	}
}

// 待确认项：删除引用字段时外键只在回收站登记一次（trash_column 的 removed），drop_constraint 步骤幂等且不登记。
func TestDropRefColumnRegistersForeignKeyOnce(t *testing.T) {
	p := build(t, st.Join(st.Application, custBuddy), st.Join(st.Application, st.Customer), plan.Options{})
	inserts := 0
	for _, s := range p.Steps {
		for _, stmt := range s.Statements {
			if strings.Contains(stmt, "INSERT INTO") && strings.Contains(stmt, "trash") && s.Kind != plan.StepBackup {
				inserts++
				if n := strings.Count(stmt, `"name":"fk_t9q2w7e401_t9q2w7e404"`); n != 1 {
					t.Fatalf("外键在回收站登记中出现 %d 次：%s", n, stmt)
				}
			}
		}
	}
	if inserts != 1 {
		t.Fatalf("回收站登记 %d 次，期望 1：\n%s", inserts, p.Text())
	}
}

// 同一次发布中把表 / 列改名，同时用旧名字新建对象 / 字段：新建发生在 expand，改名在 switch，执行时名字冲突。
// 计划直接阻止并说明分两次发布（ADR-470）。
func TestOrderBlocksNameReuseAfterRename(t *testing.T) {
	newCustomer := strings.Replace(project, "  name: project\n", "  name: customer\n", 1)
	p := buildOrder(t, st.Key, orderCase{
		old: st.Join(st.Application, st.Customer), new: st.Join(st.Application, salesOrder(st.Customer), newCustomer),
	})
	if len(p.Blocked) == 0 || !strings.Contains(strings.Join(p.Blocked, "\n"), "customer") || !strings.Contains(strings.Join(p.Blocked, "\n"), "分两次发布") {
		t.Fatalf("表名复用应被阻止：%v\n%s", p.Blocked, p.Text())
	}
	renamedCol := strings.Replace(st.Customer, "      name: {type: string, title: 客户名称,", "      full_name: {type: string, title: 客户名称,", 1)
	renamedCol = strings.Replace(renamedCol, "    properties:\n", "    properties:\n      name: {type: string, title: 简称, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E499}\n", 1)
	p = buildOrder(t, st.Key, orderCase{old: st.Join(st.Application, st.Customer), new: st.Join(st.Application, renamedCol)})
	if len(p.Blocked) == 0 || !strings.Contains(strings.Join(p.Blocked, "\n"), "customer.name") {
		t.Fatalf("列名复用应被阻止：%v\n%s", p.Blocked, p.Text())
	}
	// 只改名、不复用：不阻止
	if p := buildOrder(t, st.Key, orderCase{old: st.Join(st.Application, st.Customer), new: st.Join(st.Application, salesOrder(st.Customer))}); len(p.Blocked) != 0 {
		t.Fatalf("单纯改名不应阻止：%v", p.Blocked)
	}
}
