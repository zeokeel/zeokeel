package data

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// withCrossAppRef 给对象 obj 加一个跨应用引用列 col → hr.<target>（uuid，无 FK，第 5.5.3 节）。
// target 与本应用某个对象同名，用于验证不会被当作本应用引用处理。
func withCrossAppRef(t *testing.T, e *testEnv, obj, col, target string, notNull bool) {
	t.Helper()
	e.owner(t, `ALTER TABLE `+pgx.Identifier{"app_" + e.key, obj}.Sanitize()+` ADD COLUMN `+pgx.Identifier{col}.Sanitize()+` uuid`)
	o := e.app.Object(obj)
	o.Fields = append(o.Fields, &model.Field{ID: "fld_xapp_" + col, Name: col, Title: col, Type: model.TypeRef, NotNull: notNull,
		Ref: &model.Ref{Object: target, App: "hr"}})
}

// 恢复记录时只检查同应用父记录（第 7.8 节）；跨应用引用不检查目标记录（第 5.5.3 节），即使本应用有同名对象且该 ID 的记录已删除。
func TestRestoreSkipsCrossAppParent(t *testing.T) {
	e := newTestEnv(t)
	withCrossAppRef(t, e, "opportunity", "hr_customer", "customer", false)
	cust := e.seed(t, "customer", adminUser, rec{"name": "已删除的本地客户"})
	opp := e.seed(t, "opportunity", adminUser, rec{"name": "O", "hr_customer": cust})
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE app_`+e.key+`.customer SET deleted_at = $2, deleted_by = $3 WHERE id = $1`, cust, time.Now(), adminUser)
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE app_`+e.key+`.opportunity SET deleted_at = $2, deleted_by = $3 WHERE id = $1`, opp, time.Now(), adminUser)
		}
		return err
	})
	e.mustInvoke(t, adminUser, "opportunity", "restore", `{"id":"`+opp.String()+`"}`)
	r := e.row(t, "opportunity", opp)
	assert.Nil(t, r["deleted_at"])
	assert.Equal(t, cust.String(), r["hr_customer"])
}

// 导入时跨应用引用原样写入：不当作本应用引用延迟回填，必填也不要求目标对象先导入（第 5.5.3 节）。
func TestImportKeepsCrossAppRef(t *testing.T) {
	ctx := context.Background()
	src := newTestEnv(t)
	src.svc.d.Migrator = src.env.Migrator
	withCrossAppRef(t, src, "customer", "hr_deal", "deal", true)
	target := uuid.MustParse("01900000-0000-7000-8000-00000000beef")
	c := src.seed(t, "customer", adminUser, rec{"name": "甲", "hr_deal": target})
	tables := exportAll(t, src)

	dst := newTestEnv(t)
	dst.svc.d.Migrator = dst.env.Migrator
	withCrossAppRef(t, dst, "customer", "hr_deal", "deal", true)
	// 按 DSL 顺序导入：customer 在 deal 之前。
	err := dst.svc.ImportTables(ctx, dst.app, ImportOptions{}, func(ctx context.Context, im *Importer) error {
		for _, x := range tables {
			if err := im.Table(ctx, x.t, bytes.NewReader(x.buf.Bytes())); err != nil {
				return err
			}
		}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, target.String(), dst.rowsOf(t, "customer")[c.String()]["hr_deal"])
}
