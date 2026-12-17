package data

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// quota.bulk_max / quota.export_rows_per_day 是运行时设置（第 8.12 节、第 15.1.2 节）：变更后经 SetQuotas 生效，无需重启。
func TestSetQuotas(t *testing.T) {
	s := New(Deps{BulkMax: 50, ExportRowsPerDay: 70})
	b, e := s.Quotas()
	assert.Equal(t, 50, b, "初值来自 Deps")
	assert.Equal(t, 70, e)

	s.SetQuotas(3, 9)
	b, e = s.Quotas()
	assert.Equal(t, 3, b, "设置变更后立即生效")
	assert.Equal(t, 9, e)
	assert.Equal(t, int64(3), s.bulkMax())
	assert.Equal(t, int64(9), s.exportRowsPerDay())

	s.SetQuotas(0, -1)
	b, e = s.Quotas()
	assert.Equal(t, defaultBulkMax, b, "设置被删除（0 或负数）时回到默认值，而不是启动时的值")
	assert.Equal(t, defaultExportRows, e)

	b, e = New(Deps{}).Quotas()
	assert.Equal(t, defaultBulkMax, b)
	assert.Equal(t, defaultExportRows, e)
}

// 第 8.12 节按角色覆盖导出额度：有覆盖值的有效角色取最大值，没有时用全局值。
func TestExportLimitByRole(t *testing.T) {
	s := New(Deps{ExportRowsPerDay: 1000})
	assert.Equal(t, int64(1000), s.exportLimit("crm", []string{"sales"}), "未设置覆盖")

	s.SetExportRoleQuotas(map[string]map[string]int{"crm": {"sales": 50, "manager": 5000}, "hr": {"sales": 7}})
	assert.Equal(t, int64(50), s.exportLimit("crm", []string{"sales"}), "覆盖可以低于全局值")
	assert.Equal(t, int64(5000), s.exportLimit("crm", []string{"sales", "manager", "viewer"}), "多角色取最大值")
	assert.Equal(t, int64(1000), s.exportLimit("crm", []string{"viewer"}), "角色没有覆盖值时用全局值")
	assert.Equal(t, int64(7), s.exportLimit("hr", []string{"sales"}), "按发起导出的应用取覆盖值")
	assert.Equal(t, int64(1000), s.exportLimit("ops", []string{"sales"}))

	s.SetQuotas(0, 300)
	assert.Equal(t, int64(300), s.exportLimit("crm", []string{"viewer"}), "全局值变更同样生效")

	s.SetExportRoleQuotas(nil)
	assert.Equal(t, int64(300), s.exportLimit("crm", []string{"manager"}), "删除覆盖设置")
}

func TestExportLimitExported(t *testing.T) {
	s := New(Deps{ExportRowsPerDay: 10})
	s.SetExportRoleQuotas(map[string]map[string]int{"crm": {"sales": 20}})
	assert.Equal(t, 20, s.ExportLimit("crm", []string{"sales"}))
	assert.Equal(t, 10, s.ExportLimit("crm", nil))
}
