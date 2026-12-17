package main

import (
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// UsageModel 实现 platform.AppUsageModel：应用运营视图（ADR-291）按当前正式版快照显示对象与业务角色的名称。
func (a appInfo) UsageModel(app string) (platform.AppUsageModelInfo, bool) {
	d := a.w.dslApp(app)
	if d == nil {
		return platform.AppUsageModelInfo{}, false
	}
	return usageModelOf(d, func(name string) (string, bool) {
		p, ok := a.w.policy(app)
		if !ok {
			return "", false
		}
		return p.RoleIDByName(name)
	}), true
}

// usageModelOf 取对象与角色的显示名；角色没有稳定 ID 时按名称在权限策略中查。
func usageModelOf(d *dsl.App, roleID func(name string) (string, bool)) platform.AppUsageModelInfo {
	var out platform.AppUsageModelInfo
	for _, o := range d.Objects {
		title := o.Metadata.Title
		if title == "" {
			title = o.Metadata.Name
		}
		out.Objects = append(out.Objects, platform.AppUsageObject{Name: o.Metadata.Name, Title: title})
	}
	for _, r := range d.Roles {
		id := r.Metadata.ID
		if id == "" {
			if v, ok := roleID(r.Metadata.Name); ok {
				id = v
			} else {
				continue
			}
		}
		title := r.Metadata.Title
		if title == "" {
			title = r.Metadata.Name
		}
		out.Roles = append(out.Roles, platform.AppUsageRole{ID: id, Name: r.Metadata.Name, Title: title})
	}
	return out
}
