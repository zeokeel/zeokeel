package config

import (
	"slices"
	"time"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 进程角色（server.roles，第 3.4 节）。
const (
	RoleAPI    = "api"
	RoleWorker = "worker"
)

// DefaultPath 是未指定 --config 时读取的配置文件（存在时）。
var DefaultPath = brand.ConfigPath

// EnvPrefix 是环境变量前缀；键中的 "." 用 "__" 表示（例如 ZEOKEEL_DATABASE__URL）。
var EnvPrefix = brand.EnvPrefix

// Config 是全部配置项（第 15.1.2 节）。字段的 koanf 标签即配置键名。
type Config struct {
	Server        Server        `koanf:"server"`
	Database      Database      `koanf:"database"`
	Security      Security      `koanf:"security"`
	Worker        Worker        `koanf:"worker"`
	History       History       `koanf:"history"`
	Files         Files         `koanf:"files"`
	Migration     Migration     `koanf:"migration"`
	Mail          Mail          `koanf:"mail"`
	Observability Observability `koanf:"observability"`
	Assistant     Assistant     `koanf:"assistant"`
	Search        Search        `koanf:"search"`
	// Runtime 是用户隔离运行时（沙箱）配置（第 20.2 节、15.1.2）；规范键为顶层 runtime.*。
	Runtime RuntimeConfig `koanf:"runtime"`
	// Connectors 是连接器包目录（第 23.5.1.1 节，ADR-382）。
	Connectors Connectors `koanf:"connectors"`
	// Browser 是浏览器插件企业统一部署配置（第 21.10.1 节，ADR-475）。
	Browser Browser `koanf:"browser"`
}

// Browser 是 browser.* 配置。ExtensionKeyFile 是插件签名私钥（PEM，RSA ≥ 2048 位，不进仓库）：
// 配置后平台用它把内嵌插件打成 CRX3 签名包，经 /browser/ext/update.xml 供组策略强制安装；为空时不提供签名包。
type Browser struct {
	ExtensionKeyFile string `koanf:"extension_key_file" secret:"true"`
}

// Server 是 server.* 配置。
type Server struct {
	Listen          string        `koanf:"listen"`
	PublicURL       string        `koanf:"public_url"`
	Roles           []string      `koanf:"roles"`
	TrustedProxies  []string      `koanf:"trusted_proxies"`
	AllowedOrigins  []string      `koanf:"allowed_origins"`
	ShutdownTimeout time.Duration `koanf:"shutdown_timeout"`
	Timezone        string        `koanf:"timezone"`
}

// Database 是 database.* 配置。
type Database struct {
	URL                  string `koanf:"url"`
	RuntimePasswordFile  string `koanf:"runtime_password_file" secret:"true"`
	MigratorURL          string `koanf:"migrator_url"`
	MigratorPasswordFile string `koanf:"migrator_password_file" secret:"true"`
	Pool                 Pool   `koanf:"pool"`
}

// Pool 是各连接池的上限（第 4.3 节）。
type Pool struct {
	RuntimeMax  int `koanf:"runtime_max"`
	WorkerMax   int `koanf:"worker_max"`
	MigratorMax int `koanf:"migrator_max"`
}

// EffectiveRuntimeMax 返回 runtime 池的实际上限：0 表示 max(8, 4 × CPU)。
func (p Pool) EffectiveRuntimeMax(numCPU int) int {
	if p.RuntimeMax > 0 {
		return p.RuntimeMax
	}
	return max(8, 4*numCPU)
}

// Security 是 security.* 配置。
type Security struct {
	KEKFile                string        `koanf:"kek_file" secret:"true"`
	KEKFiles               []KEKFile     `koanf:"kek_files" secret:"true"`
	SessionIdleTimeout     time.Duration `koanf:"session_idle_timeout"`
	SessionAbsoluteTimeout time.Duration `koanf:"session_absolute_timeout"`
	ReauthWindow           time.Duration `koanf:"reauth_window"`
	// Deprecated: OutboundAllowlist（security.outbound_allowlist）已废弃（ADR-027）：出站请求不再限制内网地址，
	// 配置了也不报错，取值被忽略；启动时由 Deprecations 提示。
	OutboundAllowlist []string `koanf:"outbound_allowlist"`
	// OutboundMaxStreamTimeout 是出站流式请求（如助手的模型接口）总超时的上限（第 15.1.2、16.6 节），0–30m。
	// 未配置或为 0 时由 Load 自动取值：assistant.enabled 时 AssistantStreamTimeout，否则 DefaultStreamTimeout。
	OutboundMaxStreamTimeout time.Duration `koanf:"outbound_max_stream_timeout"`
	// Runtime 是 15.1.2 YAML 示例中嵌套在 security 下的兼容别名（security.runtime.*）；规范键为顶层 runtime.*。
	// 解析后由 resolveRuntimeAlias 合并进 Config.Runtime 并清空；默认零值。
	Runtime RuntimeConfig `koanf:"runtime"`
}

// KEKFile 是一个版本的 KEK 文件（第 4.4 节）。
type KEKFile struct {
	Version int    `koanf:"version"`
	File    string `koanf:"file"`
}

// KEKVersions 返回按版本号升序排列的 KEK 列表；kek_file 视为版本 1。
// 新建 DEK 使用最后一个（版本号最大）。
func (s Security) KEKVersions() []KEKFile {
	if s.KEKFile != "" {
		return []KEKFile{{Version: 1, File: s.KEKFile}}
	}
	out := slices.Clone(s.KEKFiles)
	slices.SortFunc(out, func(a, b KEKFile) int { return a.Version - b.Version })
	return out
}

// Worker 是 worker.* 配置。
type Worker struct {
	Concurrency Concurrency `koanf:"concurrency"`
}

// Concurrency 是每个队列每实例的并发数（第 11.1.2 节）。
type Concurrency struct {
	Default     int `koanf:"default"`
	Outbox      int `koanf:"outbox"`
	Workflow    int `koanf:"workflow"`
	Webhook     int `koanf:"webhook"`
	Backfill    int `koanf:"backfill"`
	Import      int `koanf:"import"`
	Maintenance int `koanf:"maintenance"`
}

// History 是 history.* 配置。
type History struct {
	MaskSensitive bool `koanf:"mask_sensitive"`
}

// Files 是 files.* 配置。
type Files struct {
	Backend       string   `koanf:"backend"`
	PublicURL     string   `koanf:"public_url"`
	Local         Local    `koanf:"local"`
	S3            S3       `koanf:"s3"`
	MaxSize       ByteSize `koanf:"max_size"`
	MimeAllowlist []string `koanf:"mime_allowlist"`
}

// Local 是本地附件存储配置。
type Local struct {
	Dir string `koanf:"dir"`
}

// S3 是 S3 兼容附件存储配置。
type S3 struct {
	Endpoint            string `koanf:"endpoint"`
	Region              string `koanf:"region"`
	Bucket              string `koanf:"bucket"`
	Prefix              string `koanf:"prefix"`
	AccessKeyIDFile     string `koanf:"access_key_id_file" secret:"true"`
	SecretAccessKeyFile string `koanf:"secret_access_key_file" secret:"true"`
	ForcePathStyle      bool   `koanf:"force_path_style"`
}

// Migration 是 migration.* 配置（第 6 章）。
type Migration struct {
	SmallTableRows  int64         `koanf:"small_table_rows"`
	SmallTableBytes ByteSize      `koanf:"small_table_bytes"`
	BackfillBatch   int           `koanf:"backfill_batch"`
	BackfillSleep   time.Duration `koanf:"backfill_sleep"`
}

// Mail 是 mail.* 配置。
type Mail struct {
	SMTPHost     string `koanf:"smtp_host"`
	SMTPPort     int    `koanf:"smtp_port"`
	Username     string `koanf:"username"`
	PasswordFile string `koanf:"password_file" secret:"true"`
	From         string `koanf:"from"`
	TLS          string `koanf:"tls"`
}

// Observability 是 observability.* 配置。
type Observability struct {
	LogLevel         string  `koanf:"log_level"`
	LogFormat        string  `koanf:"log_format"`
	MetricsListen    string  `koanf:"metrics_listen"`
	OTLPEndpoint     string  `koanf:"otlp_endpoint"`
	TraceSampleRatio float64 `koanf:"trace_sample_ratio"`
}

// Assistant 是 assistant.* 配置（模型参数在 platform.setting，第 14.2 节）。
type Assistant struct {
	Enabled bool `koanf:"enabled"`
}

// Search 是 search.* 配置。
type Search struct {
	Embedding Embedding `koanf:"embedding"`
}

// Embedding 是语义检索的嵌入接口（OpenAI 兼容，第 13.3 节）。base_url 为空时语义检索关闭。
type Embedding struct {
	BaseURL    string `koanf:"base_url"`
	Model      string `koanf:"model"`
	APIKeyFile string `koanf:"api_key_file" secret:"true"`
	Dimensions int    `koanf:"dimensions"` // 1–2000，须与向量表一致
}

// Enabled 报告是否配置了嵌入接口。
func (e Embedding) Enabled() bool { return e.BaseURL != "" }

// HasRole 判断本实例是否启用某个角色。
func (c *Config) HasRole(role string) bool { return slices.Contains(c.Server.Roles, role) }

// security.outbound_max_stream_timeout 的自动取值（第 15.1.2 节）。
const (
	DefaultStreamTimeout   = 30 * time.Second // 未启用助手：与非流式出站请求相同
	AssistantStreamTimeout = 10 * time.Minute // 启用助手：生成完整应用的一次模型调用通常需要数分钟
)

// resolveStreamTimeout 为未配置（0）的流式出站总超时填入自动取值。
func (c *Config) resolveStreamTimeout() {
	if c.Security.OutboundMaxStreamTimeout != 0 {
		return
	}
	c.Security.OutboundMaxStreamTimeout = DefaultStreamTimeout
	if c.Assistant.Enabled {
		c.Security.OutboundMaxStreamTimeout = AssistantStreamTimeout
	}
}

// Defaults 返回内置默认值（第 15.1.2 节）。必填项（public_url、数据库地址、KEK）没有默认值。
func Defaults() Config {
	return Config{
		Server: Server{
			Listen:          ":8080",
			Roles:           []string{RoleAPI, RoleWorker},
			TrustedProxies:  []string{},
			AllowedOrigins:  []string{},
			ShutdownTimeout: 30 * time.Second,
			Timezone:        "Asia/Shanghai",
		},
		Database: Database{Pool: Pool{RuntimeMax: 0, WorkerMax: 8, MigratorMax: 4}},
		Security: Security{
			SessionIdleTimeout:     8 * time.Hour,
			SessionAbsoluteTimeout: 168 * time.Hour,
			ReauthWindow:           5 * time.Minute,
			OutboundAllowlist:      []string{},
		},
		Worker: Worker{Concurrency: Concurrency{
			Default: 8, Outbox: 8, Workflow: 8, Webhook: 4, Backfill: 1, Import: 2, Maintenance: 1,
		}},
		History: History{MaskSensitive: true},
		Files: Files{
			Backend: "local",
			Local:   Local{Dir: brand.DataDir + "/files"},
			S3:      S3{Prefix: brand.ID},
			MaxSize: 100 * MiB,
			MimeAllowlist: []string{
				"image/png",
				"image/jpeg",
				"image/gif",
				"image/webp",
				"application/pdf",
				"text/plain",
				"text/csv",
				"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
				"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
				"application/vnd.openxmlformats-officedocument.presentationml.presentation",
				"application/zip",
			},
		},
		Migration: Migration{
			SmallTableRows:  100000,
			SmallTableBytes: 100 * MB,
			BackfillBatch:   500,
			BackfillSleep:   50 * time.Millisecond,
		},
		Mail: Mail{SMTPPort: 587, From: brand.MailFrom, TLS: "starttls"},
		Observability: Observability{
			LogLevel:         "info",
			LogFormat:        "json",
			TraceSampleRatio: 0.05,
		},
		Runtime:    DefaultRuntimeConfig(),
		Connectors: Connectors{Dir: DefaultConnectorsDir, Bundle: DefaultConnectorsBundle},
	}
}

// Deprecations 返回配置中仍出现的已废弃项的提示（中文），供启动时记录日志；没有时返回 nil。
func (c *Config) Deprecations() []string {
	var out []string
	if len(c.Security.OutboundAllowlist) > 0 {
		out = append(out, "security.outbound_allowlist 已废弃且不再生效：出站请求默认允许内网地址（第 16.6 节、ADR-027），可从配置文件中删除")
	}
	return out
}
