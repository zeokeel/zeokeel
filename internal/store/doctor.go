package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Status 是 doctor 检查结果的级别（第 15.2.1 节 "失败时" 列）。
type Status string

// 检查状态。
const (
	StatusOK      Status = "ok"
	StatusInfo    Status = "info"    // 提示
	StatusWarning Status = "warning" // 警告
	StatusError   Status = "error"   // 错误
)

// Check 是一项检查的结果。
type Check struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Status  Status   `json:"status"`
	Message string   `json:"message,omitempty"`
	Details []string `json:"details,omitempty"`
}

// DoctorOptions 是 Doctor 的参数。
type DoctorOptions struct {
	Migrations []Migration // 为空时使用内嵌迁移
	// PlatformRole 是读取平台表时 SET LOCAL ROLE 的角色：zeokeel_platform_rw（runtime 连接）或 zeokeel_platform_owner（migrator / admin 连接）。
	PlatformRole string
	Now          time.Time     // 分区检查的参考时间；为零时取数据库当前时间
	LiveWindow   time.Duration // 视为存活的实例 last_seen 窗口，默认 5 分钟
	// APIGroup 是本程序品牌的 API 组名（ADR-456）；非空时检查库里的 dsl.api_group 与之一致。
	APIGroup string
}

// Doctor 执行第 15.2.1 节中与数据库相关的检查（KEK、文件目录、快照加载等由调用方另行检查）。
// 全部检查在一个只读事务中执行；某项检查的查询失败时该项报错，不影响其他项。
func Doctor(ctx context.Context, db Beginner, opts DoctorOptions) ([]Check, error) {
	if opts.Migrations == nil {
		var err error
		if opts.Migrations, err = PlatformMigrations(); err != nil {
			return nil, err
		}
	}
	if opts.PlatformRole == "" {
		opts.PlatformRole = RolePlatformRW
	}
	if opts.LiveWindow == 0 {
		opts.LiveWindow = 5 * time.Minute
	}
	roleSQL, err := setRoleSQL(opts.PlatformRole, true)
	if err != nil {
		return nil, err
	}
	var out []Check
	err = runTx(ctx, db, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, roleSQL); err != nil {
			return fmt.Errorf("切换到 %s: %w", opts.PlatformRole, err)
		}
		if opts.Now.IsZero() {
			if err := tx.QueryRow(ctx, "SELECT now()").Scan(&opts.Now); err != nil {
				return fmt.Errorf("读取数据库时间: %w", err)
			}
		}
		checks := []struct {
			id, name string
			fn       func(ctx context.Context, q pgx.Tx, opts DoctorOptions) Check
		}{
			{"pg_version", "PostgreSQL 版本 ≥ 19.0", checkPGVersion},
			{"schema_version", "平台库结构版本与二进制兼容", checkSchemaVersionDoctor},
			{"scram", "登录角色使用 SCRAM-SHA-256", checkSCRAM},
			{"role_attributes", "角色属性", checkRoleAttributes},
			{"role_membership", "角色成员关系", checkMemberships},
			{"single_deployment", "同集群单部署", checkSingleDeployment},
			{"connection_budget", "连接数预算", checkConnectionBudget},
			{"clock_skew", "实例时钟偏差", checkClockSkew},
			{"settings", "API 组名与平台签名密钥", checkSettings},
			{"pg_upgrade", "PG 19 升级提示", checkPGUpgrade},
			{"partitions", "分区维护", checkPartitions},
			{"bloat", "表膨胀", checkBloat},
			{"pg_tuning", "PG 参数建议", checkPGTuning},
			{"audit_chain", "平台审计哈希链", checkAuditChain},
		}
		for _, c := range checks {
			// 每项检查在一个保存点中执行，查询失败只影响该项。
			sp, err := tx.Begin(ctx)
			if err != nil {
				return fmt.Errorf("创建保存点: %w", err)
			}
			r := c.fn(ctx, sp, opts)
			_ = sp.Rollback(ctx)
			r.ID, r.Name = c.id, c.name
			out = append(out, r)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func failed(err error) Check {
	return Check{Status: StatusError, Message: "检查失败: " + err.Error()}
}

func checkPGVersion(ctx context.Context, q pgx.Tx, _ DoctorOptions) Check {
	v, err := CheckServerVersion(ctx, q)
	if err != nil {
		return Check{Status: StatusError, Message: err.Error()}
	}
	return Check{Status: StatusOK, Message: fmt.Sprintf("server_version_num = %d", v)}
}

func checkSchemaVersionDoctor(ctx context.Context, q pgx.Tx, opts DoctorOptions) Check {
	if err := CheckSchemaVersion(ctx, q, opts.Migrations); err != nil {
		return Check{Status: StatusError, Message: err.Error()}
	}
	return Check{Status: StatusOK}
}

func checkSCRAM(ctx context.Context, q pgx.Tx, _ DoctorOptions) Check {
	// pg_authid 只有超级用户可读；不可读时检查 password_encryption（第 4.2.1 节）。
	sp, err := q.Begin(ctx)
	if err != nil {
		return failed(err)
	}
	rows, err := sp.Query(ctx, `SELECT rolname, coalesce(rolpassword, '') FROM pg_authid WHERE rolname IN ('zeokeel_admin', 'zeokeel_migrator', 'zeokeel_runtime')`)
	if err == nil {
		type rp struct{ name, pw string }
		list, cerr := pgx.CollectRows(rows, func(r pgx.CollectableRow) (rp, error) {
			var x rp
			return x, r.Scan(&x.name, &x.pw)
		})
		if cerr == nil {
			_ = sp.Rollback(ctx)
			var bad []string
			for _, x := range list {
				if !strings.HasPrefix(x.pw, "SCRAM-SHA-256$") {
					bad = append(bad, x.name)
				}
			}
			if len(bad) > 0 {
				return Check{Status: StatusError, Message: "以下角色的密码不是 SCRAM-SHA-256 校验串", Details: bad}
			}
			return Check{Status: StatusOK, Message: "已检查 pg_authid"}
		}
	}
	_ = sp.Rollback(ctx)
	var enc string
	if err := q.QueryRow(ctx, `SELECT current_setting('password_encryption')`).Scan(&enc); err != nil {
		return failed(err)
	}
	if enc != "scram-sha-256" {
		return Check{Status: StatusError, Message: "password_encryption = " + enc + "，必须为 scram-sha-256"}
	}
	return Check{Status: StatusOK, Message: "password_encryption = scram-sha-256（pg_authid 不可读）"}
}

var appRoleRe = regexp.MustCompile(`^zeokeel_app_([a-z][a-z0-9]{1,23})(_test)?_(owner|migrator|rw|bi)$`)

// parseAppRole 解析应用功能角色名：正式版 zeokeel_app_<key>_{owner,migrator,rw,bi}，
// 测试环境 zeokeel_app_<key>_test_{owner,migrator,rw}（没有 _test_bi，第 4.1 节）。
func parseAppRole(name string) (key string, test bool, kind string, ok bool) {
	m := appRoleRe.FindStringSubmatch(name)
	if m == nil || (m[2] != "" && m[3] == "bi") {
		return "", false, "", false
	}
	return m[1], m[2] != "", m[3], true
}

type roleAttrs struct {
	name                                           string
	login, createrole, bypass, createdb, superuser bool
}

func loadZeoKeelRoles(ctx context.Context, q pgx.Tx) (map[string]roleAttrs, error) {
	rows, err := q.Query(ctx, `SELECT rolname, rolcanlogin, rolcreaterole, rolbypassrls, rolcreatedb, rolsuper
FROM pg_roles WHERE rolname LIKE 'zeokeel\_%'`)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (roleAttrs, error) {
		var a roleAttrs
		return a, r.Scan(&a.name, &a.login, &a.createrole, &a.bypass, &a.createdb, &a.superuser)
	})
	if err != nil {
		return nil, err
	}
	m := map[string]roleAttrs{}
	for _, a := range list {
		m[a.name] = a
	}
	return m, nil
}

func checkRoleAttributes(ctx context.Context, q pgx.Tx, _ DoctorOptions) Check {
	roles, err := loadZeoKeelRoles(ctx, q)
	if err != nil {
		return failed(err)
	}
	var bad []string
	for _, r := range []string{RoleAdmin, RoleMigrator} {
		a, ok := roles[r]
		if !ok {
			bad = append(bad, r+"：不存在")
			continue
		}
		if !a.login || !a.createrole || !a.bypass {
			bad = append(bad, r+"：必须具有 LOGIN、CREATEROLE、BYPASSRLS")
		}
	}
	if a, ok := roles[RoleRuntime]; !ok {
		bad = append(bad, RoleRuntime+"：不存在")
	} else if !a.login || a.bypass || a.createrole || a.createdb || a.superuser {
		bad = append(bad, RoleRuntime+"：必须是 LOGIN，且不具有 BYPASSRLS、CREATEROLE、CREATEDB、SUPERUSER")
	}
	for name, a := range roles {
		if name == RoleAdmin || name == RoleMigrator || name == RoleRuntime {
			continue
		}
		if a.superuser || a.createrole || a.createdb {
			bad = append(bad, name+"：不得具有 SUPERUSER、CREATEROLE、CREATEDB")
		}
		_, _, kind, ok := parseAppRole(name)
		wantBypass := ok && (kind == "owner" || kind == "migrator")
		if a.bypass != wantBypass {
			if wantBypass {
				bad = append(bad, name+"：必须具有 BYPASSRLS")
			} else {
				bad = append(bad, name+"：不得具有 BYPASSRLS")
			}
		}
	}
	return result(bad, StatusError, "角色属性不符合第 4.2 节")
}

type membership struct {
	role, member            string
	admin, inherit, setRole bool
}

// expectedMemberships 返回必须存在的成员关系（非 ADMIN），keys 为 active / disabled 应用的引用
// （正式版为 key，测试环境为 "<key>@test"，第 4.1 节：测试环境的成员关系与正式版相同）。
func expectedMemberships(keys []string) []membership {
	req := []membership{
		{role: RoleMigrator, member: RoleAdmin, setRole: true},
		{role: RolePlatformOwner, member: RoleAdmin, setRole: true},
		{role: RolePlatformOwner, member: RoleMigrator, setRole: true},
		{role: RolePlatformRW, member: RoleRuntime, setRole: true},
		{role: "pg_read_all_stats", member: RoleMigrator, inherit: true, setRole: true},
	}
	for _, k := range keys {
		n, err := AppNamesFor(k)
		if err != nil {
			continue
		}
		req = append(req,
			membership{role: n.OwnerRole, member: RoleMigrator, setRole: true},
			membership{role: n.MigratorRole, member: RoleMigrator, setRole: true},
			membership{role: n.RWRole, member: RoleRuntime, setRole: true},
		)
	}
	return req
}

// allowedMembership 判断一行成员关系是否合规。
func allowedMembership(m membership, required []membership) bool {
	plain := membership{role: m.role, member: m.member, inherit: m.inherit, setRole: m.setRole}
	if !m.admin {
		for _, r := range required {
			if r == plain {
				return true
			}
		}
		// BI / SQL 登录角色经 IN ROLE 继承 zeokeel_app_<key>_bi
		if key, _, kind, ok := parseAppRole(m.role); ok && kind == "bi" &&
			(m.member == "zeokeel_bi_"+key || m.member == "zeokeel_sql_"+key) {
			return m.inherit
		}
		return false
	}
	// 创建者自动获得的 ADMIN OPTION（INHERIT FALSE, SET FALSE）
	if !m.inherit && !m.setRole {
		switch {
		case m.member == RoleAdmin && (m.role == RoleMigrator || m.role == RoleRuntime || m.role == RolePlatformOwner || m.role == RolePlatformRW):
			return true
		case m.member == RoleMigrator && (isAppRole(m.role) || strings.HasPrefix(m.role, "zeokeel_bi_") || strings.HasPrefix(m.role, "zeokeel_sql_")):
			return true
		}
	}
	// 超级用户授予 zeokeel_admin 的 pg_read_all_stats ADMIN OPTION（第 15.3.2 节第 1 步）
	return m.role == "pg_read_all_stats" && m.member == RoleAdmin
}

func isAppRole(name string) bool {
	_, _, _, ok := parseAppRole(name)
	return ok
}

// activeAppKeys 返回 active / disabled 应用的引用；测试环境已就绪（ready、syncing、blocked）的应用另加 "<key>@test"。
func activeAppKeys(ctx context.Context, q pgx.Tx) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT key FROM platform.app WHERE status IN ('active', 'disabled')
UNION ALL
SELECT key || '@test' FROM platform.app WHERE status IN ('active', 'disabled') AND test_env_status IN ('ready', 'syncing', 'blocked')
ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func checkMemberships(ctx context.Context, q pgx.Tx, _ DoctorOptions) Check {
	keys, err := activeAppKeys(ctx, q)
	if err != nil {
		return failed(err)
	}
	rows, err := q.Query(ctx, `SELECT r.rolname, u.rolname, m.admin_option, m.inherit_option, m.set_option
FROM pg_auth_members m JOIN pg_roles r ON r.oid = m.roleid JOIN pg_roles u ON u.oid = m.member
WHERE r.rolname LIKE 'zeokeel\_%' OR u.rolname LIKE 'zeokeel\_%'`)
	if err != nil {
		return failed(err)
	}
	actual, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (membership, error) {
		var m membership
		return m, r.Scan(&m.role, &m.member, &m.admin, &m.inherit, &m.setRole)
	})
	if err != nil {
		return failed(err)
	}
	required := expectedMemberships(keys)
	var bad []string
	for _, r := range required {
		found := false
		for _, a := range actual {
			if !a.admin && a.role == r.role && a.member == r.member && a.inherit == r.inherit && a.setRole == r.setRole {
				found = true
				break
			}
		}
		if !found {
			bad = append(bad, fmt.Sprintf("缺少：GRANT %s TO %s WITH INHERIT %s, SET %s", r.role, r.member, tf(r.inherit), tf(r.setRole)))
		}
	}
	for _, a := range actual {
		if !allowedMembership(a, required) {
			bad = append(bad, fmt.Sprintf("多余：%s 是 %s 的成员（ADMIN %s, INHERIT %s, SET %s）", a.member, a.role, tf(a.admin), tf(a.inherit), tf(a.setRole)))
		}
	}
	return result(bad, StatusError, "成员关系不符合第 4.2 节")
}

