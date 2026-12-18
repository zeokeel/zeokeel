package store

import (
	"errors"
	"testing"
)

// 旧项目名时期的平台库（0001–0061 已应用、记录旧校验和）在改名后应能通过版本检查并被视为无待执行迁移；
// 未知校验和仍必须报 ErrSchemaChecksum。
func TestLegacyMigrationChecksumsAccepted(t *testing.T) {
	bin, err := PlatformMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(bin) < len(legacyMigrationChecksums) {
		t.Fatalf("二进制迁移数 %d 少于旧校验和表 %d", len(bin), len(legacyMigrationChecksums))
	}
	if len(legacyMigrationChecksums) == 0 || len(legacyMigrationChecksums) > len(bin) {
		t.Fatalf("旧校验和表条数异常：%d（二进制迁移 %d）", len(legacyMigrationChecksums), len(bin))
	}
	applied := make([]AppliedMigration, 0, len(legacyMigrationChecksums))
	for v := 1; v <= len(legacyMigrationChecksums); v++ {
		applied = append(applied, AppliedMigration{Version: v, Checksum: legacyMigrationChecksums[v]})
	}
	// 版本检查只比到旧表覆盖的版本：之后新增的迁移（0062 起）属于正常的待升级，由下面的 pending 覆盖。
	if err := compareSchemaVersion(bin[:len(legacyMigrationChecksums)], applied); err != nil {
		t.Fatalf("旧校验和应被接受: %v", err)
	}
	ms, err := pending(bin, applied)
	if err != nil {
		t.Fatalf("旧校验和不应阻止待执行迁移计算: %v", err)
	}
	if len(ms) != len(bin)-len(legacyMigrationChecksums) {
		t.Fatalf("待执行迁移数 = %d，期望 %d", len(ms), len(bin)-len(legacyMigrationChecksums))
	}
	bad := append([]AppliedMigration(nil), applied...)
	bad[0].Checksum = "deadbeef"
	if err := compareSchemaVersion(bin, bad); !errors.Is(err, ErrSchemaChecksum) {
		t.Fatalf("未知校验和应返回 ErrSchemaChecksum，got %v", err)
	}
	if _, err := pending(bin, bad); !errors.Is(err, ErrSchemaChecksum) {
		t.Fatalf("未知校验和 pending 应返回 ErrSchemaChecksum，got %v", err)
	}
	// 只有含旧标识的迁移校验和会变化（约 40 个）；支持数组里未含旧标识的迁移旧/新校验和相同。
	changed := 0
	for v, old := range legacyMigrationChecksums {
		if old != bin[v-1].Checksum {
			changed++
		}
	}
	if changed == 0 {
		t.Errorf("旧/新校验和全部相同，改名可能未生效（旧校验和表 %d 条）", len(legacyMigrationChecksums))
	}
}
