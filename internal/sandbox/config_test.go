package sandbox

import (
	"strings"
	"testing"
	"time"
)

func TestParseUIDBounds(t *testing.T) {
	t.Parallel()
	ok := []struct {
		in       string
		min, max uint32
	}{
		{"100000-165535", 100000, 165535},
		{"1-1", 1, 1},
		{" 100-200 ", 100, 200},
		{"100000-2147483647", 100000, 2147483647},
	}
	for _, c := range ok {
		got, err := ParseUIDBounds(c.in)
		if err != nil {
			t.Errorf("ParseUIDBounds(%q) 返回错误: %v", c.in, err)
			continue
		}
		if got.Min != c.min || got.Max != c.max {
			t.Errorf("ParseUIDBounds(%q) = %d-%d，期望 %d-%d", c.in, got.Min, got.Max, c.min, c.max)
		}
		if !got.Contains(c.min) || !got.Contains(c.max) {
			t.Errorf("%d-%d 应包含边界", got.Min, got.Max)
		}
	}
	bad := []string{
		"", "abc", "100", "100-", "-1-5", "10-5", "0-10", "1-2-3",
		"1 - 2", "1-4294967295", "4294967295-4294967295", "1-abc", "+1-2", "1-0x10",
		"1-2147483648", "4294967290-4294967294", // host_uid 存在 PostgreSQL integer 列中，上限 2147483647（ADR-524）
	}
	for _, in := range bad {
		if _, err := ParseUIDBounds(in); err == nil {
			t.Errorf("ParseUIDBounds(%q) 应返回错误", in)
		}
	}
	if !strings.Contains(DefaultUIDRange, "-") {
		t.Fatalf("默认 uid 区间格式异常: %q", DefaultUIDRange)
	}
	b, err := ParseUIDBounds(DefaultUIDRange)
	if err != nil || b.Min != 100000 || b.Max != 2147483647 {
		t.Fatalf("默认 uid 区间应为 100000-2147483647，实际 %v, err=%v", b, err)
	}
}

func TestUIDBoundsLenAndDefault(t *testing.T) {
	t.Parallel()
	b := UIDBounds{Min: 10, Max: 19}
	if b.Len() != 10 {
		t.Fatalf("Len = %d，期望 10", b.Len())
	}
	d := DefaultUIDBounds()
	if d.Min != 100000 || d.Max != 2147483647 || d.Len() != 2147383648 {
		t.Fatalf("DefaultUIDBounds = %+v", d)
	}
	if d.Contains(99999) || !d.Contains(165536) {
		t.Fatal("Contains 边界判断错误")
	}
}

func TestRuntimeConfigNormalize(t *testing.T) {
	t.Parallel()
	c := DefaultRuntimeConfig().Normalize()
	if c.RootfsDir != DefaultRootfsDir || c.UsersDir != DefaultUsersDir {
		t.Fatalf("默认目录异常: %+v", c)
	}
	if c.UIDRange != DefaultUIDRange || c.CgroupRoot != DefaultCgroupRoot {
		t.Fatalf("默认 uid 区间/cgroup 路径异常: %+v", c)
	}
	if c.StagingDir != DefaultUsersDir+"/.staging" {
		t.Fatalf("默认 staging 目录异常: %q", c.StagingDir)
	}
	if c.Egress.Mode != "proxy" || c.Egress.FlushInterval != 60*time.Second || c.Egress.RetentionDays != 180 {
		t.Fatalf("默认 egress 配置异常: %+v", c.Egress)
	}
	if c.Limits.CPUMillis != 1000 || c.Limits.MemoryMB != 1024 || c.Limits.PidsLimit != 256 || c.Limits.DiskMB != 2048 {
		t.Fatalf("默认限额异常: %+v", c.Limits)
	}
	// 只填部分字段时其余保持默认
	c2 := RuntimeConfig{Enabled: true, UsersDir: "/data/users", UIDRange: "200000-200010", Limits: Limits{MemoryMB: 512}}.Normalize()
	if c2.RootfsDir != DefaultRootfsDir {
		t.Fatalf("RootfsDir 未回填默认: %q", c2.RootfsDir)
	}
	if c2.StagingDir != "/data/users/.staging" {
		t.Fatalf("StagingDir 应跟随 UsersDir: %q", c2.StagingDir)
	}
	if c2.Limits.MemoryMB != 512 || c2.Limits.PidsLimit != DefaultPidsLimit {
		t.Fatalf("Limits 合并错误: %+v", c2.Limits)
	}
	if c2.UIDRange != "200000-200010" {
		t.Fatalf("UIDRange 被覆盖: %q", c2.UIDRange)
	}
}

