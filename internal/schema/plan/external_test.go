package plan_test

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/plan"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

func legacyCustomer(takeover bool) string {
	head := `apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: legacy_customer
  id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E4E0
  title: 旧客户
`
	if !takeover {
		head += `  annotations:
    paas.example.com/external: local.erp.customer_master
    paas.example.com/external-key: cust_id
`
	}
	body := `spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称, maxLength: 100, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4E1}
      level: {type: integer, title: 等级, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E4E2}
`
	if !takeover {
		body += `  capabilities:
    disabled: [create, update, assign, delete, restore, history, share, unshare, shares, bulk_update, bulk_transition, bulk_delete, import, export]
`
	}
	return head + body
}

func stepsFor(p *plan.Plan, table string) []plan.Step {
	var out []plan.Step
	for _, s := range p.Steps {
		if s.Table == table {
			out = append(out, s)
		}
	}
	return out
}

// 外部对象不建表：首次发布与后续发布都没有它的步骤（第 10.9.6 节）。
func TestPlanExternalObjectHasNoDDL(t *testing.T) {
	p := build(t, "", st.Join(st.Application, st.Customer, legacyCustomer(false)), plan.Options{})
	if s := stepsFor(p, "legacy_customer"); len(s) != 0 {
		t.Fatalf("steps for external object: %+v", s)
	}
	if len(stepsFor(p, "customer")) == 0 {
		t.Fatal("ordinary object not created")
	}
	src := st.Join(st.Application, st.Customer, legacyCustomer(false))
	p = build(t, src, src, plan.Options{})
	for _, s := range p.Steps {
		if s.Kind != plan.StepPublish {
			t.Fatalf("unexpected step %+v", s)
		}
	}
}

// 迁入：建表后从来源表复制数据（系统列取迁入时间与系统用户），并预检来源表结构。
func TestPlanTakeoverCopiesFromSource(t *testing.T) {
	p := build(t, st.Join(st.Application, st.Customer, legacyCustomer(false)), st.Join(st.Application, st.Customer, legacyCustomer(true)), plan.Options{})
	if len(p.Blocked) != 0 {
		t.Fatalf("blocked: %v", p.Blocked)
	}
	steps := stepsFor(p, "legacy_customer")
	var create, check *plan.Step
	for i := range steps {
		switch steps[i].Kind {
		case plan.StepCreateTable:
			create = &steps[i]
		case plan.StepCheckValues:
			check = &steps[i]
		}
	}
	if create == nil || check == nil {
		t.Fatalf("steps = %+v", steps)
	}
	if check.Phase != plan.PhasePreflight || check.DoneCheck.Type != plan.CheckQuery ||
		strings.Contains(check.Statements[0], "to_regclass") || // 预检以 migrator 执行，没有来源 schema 的 USAGE
		!strings.Contains(check.Statements[0], `n.nspname = 'erp' AND c.relname = 'customer_master'`) ||
		!strings.Contains(check.Statements[0], `has_table_privilege('zeokeel_app_crm_owner', c.oid, 'SELECT')`) ||
		!strings.Contains(check.Statements[0], "'cust_id'") || !strings.Contains(check.Message, "erp.customer_master") {
		t.Fatalf("check = %+v", check)
	}
	stmts := strings.Join(create.Statements, "\n")
	for _, want := range []string{
		`INSERT INTO "app_crm"."legacy_customer" ("id", "created_at", "created_by", "updated_at", "updated_by", "name", "level")`,
		`SELECT s."cust_id", now(), '00000000-0000-7000-8000-000000000001'::uuid, now(), '00000000-0000-7000-8000-000000000001'::uuid, s."name"::text, s."level"::bigint`,
		`FROM "erp"."customer_master" s`,
	} {
		if !strings.Contains(stmts, want) {
			t.Errorf("missing %q in\n%s", want, stmts)
		}
	}
	if strings.Index(stmts, "CREATE TABLE") > strings.Index(stmts, "INSERT INTO") {
		t.Fatal("insert before create")
	}
	if p.Risk != plan.RiskMedium {
		t.Fatalf("risk = %s", p.Risk)
	}
}