func tf(b bool) string {
	if b {
		return "TRUE"
	}
	return "FALSE"
}

func checkSingleDeployment(ctx context.Context, q pgx.Tx, _ DoctorOptions) Check {
	rows, err := q.Query(ctx, `SELECT key FROM platform.app`)
	if err != nil {
		return failed(err)
	}
	keyList, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return failed(err)
	}
	keys := map[string]bool{}
	for _, k := range keyList {
		keys[k] = true
	}
	roles, err := loadZeoKeelRoles(ctx, q)
	if err != nil {
		return failed(err)
	}
	loginRe := regexp.MustCompile(`^zeokeel_(bi|sql)_([a-z][a-z0-9]{1,23})$`)
	var bad []string
	for name := range roles {
		switch name {
		case RoleAdmin, RoleMigrator, RoleRuntime, RolePlatformOwner, RolePlatformRW:
			continue
		}
		if key, _, _, ok := parseAppRole(name); ok && keys[key] {
			continue
		}
		if m := loginRe.FindStringSubmatch(name); m != nil && keys[m[2]] {
			continue
		}
		bad = append(bad, "角色 "+name+" 不属于本部署")
	}
	dbRows, err := q.Query(ctx, `SELECT datname FROM pg_database WHERE datdba = 'zeokeel_admin'::regrole AND datname <> current_database()`)
	if err != nil {
		return failed(err)
	}
	others, err := pgx.CollectRows(dbRows, pgx.RowTo[string])
	if err != nil {
		return failed(err)
	}
	for _, d := range others {
		bad = append(bad, "数据库 "+d+" 的属主也是 zeokeel_admin")
	}
	return result(bad, StatusError, "同一 PG 集群只允许一套部署（ADR-013）")
}

