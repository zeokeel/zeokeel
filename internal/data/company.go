package data

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

// 组织内多公司（第 7.5 节，ADR-095）：对象 company 字段的默认值与取值检查。

// companyDefault 在第 7 步合并默认值之后执行：新建记录未给出公司且声明 default: primary 时取写入者的主公司（没有时不填）。
func companyDefault(w *wctx, o *model.Object, rec map[string]any) {
	c := o.Company
	if c == nil || !c.DefaultPrimary || w.euser == nil || w.euser.Company == "" {
		return
	}
	if v, ok := rec[c.Field]; ok && v != nil && v != "" {
		return
	}
	rec[c.Field] = w.euser.Company
}

// checkCompany 在第 9 步（校验）之前执行：公司字段新建或修改后的值必须是公司部门。读取 platform.department 的
// (id, is_company)（应用 rw 角色有这两列的 SELECT）。
func checkCompany(ctx context.Context, w *wctx, o *model.Object, rec, old map[string]any) error {
	c := o.Company
	if c == nil {
		return nil
	}
	v, ok := rec[c.Field].(string)
	if !ok || v == "" {
		return nil
	}
	if old != nil && fmt.Sprint(old[c.Field]) == v {
		return nil
	}
	var isCompany bool
	err := w.tx.QueryRow(ctx, `SELECT is_company FROM platform.department WHERE id = $1::uuid`, v).Scan(&isCompany)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("检查公司字段: %w", err)
	}
	if isCompany {
		return nil
	}
	title := c.Field
	if f := o.Field(c.Field); f != nil && f.Title != "" {
		title = f.Title
	}
	e := contract.Errorf(contract.CodeValidationFailed, "%s必须是公司", title)
	e.FieldErrors = []contract.FieldError{{Field: c.Field, Reason: "FieldValueInvalid", Message: e.Message}}
	return e
}
