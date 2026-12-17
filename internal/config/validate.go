package config

import (
	"fmt"
	"net"
	"net/mail"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	hostnameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
	mimeRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9!#$&^_.+-]*/[a-z0-9][a-z0-9!#$&^_.+-]*$`)
)

// Validate 校验全部配置项，返回 *ValidationError 列出全部问题（第 15.1.2 节：任何错误都拒绝启动）。
func (c *Config) Validate() error {
	// runtime 别名归一化 + 默认值回填（必须在校验前；校验可被直接调用而不经 Load）。
	c.resolveRuntimeAlias()
	c.Runtime = c.Runtime.Normalize()
	v := &validator{}
	c.validateServer(v)
	c.validateDatabase(v)
	c.validateSecurity(v)
	c.validateWorker(v)
	c.validateFiles(v)
	c.validateMigration(v)
	c.validateMail(v)
	c.validateObservability(v)
	c.validateSearch(v)
	c.validateRuntime(v)
	c.validateConnectors(v)
	if len(v.problems) > 0 {
		return &ValidationError{Problems: v.problems}
	}
	return nil
}

type validator struct{ problems []string }

func (v *validator) add(format string, args ...any) {
	v.problems = append(v.problems, fmt.Sprintf(format, args...))
}

func (v *validator) positive(key string, d time.Duration) {
	if d <= 0 {
		v.add("%s 必须大于 0，当前为 %s", key, d)
	}
}

func (v *validator) listen(key, addr string, required bool) {
	if addr == "" {
		if required {
			v.add("%s 必须配置（示例：\":8080\"）", key)
		}
		return
	}
	if _, port, err := net.SplitHostPort(addr); err != nil || port == "" {
		v.add("%s 应为 \"主机:端口\" 形式（示例：\":8080\"），当前为 %q", key, addr)
	}
}

// httpURL 校验 http(s) 绝对地址：无查询串和片段。
func (v *validator) httpURL(key, raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		v.add("%s 应为 http:// 或 https:// 开头的绝对地址，当前为 %q", key, raw)
		return nil
	}
	if u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		v.add("%s 不能包含查询串、片段或用户信息，当前为 %q", key, raw)
		return nil
	}
	return u
}

func (c *Config) validateServer(v *validator) {
	s := c.Server
	v.listen("server.listen", s.Listen, true)
	if s.PublicURL == "" {
		v.add("server.public_url 必须配置（OAuth、MCP 资源标识、邮件链接都依赖它）")
	} else {
		if u := v.httpURL("server.public_url", s.PublicURL); u != nil {
			if _, err := netip.ParseAddr(u.Hostname()); err == nil {
				v.add("server.public_url 的主机必须是域名，不能是 IP 地址（WebAuthn 的 RP ID 只能是域名；本机测试请用 localhost），当前为 %q", s.PublicURL)
			}
		}
	}
	if len(s.Roles) == 0 {
		v.add("server.roles 至少包含 api 或 worker 之一")
	}
	seen := map[string]bool{}
	for _, r := range s.Roles {
		if r != RoleAPI && r != RoleWorker {
			v.add("server.roles 只能包含 api、worker，发现 %q", r)
		}
		if seen[r] {
			v.add("server.roles 中 %q 重复", r)
		}
		seen[r] = true
	}
	for i, p := range s.TrustedProxies {
		if !isCIDROrIP(p) {
			v.add("server.trusted_proxies[%d] 应为 CIDR 或 IP 地址，当前为 %q", i, p)
		}
	}
	for i, o := range s.AllowedOrigins {
		u, err := url.Parse(o)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			v.add("server.allowed_origins[%d] 应为 \"协议://主机[:端口]\" 形式的 Origin，当前为 %q", i, o)
		}
	}
	v.positive("server.shutdown_timeout", s.ShutdownTimeout)
	if s.Timezone == "" {
		v.add("server.timezone 必须配置（示例：Asia/Shanghai）")
	} else if _, err := time.LoadLocation(s.Timezone); err != nil {
		v.add("server.timezone 不是有效的时区名 %q", s.Timezone)
	}
}

func isCIDROrIP(s string) bool {
	if _, err := netip.ParsePrefix(s); err == nil {
		return true
	}
	_, err := netip.ParseAddr(s)
	return err == nil
}

func validPGURL(v *validator, key, raw string) {
	if raw == "" {
		v.add("%s 必须配置（示例：postgres://user@host:5432/zeokeel?sslmode=verify-full）", key)
		return
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		v.add("%s 应为 postgres:// 开头的连接地址", key)
	}
}

func (c *Config) validateDatabase(v *validator) {
	d := c.Database
	validPGURL(v, "database.url", d.URL)
	validPGURL(v, "database.migrator_url", d.MigratorURL)
	if d.Pool.RuntimeMax < 0 {
		v.add("database.pool.runtime_max 不能为负数（0 表示 max(8, 4 × CPU)）")
	}
	if d.Pool.WorkerMax < 1 {
		v.add("database.pool.worker_max 必须 ≥ 1")
	}
	if d.Pool.MigratorMax < 1 {
		v.add("database.pool.migrator_max 必须 ≥ 1")
	}
}