func checkConnectionBudget(ctx context.Context, q pgx.Tx, opts DoctorOptions) Check {
	var maxConn int
	if err := q.QueryRow(ctx, `SELECT current_setting('max_connections')::int`).Scan(&maxConn); err != nil {
		return failed(err)
	}
	rows, err := q.Query(ctx, `SELECT pools FROM platform.instance WHERE last_seen > now() - make_interval(secs => $1)`, opts.LiveWindow.Seconds())
	if err != nil {
		return failed(err)
	}
	pools, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return failed(err)
	}
	total := 0
	for _, p := range pools {
		var m map[string]int
		if err := json.Unmarshal(p, &m); err != nil {
			return failed(fmt.Errorf("解析 instance.pools: %w", err))
		}
		for _, v := range m {
			total += v
		}
	}
	var bi int
	if err := q.QueryRow(ctx, `SELECT coalesce(sum(rolconnlimit), 0) FROM pg_roles WHERE rolname LIKE 'zeokeel\_bi\_%' AND rolconnlimit > 0`).Scan(&bi); err != nil {
		return failed(err)
	}
	limit := maxConn * 7 / 10
	msg := fmt.Sprintf("%d 个实例的连接池上限 %d + BI 连接上限 %d = %d，max_connections × 70%% = %d", len(pools), total, bi, total+bi, limit)
	if total+bi > limit {
		return Check{Status: StatusWarning, Message: msg}
	}
	return Check{Status: StatusOK, Message: msg}
}

