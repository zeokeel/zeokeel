package config

import (
	"fmt"
	"github.com/zeokeel/zeokeel/internal/contract"
	"net/netip"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 用户隔离运行时（沙箱）配置（第 20.2 节、第 15.1.2 节、15.3.3；ADR-148）。
//
// 规范配置键为顶层 `runtime.*`（与 20.2.6、20.2.5、15.3.3 及任务约定的 `runtime.enabled` 一致）：
//
//	runtime:
//	  enabled: false
//	  uid_range: "100000-2147483647"
//	  egress: { mode: proxy, flush_interval: 60s, retention_days: 180, proxy_url: "", no_proxy: "", network: auto }
//
// 兼容 15.1.2 的 YAML 示例把 runtime 嵌在 `security.runtime.*` 下的写法（别名）：两处都接受，
// 顶层显式给出的非默认值优先；解析后统一归一到 c.Runtime（见 resolveRuntimeAlias）。
//
// 可选路径键（15.1.2 未列出；为部署覆盖与 doctor/测试而加，需在规格 15.1.2 同步）：
// rootfs_dir / users_dir / cgroup_root / base_image（默认值见常量；base_image 为空时由部署在 rootfs_dir
// 下自动发现唯一一个 64 位 sha256 目录）。
const (
	// DefaultRuntimeUIDRange 是 host_uid 的默认分配区间：约 21 亿个，实际不限员工人数（ADR-524）。
	DefaultRuntimeUIDRange = "100000-2147483647"
	// legacyRuntimeUIDRange 是 v1.0.11 及以前的默认区间（只容纳 65536 名员工）；配置里写的是它时按新默认处理。
	legacyRuntimeUIDRange = "100000-165535"
	// maxRuntimeUID 是 host_uid 上限（存在 PostgreSQL integer 列中）。
	maxRuntimeUID = 2147483647
	// DefaultRuntimeRootfsDir 是只读基础镜像目录（其下为 rootfs/<base_image_sha256>）。
	DefaultRuntimeRootfsDir = "/var/lib/zeokeel/rootfs"
	// DefaultRuntimeUsersDir 是用户级 workspace 与会话级 upper 的持久卷目录。
	DefaultRuntimeUsersDir = "/var/lib/zeokeel/users"
	// DefaultRuntimeCgroupRoot 是执行级 cgroup v2 父目录。
	DefaultRuntimeCgroupRoot = "/sys/fs/cgroup/zeokeel"
	// DefaultRuntimeEgressMode 是唯一支持的出网模式（强制经平台代理、完全开放、按主机聚合记录）。
	DefaultRuntimeEgressMode = "proxy"
	// DefaultRuntimeEgressFlushInterval 是出网流量聚合落库间隔。
	DefaultRuntimeEgressFlushInterval = 60 * time.Second
	// DefaultRuntimeEgressRetentionDays 是 sandbox_egress 保留天数。
	DefaultRuntimeEgressRetentionDays = 180
	// DefaultRuntimeEgressNetwork 是强制出网网络接入默认模式：auto（可用则接入 veth/nft；否则回退环回+告警）。
	DefaultRuntimeEgressNetwork = "auto"
	// RuntimeEgressNetworkOff 显式关闭网络强制重定向（仅 HTTP(S)_PROXY 注入；不声称强制出网）。
	RuntimeEgressNetworkOff = "off"
)

// RuntimeEgressConfig 是 runtime.egress.* 配置（20.2.6；proxy_url/no_proxy 为 task-19 B 项新增）：
//   - proxy_url：可配置的沙箱出网代理地址（如 http://10.200.0.1:3128）；非空时平台对沙箱命令注入
//     HTTP_PROXY/HTTPS_PROXY/NO_PROXY（调用方显式同名变量优先）。未接通 veth/nftables 前仅注入、不声称强制代理。
//     仅支持 http/https、必须含主机、不得含用户信息/查询串/片段/路径（代理认证不经此字段）。
//   - no_proxy：注入的 NO_PROXY 值；为空时平台默认 127.0.0.1,localhost,::1；
//   - network：强制出网网络接入（task-20）：auto（默认；每会话 veth/30 + nft REDIRECT + 双端口，无权限/缺工具时
//     自动回退环回模式并告警）| off（显式关闭网络重定向；仅 HTTP(S)_PROXY 注入，不声称强制出网）。
type RuntimeEgressConfig struct {
	Mode          string        `koanf:"mode"`
	FlushInterval time.Duration `koanf:"flush_interval"`
	RetentionDays int           `koanf:"retention_days"`
	ProxyURL      string        `koanf:"proxy_url"`
	NoProxy       string        `koanf:"no_proxy"`
	Network       string        `koanf:"network"`
	// Subnet / PortRange：会话网段与宿主代理端口池（ADR-249）；空 = 10.200.0.0/16 与 20000-29999。
	// 同一台机器上运行多个实例时，每个实例必须配置互不重叠的网段与端口池。
	Subnet    string `koanf:"subnet"`
	PortRange string `koanf:"port_range"`
}

// RuntimeConfig 是用户隔离运行时配置（见文件头注释）。
type RuntimeConfig struct {
	Enabled    bool                `koanf:"enabled"`
	UIDRange   string              `koanf:"uid_range"`
	Egress     RuntimeEgressConfig `koanf:"egress"`
	RootfsDir  string              `koanf:"rootfs_dir"`
	UsersDir   string              `koanf:"users_dir"`
	CgroupRoot string              `koanf:"cgroup_root"`
	BaseImage  string              `koanf:"base_image"`
	// WorkspaceRetentionDays 是用户级 workspace（用户长期数据）的保留天数；默认 0 = 永不自动删除。
	// 与 egress.retention_days（出网记录合规留存）语义独立；显式 >0 才允许 GC 删除 workspace（先写审计+通知）。
	WorkspaceRetentionDays int `koanf:"workspace_retention_days"`
	// Disk 是磁盘配额方式（ADR-269）。
	Disk RuntimeDiskConfig `koanf:"disk"`
	// Files 是工作区文件下载配置（ADR-300）。
	Files RuntimeFilesConfig `koanf:"files"`
	// IdleTimeout 是沙箱空闲回收时长（ADR-316）：没有任务在用且超过该时长未执行命令的运行时被停止，
	// 释放端口、网段、cgroup 与改动层（工作区保留）。默认 30 分钟，最小 1 分钟。
	IdleTimeout time.Duration `koanf:"idle_timeout"`
}

// DefaultRuntimeIdleTimeout 是沙箱默认空闲回收时长。
const DefaultRuntimeIdleTimeout = 30 * time.Minute

// RuntimeFilesConfig 是 runtime.files.* 配置（ADR-300）：zip_max_mb 为打包下载上限（MB，默认 2048）；
// scratch_retention_days 为助理草稿区在对话闲置多少天后清理（默认 7，ADR-359）；run_retention_days 为命令完整输出、
// 网页全文等归档保留天数（默认 30，ADR-360）。
type RuntimeFilesConfig struct {
	ZipMaxMB             int `koanf:"zip_max_mb"`
	ScratchRetentionDays int `koanf:"scratch_retention_days"`
	RunRetentionDays     int `koanf:"run_retention_days"`
}

// DefaultRuntimeScratchRetentionDays / DefaultRuntimeRunRetentionDays 是草稿区 / 归档区默认保留天数。
const (
	DefaultRuntimeScratchRetentionDays = 7
	DefaultRuntimeRunRetentionDays     = 30
)

// DefaultRuntimeZipMaxMB 是打包下载默认上限（MB）。
const DefaultRuntimeZipMaxMB = 2048

// RuntimeDiskConfig 是 runtime.disk.* 配置（ADR-269）：
//   - mode：auto（默认；loop 设备与 e2fsprogs 可用时用 image，否则 measure）| image（每用户 ext4 镜像，硬限制）|
//     measure（周期测量 + 执行前拒绝，软限制，ADR-188）。users_dir 跨宿主共享时必须用 measure。
type RuntimeDiskConfig struct {
	Mode string `koanf:"mode"`
}

// DefaultRuntimeDiskMode 是磁盘配额默认方式。
const DefaultRuntimeDiskMode = "auto"

// DefaultRuntimeConfig 返回 runtime.* 的内置默认值（enabled=false）。
func DefaultRuntimeConfig() RuntimeConfig {
	return RuntimeConfig{
		Enabled:     false,
		UIDRange:    DefaultRuntimeUIDRange,
		Egress:      RuntimeEgressConfig{Mode: DefaultRuntimeEgressMode, FlushInterval: DefaultRuntimeEgressFlushInterval, RetentionDays: DefaultRuntimeEgressRetentionDays, Network: DefaultRuntimeEgressNetwork},
		RootfsDir:   DefaultRuntimeRootfsDir,
		UsersDir:    DefaultRuntimeUsersDir,
		CgroupRoot:  DefaultRuntimeCgroupRoot,
		Disk:        RuntimeDiskConfig{Mode: DefaultRuntimeDiskMode},
		Files:       RuntimeFilesConfig{ZipMaxMB: DefaultRuntimeZipMaxMB, ScratchRetentionDays: DefaultRuntimeScratchRetentionDays, RunRetentionDays: DefaultRuntimeRunRetentionDays},
		IdleTimeout: DefaultRuntimeIdleTimeout,
	}
}

// Normalize 回填零值字段的默认值（不修改接收者）。
func (r RuntimeConfig) Normalize() RuntimeConfig {
	def := DefaultRuntimeConfig()
	if r.UIDRange == "" || strings.TrimSpace(r.UIDRange) == legacyRuntimeUIDRange {
		r.UIDRange = def.UIDRange // 老版本的默认区间随升级扩大（已分配的 uid 都在新区间内，不变）
	}
	if r.Egress.Mode == "" {
		r.Egress.Mode = def.Egress.Mode
	}
	if r.Egress.FlushInterval == 0 {
		r.Egress.FlushInterval = def.Egress.FlushInterval
	}
	if r.Egress.RetentionDays == 0 {
		r.Egress.RetentionDays = def.Egress.RetentionDays
	}
	r.Egress.Network = strings.TrimSpace(r.Egress.Network)
	if r.Egress.Network == "" {
		r.Egress.Network = def.Egress.Network
	}
	r.Egress.Subnet = strings.TrimSpace(r.Egress.Subnet)
	r.Egress.PortRange = strings.TrimSpace(r.Egress.PortRange)
	r.Egress.ProxyURL = strings.TrimSpace(r.Egress.ProxyURL)
	r.Egress.NoProxy = strings.TrimSpace(r.Egress.NoProxy)
	if r.RootfsDir == "" {
		r.RootfsDir = def.RootfsDir
	}
	if r.UsersDir == "" {
		r.UsersDir = def.UsersDir
	}
	if r.CgroupRoot == "" {
		r.CgroupRoot = def.CgroupRoot
	}
	r.Disk.Mode = strings.TrimSpace(r.Disk.Mode)
	if r.Disk.Mode == "" {
		r.Disk.Mode = def.Disk.Mode
	}
	if r.Files.ZipMaxMB == 0 {
		r.Files.ZipMaxMB = def.Files.ZipMaxMB
	}
	if r.Files.ScratchRetentionDays == 0 {
		r.Files.ScratchRetentionDays = def.Files.ScratchRetentionDays
	}
	if r.Files.RunRetentionDays == 0 {
		r.Files.RunRetentionDays = def.Files.RunRetentionDays
	}
	if r.IdleTimeout == 0 {
		r.IdleTimeout = def.IdleTimeout
	}
	return r
}

// resolveRuntimeAlias 合并 15.1.2 的 security.runtime.* 兼容别名到顶层 runtime.*：
// 顶层值与默认值不同（即显式给出非默认值）时以顶层为准；否则采用嵌套别名给出的非零值。
// 完成后清空 Security.Runtime，避免两处状态并存。
func (c *Config) resolveRuntimeAlias() {
	a := c.Security.Runtime
	def := DefaultRuntimeConfig()
	if a.Enabled && !c.Runtime.Enabled {
		c.Runtime.Enabled = true
	}
	if a.UIDRange != "" && c.Runtime.UIDRange == def.UIDRange {
		c.Runtime.UIDRange = a.UIDRange
	}
	if a.RootfsDir != "" && c.Runtime.RootfsDir == def.RootfsDir {
		c.Runtime.RootfsDir = a.RootfsDir
	}
	if a.UsersDir != "" && c.Runtime.UsersDir == def.UsersDir {
		c.Runtime.UsersDir = a.UsersDir
	}
	if a.CgroupRoot != "" && c.Runtime.CgroupRoot == def.CgroupRoot {
		c.Runtime.CgroupRoot = a.CgroupRoot
	}
	if a.BaseImage != "" && c.Runtime.BaseImage == "" {
		c.Runtime.BaseImage = a.BaseImage
	}
	if a.Egress.Mode != "" && c.Runtime.Egress.Mode == def.Egress.Mode {
		c.Runtime.Egress.Mode = a.Egress.Mode
	}
	if a.Egress.FlushInterval != 0 && c.Runtime.Egress.FlushInterval == def.Egress.FlushInterval {
		c.Runtime.Egress.FlushInterval = a.Egress.FlushInterval
	}
	if a.Egress.RetentionDays != 0 && c.Runtime.Egress.RetentionDays == def.Egress.RetentionDays {
		c.Runtime.Egress.RetentionDays = a.Egress.RetentionDays
	}
	if a.Egress.ProxyURL != "" && c.Runtime.Egress.ProxyURL == "" {
		c.Runtime.Egress.ProxyURL = a.Egress.ProxyURL
	}
	if a.Egress.NoProxy != "" && c.Runtime.Egress.NoProxy == "" {
		c.Runtime.Egress.NoProxy = a.Egress.NoProxy
	}
	if a.Egress.Subnet != "" && c.Runtime.Egress.Subnet == "" {
		c.Runtime.Egress.Subnet = a.Egress.Subnet
	}
	if a.Egress.PortRange != "" && c.Runtime.Egress.PortRange == "" {
		c.Runtime.Egress.PortRange = a.Egress.PortRange
	}
	if a.Egress.Network != "" && c.Runtime.Egress.Network == def.Egress.Network {
		c.Runtime.Egress.Network = a.Egress.Network
	}
	if a.Disk.Mode != "" && c.Runtime.Disk.Mode == def.Disk.Mode {
		c.Runtime.Disk.Mode = a.Disk.Mode
	}
	if a.IdleTimeout != 0 && c.Runtime.IdleTimeout == def.IdleTimeout {
		c.Runtime.IdleTimeout = a.IdleTimeout
	}
	if a.WorkspaceRetentionDays != 0 && c.Runtime.WorkspaceRetentionDays == def.WorkspaceRetentionDays {
		c.Runtime.WorkspaceRetentionDays = a.WorkspaceRetentionDays
	}
	c.Security.Runtime = RuntimeConfig{}
}

var runtimeBaseImageRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// validateRuntime 校验 runtime.* 配置：uid 区间、egress 模式与时长/保留期、规范化绝对路径、base_image 格式。
// 不检查宿主机路径是否存在（由 `zeokeel runtime doctor` 与启动自检负责，避免配置校验依赖宿主状态）。
func (c *Config) validateRuntime(v *validator) {
	r := c.Runtime
	if err := validRuntimeUIDRange(r.UIDRange); err != nil {
		v.add("runtime.uid_range 非法：%v（应为 起始-结束，如 100000-2147483647，起点 ≥ 1，终点 ≤ 2147483647）", err)
	}
	switch r.Egress.Mode {
	case "proxy":
	default:
		v.add("runtime.egress.mode 非法：%q（唯一取值 proxy：出网完全开放但强制经平台代理，第 20.2.6 节）", r.Egress.Mode)
	}
	if r.Egress.FlushInterval <= 0 {
		v.add("runtime.egress.flush_interval 必须大于 0，当前为 %s", r.Egress.FlushInterval)
	}
	if r.Egress.RetentionDays <= 0 {
		v.add("runtime.egress.retention_days 必须大于 0，当前为 %d", r.Egress.RetentionDays)
	}
	if r.IdleTimeout < time.Minute {
		v.add("runtime.idle_timeout 不能小于 1 分钟（沙箱空闲多久后回收，默认 30m），当前为 %s", r.IdleTimeout)
	}
	if r.WorkspaceRetentionDays < 0 {
		v.add("runtime.workspace_retention_days 不能为负（0 表示永不自动删除），当前为 %d", r.WorkspaceRetentionDays)
	}
	for _, p := range []struct{ key, val string }{
		{"runtime.rootfs_dir", r.RootfsDir},
		{"runtime.users_dir", r.UsersDir},
		{"runtime.cgroup_root", r.CgroupRoot},
	} {
		if p.val == "" || strings.ContainsRune(p.val, 0) || !filepath.IsAbs(p.val) || filepath.Clean(p.val) != p.val {
			v.add("%s 必须为规范化的绝对路径，当前为 %q", p.key, p.val)
		}
	}
	if r.RootfsDir != "" && r.UsersDir != "" && filepath.Clean(r.RootfsDir) == filepath.Clean(r.UsersDir) {
		v.add("runtime.rootfs_dir 与 runtime.users_dir 不能相同（%q）", r.UsersDir)
	}
	if r.BaseImage != "" && !runtimeBaseImageRe.MatchString(r.BaseImage) {
		v.add("runtime.base_image 必须为 64 位小写十六进制 sha256（base_image 列值），当前为 %q", r.BaseImage)
	}
	// B 项：沙箱 HTTP(S)_PROXY 注入地址。校验规则与 platform.ValidateEgressProxyURL 等价；
	// config（第 5 层）不能 import platform（第 3 层，archcheck 禁止同层/向上 import），故独立实现并在两包测试中覆盖同一组用例。
	if r.Egress.ProxyURL != "" {
		if err := validEgressProxyURL(r.Egress.ProxyURL); err != nil {
			v.add("runtime.egress.proxy_url 非法：%v（仅支持 http/https，须含主机，不得含用户信息/查询串/片段/路径）", err)
		}
	}
	if err := validEgressNoProxy(r.Egress.NoProxy); err != nil {
		v.add("runtime.egress.no_proxy 非法：%v", err)
	}
	if err := validRuntimeSubnet(r.Egress.Subnet); err != nil {
		v.add("runtime.egress.subnet 非法：%v（IPv4 网段，前缀长度 16–24，写网络地址，例如 10.201.0.0/16；同机多实例各用一段）", err)
	}
	if err := validRuntimePortRange(r.Egress.PortRange); err != nil {
		v.add("runtime.egress.port_range 非法：%v（写成 起始-结束，例如 31000-31999，至少 2 个端口；同机多实例各用一段）", err)
	}
	if r.Files.ScratchRetentionDays < 0 {
		v.add("runtime.files.scratch_retention_days 非法：%d（助理草稿区在对话闲置多少天后清理，至少 1；默认 7）", r.Files.ScratchRetentionDays)
	}
	if r.Files.RunRetentionDays < 0 {
		v.add("runtime.files.run_retention_days 非法：%d（命令完整输出、网页全文保留天数，至少 1；默认 30）", r.Files.RunRetentionDays)
	}
	if r.Files.ZipMaxMB < 0 {
		v.add("runtime.files.zip_max_mb 非法：%d（打包下载上限，单位 MB，必须大于 0；默认 2048）", r.Files.ZipMaxMB)
	}
	switch r.Disk.Mode {
	case "auto", "image", "measure":
	default:
		v.add("runtime.disk.mode 非法：%q（取值 auto：能用磁盘镜像时用，否则软限制；image：每用户磁盘镜像硬限制；measure：周期测量软限制）", r.Disk.Mode)
	}
	switch r.Egress.Network {
	case "auto", "off":
	default:
		v.add("runtime.egress.network 非法：%q（取值 auto：每会话 veth/nft 强制重定向，无权限/缺工具时回退环回模式并告警；off：显式关闭网络重定向，仅 HTTP(S)_PROXY 注入，不声称强制出网）", r.Egress.Network)
	}
}

// validEgressProxyURL 校验 runtime.egress.proxy_url（规则与文案统一在 contract.ValidateEgressProxyURL）。
func validEgressProxyURL(raw string) error { return contract.ValidateEgressProxyURL(raw) }

// validEgressNoProxy 校验 runtime.egress.no_proxy：允许逗号/空格/点/域名/CIDR 等常见写法，拒绝控制字符与超长值
// （该值会作为环境变量注入沙箱命令，禁止换行/NUL 等）。
func validEgressNoProxy(s string) error {
	if len(s) > 1024 {
		return fmt.Errorf("长度超过 1024 字节（%d）", len(s))
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("含控制字符（%q）", r)
		}
	}
	return nil
}

