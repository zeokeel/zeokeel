package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// ADR-474：doctor 检查沙箱基础镜像存在（未启用运行时为提示）。
func TestSandboxRootfsCheck(t *testing.T) {
	dir := t.TempDir()
	rc := config.RuntimeConfig{Enabled: false, RootfsDir: dir}
	if c := sandboxRootfsCheck(rc); c.Status != store.StatusInfo {
		t.Fatalf("未启用应为提示: %+v", c)
	}
	rc.Enabled = true
	if c := sandboxRootfsCheck(rc); c.Status != store.StatusError {
		t.Fatalf("没有基础镜像应为错误: %+v", c)
	}
	sha := strings.Repeat("a", 64)
	if err := os.MkdirAll(filepath.Join(dir, sha), 0o755); err != nil {
		t.Fatal(err)
	}
	if c := sandboxRootfsCheck(rc); c.Status != store.StatusError || !strings.Contains(c.Message, "为空") {
		t.Fatalf("空的镜像目录应为错误: %+v", c)
	}
	if err := os.MkdirAll(filepath.Join(dir, sha, "usr"), 0o755); err != nil {
		t.Fatal(err)
	}
	if c := sandboxRootfsCheck(rc); c.Status != store.StatusOK {
		t.Fatalf("镜像存在应通过: %+v", c)
	}
	rc.BaseImage = strings.Repeat("b", 64)
	if c := sandboxRootfsCheck(rc); c.Status != store.StatusError {
		t.Fatalf("配置的 base_image 不存在应为错误: %+v", c)
	}
}

// ADR-474：磁盘剩余空间低于 10% 或 5 GiB 时警告；同一路径只检查一次；不存在的目录跳过。
func TestDiskSpaceCheck(t *testing.T) {
	free := map[string][2]uint64{ // 路径 → {可用, 总量}
		"/data":  {100 << 30, 200 << 30},
		"/files": {3 << 30, 1000 << 30},
		"/users": {50 << 30, 1000 << 30},
	}
	stat := func(p string) (uint64, uint64, error) {
		v, ok := free[p]
		if !ok {
			return 0, 0, os.ErrNotExist
		}
		return v[0], v[1], nil
	}
	c := diskSpaceCheck([]diskPath{{"数据目录", "/data"}, {"附件目录", "/data"}}, stat)
	if c.Status != store.StatusOK {
		t.Fatalf("空间充足应通过: %+v", c)
	}
	c = diskSpaceCheck([]diskPath{{"数据目录", "/data"}, {"附件目录", "/files"}, {"工作区", "/users"}, {"缺失", "/nope"}}, stat)
	if c.Status != store.StatusWarning || len(c.Details) != 2 {
		t.Fatalf("剩余不足应逐项警告: %+v", c)
	}
	if !strings.Contains(strings.Join(c.Details, "\n"), "/files") || !strings.Contains(strings.Join(c.Details, "\n"), "/users") {
		t.Fatalf("明细: %v", c.Details)
	}
}

// ADR-474：队列健康：近 24 小时有失败任务、最老的到期排队任务等待超过 10 分钟、业务行对账不一致时警告。
func TestQueueHealthCheck(t *testing.T) {
	if c := queueHealthCheck(queue.Health{}, 0); c.Status != store.StatusOK {
		t.Fatalf("健康: %+v", c)
	}
	c := queueHealthCheck(queue.Health{Failed24h: 3, FailedByKind: map[string]int{"platform.kb_compile": 3}, OldestQueuedWait: 20 * time.Minute}, 2)
	if c.Status != store.StatusWarning || len(c.Details) != 3 {
		t.Fatalf("应警告三项: %+v", c)
	}
	if c := queueHealthCheck(queue.Health{OldestQueuedWait: 5 * time.Minute}, 0); c.Status != store.StatusOK {
		t.Fatalf("短暂排队不告警: %+v", c)
	}
}