// checkClockSkew：实例以本机时间写 last_seen；last_seen 晚于数据库时间超过 2 秒说明该实例时钟超前。
// 时钟落后与心跳间隔无法区分，只能由 last_seen 过旧间接发现。
func checkClockSkew(ctx context.Context, q pgx.Tx, opts DoctorOptions) Check {
	rows, err := q.Query(ctx, `SELECT hostname || ' (' || id || ')' FROM platform.instance
WHERE last_seen > now() + interval '2 seconds'`)
	if err != nil {
		return failed(err)
	}
	bad, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return failed(err)
	}
	return result(bad, StatusWarning, "以下实例的时钟比数据库超前 2 秒以上")
}

func checkSettings(ctx context.Context, q pgx.Tx, opts DoctorOptions) Check {
	var bad []string
	g, err := GetSettingString(ctx, q, SettingAPIGroup)
	switch {
	case errors.Is(err, ErrNotFound):
		bad = append(bad, "platform.setting 中缺少 dsl.api_group")
	case err != nil:
		return failed(err)
	default:
		if verr := ValidateAPIGroup(g); verr != nil {
			bad = append(bad, verr.Error())
		} else if opts.APIGroup != "" {
			if merr := CheckAPIGroupMatches(g, opts.APIGroup); merr != nil {
				bad = append(bad, merr.Error())
			}
		}
	}
	var n int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM platform.data_key WHERE id = $1`, PlatformHMACKeyID).Scan(&n); err != nil {
		return failed(err)
	}
	if n == 0 {
		bad = append(bad, "platform.data_key 中缺少平台签名密钥 "+PlatformHMACKeyID)
	}
	return result(bad, StatusError, "平台设置不完整")
}

func checkPGUpgrade(ctx context.Context, q pgx.Tx, _ DoctorOptions) Check {
	var provider string
	if err := q.QueryRow(ctx, `SELECT datlocprovider::text FROM pg_database WHERE datname = current_database()`).Scan(&provider); err != nil {
		return failed(err)
	}
	if provider == "c" {
		return Check{Status: StatusOK, Message: "libc locale provider，不受影响"}
	}
	var last int
	raw, err := GetSetting(ctx, q, SettingPGMajor)
	if err == nil {
		_ = json.Unmarshal(raw, &last)
	} else if !errors.Is(err, ErrNotFound) {
		return failed(err)
	}
	if last < 19 {
		return Check{Status: StatusWarning, Message: "数据库使用非 libc locale provider，且平台记录的上次 PG 大版本低于 19：必须由回填任务重建 search_doc（第 2.1.1 节）"}
	}
	return Check{Status: StatusOK}
}

func checkPartitions(ctx context.Context, q pgx.Tx, opts DoctorOptions) Check {
	rows, err := q.Query(ctx, `SELECT n.nspname, c.relname FROM pg_partitioned_table p
JOIN pg_class c ON c.oid = p.partrelid JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE p.partstrat = 'r' -- 只查按时间范围分区的表；哈希分区（ADR-531）的分区在迁移中一次建齐
  AND (n.nspname = 'platform' OR n.nspname ~ '^app_[a-z][a-z0-9]*_sys$')`)
	if err != nil {
		return failed(err)
	}
	type tbl struct{ schema, name string }
	tables, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (tbl, error) {
		var t tbl
		return t, r.Scan(&t.schema, &t.name)
	})
	if err != nil {
		return failed(err)
	}
	var bad []string
	u := opts.Now.UTC()
	for _, t := range tables {
		var want []string
		if t.schema == PlatformSchema && t.name == "call_log" { // 按天，预建未来 7 天
			start := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
			for i := 0; i <= 7; i++ {
				want = append(want, t.name+"_"+start.AddDate(0, 0, i).Format("20060102"))
			}
		} else { // 按月，预建未来 3 个月；历史分区（ADR-528）已覆盖的月份不需要
			// 历史分区只在平台表上（迁移 0078）；诊断角色对应用 schema 没有 USAGE，不查
			var upper time.Time
			var hasLegacy bool
			if t.schema == PlatformSchema {
				var err error
				if upper, hasLegacy, err = LegacyUpperBound(ctx, q, PartitionTable{Schema: t.schema, Table: t.name, Monthly: true}); err != nil {
					return failed(err)
				}
			}
			start := time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
			for i := 0; i <= 3; i++ {
				m := start.AddDate(0, i, 0)
				if hasLegacy && m.Before(upper) {
					continue
				}
				want = append(want, t.name+"_"+m.Format("200601"))
			}
		}
		prow, err := q.Query(ctx, `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
WHERE i.inhparent = (SELECT oid FROM pg_class WHERE relname = $2 AND relnamespace = (SELECT oid FROM pg_namespace WHERE nspname = $1))`, t.schema, t.name)
		if err != nil {
			return failed(err)
		}
		have, err := pgx.CollectRows(prow, pgx.RowTo[string])
		if err != nil {
			return failed(err)
		}
		set := map[string]bool{}
		for _, h := range have {
			set[h] = true
		}
		want = append(want, t.name+"_default") // 兜底分区（ADR-525）
		for _, w := range want {
			if !set[w] {
				bad = append(bad, t.schema+"."+w)
			}
		}
		// 兜底分区里有行，说明分区维护没有按时运行。按统计信息判断：诊断角色不一定能读分区本身，
		// 也不能为此扫描整张大表。
		if set[t.name+"_default"] {
			var stray bool
			if err := q.QueryRow(ctx, `SELECT coalesce((SELECT s.n_live_tup > 0 FROM pg_stat_all_tables s
WHERE s.schemaname = $1 AND s.relname = $2), false)`, t.schema, t.name+"_default").Scan(&stray); err != nil {
				return failed(err)
			}
			if stray {
				bad = append(bad, t.schema+"."+t.name+"_default（兜底分区有数据，分区维护可能没有按时运行）")
			}
		}
	}
	sort.Strings(bad)
	return result(bad, StatusWarning, "缺少预建分区或兜底分区，或兜底分区有数据")
}

func checkBloat(ctx context.Context, q pgx.Tx, _ DoctorOptions) Check {
	rows, err := q.Query(ctx, `SELECT schemaname || '.' || relname || '（' || round(100.0 * n_dead_tup / (n_live_tup + n_dead_tup)) || '%）'
FROM pg_stat_all_tables
WHERE (schemaname = 'platform' OR schemaname LIKE 'app\_%') AND n_live_tup + n_dead_tup >= 1000
  AND n_dead_tup::float8 / (n_live_tup + n_dead_tup) > 0.3 ORDER BY 1`)
	if err != nil {
		return failed(err)
	}
	bad, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return failed(err)
	}
	return result(bad, StatusInfo, "以下表的死元组比例超过 30%，可考虑 REPACK (CONCURRENTLY)")
}

func result(bad []string, level Status, msg string) Check {
	if len(bad) == 0 {
		return Check{Status: StatusOK}
	}
	sort.Strings(bad)
	return Check{Status: level, Message: msg, Details: bad}
}

// FormatChecks 以文本格式输出检查结果（供 zeokeel doctor 打印）。
func FormatChecks(cs []Check) string {
	var b strings.Builder
	for _, c := range cs {
		fmt.Fprintf(&b, "[%s] %s", c.Status, c.Name)
		if c.Message != "" {
			fmt.Fprintf(&b, "：%s", c.Message)
		}
		b.WriteByte('\n')
		for _, d := range c.Details {
			fmt.Fprintf(&b, "    - %s\n", d)
		}
	}
	return b.String()
}

// hugePagesMinBuffers 是建议启用大页的 shared_buffers 下限（8 GiB）。
const hugePagesMinBuffers = 8 << 30

// pgTuningAdvice 根据 pg_settings 的取值给出 PG 参数建议（ADR-538，第 15.3.4 节）；缺少的参数（版本不同或无权读取）不报。
// settings 的 shared_buffers_bytes 为 shared_buffers 的字节数。
func pgTuningAdvice(settings map[string]string) []string {
	var out []string
	if settings["jit"] == "on" {
		out = append(out, "jit = on：本项目以短查询为主，JIT 编译开销大于收益，建议 jit = off")
	}
	if v, ok := settings["random_page_cost"]; ok {
		var c float64
		if _, err := fmt.Sscan(v, &c); err == nil && c >= 2 {
			out = append(out, "random_page_cost = "+v+"：SSD / 云盘建议 1.1，否则规划器会高估索引扫描的代价、偏向顺序扫描")
		}
	}
	if v, ok := settings["shared_preload_libraries"]; ok && !strings.Contains(v, "pg_stat_statements") {
		out = append(out, "shared_preload_libraries 未加载 pg_stat_statements：性能排查与本机基线（第 15.12 节）依赖它")
	}
	var buf int64
	if v, ok := settings["shared_buffers_bytes"]; ok {
		_, _ = fmt.Sscan(v, &buf)
	}
	if settings["huge_pages_status"] == "off" && buf >= hugePagesMinBuffers {
		out = append(out, "shared_buffers ≥ 8 GiB 但未使用大页：建议 huge_pages = on 并按 shared_buffers 配置 vm.nr_hugepages")
	}
	return out
}

func checkPGTuning(ctx context.Context, q pgx.Tx, _ DoctorOptions) Check {
	rows, err := q.Query(ctx, `SELECT name, setting FROM pg_settings
WHERE name IN ('jit', 'random_page_cost', 'shared_preload_libraries', 'huge_pages_status')
UNION ALL SELECT 'shared_buffers_bytes', pg_size_bytes(current_setting('shared_buffers'))::text`)
	if err != nil {
		return failed(err)
	}
	settings := map[string]string{}
	var name, v string
	if _, err := pgx.ForEachRow(rows, []any{&name, &v}, func() error {
		settings[name] = v
		return nil
	}); err != nil {
		return failed(err)
	}
	a := pgTuningAdvice(settings)
	if len(a) == 0 {
		return Check{Status: StatusOK}
	}
	return Check{Status: StatusInfo, Message: "PG 参数建议（第 15.3.4 节）", Details: a}
}
