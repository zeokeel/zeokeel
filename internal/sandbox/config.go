package sandbox

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// 默认配置（规格第 15.1 节 runtime.* 与第 20.2.2/20.2.6 节）。
const (
	// DefaultRootfsDir 是只读基础镜像目录（rootfs/<base_image_sha256>）。
	DefaultRootfsDir = "/var/lib/zeokeel/rootfs"
	// DefaultUsersDir 是用户级持久目录（users/<user>/workspace 与 users/<user>/sessions/<runtime>/）。
	DefaultUsersDir = "/var/lib/zeokeel/users"
	// DefaultUIDRange 是 host_uid 的默认分配区间：从 100000 到 MaxHostUID，约 21 亿个，实际不限员工人数（ADR-524）。
	DefaultUIDRange = "100000-2147483647"
	// LegacyDefaultUIDRange 是 v1.0.11 及以前的默认区间（只容纳 65536 名员工）；配置里写的是它时按新默认处理。
	LegacyDefaultUIDRange = "100000-165535"
	// MaxHostUID 是 host_uid 上限：存在 PostgreSQL integer 列（platform.runtime_uid.host_uid）中。
	MaxHostUID = 2147483647
	// DefaultCgroupRoot 是本运行时创建执行级 cgroup 的父目录（cgroup v2）。
	DefaultCgroupRoot = "/sys/fs/cgroup/zeokeel"
	// StagingDirName 是父进程暂存 proc/sysfs 可见性挂载点的子目录名（位于 UsersDir 下）。
	StagingDirName = ".staging"

	// DefaultCPUQuotaMillis 默认 CPU 配额（毫核，1000 = 1 核），写入 cpu.max = "100000 100000"（ADR-363）。
	DefaultCPUQuotaMillis = 1000
	// DefaultMemoryMB 默认内存上限（MiB）。
	DefaultMemoryMB = 1024
	// DefaultPidsLimit 默认进程/线程数上限。
	DefaultPidsLimit = 256
	// DefaultDiskMB 默认磁盘配额：image 模式由每用户 ext4 磁盘镜像硬限制（ADR-269），measure 模式由平台测量强制（ADR-188）。
	DefaultDiskMB = 2048
	// DefaultScratchMB 默认会话临时空间（ADR-462）：会话可写层（upper/work）的上限，会话销毁或重置时清空。
	DefaultScratchMB = 2048

	// DefaultTimeout 是 Exec 未指定 Timeout 时的命令执行超时。
	DefaultTimeout = 5 * time.Minute
	// SetupTimeout 是 init 进程完成命名空间/挂载/切换根文件系统的上限。
	SetupTimeout = 30 * time.Second
	// DefaultFlushInterval 是出网流量聚合落库间隔（20.2.6）。
	DefaultFlushInterval = 60 * time.Second
	// DefaultRetentionDays 是 sandbox_egress 保留天数（20.2.6）。
	DefaultRetentionDays = 180

	// DefaultWorkDir 是沙箱内默认工作目录（workspace 的 bind 目标）。
	DefaultWorkDir = "/mnt/workspace"
	// DefaultHostname 是沙箱内 UTS 主机名。
	DefaultHostname = "zeokeel-sandbox"
	// OutputHeadBytes / OutputTailBytes 是 20.3.12 规定的 stdout/stderr 摘要大小（前/后 8KB）。
	OutputHeadBytes = 8192
	OutputTailBytes = 8192
)

// EgressConfig 是出网代理配置（20.2.6）；mode 唯一支持 "proxy"。
type EgressConfig struct {
	Mode          string        `json:"mode"`
	FlushInterval time.Duration `json:"flushInterval"`
	RetentionDays int           `json:"retentionDays"`
}

// Limits 是单个执行（运行时）的资源限额（20.2.4 的 cpu/memory/disk/pids 列）。
type Limits struct {
	CPUMillis        int    `json:"cpuMillis"`
	MemoryMB         int    `json:"memoryMb"`
	PidsLimit        int    `json:"pidsLimit"`
	DiskMB           int    `json:"diskMb"`
	ScratchMB        int    `json:"scratchMb,omitempty"`        // 会话临时空间（ADR-462）：image 模式下会话临时镜像大小，measure 模式下会话可写层上限
	IODevice         string `json:"ioDevice,omitempty"`         // 可选，块设备 "major:minor"；与 IOMaxBytesPerSec 同时给出时写 io.max
	IOMaxBytesPerSec int64  `json:"ioMaxBytesPerSec,omitempty"` // 可选，读写带宽上限（字节/秒）
}

