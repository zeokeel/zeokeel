package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/oklog/ulid/v2"
)

// platform.setting 中平台使用的键。
const (
	SettingDeploymentID = "deployment_id"
	SettingAPIGroup     = "dsl.api_group"
	// SettingPGMajor 记录平台上次确认的 PG 大版本（doctor 的 PG 19 升级提示，第 2.1.1、15.2.1 节）。
	SettingPGMajor = "pg.last_major_version"
)

// readOnlySettings 是初始化后禁止修改的设置（第 5.2.4 节、第 15.1.2 节）。
// bounded: 只读常量表，初始化后不再写入。
var readOnlySettings = map[string]bool{SettingDeploymentID: true, SettingAPIGroup: true}

// PlatformRoleAdmin 是平台业务角色 platform_admin（不是 PG 角色，第 8.3 节）。
const PlatformRoleAdmin = "platform_admin"

// ErrAlreadyInitialized 表示集群中已有平台部署（同集群单部署，第 4.1 节、ADR-013）。
var ErrAlreadyInitialized = errors.New("该 PostgreSQL 集群中已存在 zeokeel 部署的角色，拒绝初始化")

// PrepareOptions 是第 15.3.2 节第 1 步（超级用户执行）的参数。
type PrepareOptions struct {
	AdminPassword string
	Database      string // 默认 zeokeel
}

// PrepareCluster 以超级用户执行第 15.3.2 节第 1 步：创建 zeokeel_admin（LOGIN CREATEROLE BYPASSRLS，SCRAM 密码）、
// 数据库（属主 zeokeel_admin），并授予 pg_read_all_stats 的 ADMIN OPTION。用于自动化安装与测试；
// 生产环境通常由 DBA 手工执行同样的语句。
func PrepareCluster(ctx context.Context, super DBTX, opts PrepareOptions) error {
	db := opts.Database
	if db == "" {
		db = "zeokeel"
	}
	pw, err := passwordClause(opts.AdminPassword)
	if err != nil {
		return err
	}
	stmts := []string{
		"CREATE ROLE " + RoleAdmin + " LOGIN CREATEROLE BYPASSRLS " + pw,
		"CREATE DATABASE " + pgx.Identifier{db}.Sanitize() + " OWNER " + RoleAdmin,
		"GRANT pg_read_all_stats TO " + RoleAdmin + " WITH ADMIN OPTION",
	}
	for _, s := range stmts {
		if _, err := super.Exec(ctx, s); err != nil {
			return fmt.Errorf("准备集群: %w", err)
		}
	}
	return nil
}

// FirstAdmin 是 init 创建的首个平台管理员。
type FirstAdmin struct {
	Username     string // 小写
	DisplayName  string
	Email        string
	PasswordHash string // argon2id（internal/crypto.HashPassword）
}

// DataKey 对应 platform.data_key 的一行。
type DataKey struct {
	ID         string
	Purpose    string
	Ciphertext []byte
	KEKVersion int
	CreatedAt  time.Time
}

// SigningKey 对应 platform.signing_key 的一行（令牌签名密钥，私钥按第 4.4 节格式加密）。
type SigningKey struct {
	KID        string
	Alg        string
	PrivateKey string
	PublicJWK  json.RawMessage
	Status     string
}

// BootstrapOptions 是 zeokeel init 中数据库部分的参数（第 15.3.2 节第 4 步）。
// 密钥材料由调用方用 internal/crypto 生成后传入（store 与 crypto 同层，不互相 import）。
type BootstrapOptions struct {
	APIGroup         string
	MigratorPassword string // 为空时随机生成
	RuntimePassword  string // 为空时随机生成
	Admin            FirstAdmin
	DataKeys         []DataKey // 必须包含 dek_platform_hmac
	SigningKeys      []SigningKey
	// Seed 在同一事务中（角色 zeokeel_platform_owner）写入其他种子数据，可为空。
	Seed         func(ctx context.Context, tx pgx.Tx) error
	Migrations   []Migration // 为空时使用内嵌的平台库迁移
	Now          time.Time   // 为零时取当前时间
	DeploymentID string      // 为空时生成 ULID
	AdminUserID  string      // 为空时生成 UUIDv7
}

