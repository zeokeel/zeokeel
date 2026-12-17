package data

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/store"
)

// companyDecider 在 fakeDecider 上给出调用者的主公司与所属公司（ADR-095）。
type companyDecider struct {
	fakeDecider
	primary map[uuid.UUID]string
}

func (d companyDecider) Subject(ctx context.Context, app string, p *contract.Principal) (*model.Subject, error) {
	s, err := d.fakeDecider.Subject(ctx, app, p)
	if err == nil && d.primary[p.UserID] != "" {
		s.PrimaryCompany, s.CompanyIDs = d.primary[p.UserID], []string{d.primary[p.UserID]}
	}
	return s, err
}

// 对象 company 字段（ADR-095，第 7.5 节）：新建时为空取创建者的主公司；取值必须是公司部门（422）；未修改时不检查。
func TestObjectCompanyField(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	compA, plain := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	err := store.InTx(ctx, e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.department (id, name, status, is_company) VALUES ($1, 'A 公司', 'active', true), ($2, '销售部', 'active', false)`, compA, plain)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	e.owner(t, `ALTER TABLE app_`+e.key+`.opportunity ADD COLUMN corp uuid`)
	opp := e.app.Object("opportunity")
	opp.Fields = append(opp.Fields, &model.Field{ID: "fld_01JF8Z6X3T8ZK4MNT9Q2W7E0C1", Name: "corp", Title: "签约主体", Type: model.TypeDepartment})
	opp.Company = &model.CompanyField{Field: "corp", DefaultPrimary: true}
	opp.CreateInput, opp.UpdateInput = createSchema(opp), updateSchema(opp)
	withCompany, without := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	e.svc.d.Decider = companyDecider{primary: map[uuid.UUID]string{withCompany: compA.String()}}

	corpOf := func(id any) any {
		t.Helper()
		rows := e.appRows(t, `SELECT jsonb_build_object('corp', corp) FROM APP.opportunity WHERE id = $1`, id)
		return rows[0]["corp"]
	}
	// 默认取主公司
	out := e.mustInvoke(t, withCompany, "opportunity", "create", `{"name":"甲"}`)
	if got := corpOf(out["id"]); got != compA.String() {
		t.Fatalf("默认公司 = %v，应为 %s", got, compA)
	}
	// 没有公司的用户：不填
	out = e.mustInvoke(t, without, "opportunity", "create", `{"name":"乙"}`)
	if got := corpOf(out["id"]); got != nil {
		t.Fatalf("没有主公司时不应填：%v", got)
	}
	// 非公司部门：validation_failed
	_, err = e.invoke(t, withCompany, "opportunity", "create", `{"name":"丙","corp":"`+plain.String()+`"}`)
	if codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("非公司部门应 validation_failed：%v", err)
	}
	if ce := contract.AsError(err); len(ce.FieldErrors) == 0 || ce.FieldErrors[0].Field != "corp" {
		t.Fatalf("应指出字段 corp：%+v", ce)
	}
	// 修改为非公司部门同样拒绝；修改其他字段时不检查
	id := out["id"].(string)
	_, err = e.invoke(t, without, "opportunity", "update", `{"id":"`+id+`","row_version":1,"corp":"`+plain.String()+`"}`)
	if codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("修改为非公司部门应 validation_failed：%v", err)
	}
	e.mustInvoke(t, without, "opportunity", "update", `{"id":"`+id+`","row_version":1,"corp":"`+compA.String()+`"}`)
	e.mustInvoke(t, without, "opportunity", "update", `{"id":"`+id+`","row_version":2,"note":"x"}`)
	// default: none 不填
	opp.Company.DefaultPrimary = false
	out = e.mustInvoke(t, withCompany, "opportunity", "create", `{"name":"丁"}`)
	if got := corpOf(out["id"]); got != nil {
		t.Fatalf("default: none 不应填：%v", got)
	}
}