// DefaultLimits 返回默认限额。
func DefaultLimits() Limits {
	return Limits{
		CPUMillis: DefaultCPUQuotaMillis,
		MemoryMB:  DefaultMemoryMB,
		PidsLimit: DefaultPidsLimit,
		DiskMB:    DefaultDiskMB,
		ScratchMB: DefaultScratchMB,
	}
}

// Normalize 用 fallback 回填零值字段。
func (l Limits) Normalize(fallback Limits) Limits {
	if l.CPUMillis == 0 {
		l.CPUMillis = fallback.CPUMillis
	}
	if l.MemoryMB == 0 {
		l.MemoryMB = fallback.MemoryMB
	}
	if l.PidsLimit == 0 {
		l.PidsLimit = fallback.PidsLimit
	}
	if l.DiskMB == 0 {
		l.DiskMB = fallback.DiskMB
	}
	if l.ScratchMB == 0 {
		l.ScratchMB = fallback.ScratchMB
	}
	return l
}

// Validate 校验限额字段；返回的错误包含对应字段名，供配置自检定位。
func (l Limits) Validate() error {
	var problems []string
	if l.CPUMillis <= 0 {
		problems = append(problems, fmt.Sprintf("cpu 限额（CPUMillis）必须大于 0，当前 %d", l.CPUMillis))
	}
	if l.MemoryMB <= 0 {
		problems = append(problems, fmt.Sprintf("memory 限额（MemoryMB）必须大于 0，当前 %d", l.MemoryMB))
	}
	if l.PidsLimit <= 0 {
		problems = append(problems, fmt.Sprintf("pids 限额（PidsLimit）必须大于 0，当前 %d", l.PidsLimit))
	}
	if l.DiskMB <= 0 {
		problems = append(problems, fmt.Sprintf("disk 限额（DiskMB）必须大于 0，当前 %d", l.DiskMB))
	}
	if (l.IODevice == "") != (l.IOMaxBytesPerSec == 0) {
		problems = append(problems, "io 限速配置错误：IODevice 与 IOMaxBytesPerSec 必须同时设置")
	}
	if l.IODevice != "" {
		if !validIODevice(l.IODevice) {
			problems = append(problems, fmt.Sprintf("io 设备格式错误：应为 major:minor（如 8:0），当前 %q", l.IODevice))
		}
		if l.IOMaxBytesPerSec < 0 {
			problems = append(problems, fmt.Sprintf("io 限速必须大于 0，当前 %d", l.IOMaxBytesPerSec))
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("%s", strings.Join(problems, "；"))
}

func validIODevice(s string) bool {
	parts := strings.Split(s, ":")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return false
	}
	for _, p := range parts {
		for _, r := range p {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

// RuntimeConfig 是用户隔离运行时的配置（规格第 15.1 节 runtime.* 与第 20.2.2/20.2.6 节）。
type RuntimeConfig struct {
	Enabled       bool         `json:"enabled"`
	RootfsDir     string       `json:"rootfsDir"`     // 只读基础镜像根目录（其下按 base_image_sha256 分目录）
	UsersDir      string       `json:"usersDir"`      // 用户级 workspace 与会话级 upper 的根目录
	UIDRange      string       `json:"uidRange"`      // host_uid 分配区间，形如 "100000-165535"
	CgroupRoot    string       `json:"cgroupRoot"`    // cgroup v2 父目录
	StagingDir    string       `json:"stagingDir"`    // 父进程暂存 proc/sysfs 可见性挂载点（必须在 UsersDir 下）
	DisableCgroup bool         `json:"disableCgroup"` // 仅用于无 cgroup 委派的环境/测试降级；生产不应开启
	Egress        EgressConfig `json:"egress"`
	Limits        Limits       `json:"limits"`
	DiskMode      string       `json:"diskMode"` // 磁盘配额模式 auto|image|measure（ADR-269）；空 = measure（保持旧行为，配置层默认 auto）
}

// DefaultRuntimeConfig 返回默认运行时配置（尚未 Normalize）。
func DefaultRuntimeConfig() RuntimeConfig {
	return RuntimeConfig{
		RootfsDir:  DefaultRootfsDir,
		UsersDir:   DefaultUsersDir,
		UIDRange:   DefaultUIDRange,
		CgroupRoot: DefaultCgroupRoot,
		Egress: EgressConfig{
			Mode:          "proxy",
			FlushInterval: DefaultFlushInterval,
			RetentionDays: DefaultRetentionDays,
		},
		Limits: DefaultLimits(),
	}
}

// Normalize 回填默认值（不修改接收者）。
func (c RuntimeConfig) Normalize() RuntimeConfig {
	def := DefaultRuntimeConfig()
	if c.RootfsDir == "" {
		c.RootfsDir = def.RootfsDir
	}
	if c.UsersDir == "" {
		c.UsersDir = def.UsersDir
	}
	if c.UIDRange == "" {
		c.UIDRange = def.UIDRange
	}
	if c.CgroupRoot == "" {
		c.CgroupRoot = def.CgroupRoot
	}
	if c.StagingDir == "" {
		c.StagingDir = filepath.Join(c.UsersDir, StagingDirName)
	}
	if c.Egress.Mode == "" {
		c.Egress.Mode = def.Egress.Mode
	}
	if c.Egress.FlushInterval == 0 {
		c.Egress.FlushInterval = def.Egress.FlushInterval
	}
	if c.Egress.RetentionDays == 0 {
		c.Egress.RetentionDays = def.Egress.RetentionDays
	}
	c.Limits = c.Limits.Normalize(def.Limits)
	return c
}

// UIDBounds 解析并返回运行时 uid/gid 区间。
func (c RuntimeConfig) UIDBounds() (UIDBounds, error) {
	return ParseUIDBounds(c.UIDRange)
}

// Validate 校验配置（调用前应先 Normalize）。返回全部问题的汇总错误。
func (c RuntimeConfig) Validate() error {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if !isAbsClean(c.RootfsDir) {
		add("runtime.rootfs 目录必须为绝对路径且规范化，当前 %q", c.RootfsDir)
	}
	if !isAbsClean(c.UsersDir) {
		add("runtime.users 目录必须为绝对路径且规范化，当前 %q", c.UsersDir)
	}
	if c.RootfsDir != "" && c.UsersDir != "" && filepath.Clean(c.RootfsDir) == filepath.Clean(c.UsersDir) {
		add("runtime.rootfs 与 runtime.users 不能相同（%q）", c.UsersDir)
	}
	if _, err := c.UIDBounds(); err != nil {
		add("runtime.uid_range 非法：%v", err)
	}
	if err := validateDiskMode(c.DiskMode); err != nil {
		add("%v", err)
	}
	if err := c.Limits.Validate(); err != nil {
		add("%v", err)
	}
	switch c.Egress.Mode {
	case "proxy":
	case "":
		add("runtime.egress.mode 不能为空（唯一取值 proxy）")
	default:
		add("runtime.egress.mode 非法：%q（唯一取值 proxy）", c.Egress.Mode)
	}
	if c.Egress.FlushInterval <= 0 {
		add("runtime.egress.flush_interval 必须大于 0，当前 %s", c.Egress.FlushInterval)
	}
	if c.Egress.RetentionDays <= 0 {
		add("runtime.egress.retention_days 必须大于 0，当前 %d", c.Egress.RetentionDays)
	}
	if !isAbsClean(c.StagingDir) {
		add("runtime.staging 目录必须为绝对路径且规范化（默认 <users>/.staging），当前 %q", c.StagingDir)
	} else {
		rel, err := filepath.Rel(c.UsersDir, c.StagingDir)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			add("runtime.staging 目录必须位于 runtime.users 之下，当前 %q", c.StagingDir)
		}
		if withinDir(c.RootfsDir, c.StagingDir) {
			add("runtime.staging 目录不能位于 runtime.rootfs 之内，当前 %q", c.StagingDir)
		}
	}
	if c.CgroupRoot == "" {
		if !c.DisableCgroup {
			add("runtime.cgroup 目录不能为空（如 /sys/fs/cgroup/zeokeel）；仅 DisableCgroup 时可省略")
		}
	} else if !isAbsClean(c.CgroupRoot) {
		add("runtime.cgroup 目录必须为绝对路径且规范化，当前 %q", c.CgroupRoot)
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("runtime 配置无效：%s", strings.Join(problems, "；"))
}

func isAbsClean(p string) bool {
	if p == "" || strings.ContainsRune(p, 0) || !filepath.IsAbs(p) {
		return false
	}
	return filepath.Clean(p) == p
}

// withinDir 判断 p 是否位于 dir 之内（或等于 dir）。
func withinDir(dir, p string) bool {
	if dir == "" || p == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(p))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// UIDBounds 是 host_uid/host_gid 的闭区间。
type UIDBounds struct {
	Min uint32 `json:"min"`
	Max uint32 `json:"max"`
}

// DefaultUIDBounds 返回默认区间（DefaultUIDRange）。
func DefaultUIDBounds() UIDBounds {
	b, _ := ParseUIDBounds(DefaultUIDRange)
	return b
}

// Contains 判断 id 是否在区间内。
func (b UIDBounds) Contains(id uint32) bool { return id >= b.Min && id <= b.Max }

// Len 返回区间内可用 uid 数量。
func (b UIDBounds) Len() int {
	if b.Max < b.Min {
		return 0
	}
	return int(uint64(b.Max) - uint64(b.Min) + 1)
}

// ParseUIDBounds 解析 "起始-结束" 形式的 uid 区间（如 "100000-165535"）。
// 只接受十进制非负整数，且起点必须 ≥ 1（0 为宿主 root，禁止映射），终点 ≤ MaxHostUID（host_uid 存在 integer 列中）。
func ParseUIDBounds(s string) (UIDBounds, error) {
	raw := strings.TrimSpace(s)
	parts := strings.Split(raw, "-")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return UIDBounds{}, fmt.Errorf("uid_range 格式无效：%q（应为 起始-结束，如 100000-165535）", s)
	}
	for _, p := range parts {
		for _, r := range p {
			if r < '0' || r > '9' {
				return UIDBounds{}, fmt.Errorf("uid_range 格式无效：%q（只接受十进制数字）", s)
			}
		}
	}
	min, err := strconv.ParseUint(parts[0], 10, 64)
	if err != nil {
		return UIDBounds{}, fmt.Errorf("uid_range 起点无效：%q", s)
	}
	max, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil {
		return UIDBounds{}, fmt.Errorf("uid_range 终点无效：%q", s)
	}
	if min == 0 {
		return UIDBounds{}, fmt.Errorf("uid_range 不能包含 0（宿主 root 不可映射）：%q", s)
	}
	if max > MaxHostUID {
		return UIDBounds{}, fmt.Errorf("uid_range 终点超过可用 uid 上限 %d：%q", MaxHostUID, s)
	}
	if min > MaxHostUID {
		return UIDBounds{}, fmt.Errorf("uid_range 起点超过可用 uid 上限 %d：%q", MaxHostUID, s)
	}
	if min > max {
		return UIDBounds{}, fmt.Errorf("uid_range 起点大于终点：%q", s)
	}
	return UIDBounds{Min: uint32(min), Max: uint32(max)}, nil
}

// UIDPair 是一次运行时映射使用的宿主非特权 uid/gid。
type UIDPair struct {
	UID uint32 `json:"uid"`
	GID uint32 `json:"gid"`
}

// ValidateUIDPair 校验 host_uid/host_gid 均落在允许区间内（20.2.2：映射到配置区间内的宿主非特权 uid）。
func ValidateUIDPair(b UIDBounds, p UIDPair) error {
	if !b.Contains(p.UID) {
		return fmt.Errorf("%w：host_uid %d 不在允许区间 %d-%d 内", ErrUIDInvalid, p.UID, b.Min, b.Max)
	}
	if !b.Contains(p.GID) {
		return fmt.Errorf("%w：host_gid %d 不在允许区间 %d-%d 内", ErrUIDInvalid, p.GID, b.Min, b.Max)
	}
	return nil
}
