package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// ADR-269/270：doctor 的 disk 行——硬限制 ok；auto 退回软限制 warn；显式 image 不可用 error；显式 measure info。
func TestCheckRuntimeDisk(t *testing.T) {
	st, d := checkRuntimeDisk("auto", "image", "硬限制：每用户磁盘镜像")
	assert.Equal(t, "ok", st)
	assert.Contains(t, d, "硬限制")

	st, d = checkRuntimeDisk("auto", "measure", "磁盘配额为软限制（本机不能使用磁盘镜像：无法打开 /dev/loop-control）")
	assert.Equal(t, "warn", st)
	assert.Contains(t, d, "软限制")
	assert.Contains(t, d, "处置")
	assert.Contains(t, d, "e2fsprogs")

	st, _ = checkRuntimeDisk("image", "measure", "已配置 runtime.disk.mode=image 但磁盘镜像不可用")
	assert.Equal(t, "error", st)

	st, d = checkRuntimeDisk("measure", "measure", "已配置 runtime.disk.mode=measure：磁盘配额为软限制")
	assert.Equal(t, "info", st)
	assert.Contains(t, d, "measure")
}
