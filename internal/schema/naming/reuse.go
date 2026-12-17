package naming

import "time"

// HoldReason 是物理名被占用的原因（第 6.5 节第 3 条）。
type HoldReason string

const (
	HoldTrash               HoldReason = "trash"                 // 在回收站中（保留期内）
	HoldAlias               HoldReason = "alias"                 // 改名前的旧名，仍在别名保留期内
	HoldReleasedInMigration HoldReason = "released_in_migration" // 在同一次迁移中被释放
)

// NameHold 描述一个仍被某个稳定 ID 占用的物理名。Column 为空表示表名。
// Until 为占用结束时间；HoldReleasedInMigration 不看 Until。
type NameHold struct {
	Table   string
	Column  string
	OwnerID string
	Until   time.Time
	Reason  HoldReason
}

// FindHold 返回阻止 ownerID 在 now 时使用物理名 (table, column) 的占用；没有时返回 nil。
func FindHold(holds []NameHold, table, column, ownerID string, now time.Time) *NameHold {
	for i := range holds {
		h := &holds[i]
		if h.Table != table || h.Column != column || h.OwnerID == ownerID {
			continue
		}
		if h.Reason == HoldReleasedInMigration || now.Before(h.Until) {
			return h
		}
	}
	return nil
}
