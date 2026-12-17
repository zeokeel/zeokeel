package schema_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/store"
)

var biApplication = st.Replace(st.Application, "  timezone: Asia/Shanghai\n", "  timezone: Asia/Shanghai\n  bi: {enabled: true}\n")

// biColumns 返回 app_<key>_bi 中视图 name 的列（按列序）；视图不存在时为空。
func (a *svcApp) biColumns(name string) string {
	a.t.Helper()
	var cols *string
	err := store.MigratorTx(context.Background(), a.env.Migrator, store.MigratorTxOptions{Role: a.names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT string_agg(a.attname, ',' ORDER BY a.attnum) FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid
		 JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind = 'v' AND a.attnum > 0`,
			a.names.BISchema, name).Scan(&cols)
	})
	if err != nil {
		a.t.Fatal(err)
	}
	if cols == nil {
		return ""
	}
	return *cols
}

// 第 6.18 节：发布时在 switch 事务中重建 BI 视图；字段改名后视图随之重建，计划说明列出受影响的视图与列；关闭 BI 时删除视图。
func TestPublishRebuildsBIViews(t *testing.T) {
	a := newSvcApp(t)
	pub := a.publish(st.Join(biApplication, st.Customer+phoneField), schema.PublishOptions{})
	const sys = "id,created_at,created_by,updated_at,updated_by,owner_id"
	if got := a.biColumns("customer"); got != sys+",name,level,phone" {
		t.Fatalf("首次开启 BI 的视图列 = %q", got)
	}
	if pub.Risk != "high" || !strings.Contains(pub.PlanText, "BI") {
		t.Fatalf("开启 BI 的风险为高并在说明中写明：%s\n%s", pub.Risk, pub.PlanText)
	}
	// 字段改名：level → grade
	pub = a.publish(st.Join(biApplication, st.Replace(st.Customer, "      level:\n", "      grade:\n")+phoneField), schema.PublishOptions{})
	if got := a.biColumns("customer"); got != sys+",name,grade,phone" {
		t.Fatalf("改名后视图列 = %q", got)
	}
	if !strings.Contains(pub.PlanText, "level") || !strings.Contains(pub.PlanText, "grade") || !strings.Contains(pub.PlanText, "BI 视图 customer") {
		t.Fatalf("计划说明须列出受影响的 BI 视图与列：\n%s", pub.PlanText)
	}
	// 删除字段（进入回收站）：视图先删后建
	a.publish(st.Join(biApplication, st.Replace(st.Customer, "      level:\n", "      grade:\n")), schema.PublishOptions{})
	if got := a.biColumns("customer"); got != sys+",name,grade" {
		t.Fatalf("删字段后视图列 = %q", got)
	}
	// 关闭 BI：删除视图
	a.publish(st.Join(st.Application, st.Replace(st.Customer, "      level:\n", "      grade:\n")), schema.PublishOptions{})
	if got := a.biColumns("customer"); got != "" {
		t.Fatalf("关闭 BI 后视图应删除：%q", got)
	}
}
