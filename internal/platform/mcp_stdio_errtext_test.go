package platform

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 命令型自定义连接启动失败的原因会显示在员工的卡片和日志里（r7 走查）：内部错误不能把 "internal: 沙箱执行失败" 原样给员工。
func TestStdioErrTextHidesInternalCode(t *testing.T) {
	internal := contract.Wrap(contract.CodeInternal, errors.New("mkdir: 创建新根挂载点 /dev/pts 失败: permission denied"), "沙箱执行失败")
	got := stdioErrText(internal)
	assert.NotContains(t, got, "internal")
	assert.NotContains(t, got, "/dev/pts")
	assert.Contains(t, got, "电脑环境")

	plain := stdioErrText(errors.New("dial unix /run/x.sock: connect: refused"))
	assert.NotContains(t, plain, "dial")
	assert.Contains(t, plain, "电脑环境")

	// 业务化的错误（非 internal）照原文显示。
	busy := contract.Errorf(contract.CodeUnavailable, "工作区已满，请清理文件")
	assert.Equal(t, "工作区已满，请清理文件", stdioErrText(busy))
}