// BootstrapResult 是 init 的输出；两个密码只显示一次。
type BootstrapResult struct {
	DeploymentID     string
	AdminUserID      string
	MigratorPassword string
	RuntimePassword  string
	SchemaVersion    int
}

// PlatformHMACKeyID 是平台签名密钥的 dek_id（第 4.4 节）。
const PlatformHMACKeyID = "dek_platform_hmac"

func (o *BootstrapOptions) validate() error {
	if err := ValidateAPIGroup(o.APIGroup); err != nil {
		return err
	}
	a := o.Admin
	if a.Username == "" || a.Username != strings.ToLower(a.Username) || a.Username == "system" {
		return fmt.Errorf("首个管理员用户名 %q 不合法（必须小写，不能是保留名 system）", a.Username)
	}
	if a.PasswordHash == "" {
		return errors.New("首个管理员缺少密码哈希")
	}
	hasHMAC := false
	for _, k := range o.DataKeys {
		if k.ID == PlatformHMACKeyID {
			hasHMAC = true
		}
	}
	if !hasHMAC {
		return fmt.Errorf("缺少平台签名密钥 %s", PlatformHMACKeyID)
	}
	return nil
}

// Bootstrap 执行 zeokeel init 的数据库步骤（第 4.2.4 节、第 15.3.2 节第 4 步 1–6）。
// conn 必须以 zeokeel_admin 连接目标数据库；全部步骤在一个事务中，失败整体回滚。
func Bootstrap(ctx context.Context, conn Beginner, opts BootstrapOptions) (*BootstrapResult, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	ms := opts.Migrations
	if ms == nil {
		var err error
		if ms, err = PlatformMigrations(); err != nil {
			return nil, err
		}
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	res := &BootstrapResult{
		DeploymentID: opts.DeploymentID, AdminUserID: opts.AdminUserID,
		MigratorPassword: opts.MigratorPassword, RuntimePassword: opts.RuntimePassword,
	}
	if res.DeploymentID == "" {
		res.DeploymentID = ulid.Make().String()
	}
	if res.AdminUserID == "" {
		id, err := uuid.NewV7()
		if err != nil {
			return nil, fmt.Errorf("生成管理员 ID: %w", err)
		}
		res.AdminUserID = id.String()
	}
	for _, p := range []*string{&res.MigratorPassword, &res.RuntimePassword} {
		if *p == "" {
			pw, err := RandomPassword()
			if err != nil {
				return nil, err
			}
			*p = pw
		}
	}
	err := runTx(ctx, conn, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		if err := checkNoDeployment(ctx, tx); err != nil {
			return err
		}
		if err := createPlatformRoles(ctx, tx, res); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+RolePlatformOwner); err != nil {
			return fmt.Errorf("切换到 %s: %w", RolePlatformOwner, err)
		}
		if _, err := tx.Exec(ctx, "GRANT USAGE ON SCHEMA platform TO "+RolePlatformRW+";\n"+
			"ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC"); err != nil {
			return fmt.Errorf("平台 schema 授权: %w", err)
		}
		if err := applyMigrations(ctx, tx, ms); err != nil {
			return err
		}
		res.SchemaVersion = ms[len(ms)-1].Version
		if err := EnsurePlatformPartitions(ctx, tx, opts.Now); err != nil {
			return err
		}
		if err := seed(ctx, tx, opts, res); err != nil {
			return err
		}
		if opts.Seed != nil {
			if err := opts.Seed(ctx, tx); err != nil {
				return fmt.Errorf("写入附加种子数据: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// checkNoDeployment 实现第 15.3.2 节第 4 步第 1 项与当前连接身份检查。
func checkNoDeployment(ctx context.Context, tx pgx.Tx) error {
	var user string
	if err := tx.QueryRow(ctx, "SELECT current_user").Scan(&user); err != nil {
		return fmt.Errorf("读取当前用户: %w", err)
	}
	if user != RoleAdmin {
		return fmt.Errorf("init 必须以 %s 连接，当前为 %s", RoleAdmin, user)
	}
	rows, err := tx.Query(ctx, `SELECT rolname FROM pg_roles
WHERE rolname IN ('zeokeel_migrator', 'zeokeel_runtime')
   OR rolname LIKE 'zeokeel\_platform\_%' OR rolname LIKE 'zeokeel\_app\_%' ORDER BY rolname`)
	if err != nil {
		return fmt.Errorf("检查已有角色: %w", err)
	}
	existing, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("检查已有角色: %w", err)
	}
	if len(existing) > 0 {
		return fmt.Errorf("%w：%s", ErrAlreadyInitialized, strings.Join(existing, ", "))
	}
	return nil
}

func createPlatformRoles(ctx context.Context, tx pgx.Tx, res *BootstrapResult) error {
	var db string
	if err := tx.QueryRow(ctx, "SELECT current_database()").Scan(&db); err != nil {
		return fmt.Errorf("读取数据库名: %w", err)
	}
	migPW, err := passwordClause(res.MigratorPassword)
	if err != nil {
		return err
	}
	rtPW, err := passwordClause(res.RuntimePassword)
	if err != nil {
		return err
	}
	stmts := []string{
		"REVOKE ALL ON SCHEMA public FROM PUBLIC",
		"CREATE ROLE zeokeel_migrator LOGIN CREATEROLE BYPASSRLS " + migPW,
		"CREATE ROLE zeokeel_runtime LOGIN " + rtPW,
		"GRANT zeokeel_migrator TO zeokeel_admin WITH INHERIT FALSE, SET TRUE",
		"GRANT pg_read_all_stats TO zeokeel_migrator",
		"GRANT CREATE ON DATABASE " + pgx.Identifier{db}.Sanitize() + " TO zeokeel_migrator",
		"CREATE ROLE zeokeel_platform_owner NOLOGIN",
		"CREATE ROLE zeokeel_platform_rw NOLOGIN",
		"GRANT zeokeel_platform_owner TO zeokeel_admin, zeokeel_migrator WITH INHERIT FALSE, SET TRUE",
		"GRANT zeokeel_platform_rw TO zeokeel_runtime WITH INHERIT FALSE, SET TRUE",
		"CREATE SCHEMA platform AUTHORIZATION zeokeel_platform_owner",
	}
	for _, s := range stmts {
		if _, err := tx.Exec(ctx, s); err != nil {
			return fmt.Errorf("初始化角色与 schema（%s）: %w", strings.SplitN(s, " PASSWORD", 2)[0], err)
		}
	}
	return nil
}

func seed(ctx context.Context, tx pgx.Tx, opts BootstrapOptions, res *BootstrapResult) error {
	now := opts.Now
	if _, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, status, is_service, created_at, updated_at)
VALUES ($1, 'system', '系统', 'active', true, $2, $2)`, SystemUserID, now); err != nil {
		return fmt.Errorf("写入 system 用户: %w", err)
	}
	var major int
	if err := tx.QueryRow(ctx, `SELECT current_setting('server_version_num')::int / 10000`).Scan(&major); err != nil {
		return fmt.Errorf("读取 PG 大版本: %w", err)
	}
	for k, v := range map[string]any{SettingDeploymentID: res.DeploymentID, SettingAPIGroup: opts.APIGroup, SettingPGMajor: major} {
		if err := upsertSetting(ctx, tx, k, v, "", now); err != nil {
			return err
		}
	}
	a := opts.Admin
	display := a.DisplayName
	if display == "" {
		display = a.Username
	}
	if _, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, email, status, password_hash, created_at, updated_at)
VALUES ($1, $2, $3, NULLIF($4, ''), 'active', $5, $6, $6)`, res.AdminUserID, a.Username, display, a.Email, a.PasswordHash, now); err != nil {
		return fmt.Errorf("写入首个管理员: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ($1, 'user', $2)`,
		PlatformRoleAdmin, res.AdminUserID); err != nil {
		return fmt.Errorf("绑定 platform_admin: %w", err)
	}
	for _, k := range opts.DataKeys {
		if k.CreatedAt.IsZero() {
			k.CreatedAt = now
		}
		if err := InsertDataKey(ctx, tx, k); err != nil {
			return err
		}
	}
	for _, k := range opts.SigningKeys {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.signing_key (kid, alg, private_key, public_jwk, status, created_at)
VALUES ($1, $2, $3, $4, $5, $6)`, k.KID, k.Alg, k.PrivateKey, []byte(k.PublicJWK), k.Status, now); err != nil {
			return fmt.Errorf("写入签名密钥 %s: %w", k.KID, err)
		}
	}
	return nil
}

// EnsurePlatformPartitions 创建平台分区表的当前与预建分区（第 4.5.5 节）：
// platform.audit / platform.sandbox_egress 当月与未来 3 个月，platform.call_log 当天与未来 7 天。调用方已切换到 zeokeel_platform_owner。
func EnsurePlatformPartitions(ctx context.Context, q DBTX, now time.Time) error {
	if err := EnsureMonthlyPartitions(ctx, q, PlatformSchema, "audit", now, 3); err != nil {
		return err
	}
	var hasEgress bool
	if err := q.QueryRow(ctx, `SELECT to_regclass('platform.sandbox_egress') IS NOT NULL`).Scan(&hasEgress); err != nil {
		return fmt.Errorf("检查 platform.sandbox_egress: %w", err)
	}
	if hasEgress {
		if err := EnsureMonthlyPartitions(ctx, q, PlatformSchema, "sandbox_egress", now, 3); err != nil {
			return err
		}
	}
	// platform.agent_activity（0067，ADR-476）：按月分区，同样当月与未来 3 个月
	var hasActivity bool
	if err := q.QueryRow(ctx, `SELECT to_regclass('platform.agent_activity') IS NOT NULL`).Scan(&hasActivity); err != nil {
		return fmt.Errorf("检查 platform.agent_activity: %w", err)
	}
	if hasActivity {
		if err := EnsureMonthlyPartitions(ctx, q, PlatformSchema, "agent_activity", now, 3); err != nil {
			return err
		}
	}
	return EnsureDailyPartitions(ctx, q, PlatformSchema, "call_log", now, 7)
}

// EnsureMonthlyPartitions 为 schema.table 创建 now 所在月及之后 ahead 个月的分区（UTC，<表名>_<yyyymm>）。
func EnsureMonthlyPartitions(ctx context.Context, q DBTX, schema, table string, now time.Time, ahead int) error {
	u := now.UTC()
	start := time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i <= ahead; i++ {
		from := start.AddDate(0, i, 0)
		if err := createPartition(ctx, q, schema, table, table+"_"+from.Format("200601"), from, from.AddDate(0, 1, 0)); err != nil {
			return err
		}
	}
	return nil
}

// EnsureDailyPartitions 为 schema.table 创建 now 所在天及之后 ahead 天的分区（UTC，<表名>_<yyyymmdd>）。
func EnsureDailyPartitions(ctx context.Context, q DBTX, schema, table string, now time.Time, ahead int) error {
	u := now.UTC()
	start := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	for i := 0; i <= ahead; i++ {
		from := start.AddDate(0, 0, i)
		if err := createPartition(ctx, q, schema, table, table+"_"+from.Format("20060102"), from, from.AddDate(0, 0, 1)); err != nil {
			return err
		}
	}
	return nil
}

func createPartition(ctx context.Context, q DBTX, schema, parent, name string, from, to time.Time) error {
	const layout = "2006-01-02 15:04:05+00"
	sql := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM (%s) TO (%s)",
		pgx.Identifier{schema, name}.Sanitize(), pgx.Identifier{schema, parent}.Sanitize(),
		quoteLiteral(from.Format(layout)), quoteLiteral(to.Format(layout)))
	if _, err := q.Exec(ctx, sql); err != nil {
		return fmt.Errorf("创建分区 %s.%s: %w", schema, name, err)
	}
	return nil
}
