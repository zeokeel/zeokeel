package workflow

import "github.com/google/uuid"

// OrgUser 是审批人解析使用的组织成员（ADR-070、072）：用户 ID、职级（主岗位职级，platform.users.level）
// 与所任岗位编码（platform.position.code）。由 Directory 的链式与岗位查询返回。
type OrgUser struct {
	ID        uuid.UUID
	Level     int
	Positions []string
}
