package authz

import (
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// TablePolicy 是一张业务表的 RLS 策略（第 8.10 节）。由迁移引擎在建表时执行 CreateSQL，
// 角色行级规则变化时在 switch 阶段执行 AlterSQL。
type TablePolicy struct {
	Object   string
	ObjectID string
	Table    string // 已加引号的 "app_<key>"."<表>"
	Name     string // rls_<对象短码>（未加引号）
	Role     string // zeokeel_app_<key>_rw（未加引号）
	// Using 是 USING 表达式：读行谓词，参数替换为会话变量（U、R、D）。
	Using string
}

// CreateSQL 返回启用、强制 RLS 与创建策略的语句。
func (t TablePolicy) CreateSQL() []string {
	return []string{
		"ALTER TABLE " + t.Table + " ENABLE ROW LEVEL SECURITY",
		"ALTER TABLE " + t.Table + " FORCE ROW LEVEL SECURITY",
		"CREATE POLICY " + pgx.Identifier{t.Name}.Sanitize() + " ON " + t.Table + " AS PERMISSIVE FOR ALL TO " +
			pgx.Identifier{t.Role}.Sanitize() + t.body(),
	}
}

// AlterSQL 返回更新策略谓词的语句（角色行级规则变化，第 8.10 节）。
func (t TablePolicy) AlterSQL() string {
	return "ALTER POLICY " + pgx.Identifier{t.Name}.Sanitize() + " ON " + t.Table + " TO " +
		pgx.Identifier{t.Role}.Sanitize() + t.body()
}

func (t TablePolicy) body() string {
	return "\n  USING (\n      " + t.Using + "\n  )\n  WITH CHECK (true)"
}

// TablePolicies 返回全部对象的 RLS 策略（DSL 顺序）。
func (p *Policy) TablePolicies() ([]TablePolicy, error) {
	out := make([]TablePolicy, 0, len(p.objNames))
	for _, n := range p.objNames {
		tp, err := p.TablePolicy(n)
		if err != nil {
			return nil, err
		}
		out = append(out, tp)
	}
	return out, nil
}

// TablePolicy 生成对象的 RLS 策略。谓词与查询编译器的 ReadPredicate 出自同一套生成代码，
// 只是 :user_id、:user_dept_ids 改为会话变量，有效角色以 R 判定；共享项同样只对有 read 条目的用户生效。
func (p *Policy) TablePolicy(object string) (TablePolicy, error) {
	o, ok := p.objects[object]
	if !ok {
		return TablePolicy{}, fmt.Errorf("应用 %s 没有对象 %s", p.AppKey, object)
	}
	sc, err := shortCode(o.ID)
	if err != nil {
		return TablePolicy{}, fmt.Errorf("对象 %s 的策略名：%w", object, err)
	}
	name := "rls_" + sc
	b := p.binder("", 0, nil)
	if po := o.parent; po != nil {
		// 组成明细（ADR-060）：父记录对当前会话可见即可见；父表的 RLS 在子查询中自动生效，不复制父谓词。
		using := "EXISTS (SELECT 1 FROM " + po.Table + " p WHERE p." + pgx.Identifier{"id"}.Sanitize() + " = " + b.col(o.parentFK) + ")" +
			"\n   OR (" + b.col("updated_by") + " = " + SessionUserID + " AND " + b.col("updated_at") + " = transaction_timestamp())"
		return TablePolicy{Object: object, ObjectID: o.ID, Table: o.Table, Name: name, Role: p.rwRole, Using: using}, nil
	}
	var terms []string
	var roleOrder []string
	byRole := map[string][]*Grant{}
	for _, g := range o.Grants {
		// 业务管理员的全部只读不进入策略：会话变量中以 rol_admin 表达（ADR-240），生成的策略因此与升级前一致。
		if !g.Allows(ActionRead) || g.RoleID == BizAdminRoleID {
			continue
		}
		if _, seen := byRole[g.RoleID]; !seen {
			roleOrder = append(roleOrder, g.RoleID)
		}
		byRole[g.RoleID] = append(byRole[g.RoleID], g)
	}
	for _, id := range roleOrder {
		has := quoteLiteral(id) + " = ANY (" + SessionRoleIDs + ")"
		var preds []string
		b.role = id
		for _, g := range byRole[id] {
			s, err := b.rows(o, g.Rows)
			if err != nil {
				return TablePolicy{}, err
			}
			preds = append(preds, s)
		}
		if cond := orTerms(preds); cond == "true" {
			terms = append(terms, has)
		} else {
			terms = append(terms, "("+has+" AND "+cond+")")
		}
	}
	// 共享项只对 "在该对象有授予 read 的条目" 的用户生效（第 8.9 节）：查询编译器在编译时判定，
	// RLS 中以有效角色与授予 read 的角色列表相交判定。rol_admin 已由首项放行，不列入。
	var readers []string
	for _, id := range roleOrder {
		if id != AdminRoleID {
			readers = append(readers, quoteLiteral(id))
		}
	}
	if len(readers) > 0 {
		terms = append(terms, "("+SessionRoleIDs+" && ARRAY["+strings.Join(readers, ", ")+"]::text[] AND "+b.share(o, "")+")")
	}
	terms = append(terms,
		"("+b.col("updated_by")+" = "+SessionUserID+" AND "+b.col("updated_at")+" = transaction_timestamp())")
	return TablePolicy{Object: object, ObjectID: o.ID, Table: o.Table, Name: name, Role: p.rwRole,
		Using: strings.Join(terms, "\n   OR ")}, nil
}