// validRuntimeUIDRange 校验 uid 区间语法（与 internal/sandbox.ParseUIDBounds 的约束一致；
// config 与 sandbox 同属第 5 层，archcheck 禁止同层 import，故在此独立校验，运行期由 sandbox 再校验一次）。
func validRuntimeUIDRange(s string) error {
	parts := strings.Split(strings.TrimSpace(s), "-")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return fmt.Errorf("格式应为 起始-结束")
	}
	for _, p := range parts {
		for _, r := range p {
			if r < '0' || r > '9' {
				return fmt.Errorf("只接受十进制数字")
			}
		}
	}
	minV, err := strconv.ParseUint(parts[0], 10, 64)
	if err != nil {
		return fmt.Errorf("起点无效")
	}
	maxV, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil {
		return fmt.Errorf("终点无效")
	}
	if minV == 0 {
		return fmt.Errorf("不能包含 0（宿主 root 不可映射）")
	}
	if maxV > maxRuntimeUID {
		return fmt.Errorf("终点超过 %d", maxRuntimeUID)
	}
	if minV > maxV {
		return fmt.Errorf("起点大于终点")
	}
	return nil
}

// validRuntimeSubnet 校验 runtime.egress.subnet（与 sandbox.ParseNetworkConfig 同规则；config 不依赖 sandbox）。
func validRuntimeSubnet(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	p, err := netip.ParsePrefix(strings.TrimSpace(raw))
	switch {
	case err != nil:
		return fmt.Errorf("%q 不是合法网段", raw)
	case !p.Addr().Is4():
		return fmt.Errorf("%q 不是 IPv4 网段", raw)
	case p.Bits() < 16 || p.Bits() > 24:
		return fmt.Errorf("%q 前缀长度须在 16–24 之间", raw)
	case p.Masked() != p:
		return fmt.Errorf("%q 应写网络地址 %s", raw, p.Masked())
	}
	return nil
}

// validRuntimePortRange 校验 runtime.egress.port_range。
func validRuntimePortRange(raw string) error {
	r := strings.TrimSpace(raw)
	if r == "" {
		return nil
	}
	lo, hi, ok := strings.Cut(r, "-")
	a, err1 := strconv.Atoi(strings.TrimSpace(lo))
	b, err2 := strconv.Atoi(strings.TrimSpace(hi))
	if !ok || err1 != nil || err2 != nil || a < 1 || b > 65535 || b-a+1 < 2 {
		return fmt.Errorf("%q", r)
	}
	return nil
}
