package diff

// encryptionChange 检查已有字段的加密变更（第 5.5.10 节）：开启或关闭 x-zeokeel-encrypted、修改加密字段的逻辑类型
// 都需要重写存量数据，M5 不支持自动迁移。返回非空的说明表示不支持。
func encryptionChange(in Input, objectID, fieldID string) string {
	of, nf := field(in.CurApp, objectID, fieldID), field(in.TargetApp, objectID, fieldID)
	if of == nil || nf == nil {
		return ""
	}
	switch {
	case !of.IsEncrypted() && nf.IsEncrypted():
		return "已有字段不能开启加密（x-zeokeel-encrypted）：请新建加密字段，用 bulk_update 迁移数据后删除旧字段"
	case of.IsEncrypted() && !nf.IsEncrypted():
		return "已有字段不能关闭加密（x-zeokeel-encrypted）：请新建字段，用 bulk_update 迁移数据后删除旧字段"
	case of.IsEncrypted():
		olt, _ := of.LogicalType()
		nlt, _ := nf.LogicalType()
		if olt != nlt {
			return "加密字段不能修改逻辑类型"
		}
	}
	return ""
}
