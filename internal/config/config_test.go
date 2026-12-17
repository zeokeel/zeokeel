package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// minimalEnv 是通过校验所需的最少配置（必填项）。
func minimalEnv() []string {
	return []string{
		"ZEOKEEL_SERVER__PUBLIC_URL=https://zeokeel.example.com",
		"ZEOKEEL_DATABASE__URL=postgres://zeokeel_runtime@db:5432/zeokeel",
		"ZEOKEEL_DATABASE__MIGRATOR_URL=postgres://zeokeel_migrator@db:5432/zeokeel",
		"ZEOKEEL_SECURITY__KEK_FILE=/run/secrets/kek",
	}
}

func writeFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "zeokeel.yaml")
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	return p
}

func TestLoad_Defaults(t *testing.T) {
	c, err := Load(Options{Environ: minimalEnv(), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)

	assert.Equal(t, ":8080", c.Server.Listen)
	assert.Equal(t, []string{RoleAPI, RoleWorker}, c.Server.Roles)
	assert.Empty(t, c.Server.TrustedProxies)
	assert.Empty(t, c.Server.AllowedOrigins)
	assert.Equal(t, 30*time.Second, c.Server.ShutdownTimeout)
	assert.Equal(t, "Asia/Shanghai", c.Server.Timezone)

	assert.Equal(t, 0, c.Database.Pool.RuntimeMax)
	assert.Equal(t, 8, c.Database.Pool.WorkerMax)
	assert.Equal(t, 4, c.Database.Pool.MigratorMax)

	assert.Equal(t, 8*time.Hour, c.Security.SessionIdleTimeout)
	assert.Equal(t, 168*time.Hour, c.Security.SessionAbsoluteTimeout)
	assert.Equal(t, 5*time.Minute, c.Security.ReauthWindow)
	assert.Empty(t, c.Security.OutboundAllowlist)
	assert.Equal(t, 30*time.Second, c.Security.OutboundMaxStreamTimeout)

	assert.Equal(t, Concurrency{Default: 8, Outbox: 8, Workflow: 8, Webhook: 4, Backfill: 1, Import: 2, Maintenance: 1}, c.Worker.Concurrency)
	assert.True(t, c.History.MaskSensitive)

	assert.Equal(t, "local", c.Files.Backend)
	assert.Equal(t, "", c.Files.PublicURL)
	assert.Equal(t, "/var/lib/zeokeel/files", c.Files.Local.Dir)
	assert.Equal(t, "zeokeel", c.Files.S3.Prefix)
	assert.False(t, c.Files.S3.ForcePathStyle)
	assert.Equal(t, ByteSize(100<<20), c.Files.MaxSize)
	assert.Len(t, c.Files.MimeAllowlist, 11)
	assert.Contains(t, c.Files.MimeAllowlist, "application/pdf")

	assert.Equal(t, int64(100000), c.Migration.SmallTableRows)
	assert.Equal(t, ByteSize(100_000_000), c.Migration.SmallTableBytes)
	assert.Equal(t, 500, c.Migration.BackfillBatch)
	assert.Equal(t, 50*time.Millisecond, c.Migration.BackfillSleep)

	assert.Equal(t, 587, c.Mail.SMTPPort)
	assert.Equal(t, "ZeoKeel <noreply@example.com>", c.Mail.From)
	assert.Equal(t, "starttls", c.Mail.TLS)

	assert.Equal(t, "info", c.Observability.LogLevel)
	assert.Equal(t, "json", c.Observability.LogFormat)
	assert.Equal(t, "", c.Observability.MetricsListen)
	assert.Equal(t, "", c.Observability.OTLPEndpoint)
	assert.InDelta(t, 0.05, c.Observability.TraceSampleRatio, 1e-9)

	assert.False(t, c.Assistant.Enabled)
	assert.False(t, c.Search.Embedding.Enabled(), "未配置嵌入接口时语义检索关闭")
}

func TestLoad_FullFile(t *testing.T) {
	p := writeFile(t, `
server:
  listen: "127.0.0.1:9000"
  public_url: "https://zeokeel.example.com"
  roles: [api]
  trusted_proxies: ["10.0.0.0/8", "192.168.1.1"]
  allowed_origins: ["https://claude.ai"]
  shutdown_timeout: 45s
  timezone: "UTC"
database:
  url: "postgres://zeokeel_runtime@db:5432/zeokeel?sslmode=verify-full"
  runtime_password_file: /run/secrets/runtime_pw
  migrator_url: "postgres://zeokeel_migrator@db:5432/zeokeel?sslmode=verify-full"
  migrator_password_file: /run/secrets/migrator_pw
  pool: {runtime_max: 20, worker_max: 6, migrator_max: 2}
security:
  kek_files:
    - {version: 2, file: /run/secrets/kek_v2}
    - {version: 1, file: /run/secrets/kek_v1}
  session_idle_timeout: 1h
  session_absolute_timeout: 24h
  reauth_window: 10m
  outbound_allowlist: ["10.1.2.0/24", "erp.corp.local"]
  outbound_max_stream_timeout: 10m
worker:
  concurrency: {default: 1, outbox: 2, workflow: 3, webhook: 4, backfill: 5, import: 6, maintenance: 7}
history:
  mask_sensitive: false
files:
  backend: s3
  public_url: "https://files.example.com"
  s3:
    endpoint: "https://s3.local"
    region: "cn-north-1"
    bucket: "b"
    prefix: "p"
    access_key_id_file: /run/secrets/ak
    secret_access_key_file: /run/secrets/sk
    force_path_style: true
  max_size: 10MiB
  mime_allowlist: [image/png]
migration:
  small_table_rows: 10
  small_table_bytes: 1KB
  backfill_batch: 100
  backfill_sleep: 0s
mail:
  smtp_host: smtp.example.com
  smtp_port: 465
  username: u
  password_file: /run/secrets/mail
  from: "x@example.com"
  tls: tls
observability:
  log_level: debug
  log_format: text
  metrics_listen: ":9090"
  otlp_endpoint: "http://otel:4318"
  trace_sample_ratio: 1
assistant:
  enabled: true
search:
  embedding:
    base_url: "https://llm.example.com/v1"
    model: "bge-m3"
    api_key_file: /run/secrets/embed_key
    dimensions: 1024
`)
	c, err := Load(Options{File: p})
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:9000", c.Server.Listen)
	assert.Equal(t, []string{RoleAPI}, c.Server.Roles)
	assert.Equal(t, []string{"10.0.0.0/8", "192.168.1.1"}, c.Server.TrustedProxies)
	assert.Equal(t, 45*time.Second, c.Server.ShutdownTimeout)
	assert.Equal(t, 20, c.Database.Pool.RuntimeMax)
	assert.Equal(t, []KEKFile{{Version: 2, File: "/run/secrets/kek_v2"}, {Version: 1, File: "/run/secrets/kek_v1"}}, c.Security.KEKFiles)
	assert.Equal(t, []string{"10.1.2.0/24", "erp.corp.local"}, c.Security.OutboundAllowlist)
	assert.Equal(t, 10*time.Minute, c.Security.OutboundMaxStreamTimeout)
	assert.Equal(t, Concurrency{1, 2, 3, 4, 5, 6, 7}, c.Worker.Concurrency)
	assert.False(t, c.History.MaskSensitive)
	assert.Equal(t, "s3", c.Files.Backend)
	assert.True(t, c.Files.S3.ForcePathStyle)
	assert.Equal(t, "/run/secrets/sk", c.Files.S3.SecretAccessKeyFile)
	assert.Equal(t, ByteSize(10<<20), c.Files.MaxSize)
	assert.Equal(t, ByteSize(1000), c.Migration.SmallTableBytes)
	assert.Equal(t, time.Duration(0), c.Migration.BackfillSleep)
	assert.Equal(t, 465, c.Mail.SMTPPort)
	assert.Equal(t, "text", c.Observability.LogFormat)
	assert.InDelta(t, 1.0, c.Observability.TraceSampleRatio, 1e-9)
	assert.True(t, c.Assistant.Enabled)
	assert.Equal(t, Embedding{BaseURL: "https://llm.example.com/v1", Model: "bge-m3", APIKeyFile: "/run/secrets/embed_key", Dimensions: 1024}, c.Search.Embedding)
	assert.True(t, c.Search.Embedding.Enabled())
}

func TestLoad_Precedence(t *testing.T) {
	p := writeFile(t, "server:\n  listen: \":9000\"\n  shutdown_timeout: 10s\n")
	env := append(minimalEnv(), "ZEOKEEL_SERVER__LISTEN=:9100", "ZEOKEEL_SERVER__TIMEZONE=UTC")
	c, err := Load(Options{File: p, Environ: env, Overrides: map[string]any{"server.timezone": "Asia/Tokyo"}})
	require.NoError(t, err)
	assert.Equal(t, ":9100", c.Server.Listen, "环境变量覆盖配置文件")
	assert.Equal(t, 10*time.Second, c.Server.ShutdownTimeout, "配置文件覆盖默认值")
	assert.Equal(t, "Asia/Tokyo", c.Server.Timezone, "命令行参数覆盖环境变量")
}

func TestLoad_EnvTypes(t *testing.T) {
	env := append(minimalEnv(),
		"ZEOKEEL_SERVER__ROLES=worker",
		"ZEOKEEL_SERVER__TRUSTED_PROXIES=10.0.0.0/8, 172.16.0.0/12",
		"ZEOKEEL_WORKER__CONCURRENCY__WEBHOOK=2",
		"ZEOKEEL_HISTORY__MASK_SENSITIVE=false",
		"ZEOKEEL_MIGRATION__BACKFILL_SLEEP=100ms",
		"ZEOKEEL_FILES__MAX_SIZE=10MiB",
		"ZEOKEEL_OBSERVABILITY__TRACE_SAMPLE_RATIO=0.5",
		"OTHER_VAR=ignored",
	)
	c, err := Load(Options{Environ: env, DefaultPath: "/nonexistent/zeokeel.yaml"})
	require.NoError(t, err)
	assert.Equal(t, []string{RoleWorker}, c.Server.Roles)
	assert.Equal(t, []string{"10.0.0.0/8", "172.16.0.0/12"}, c.Server.TrustedProxies)
	assert.Equal(t, 2, c.Worker.Concurrency.Webhook)
	assert.False(t, c.History.MaskSensitive)
	assert.Equal(t, 100*time.Millisecond, c.Migration.BackfillSleep)
	assert.Equal(t, ByteSize(10<<20), c.Files.MaxSize)
	assert.InDelta(t, 0.5, c.Observability.TraceSampleRatio, 1e-9)
}

func TestLoad_DefaultPathUsedWhenPresent(t *testing.T) {
	p := writeFile(t, "server:\n  listen: \":7000\"\n")
	c, err := Load(Options{DefaultPath: p, Environ: minimalEnv()})
	require.NoError(t, err)
	assert.Equal(t, ":7000", c.Server.Listen)
}

func TestLoad_ExplicitFileMissing(t *testing.T) {
	_, err := Load(Options{File: "/nonexistent/zeokeel.yaml", Environ: minimalEnv()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "读取配置文件")
}

func TestLoad_BadYAML(t *testing.T) {
	p := writeFile(t, "server: [\n")
	_, err := Load(Options{File: p, Environ: minimalEnv()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "解析配置文件")
}

func TestLoad_UnknownKeysAndTypeErrorsAllReported(t *testing.T) {
	p := writeFile(t, `
server:
  listn: ":1"
  shutdown_timeout: abc
worker:
  concurrency:
    default: many
`)
	env := append(minimalEnv(), "ZEOKEEL_FOO__BAR=1")
	_, err := Load(Options{File: p, Environ: env})
	var ve *ValidationError
	require.ErrorAs(t, err, &ve)
	msg := err.Error()
	assert.Contains(t, msg, "未知配置项 server.listn")
	assert.Contains(t, msg, "未知配置项 foo.bar")
	assert.Contains(t, msg, "server.shutdown_timeout")
	assert.Contains(t, msg, "worker.concurrency.default")
	assert.GreaterOrEqual(t, len(ve.Problems), 4)
}

func TestValidate(t *testing.T) {
	base := func() *Config {
		c, err := Load(Options{Environ: minimalEnv(), DefaultPath: "/nonexistent"})
		require.NoError(t, err)
		return c
	}
	cases := []struct {
		name string
		mut  func(c *Config)
		want string
	}{
		{"listen 空", func(c *Config) { c.Server.Listen = "" }, "server.listen"},
		{"listen 格式", func(c *Config) { c.Server.Listen = "8080" }, "server.listen"},
		{"public_url 必填", func(c *Config) { c.Server.PublicURL = "" }, "server.public_url 必须配置"},
		{"public_url 协议", func(c *Config) { c.Server.PublicURL = "ftp://x" }, "server.public_url"},
		{"public_url 查询串", func(c *Config) { c.Server.PublicURL = "https://x?a=1" }, "server.public_url"},
		{"public_url IPv4", func(c *Config) { c.Server.PublicURL = "http://127.0.0.1:8080" }, "server.public_url 的主机必须是域名"},
		{"public_url IPv6", func(c *Config) { c.Server.PublicURL = "http://[::1]:8080" }, "server.public_url 的主机必须是域名"},
		{"roles 空", func(c *Config) { c.Server.Roles = nil }, "server.roles"},
		{"roles 非法", func(c *Config) { c.Server.Roles = []string{"api", "web"} }, "server.roles"},
		{"roles 重复", func(c *Config) { c.Server.Roles = []string{"api", "api"} }, "server.roles"},
		{"trusted_proxies", func(c *Config) { c.Server.TrustedProxies = []string{"10.0.0.0/33"} }, "server.trusted_proxies"},
		{"allowed_origins", func(c *Config) { c.Server.AllowedOrigins = []string{"https://a.com/path"} }, "server.allowed_origins"},
		{"shutdown_timeout", func(c *Config) { c.Server.ShutdownTimeout = 0 }, "server.shutdown_timeout"},
		{"timezone", func(c *Config) { c.Server.Timezone = "Mars/Base" }, "server.timezone"},
		{"database.url 必填", func(c *Config) { c.Database.URL = "" }, "database.url 必须配置"},
		{"database.url 协议", func(c *Config) { c.Database.URL = "mysql://x" }, "database.url"},
		{"migrator_url 必填", func(c *Config) { c.Database.MigratorURL = "" }, "database.migrator_url 必须配置"},
		{"pool runtime", func(c *Config) { c.Database.Pool.RuntimeMax = -1 }, "database.pool.runtime_max"},
		{"pool worker", func(c *Config) { c.Database.Pool.WorkerMax = 0 }, "database.pool.worker_max"},
		{"pool migrator", func(c *Config) { c.Database.Pool.MigratorMax = 0 }, "database.pool.migrator_max"},
		{"kek 缺失", func(c *Config) { c.Security.KEKFile = "" }, "security.kek_file"},
		{"kek 二选一", func(c *Config) { c.Security.KEKFiles = []KEKFile{{1, "/a"}} }, "二选一"},
		{"kek_files 版本", func(c *Config) {
			c.Security.KEKFile = ""
			c.Security.KEKFiles = []KEKFile{{0, "/a"}}
		}, "security.kek_files[0].version"},
		{"kek_files 重复", func(c *Config) {
			c.Security.KEKFile = ""
			c.Security.KEKFiles = []KEKFile{{1, "/a"}, {1, "/b"}}
		}, "重复"},
		{"kek_files 文件", func(c *Config) {
			c.Security.KEKFile = ""
			c.Security.KEKFiles = []KEKFile{{1, ""}}
		}, "security.kek_files[0].file"},
		{"会话超时", func(c *Config) { c.Security.SessionIdleTimeout = 0 }, "security.session_idle_timeout"},
		{"会话超时关系", func(c *Config) { c.Security.SessionIdleTimeout = 200 * time.Hour }, "不能大于"},
		{"absolute", func(c *Config) { c.Security.SessionAbsoluteTimeout = -1 }, "security.session_absolute_timeout"},
		{"reauth", func(c *Config) { c.Security.ReauthWindow = 0 }, "security.reauth_window"},
		{"stream 超时上限", func(c *Config) { c.Security.OutboundMaxStreamTimeout = 31 * time.Minute }, "security.outbound_max_stream_timeout"},
		{"stream 超时负数", func(c *Config) { c.Security.OutboundMaxStreamTimeout = -1 }, "security.outbound_max_stream_timeout"},
		{"并发", func(c *Config) { c.Worker.Concurrency.Webhook = -1 }, "worker.concurrency.webhook"},
		{"backend", func(c *Config) { c.Files.Backend = "ftp" }, "files.backend"},
		{"local.dir", func(c *Config) { c.Files.Local.Dir = "" }, "files.local.dir"},
		{"s3 bucket", func(c *Config) { c.Files.Backend = "s3" }, "files.s3.bucket"},
		{"files.public_url", func(c *Config) { c.Files.PublicURL = "files.example.com" }, "files.public_url"},
		{"files.public_url 同主机", func(c *Config) { c.Files.PublicURL = "https://zeokeel.example.com" }, "files.public_url"},
		{"max_size", func(c *Config) { c.Files.MaxSize = 0 }, "files.max_size"},
		{"mime", func(c *Config) { c.Files.MimeAllowlist = []string{"pdf"} }, "files.mime_allowlist"},
		{"small_table_rows", func(c *Config) { c.Migration.SmallTableRows = 0 }, "migration.small_table_rows"},
		{"small_table_bytes", func(c *Config) { c.Migration.SmallTableBytes = 0 }, "migration.small_table_bytes"},
		{"backfill_batch", func(c *Config) { c.Migration.BackfillBatch = 0 }, "migration.backfill_batch"},
		{"backfill_sleep", func(c *Config) { c.Migration.BackfillSleep = -1 }, "migration.backfill_sleep"},
		{"smtp_port", func(c *Config) { c.Mail.SMTPPort = 70000 }, "mail.smtp_port"},
		{"mail tls", func(c *Config) { c.Mail.TLS = "ssl" }, "mail.tls"},
		{"mail from", func(c *Config) {
			c.Mail.SMTPHost = "smtp"
			c.Mail.From = "not an address"
		}, "mail.from"},
		{"log_level", func(c *Config) { c.Observability.LogLevel = "trace" }, "observability.log_level"},
		{"log_format", func(c *Config) { c.Observability.LogFormat = "xml" }, "observability.log_format"},
		{"metrics_listen", func(c *Config) { c.Observability.MetricsListen = "9090" }, "observability.metrics_listen"},
		{"otlp", func(c *Config) { c.Observability.OTLPEndpoint = "otel:4318" }, "observability.otlp_endpoint"},
		{"ratio", func(c *Config) { c.Observability.TraceSampleRatio = 1.5 }, "observability.trace_sample_ratio"},
		{"embedding base_url", func(c *Config) { c.Search.Embedding = Embedding{BaseURL: "llm/v1", Model: "m", Dimensions: 8} }, "search.embedding.base_url"},
		{"embedding model", func(c *Config) { c.Search.Embedding = Embedding{BaseURL: "https://llm/v1", Dimensions: 8} }, "search.embedding.model"},
		{"embedding dimensions", func(c *Config) { c.Search.Embedding = Embedding{BaseURL: "https://llm/v1", Model: "m"} }, "search.embedding.dimensions"},
		{"embedding dimensions 上限", func(c *Config) {
			c.Search.Embedding = Embedding{BaseURL: "https://llm/v1", Model: "m", Dimensions: 2001}
		}, "search.embedding.dimensions"},
		{"embedding 缺 base_url", func(c *Config) { c.Search.Embedding = Embedding{Model: "m", Dimensions: 8} }, "search.embedding.base_url"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := base()
			require.NoError(t, c.Validate())
			tc.mut(c)
			err := c.Validate()
			require.Error(t, err)
			var ve *ValidationError
			require.True(t, errors.As(err, &ve))
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestValidate_ReportsAllProblems(t *testing.T) {
	_, err := Load(Options{DefaultPath: "/nonexistent"})
	var ve *ValidationError
	require.ErrorAs(t, err, &ve)
	// public_url、database.url、database.migrator_url、kek 四个必填项全部列出。
	assert.Len(t, ve.Problems, 4)
	assert.True(t, strings.HasPrefix(err.Error(), "配置校验失败"))
}

func TestValidate_AcceptsValidVariants(t *testing.T) {
	c, err := Load(Options{Environ: minimalEnv(), DefaultPath: "/nonexistent"})
	require.NoError(t, err)
	c.Server.PublicURL = "http://localhost:8080"
	c.Server.TrustedProxies = []string{"10.0.0.0/8", "::1", "fd00::/8"}
	c.Server.AllowedOrigins = []string{"https://claude.ai", "http://localhost:3000"}
	// security.outbound_allowlist 已废弃（ADR-027）：任何取值都不报错。
	c.Security.OutboundAllowlist = []string{"10.1.2.0/24", "erp.corp.local", "192.168.1.5", "localhost", "*.corp.local", ""}
	c.Files.Backend = "s3"
	c.Files.S3.Bucket = "b"
	c.Files.Local.Dir = ""
	c.Files.PublicURL = "https://files.example.com"
	c.Mail.SMTPHost = "smtp.example.com"
	c.Mail.TLS = "none"
	c.Observability.OTLPEndpoint = "https://otel.example.com:4318"
	c.Observability.MetricsListen = "127.0.0.1:9090"
	c.Worker.Concurrency.Backfill = 0
	require.NoError(t, c.Validate())
}

func TestHasRole(t *testing.T) {
	c := &Config{Server: Server{Roles: []string{RoleWorker}}}
	assert.True(t, c.HasRole(RoleWorker))
	assert.False(t, c.HasRole(RoleAPI))
}

func TestPool_EffectiveRuntimeMax(t *testing.T) {
	assert.Equal(t, 8, Pool{}.EffectiveRuntimeMax(1))
	assert.Equal(t, 16, Pool{}.EffectiveRuntimeMax(4))
	assert.Equal(t, 5, Pool{RuntimeMax: 5}.EffectiveRuntimeMax(16))
}

func TestSecurity_KEKVersions(t *testing.T) {
	s := Security{KEKFile: "/k"}
	assert.Equal(t, []KEKFile{{Version: 1, File: "/k"}}, s.KEKVersions())
	s = Security{KEKFiles: []KEKFile{{2, "/b"}, {1, "/a"}, {3, "/c"}}}
	assert.Equal(t, []KEKFile{{1, "/a"}, {2, "/b"}, {3, "/c"}}, s.KEKVersions())
	s = Security{}
	assert.Empty(t, s.KEKVersions())
}

func TestReadSecretFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "pw")
	require.NoError(t, os.WriteFile(p, []byte("s3cret\n"), 0o600))
	v, err := ReadSecretFile(p)
	require.NoError(t, err)
	assert.Equal(t, "s3cret", v)

	v, err = ReadSecretFile("")
	require.NoError(t, err)
	assert.Equal(t, "", v)

	_, err = ReadSecretFile(filepath.Join(t.TempDir(), "none"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "读取密钥文件")
}

func TestRedacted_HidesSecrets(t *testing.T) {
	env := []string{
		"ZEOKEEL_SERVER__PUBLIC_URL=https://zeokeel.example.com",
		"ZEOKEEL_DATABASE__URL=postgres://zeokeel_runtime:topsecret@db:5432/zeokeel",
		"ZEOKEEL_DATABASE__MIGRATOR_URL=postgres://zeokeel_migrator@db:5432/zeokeel",
		"ZEOKEEL_DATABASE__RUNTIME_PASSWORD_FILE=/run/secrets/runtime_pw",
		"ZEOKEEL_SECURITY__KEK_FILE=/run/secrets/kek",
		"ZEOKEEL_MAIL__PASSWORD_FILE=/run/secrets/mailpw",
		"ZEOKEEL_FILES__S3__SECRET_ACCESS_KEY_FILE=/run/secrets/sk",
		"ZEOKEEL_SEARCH__EMBEDDING__API_KEY_FILE=/run/secrets/embed",
		"ZEOKEEL_SEARCH__EMBEDDING__BASE_URL=https://llm.example.com/v1",
		"ZEOKEEL_SEARCH__EMBEDDING__MODEL=bge-m3",
		"ZEOKEEL_SEARCH__EMBEDDING__DIMENSIONS=1024",
	}
	c, err := Load(Options{Environ: env, DefaultPath: "/nonexistent"})
	require.NoError(t, err)
	c.Security.KEKFiles = []KEKFile{{2, "/run/secrets/kek_v2"}}
	s := c.String()
	for _, secret := range []string{"topsecret", "/run/secrets/runtime_pw", "/run/secrets/kek", "/run/secrets/mailpw", "/run/secrets/sk", "kek_v2", "/run/secrets/embed"} {
		assert.NotContains(t, s, secret)
	}
	assert.Contains(t, s, "zeokeel_runtime")
	assert.Contains(t, s, "https://zeokeel.example.com")
	assert.Contains(t, s, RedactedValue)

	r := c.Redacted()
	db := r["database"].(map[string]any)
	assert.Equal(t, RedactedValue, db["runtime_password_file"])
	assert.Equal(t, "", db["migrator_password_file"], "空值不需要遮盖")
	assert.NotContains(t, c.LogValue().String(), "topsecret")
}

func TestByteSize(t *testing.T) {
	ok := map[string]ByteSize{
		"1024": 1024, "1B": 1, "1KB": 1000, "1KiB": 1024, "100MB": 100_000_000,
		"100MiB": 100 << 20, "2GB": 2_000_000_000, "2GiB": 2 << 30, " 5 MiB ": 5 << 20, "1kb": 1000,
	}
	for in, want := range ok {
		got, err := ParseByteSize(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"", "MB", "-1MB", "1.5MB", "1XB", "99999999999999999999"} {
		_, err := ParseByteSize(in)
		assert.Error(t, err, in)
	}
	assert.Equal(t, "100MiB", ByteSize(100<<20).String())
	assert.Equal(t, "1000B", ByteSize(1000).String())
}

func TestDeprecations(t *testing.T) {
	c, err := Load(Options{Environ: minimalEnv(), DefaultPath: "/nonexistent"})
	require.NoError(t, err)
	assert.Empty(t, c.Deprecations(), "未配置已废弃项时没有提示")

	c.Security.OutboundAllowlist = []string{"10.1.2.0/24"}
	d := c.Deprecations()
	require.Len(t, d, 1)
	assert.Contains(t, d[0], "security.outbound_allowlist")
	assert.Contains(t, d[0], "已废弃")
}
