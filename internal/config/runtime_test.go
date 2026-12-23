package config

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuntimeConfigDefaults(t *testing.T) {
	c, err := Load(Options{Environ: minimalEnv(), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	r := c.Runtime
	assert.False(t, r.Enabled, "runtime.enabled 默认必须为 false（20.2.5）")
	assert.Equal(t, "100000-2147483647", r.UIDRange)
	assert.Equal(t, "proxy", r.Egress.Mode)
	assert.Equal(t, 60*time.Second, r.Egress.FlushInterval)
	assert.Equal(t, 180, r.Egress.RetentionDays)
	assert.Equal(t, "/var/lib/zeokeel/rootfs", r.RootfsDir)
	assert.Equal(t, "/var/lib/zeokeel/users", r.UsersDir)
	assert.Equal(t, "/sys/fs/cgroup/zeokeel", r.CgroupRoot)
	assert.Equal(t, "", r.BaseImage)
	// 兼容别名：未配置 security.runtime 时保持零值
	assert.Equal(t, RuntimeConfig{}, c.Security.Runtime)
}

func TestRuntimeConfigYAMLTopLevel(t *testing.T) {
	yaml := `server:
  public_url: https://zeokeel.example.com
database:
  url: postgres://zeokeel_runtime@db:5432/zeokeel
  migrator_url: postgres://zeokeel_migrator@db:5432/zeokeel
security:
  kek_file: /run/secrets/kek
runtime:
  enabled: true
  uid_range: "200000-200099"
  rootfs_dir: /srv/zeokeel/rootfs
  users_dir: /srv/zeokeel/users
  cgroup_root: /sys/fs/cgroup/zeokeel-test
  base_image: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  egress:
    mode: proxy
    flush_interval: 30s
    retention_days: 90
`
	c, err := Load(Options{File: writeFile(t, yaml), Environ: []string{}})
	require.NoError(t, err)
	r := c.Runtime
	assert.True(t, r.Enabled)
	assert.Equal(t, "200000-200099", r.UIDRange)
	assert.Equal(t, "/srv/zeokeel/rootfs", r.RootfsDir)
	assert.Equal(t, "/srv/zeokeel/users", r.UsersDir)
	assert.Equal(t, "/sys/fs/cgroup/zeokeel-test", r.CgroupRoot)
	assert.Equal(t, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", r.BaseImage)
	assert.Equal(t, 30*time.Second, r.Egress.FlushInterval)
	assert.Equal(t, 90, r.Egress.RetentionDays)
}

func TestRuntimeConfigEnvOverrides(t *testing.T) {
	env := append(minimalEnv(),
		"ZEOKEEL_RUNTIME__ENABLED=true",
		"ZEOKEEL_RUNTIME__UID_RANGE=100010-100020",
		"ZEOKEEL_RUNTIME__EGRESS__FLUSH_INTERVAL=15s",
		"ZEOKEEL_RUNTIME__EGRESS__RETENTION_DAYS=7",
		"ZEOKEEL_RUNTIME__ROOTFS_DIR=/tmp/rootfs",
		"ZEOKEEL_RUNTIME__USERS_DIR=/tmp/users",
	)
	c, err := Load(Options{Environ: env, DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	r := c.Runtime
	assert.True(t, r.Enabled)
	assert.Equal(t, "100010-100020", r.UIDRange)
	assert.Equal(t, 15*time.Second, r.Egress.FlushInterval)
	assert.Equal(t, 7, r.Egress.RetentionDays)
	assert.Equal(t, "/tmp/rootfs", r.RootfsDir)
	assert.Equal(t, "/tmp/users", r.UsersDir)
}

func TestRuntimeConfigSecurityNestedAlias(t *testing.T) {
	// 15.1.2 的 YAML 示例把 runtime 嵌在 security 下；两种写法都接受，规范键为顶层 runtime.*。
	yaml := `server:
  public_url: https://zeokeel.example.com
database:
  url: postgres://zeokeel_runtime@db:5432/zeokeel
  migrator_url: postgres://zeokeel_migrator@db:5432/zeokeel
security:
  kek_file: /run/secrets/kek
  runtime:
    enabled: true
    uid_range: "300000-300010"
    egress:
      flush_interval: 45s
      retention_days: 60
`
	c, err := Load(Options{File: writeFile(t, yaml), Environ: []string{}})
	require.NoError(t, err)
	assert.True(t, c.Runtime.Enabled, "security.runtime 别名应生效")
	assert.Equal(t, "300000-300010", c.Runtime.UIDRange)
	assert.Equal(t, 45*time.Second, c.Runtime.Egress.FlushInterval)
	assert.Equal(t, 60, c.Runtime.Egress.RetentionDays)
	assert.Equal(t, "proxy", c.Runtime.Egress.Mode, "未给出的字段回填默认")
	assert.Equal(t, RuntimeConfig{}, c.Security.Runtime, "解析后别名归一化清空")

	// 顶层显式给出非默认值时优先于嵌套别名
	yaml2 := `server:
  public_url: https://zeokeel.example.com
database:
  url: postgres://zeokeel_runtime@db:5432/zeokeel
  migrator_url: postgres://zeokeel_migrator@db:5432/zeokeel
security:
  kek_file: /run/secrets/kek
  runtime:
    enabled: true
    uid_range: "300000-300010"
    egress:
      flush_interval: 45s
runtime:
  uid_range: "400000-400010"
`
	c2, err := Load(Options{File: writeFile(t, yaml2), Environ: []string{}})
	require.NoError(t, err)
	assert.Equal(t, "400000-400010", c2.Runtime.UIDRange, "顶层非默认值优先")
	assert.True(t, c2.Runtime.Enabled, "顶层未给出的字段由嵌套别名补齐")
	assert.Equal(t, 45*time.Second, c2.Runtime.Egress.FlushInterval)
	_ = strings.Builder{}
}

func TestRuntimeConfigValidate(t *testing.T) {
	ok := func() *Config {
		c := Defaults()
		c.Server.PublicURL = "https://zeokeel.example.com"
		c.Database.URL = "postgres://zeokeel_runtime@db:5432/zeokeel"
		c.Database.MigratorURL = "postgres://zeokeel_migrator@db:5432/zeokeel"
		c.Security.KEKFile = "/run/secrets/kek"
		return &c
	}
	require.NoError(t, ok().Validate(), "默认 runtime 配置应通过校验")
	c := ok()
	c.Runtime.Enabled = true
	require.NoError(t, c.Validate(), "enabled=true 且为默认合法配置应通过")

	cases := []struct {
		name string
		mod  func(*Config)
		want string
	}{
		{"uid 区间非法", func(c *Config) { c.Runtime.UIDRange = "10-5" }, "runtime.uid_range"},
		{"uid 区间含 0", func(c *Config) { c.Runtime.UIDRange = "0-10" }, "runtime.uid_range"},
		{"uid 区间格式", func(c *Config) { c.Runtime.UIDRange = "abc" }, "runtime.uid_range"},
		{"egress mode 非法", func(c *Config) { c.Runtime.Egress.Mode = "direct" }, "runtime.egress.mode"},
		{"egress flush 为负", func(c *Config) { c.Runtime.Egress.FlushInterval = -time.Second }, "runtime.egress.flush_interval"},
		{"egress retention 为负", func(c *Config) { c.Runtime.Egress.RetentionDays = -1 }, "runtime.egress.retention_days"},
		{"rootfs 相对路径", func(c *Config) { c.Runtime.RootfsDir = "rootfs" }, "runtime.rootfs_dir"},
		{"users 相对路径", func(c *Config) { c.Runtime.UsersDir = "users" }, "runtime.users_dir"},
		{"rootfs 与 users 相同", func(c *Config) { c.Runtime.UsersDir = c.Runtime.RootfsDir }, "不能相同"},
		{"cgroup 相对路径", func(c *Config) { c.Runtime.CgroupRoot = "cgroup" }, "runtime.cgroup_root"},
		{"base_image 非法", func(c *Config) { c.Runtime.BaseImage = "sha256:abc" }, "runtime.base_image"},
	}
	for _, tc := range cases {
		c := ok()
		c.Runtime.Enabled = true
		tc.mod(c)
		err := c.Validate()
		require.Error(t, err, tc.name)
		assert.Contains(t, err.Error(), tc.want, tc.name)
	}
	// 关闭时也校验语法（错误配置应在启动时暴露）
	c = ok()
	c.Runtime.Enabled = false
	c.Runtime.UIDRange = "bad"
	require.Error(t, c.Validate())
	// 非规范化路径被拒绝
	c = ok()
	c.Runtime.RootfsDir = "/srv//rootfs/"
	require.Error(t, c.Validate(), "未规范化的路径应被拒绝")
}

func TestRuntimeEgressProxyConfig(t *testing.T) {
	// 默认空：不注入 HTTP(S)_PROXY。
	c, err := Load(Options{Environ: minimalEnv(), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, "", c.Runtime.Egress.ProxyURL)
	assert.Equal(t, "", c.Runtime.Egress.NoProxy)

	// YAML 顶层 runtime.egress.proxy_url / no_proxy。
	yaml := `server:
  public_url: https://zeokeel.example.com
database:
  url: postgres://zeokeel_runtime@db:5432/zeokeel
  migrator_url: postgres://zeokeel_migrator@db:5432/zeokeel
security:
  kek_file: /run/secrets/kek
runtime:
  enabled: true
  egress:
    proxy_url: "http://10.200.0.1:3128"
    no_proxy: "127.0.0.1,localhost,10.0.0.0/8,.internal.example.com"
`
	c, err = Load(Options{File: writeFile(t, yaml), Environ: []string{}})
	require.NoError(t, err)
	assert.Equal(t, "http://10.200.0.1:3128", c.Runtime.Egress.ProxyURL)
	assert.Equal(t, "127.0.0.1,localhost,10.0.0.0/8,.internal.example.com", c.Runtime.Egress.NoProxy)

	// env 覆盖（ZEOKEEL_RUNTIME__EGRESS__PROXY_URL / NO_PROXY）。
	env := append(minimalEnv(),
		"ZEOKEEL_RUNTIME__EGRESS__PROXY_URL=https://proxy.example.com:8443",
		"ZEOKEEL_RUNTIME__EGRESS__NO_PROXY=localhost",
	)
	c, err = Load(Options{Environ: env, DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, "https://proxy.example.com:8443", c.Runtime.Egress.ProxyURL)
	assert.Equal(t, "localhost", c.Runtime.Egress.NoProxy)
	require.NoError(t, c.Validate())

	// security.runtime 别名同样支持 proxy_url/no_proxy；解析后归一化清空。
	yamlAlias := `server:
  public_url: https://zeokeel.example.com
database:
  url: postgres://zeokeel_runtime@db:5432/zeokeel
  migrator_url: postgres://zeokeel_migrator@db:5432/zeokeel
security:
  kek_file: /run/secrets/kek
  runtime:
    egress:
      proxy_url: "http://10.200.0.9:3128"
      no_proxy: "localhost"
`
	c, err = Load(Options{File: writeFile(t, yamlAlias), Environ: []string{}})
	require.NoError(t, err)
	assert.Equal(t, "http://10.200.0.9:3128", c.Runtime.Egress.ProxyURL)
	assert.Equal(t, "localhost", c.Runtime.Egress.NoProxy)
	assert.Equal(t, RuntimeConfig{}, c.Security.Runtime)

	// 非法 proxy_url：与 platform 校验同一组反例（非 http/https、带凭据、带路径、带查询串、缺主机、畸形）。
	for _, bad := range []string{
		"socks5://127.0.0.1:1080",
		"http://user:pass@proxy:3128",
		"http://10.200.0.1:3128/path",
		"http://10.200.0.1:3128/?a=1",
		"http://10.200.0.1:3128/#frag",
		"http://",
		"://bad",
	} {
		cfg := Defaults()
		cfg.Server.PublicURL = "https://zeokeel.example.com"
		cfg.Database.URL = "postgres://zeokeel_runtime@db:5432/zeokeel"
		cfg.Database.MigratorURL = "postgres://zeokeel_migrator@db:5432/zeokeel"
		cfg.Security.KEKFile = "/run/secrets/kek"
		cfg.Runtime.Egress.ProxyURL = bad
		err := cfg.Validate()
		require.Error(t, err, "proxy_url=%q 应被拒绝", bad)
		assert.Contains(t, err.Error(), "runtime.egress.proxy_url", "proxy_url=%q", bad)
	}
	// 合法：http 无端口、https 带端口、结尾 "/"（等价无路径）。
	for _, good := range []string{"http://proxy", "https://proxy.example.com:8443", "http://10.200.0.1:3128/"} {
		cfg := Defaults()
		cfg.Server.PublicURL = "https://zeokeel.example.com"
		cfg.Database.URL = "postgres://zeokeel_runtime@db:5432/zeokeel"
		cfg.Database.MigratorURL = "postgres://zeokeel_migrator@db:5432/zeokeel"
		cfg.Security.KEKFile = "/run/secrets/kek"
		cfg.Runtime.Egress.ProxyURL = good
		require.NoError(t, cfg.Validate(), "proxy_url=%q 应合法", good)
	}
	// 非法 no_proxy：控制字符（换行/NUL/制表）与超长。
	for _, bad := range []string{"localhost\n10.0.0.0/8", "a\x00b", "a\tb", strings.Repeat("a", 1025)} {
		cfg := Defaults()
		cfg.Server.PublicURL = "https://zeokeel.example.com"
		cfg.Database.URL = "postgres://zeokeel_runtime@db:5432/zeokeel"
		cfg.Database.MigratorURL = "postgres://zeokeel_migrator@db:5432/zeokeel"
		cfg.Security.KEKFile = "/run/secrets/kek"
		cfg.Runtime.Egress.NoProxy = bad
		err := cfg.Validate()
		require.Error(t, err, "no_proxy=%q 应被拒绝", bad)
		assert.Contains(t, err.Error(), "runtime.egress.no_proxy")
	}
	// 首尾空白被规范化（Normalize 裁剪）；纯空白等价空（不注入）。
	cfg := Defaults()
	cfg.Server.PublicURL = "https://zeokeel.example.com"
	cfg.Database.URL = "postgres://zeokeel_runtime@db:5432/zeokeel"
	cfg.Database.MigratorURL = "postgres://zeokeel_migrator@db:5432/zeokeel"
	cfg.Security.KEKFile = "/run/secrets/kek"
	cfg.Runtime.Egress.ProxyURL = "  http://10.200.0.1:3128  "
	cfg.Runtime.Egress.NoProxy = "  localhost,127.0.0.1  "
	require.NoError(t, cfg.Validate())
	assert.Equal(t, "http://10.200.0.1:3128", cfg.Runtime.Egress.ProxyURL)
	assert.Equal(t, "localhost,127.0.0.1", cfg.Runtime.Egress.NoProxy)
}

func TestRuntimeEgressNetworkConfig(t *testing.T) {
	// 默认 auto（默认 Exec 尝试接入 veth/nft；无权限回退环回+告警）。
	cfg := Defaults()
	cfg.Server.PublicURL = "https://zeokeel.example.com"
	cfg.Database.URL = "postgres://zeokeel_runtime@db:5432/zeokeel"
	cfg.Database.MigratorURL = "postgres://zeokeel_migrator@db:5432/zeokeel"
	cfg.Security.KEKFile = "/run/secrets/kek"
	assert.Equal(t, "auto", cfg.Runtime.Egress.Network)
	require.NoError(t, cfg.Validate())

	// YAML / env / 别名均可配置；off 合法。
	yaml := `server:
  public_url: https://zeokeel.example.com
database:
  url: postgres://zeokeel_runtime@db:5432/zeokeel
  migrator_url: postgres://zeokeel_migrator@db:5432/zeokeel
security:
  kek_file: /run/secrets/kek
runtime:
  enabled: true
  egress:
    network: off
`
	c, err := Load(Options{File: writeFile(t, yaml), Environ: []string{}})
	require.NoError(t, err)
	assert.Equal(t, "off", c.Runtime.Egress.Network)
	require.NoError(t, c.Validate())

	c, err = Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_RUNTIME__EGRESS__NETWORK=off"), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, "off", c.Runtime.Egress.Network)
	require.NoError(t, c.Validate())

	yamlAlias := `server:
  public_url: https://zeokeel.example.com
database:
  url: postgres://zeokeel_runtime@db:5432/zeokeel
  migrator_url: postgres://zeokeel_migrator@db:5432/zeokeel
security:
  kek_file: /run/secrets/kek
  runtime:
    egress:
      network: off
`
	c, err = Load(Options{File: writeFile(t, yamlAlias), Environ: []string{}})
	require.NoError(t, err)
	assert.Equal(t, "off", c.Runtime.Egress.Network, "security.runtime 别名也应支持 network")

	// 非法取值拒绝。
	for _, bad := range []string{"veth", "on", "true", "AUTO", "none"} {
		cfg := Defaults()
		cfg.Server.PublicURL = "https://zeokeel.example.com"
		cfg.Database.URL = "postgres://zeokeel_runtime@db:5432/zeokeel"
		cfg.Database.MigratorURL = "postgres://zeokeel_migrator@db:5432/zeokeel"
		cfg.Security.KEKFile = "/run/secrets/kek"
		cfg.Runtime.Egress.Network = bad
		err := cfg.Validate()
		require.Error(t, err, "network=%q 应被拒绝", bad)
		assert.Contains(t, err.Error(), "runtime.egress.network")
	}
	// 首尾空白规范化后合法。
	cfg = Defaults()
	cfg.Server.PublicURL = "https://zeokeel.example.com"
	cfg.Database.URL = "postgres://zeokeel_runtime@db:5432/zeokeel"
	cfg.Database.MigratorURL = "postgres://zeokeel_migrator@db:5432/zeokeel"
	cfg.Security.KEKFile = "/run/secrets/kek"
	cfg.Runtime.Egress.Network = "  off  "
	require.NoError(t, cfg.Validate())
	assert.Equal(t, "off", cfg.Runtime.Egress.Network)
}

// 会话网段与端口池可配置（ADR-249）：默认空 = 10.200.0.0/16、20000-29999；同机多实例各配一段。
func TestRuntimeEgressSubnetConfig(t *testing.T) {
	yaml := `server:
  public_url: https://zeokeel.example.com
database:
  url: postgres://zeokeel_runtime@db:5432/zeokeel
  migrator_url: postgres://zeokeel_migrator@db:5432/zeokeel
security:
  kek_file: /run/secrets/kek
runtime:
  egress:
    subnet: 10.201.0.0/16
    port_range: 31000-31999
`
	c, err := Load(Options{File: writeFile(t, yaml), Environ: []string{}})
	require.NoError(t, err)
	assert.Equal(t, "10.201.0.0/16", c.Runtime.Egress.Subnet)
	assert.Equal(t, "31000-31999", c.Runtime.Egress.PortRange)
	require.NoError(t, c.Validate())

	c, err = Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_RUNTIME__EGRESS__SUBNET=172.30.0.0/20", "ZEOKEEL_RUNTIME__EGRESS__PORT_RANGE=40000-40999"),
		DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, "172.30.0.0/20", c.Runtime.Egress.Subnet)
	require.NoError(t, c.Validate())

	for _, bad := range []struct{ subnet, ports, want string }{
		{"10.0.0.0/8", "", "runtime.egress.subnet"},
		{"10.201.1.0/16", "", "runtime.egress.subnet"},
		{"fd00::/16", "", "runtime.egress.subnet"},
		{"", "31000", "runtime.egress.port_range"},
		{"", "31000-30000", "runtime.egress.port_range"},
	} {
		c, err := Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_RUNTIME__EGRESS__SUBNET="+bad.subnet, "ZEOKEEL_RUNTIME__EGRESS__PORT_RANGE="+bad.ports),
			DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
		if err == nil {
			err = c.Validate()
		}
		require.Error(t, err, "%+v", bad)
		assert.Contains(t, err.Error(), bad.want)
	}
}

// TestRuntimeDiskModeConfig：runtime.disk.mode（ADR-269）默认 auto，可配 image/measure，非法值报错。
func TestRuntimeDiskModeConfig(t *testing.T) {
	c, err := Load(Options{Environ: minimalEnv(), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, "auto", c.Runtime.Disk.Mode)
	require.NoError(t, c.Validate())

	yaml := `server:
  public_url: https://zeokeel.example.com
database:
  url: postgres://zeokeel_runtime@db:5432/zeokeel
  migrator_url: postgres://zeokeel_migrator@db:5432/zeokeel
security:
  kek_file: /run/secrets/kek
runtime:
  disk:
    mode: measure
`
	c, err = Load(Options{File: writeFile(t, yaml), Environ: []string{}})
	require.NoError(t, err)
	assert.Equal(t, "measure", c.Runtime.Disk.Mode)
	require.NoError(t, c.Validate())

	c, err = Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_RUNTIME__DISK__MODE=image"), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, "image", c.Runtime.Disk.Mode)
	require.NoError(t, c.Validate())

	c, err = Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_RUNTIME__DISK__MODE=quota"), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	if err == nil {
		err = c.Validate()
	}
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runtime.disk.mode")
}

// TestRuntimeFilesZipMaxConfig：runtime.files.zip_max_mb（ADR-300）默认 2048，可配，负数报错。
func TestRuntimeFilesZipMaxConfig(t *testing.T) {
	c, err := Load(Options{Environ: minimalEnv(), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, 2048, c.Runtime.Files.ZipMaxMB)
	require.NoError(t, c.Validate())

	c, err = Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_RUNTIME__FILES__ZIP_MAX_MB=512"), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, 512, c.Runtime.Files.ZipMaxMB)
	require.NoError(t, c.Validate())

	c, err = Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_RUNTIME__FILES__ZIP_MAX_MB=-1"), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	if err == nil {
		err = c.Validate()
	}
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runtime.files.zip_max_mb")
}

// TestRuntimeIdleTimeoutConfig：runtime.idle_timeout（ADR-316）默认 30 分钟，可配，小于 1 分钟报错。
func TestRuntimeIdleTimeoutConfig(t *testing.T) {
	c, err := Load(Options{Environ: minimalEnv(), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, 30*time.Minute, c.Runtime.IdleTimeout)
	require.NoError(t, c.Validate())

	c, err = Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_RUNTIME__IDLE_TIMEOUT=10m"), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, 10*time.Minute, c.Runtime.IdleTimeout)
	require.NoError(t, c.Validate())

	c, err = Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_RUNTIME__IDLE_TIMEOUT=10s"), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	if err == nil {
		err = c.Validate()
	}
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runtime.idle_timeout")
}

// 助理草稿区 / 归档区保留天数（ADR-359、ADR-360）：默认 7 / 30 天，最少 1 天。
func TestRuntimeFilesRetentionConfig(t *testing.T) {
	c, err := Load(Options{Environ: minimalEnv(), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, 7, c.Runtime.Files.ScratchRetentionDays)
	assert.Equal(t, 30, c.Runtime.Files.RunRetentionDays)
	require.NoError(t, c.Validate())

	c, err = Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_RUNTIME__FILES__SCRATCH_RETENTION_DAYS=3", "ZEOKEEL_RUNTIME__FILES__RUN_RETENTION_DAYS=90"),
		DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, 3, c.Runtime.Files.ScratchRetentionDays)
	assert.Equal(t, 90, c.Runtime.Files.RunRetentionDays)
	require.NoError(t, c.Validate())

	c, err = Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_RUNTIME__FILES__RUN_RETENTION_DAYS=-1"), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	if err == nil {
		err = c.Validate()
	}
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runtime.files.run_retention_days")
}

// 老版本的默认区间 100000-165535（只容纳 65536 名员工）写在配置里时按新默认处理，升级后不用改配置（ADR-524）；
// 其他显式区间保持不变。
func TestRuntimeConfigLegacyDefaultUIDRange(t *testing.T) {
	base := `server:
  public_url: https://zeokeel.example.com
database:
  url: postgres://zeokeel_runtime@db:5432/zeokeel
  migrator_url: postgres://zeokeel_migrator@db:5432/zeokeel
security:
  kek_file: /run/secrets/kek
runtime:
  uid_range: "%s"
`
	for in, want := range map[string]string{"100000-165535": "100000-2147483647", "200000-200099": "200000-200099"} {
		c, err := Load(Options{File: writeFile(t, fmt.Sprintf(base, in)), Environ: []string{}})
		require.NoError(t, err)
		assert.Equal(t, want, c.Runtime.UIDRange, in)
	}
	c, err := Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_RUNTIME__UID_RANGE=100000-165535"), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, "100000-2147483647", c.Runtime.UIDRange)
}