func (c *Config) validateSecurity(v *validator) {
	s := c.Security
	switch {
	case s.KEKFile == "" && len(s.KEKFiles) == 0:
		v.add("security.kek_file 或 security.kek_files 必须配置其一")
	case s.KEKFile != "" && len(s.KEKFiles) > 0:
		v.add("security.kek_file 与 security.kek_files 二选一，不能同时配置")
	}
	versions := map[int]bool{}
	for i, kf := range s.KEKFiles {
		if kf.Version < 1 {
			v.add("security.kek_files[%d].version 必须 ≥ 1", i)
		} else if versions[kf.Version] {
			v.add("security.kek_files[%d].version %d 重复", i, kf.Version)
		}
		versions[kf.Version] = true
		if kf.File == "" {
			v.add("security.kek_files[%d].file 必须配置", i)
		}
	}
	v.positive("security.session_idle_timeout", s.SessionIdleTimeout)
	v.positive("security.session_absolute_timeout", s.SessionAbsoluteTimeout)
	if s.SessionIdleTimeout > 0 && s.SessionAbsoluteTimeout > 0 && s.SessionIdleTimeout > s.SessionAbsoluteTimeout {
		v.add("security.session_idle_timeout 不能大于 security.session_absolute_timeout")
	}
	v.positive("security.reauth_window", s.ReauthWindow)
	if s.OutboundMaxStreamTimeout < 0 || s.OutboundMaxStreamTimeout > 30*time.Minute {
		v.add("security.outbound_max_stream_timeout 应在 0–30m 之间，当前为 %s", s.OutboundMaxStreamTimeout)
	}
	// security.outbound_allowlist 已废弃（ADR-027）：不校验，见 Deprecations。
}

func (c *Config) validateWorker(v *validator) {
	q := c.Worker.Concurrency
	for _, e := range []struct {
		name string
		n    int
	}{
		{"default", q.Default}, {"outbox", q.Outbox}, {"workflow", q.Workflow}, {"webhook", q.Webhook},
		{"backfill", q.Backfill}, {"import", q.Import}, {"maintenance", q.Maintenance},
	} {
		if e.n < 0 {
			v.add("worker.concurrency.%s 不能为负数", e.name)
		}
	}
}

func (c *Config) validateFiles(v *validator) {
	f := c.Files
	switch f.Backend {
	case "local":
		if f.Local.Dir == "" {
			v.add("files.local.dir 必须配置（files.backend = local）")
		}
	case "s3":
		if f.S3.Bucket == "" {
			v.add("files.s3.bucket 必须配置（files.backend = s3）")
		}
		if f.S3.Endpoint != "" {
			v.httpURL("files.s3.endpoint", f.S3.Endpoint)
		}
	default:
		v.add("files.backend 只能是 local 或 s3，当前为 %q", f.Backend)
	}
	if f.PublicURL != "" {
		if u := v.httpURL("files.public_url", f.PublicURL); u != nil {
			if main, err := url.Parse(c.Server.PublicURL); err == nil && strings.EqualFold(main.Host, u.Host) {
				v.add("files.public_url 应为独立的文件域名，不能与 server.public_url 同主机（同源时留空即可）")
			}
		}
	}
	if f.MaxSize <= 0 {
		v.add("files.max_size 必须大于 0")
	}
	for i, m := range f.MimeAllowlist {
		if !mimeRe.MatchString(m) {
			v.add("files.mime_allowlist[%d] 应为小写的 \"类型/子类型\"，当前为 %q", i, m)
		}
	}
}

func (c *Config) validateMigration(v *validator) {
	m := c.Migration
	if m.SmallTableRows <= 0 {
		v.add("migration.small_table_rows 必须大于 0")
	}
	if m.SmallTableBytes <= 0 {
		v.add("migration.small_table_bytes 必须大于 0")
	}
	if m.BackfillBatch <= 0 {
		v.add("migration.backfill_batch 必须大于 0")
	}
	if m.BackfillSleep < 0 {
		v.add("migration.backfill_sleep 不能为负数")
	}
}

func (c *Config) validateMail(v *validator) {
	m := c.Mail
	if m.SMTPPort < 1 || m.SMTPPort > 65535 {
		v.add("mail.smtp_port 应在 1–65535 之间，当前为 %d", m.SMTPPort)
	}
	switch m.TLS {
	case "none", "starttls", "tls":
	default:
		v.add("mail.tls 只能是 none、starttls 或 tls，当前为 %q", m.TLS)
	}
	if m.SMTPHost != "" {
		if _, err := mail.ParseAddress(m.From); err != nil {
			v.add("mail.from 不是有效的邮件地址 %q", m.From)
		}
	}
}

func (c *Config) validateObservability(v *validator) {
	o := c.Observability
	switch o.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		v.add("observability.log_level 只能是 debug、info、warn、error，当前为 %q", o.LogLevel)
	}
	switch o.LogFormat {
	case "json", "text":
	default:
		v.add("observability.log_format 只能是 json 或 text，当前为 %q", o.LogFormat)
	}
	v.listen("observability.metrics_listen", o.MetricsListen, false)
	if o.OTLPEndpoint != "" {
		v.httpURL("observability.otlp_endpoint", o.OTLPEndpoint)
	}
	if o.TraceSampleRatio < 0 || o.TraceSampleRatio > 1 {
		v.add("observability.trace_sample_ratio 应在 0–1 之间，当前为 %v", o.TraceSampleRatio)
	}
}

// validateSearch 校验语义检索的嵌入接口：配置了任一项时 base_url、model、dimensions 都必须有效。
func (c *Config) validateSearch(v *validator) {
	e := c.Search.Embedding
	if e == (Embedding{}) {
		return
	}
	if e.BaseURL == "" {
		v.add("search.embedding.base_url 必须配置（已配置其他 search.embedding 项）")
	} else {
		v.httpURL("search.embedding.base_url", e.BaseURL)
	}
	if e.Model == "" {
		v.add("search.embedding.model 必须配置")
	}
	if e.Dimensions < 1 || e.Dimensions > 2000 {
		v.add("search.embedding.dimensions 应在 1–2000 之间，当前为 %d", e.Dimensions)
	}
}
