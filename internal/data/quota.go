package data

// quotaValues 是运行时设置的额度（SetQuotas 写入）；0 表示使用默认值。
type quotaValues struct {
	bulkMax, exportRowsPerDay int
}

// SetQuotas 更新 quota.bulk_max 与 quota.export_rows_per_day（第 8.12 节）。平台设置变更（settings_changed 事件）后
// 由装配层调用，无需重启即生效；值 ≤ 0 表示未设置，使用默认值。并发安全。
func (s *Service) SetQuotas(bulkMax, exportRowsPerDay int) {
	s.quota.Store(&quotaValues{bulkMax: bulkMax, exportRowsPerDay: exportRowsPerDay})
}

// Quotas 返回当前生效的批量操作上限与每人每天导出行数上限。
func (s *Service) Quotas() (bulkMax, exportRowsPerDay int) {
	return int(s.bulkMax()), int(s.exportRowsPerDay())
}

func (s *Service) bulkMax() int64 {
	v := s.d.BulkMax
	if q := s.quota.Load(); q != nil {
		v = q.bulkMax
	}
	if v > 0 {
		return int64(v)
	}
	return defaultBulkMax
}

func (s *Service) exportRowsPerDay() int64 {
	v := s.d.ExportRowsPerDay
	if q := s.quota.Load(); q != nil {
		v = q.exportRowsPerDay
	}
	if v > 0 {
		return int64(v)
	}
	return defaultExportRows
}

// SetExportRoleQuotas 更新按角色覆盖的导出额度 quota.export_rows_per_day.roles（{应用 key: {角色名: 行数}}，第 8.12 节）；
// nil 表示未设置。由装配层在设置变更后调用，并发安全；调用方不得再修改 m。
func (s *Service) SetExportRoleQuotas(m map[string]map[string]int) {
	s.exportRoles.Store(&m)
}

// exportLimit 返回用户在应用 app 中发起导出时的每日行数上限：有效角色 roleNames 中有覆盖值的取最大值，
// 没有任何覆盖值时为全局 quota.export_rows_per_day。
func (s *Service) exportLimit(app string, roleNames []string) int64 {
	var best int64
	if p := s.exportRoles.Load(); p != nil {
		byRole := (*p)[app]
		for _, r := range roleNames {
			if v := int64(byRole[r]); v > best {
				best = v
			}
		}
	}
	if best > 0 {
		return best
	}
	return s.exportRowsPerDay()
}

// ExportLimit 返回有效角色为 roleNames 的用户在应用 app 中当前生效的每人每天导出行数上限。
func (s *Service) ExportLimit(app string, roleNames []string) int {
	return int(s.exportLimit(app, roleNames))
}