func TestRuntimeConfigValidate(t *testing.T) {
	t.Parallel()
	if err := DefaultRuntimeConfig().Normalize().Validate(); err != nil {
		t.Fatalf("默认配置应通过校验: %v", err)
	}
	cases := []struct {
		name string
		mod  func(*RuntimeConfig)
		want string
	}{
		{"相对 rootfs", func(c *RuntimeConfig) { c.RootfsDir = "rootfs" }, "rootfs"},
		{"相对 users", func(c *RuntimeConfig) { c.UsersDir = "users" }, "users"},
		{"uid 区间非法", func(c *RuntimeConfig) { c.UIDRange = "10-5" }, "uid_range"},
		{"uid 区间含 0", func(c *RuntimeConfig) { c.UIDRange = "0-10" }, "uid_range"},
		{"CPU 限额为负", func(c *RuntimeConfig) { c.Limits.CPUMillis = -1 }, "cpu"},
		{"内存限额为负", func(c *RuntimeConfig) { c.Limits.MemoryMB = -1 }, "memory"},
		{"pids 限额为负", func(c *RuntimeConfig) { c.Limits.PidsLimit = -1 }, "pids"},
		{"磁盘限额为负", func(c *RuntimeConfig) { c.Limits.DiskMB = -5 }, "disk"},
		{"egress mode 非法", func(c *RuntimeConfig) { c.Egress.Mode = "direct" }, "egress.mode"},
		{"egress flush 为负", func(c *RuntimeConfig) { c.Egress.FlushInterval = -time.Second }, "flush_interval"},
		{"egress 保留天数为负", func(c *RuntimeConfig) { c.Egress.RetentionDays = -1 }, "retention_days"},
		{"staging 在 rootfs 内", func(c *RuntimeConfig) { c.StagingDir = c.RootfsDir + "/stage" }, "staging"},
		{"users 等于 rootfs", func(c *RuntimeConfig) { c.UsersDir = c.RootfsDir }, "不能相同"},
		{"cgroup 相对路径", func(c *RuntimeConfig) { c.CgroupRoot = "cgroup" }, "cgroup"},
		{"io 设备格式非法", func(c *RuntimeConfig) { c.Limits.IODevice = "sda"; c.Limits.IOMaxBytesPerSec = 1 }, "io"},
		{"io 限速缺少设备", func(c *RuntimeConfig) { c.Limits.IOMaxBytesPerSec = 1 }, "io"},
		{"io 设备缺少限速", func(c *RuntimeConfig) { c.Limits.IODevice = "8:0" }, "io"},
		{"staging 在 users 之外", func(c *RuntimeConfig) { c.StagingDir = "/elsewhere/stage" }, "staging"},
	}
	for _, tc := range cases {
		c := DefaultRuntimeConfig()
		tc.mod(&c)
		err := c.Normalize().Validate()
		if err == nil {
			t.Errorf("%s: 应校验失败", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: 错误信息 %q 未包含 %q", tc.name, err.Error(), tc.want)
		}
	}
	// 关闭 cgroup 的降级配置应允许
	c := DefaultRuntimeConfig()
	c.DisableCgroup = true
	if err := c.Normalize().Validate(); err != nil {
		t.Fatalf("DisableCgroup 配置应通过: %v", err)
	}
	// 关闭 Enabled 时仍校验（配置错误应在启动时暴露）
	c = DefaultRuntimeConfig()
	c.Enabled = false
	c.UIDRange = "bad"
	if err := c.Normalize().Validate(); err == nil {
		t.Fatal("Enabled=false 时非法 uid 区间也应报错")
	}
}

func TestLimitsNormalize(t *testing.T) {
	t.Parallel()
	fallback := DefaultLimits()
	l := Limits{MemoryMB: 128}.Normalize(fallback)
	if l.CPUMillis != fallback.CPUMillis || l.PidsLimit != fallback.PidsLimit || l.DiskMB != fallback.DiskMB {
		t.Fatalf("未回填默认值: %+v", l)
	}
	if l.MemoryMB != 128 {
		t.Fatalf("显式值被覆盖: %+v", l)
	}
}

func TestValidateUIDPair(t *testing.T) {
	t.Parallel()
	b := UIDBounds{Min: 100000, Max: 100009}
	if err := ValidateUIDPair(b, UIDPair{UID: 100000, GID: 100009}); err != nil {
		t.Fatalf("合法映射被拒绝: %v", err)
	}
	for _, p := range []UIDPair{{UID: 99999, GID: 100000}, {UID: 100000, GID: 100010}, {UID: 0, GID: 100000}, {UID: 100000, GID: 0}} {
		if err := ValidateUIDPair(b, p); err == nil {
			t.Errorf("非法映射 %+v 应被拒绝", p)
		}
	}
}

func TestConfigUIDBounds(t *testing.T) {
	t.Parallel()
	c := DefaultRuntimeConfig()
	b, err := c.UIDBounds()
	if err != nil || b.Min != 100000 || b.Max != 2147483647 {
		t.Fatalf("UIDBounds = %+v, err=%v", b, err)
	}
	c.UIDRange = "x"
	if _, err := c.UIDBounds(); err == nil {
		t.Fatal("非法 UIDRange 应返回错误")
	}
}
