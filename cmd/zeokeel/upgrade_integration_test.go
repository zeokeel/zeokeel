package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// TestUpgrade：zeokeel upgrade 以 zeokeel_admin 执行平台库迁移、对每个应用补齐系统表（经 zeokeel_migrator → 应用 owner），
// 并更新 pg.last_major_version（第 15.4 节）。--dry-run 只打印、不修改；重复执行无副作用。
func TestUpgrade(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	key := uniqueKey("upg")
	n, err := store.AppNamesFor(key)
	require.NoError(t, err)

	// 建一个已存在的应用（第 6.19.1 节第 1–4 步），然后删掉 flow_instance.state 模拟旧版本创建的应用。
	mig, err := pgxpool.New(ctx, d.migratorDSN)
	require.NoError(t, err)
	defer mig.Close()
	require.NoError(t, store.CreateAppRoles(ctx, mig, key))
	require.NoError(t, store.CreateAppSchemas(ctx, mig, key))
	require.NoError(t, store.GrantAppPrivileges(ctx, mig, key))
	require.NoError(t, store.MigratorTx(ctx, mig, store.MigratorTxOptions{Role: n.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		if err := sysdb.CreateSystemTables(ctx, tx, key, time.Now()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `ALTER TABLE `+n.SysSchema+`.flow_instance DROP COLUMN state`)
		if err != nil {
			return err
		}
		// M2 结束时的系统表结构（M3 之前）：role_binding 以 (role_id, subject_type, subject_id) 为主键、没有按部门授予的列；
		// approval_task 没有并行分支、抄送、委托、填写字段、已读与作废列。已有数据须在升级后保留并取默认值。
		for _, q := range []string{
			`DROP INDEX ` + n.SysSchema + `.ux_role_binding`,
			`ALTER TABLE ` + n.SysSchema + `.role_binding DROP COLUMN scope_dept_id, DROP COLUMN scope_include_children`,
			`ALTER TABLE ` + n.SysSchema + `.role_binding ADD CONSTRAINT role_binding_pkey PRIMARY KEY (role_id, subject_type, subject_id)`,
			`DROP INDEX ` + n.SysSchema + `.ix_approval_task_delegated`,
			`ALTER TABLE ` + n.SysSchema + `.approval_task DROP COLUMN branch, DROP COLUMN kind, DROP COLUMN delegated_from,
  DROP COLUMN field_values, DROP COLUMN read_at, DROP COLUMN superseded_at`,
			// M3 结束时（M4 之前）没有入站与公开表单的接收记录表（ADR-081、086）。
			`DROP TABLE ` + n.SysSchema + `.inbound_log`,
			// M4 结束时（M5 之前）没有服务时限计时表（ADR-091）。
			`DROP TABLE ` + n.SysSchema + `.sla_clock`,
		} {
			if _, err := tx.Exec(ctx, q); err != nil {
				return err
			}
		}
		return nil
	}))
	super, err := pgx.Connect(ctx, d.superDSN)
	require.NoError(t, err)
	defer super.Close(ctx)
	_, err = super.Exec(ctx, `INSERT INTO platform.app (id, key, name, status, created_by, created_at) VALUES ($1, $2, $2, 'active', $3, now())`,
		uuid.New(), key, store.SystemUserID)
	require.NoError(t, err)
	_, err = super.Exec(ctx, `UPDATE platform.setting SET value = '18' WHERE key = $1`, store.SettingPGMajor)
	require.NoError(t, err)
	// M2 时期已有的角色成员与审批待办
	member, inst, task := uuid.New(), uuid.New(), uuid.New()
	_, err = super.Exec(ctx, `INSERT INTO `+n.SysSchema+`.role_binding (role_id, subject_type, subject_id, created_by, created_at)
VALUES ('rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R5', 'user', $1, $2, now())`, member, store.SystemUserID)
	require.NoError(t, err)
	_, err = super.Exec(ctx, `INSERT INTO `+n.SysSchema+`.approval_instance (id, approval_id, dsl_version, object_id, record_id, purpose, initiator_id, status, current_step, created_at)
VALUES ($1, 'apv_x', 1, 'obj_x', $2, '{"type":"transition","name":"submit"}', $3, 'running', 'review', now())`, inst, uuid.New(), member)
	require.NoError(t, err)
	_, err = super.Exec(ctx, `INSERT INTO `+n.SysSchema+`.approval_task (id, instance_id, step, assignee_id, status, created_at)
VALUES ($1, $2, 'review', $3, 'pending', now())`, task, inst, member)
	require.NoError(t, err)
	// 已发布的 DSL 是旧版本 v1alpha1（第 5.2.2 节：upgrade 转换为存储版本并重新发布）。
	_, err = super.Exec(ctx, `INSERT INTO `+n.SysSchema+`.dsl_version (id, version_no, status, content, sources, content_hash, created_by, created_at, updated_by, updated_at)
VALUES ($1, 1, 'published', $2, $3, 'h', $4, now(), $4, now())`, uuid.New(),
		`{"resources":[{"apiVersion":"paas.example.com/v1alpha1","kind":"Role","metadata":{"name":"sales","title":"销售","id":"rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R5"},"spec":{}}]}`,
		`{"rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R5":"apiVersion: paas.example.com/v1alpha1\nkind: Role\nmetadata:\n  name: sales\n  title: 销售\n  id: rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R5\nspec: {}\n"}`,
		store.SystemUserID)
	require.NoError(t, err)
	_, err = super.Exec(ctx, `UPDATE `+n.SysSchema+`.current_state SET published_version_no = 1`)
	require.NoError(t, err)
	published := func() (ver int, src string) {
		require.NoError(t, super.QueryRow(ctx, `SELECT s.published_version_no, v.sources::text FROM `+n.SysSchema+`.current_state s
			JOIN `+n.SysSchema+`.dsl_version v ON v.version_no = s.published_version_no`).Scan(&ver, &src))
		return
	}

	hasState := func() bool {
		var ok bool
		require.NoError(t, super.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = $1::regclass
			AND attname = 'state' AND NOT attisdropped)`, n.SysSchema+".flow_instance").Scan(&ok))
		return ok
	}
	major := func() string {
		var v string
		require.NoError(t, super.QueryRow(ctx, `SELECT value::text FROM platform.setting WHERE key = $1`, store.SettingPGMajor).Scan(&v))
		return v
	}
	args := []string{"upgrade", "--config", d.configPath, "--admin-url", d.adminURL, "--admin-db-password-file", filepath.Join(d.dir, "admin_db_pw")}

	out, err := runCmd(t, &deps{environ: []string{}}, append(args, "--dry-run")...)
	require.NoError(t, err, out)
	assert.Contains(t, out, "平台库结构已是最新")
	assert.Contains(t, out, key)
	assert.Contains(t, out, "18 → 19")
	assert.False(t, hasState(), "--dry-run 不修改")
	assert.Equal(t, "18", major())
	assert.Contains(t, out, "将把应用 "+key+" 的 DSL 转换为存储版本 v1")
	ver, _ := published()
	assert.Equal(t, 1, ver, "--dry-run 不转换 DSL")

	for i := 0; i < 2; i++ {
		out, err = runCmd(t, &deps{environ: []string{}}, args...)
		require.NoError(t, err, out)
		assert.Contains(t, out, "升级完成", out)
		assert.True(t, hasState(), "补齐 flow_instance.state")
		assert.Equal(t, "19", major())
		if i == 0 {
			assert.Contains(t, out, "已把应用 "+key+" 的 DSL 转换为存储版本 v1 并发布为版本 2", out)
		} else {
			assert.NotContains(t, out, "转换为存储版本", "已是存储版本时不再转换")
		}
		ver, src := published()
		assert.Equal(t, 2, ver)
		assert.Contains(t, src, "paas.example.com/v1\\n")
		assert.NotContains(t, src, "v1alpha1")
	}
	// M3 新列已补齐（ADR-071、ADR-072～075），已有数据取默认值；按部门授予后同一成员可在多个部门各有一条绑定。
	var scope *uuid.UUID
	var children bool
	require.NoError(t, super.QueryRow(ctx, `SELECT scope_dept_id, scope_include_children FROM `+n.SysSchema+`.role_binding WHERE subject_id = $1`, member).
		Scan(&scope, &children))
	assert.Nil(t, scope)
	assert.False(t, children)
	var kind string
	var branch, delegated *string
	require.NoError(t, super.QueryRow(ctx, `SELECT kind, branch, delegated_from::text FROM `+n.SysSchema+`.approval_task WHERE id = $1`, task).
		Scan(&kind, &branch, &delegated))
	assert.Equal(t, "approve", kind, "旧待办为审批任务")
	assert.Nil(t, branch)
	assert.Nil(t, delegated)
	var pk bool
	require.NoError(t, super.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = $1::regclass AND contype = 'p')`,
		n.SysSchema+".role_binding").Scan(&pk))
	assert.False(t, pk, "原主键改为含部门的唯一索引")
	for _, d := range []uuid.UUID{uuid.New(), uuid.New()} {
		_, err = super.Exec(ctx, `INSERT INTO `+n.SysSchema+`.role_binding (role_id, subject_type, subject_id, created_by, created_at, scope_dept_id)
VALUES ('rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R5', 'user', $1, $2, now(), $3)`, member, store.SystemUserID, d)
		require.NoError(t, err, "同一成员按不同部门授予")
	}
	_, err = super.Exec(ctx, `INSERT INTO `+n.SysSchema+`.role_binding (role_id, subject_type, subject_id, created_by, created_at)
VALUES ('rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R5', 'user', $1, $2, now())`, member, store.SystemUserID)
	require.Error(t, err, "普通授予仍唯一")

	// M4 系统表 inbound_log 已补齐，应用运行角色可写入（ADR-089 升级兼容）。
	var inboundLog bool
	require.NoError(t, super.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, n.SysSchema+".inbound_log").Scan(&inboundLog))
	assert.True(t, inboundLog, "升级补齐 inbound_log")
	// M5 系统表 sla_clock 已补齐（ADR-091 升级兼容）。
	var slaClock bool
	require.NoError(t, super.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, n.SysSchema+".sla_clock").Scan(&slaClock))
	assert.True(t, slaClock, "升级补齐 sla_clock")

	// 审计哈希链已启用（EnsureAuditChain，可重复执行）。
	ac, err := store.AppAuditChain(key)
	require.NoError(t, err)
	var chain bool
	require.NoError(t, super.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, ac.Head).Scan(&chain))
	assert.True(t, chain)

	// 未配置嵌入接口时不涉及语义检索向量表。
	assert.NotContains(t, out, "向量表")

	// 配置了 search.embedding 时为每个应用执行 semantic.EnsureTable（第 13.3 节建表时机）；
	// pgvector 不可用时为空操作，可用时建 search_vec。
	embEnv := []string{"ZEOKEEL_SEARCH__EMBEDDING__BASE_URL=http://embed.test/v1", "ZEOKEEL_SEARCH__EMBEDDING__MODEL=m",
		"ZEOKEEL_SEARCH__EMBEDDING__DIMENSIONS=8"}
	out, err = runCmd(t, &deps{environ: embEnv}, append(args, "--dry-run")...)
	require.NoError(t, err, out)
	assert.Contains(t, out, "将检查应用 "+key+" 的语义检索向量表（维度 8）", out)
	out, err = runCmd(t, &deps{environ: embEnv}, args...)
	require.NoError(t, err, out)
	assert.Contains(t, out, "已检查应用 "+key+" 的语义检索向量表（维度 8）", out)
	var pgvector, vec bool
	require.NoError(t, super.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'vector')`).Scan(&pgvector))
	require.NoError(t, super.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, n.SysSchema+".search_vec").Scan(&vec))
	assert.Equal(t, pgvector, vec, "pgvector 可用时建向量表，否则为空操作")
}

// TestUpgradeTestEnv：zeokeel upgrade 同样补齐各应用测试环境（"<key>@test"）的系统表（第 15.4 节、ADR-102）。
// 走查发现 asset@test 的 approval_task 缺 M3 新列，待办对账查询 t.kind 报 42703。
func TestUpgradeTestEnv(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	key := uniqueKey("upgt")
	ref := key + store.TestRefSuffix
	tn, err := store.AppNamesFor(ref)
	require.NoError(t, err)

	mig, err := pgxpool.New(ctx, d.migratorDSN)
	require.NoError(t, err)
	defer mig.Close()
	for _, r := range []string{key, ref} {
		n, err := store.AppNamesFor(r)
		require.NoError(t, err)
		require.NoError(t, store.CreateAppRoles(ctx, mig, r))
		require.NoError(t, store.CreateAppSchemas(ctx, mig, r))
		require.NoError(t, store.GrantAppPrivileges(ctx, mig, r))
		require.NoError(t, store.MigratorTx(ctx, mig, store.MigratorTxOptions{Role: n.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
			return sysdb.CreateSystemTables(ctx, tx, r, time.Now())
		}))
	}
	// 测试环境是 M2 时期建的：approval_task 没有 M3 新列，也没有 M5 的 sla_clock。
	require.NoError(t, store.MigratorTx(ctx, mig, store.MigratorTxOptions{Role: tn.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		for _, q := range []string{
			`DROP INDEX ` + tn.SysSchema + `.ix_approval_task_delegated`,
			`ALTER TABLE ` + tn.SysSchema + `.approval_task DROP COLUMN branch, DROP COLUMN kind, DROP COLUMN delegated_from,
  DROP COLUMN field_values, DROP COLUMN read_at, DROP COLUMN superseded_at`,
			`DROP TABLE ` + tn.SysSchema + `.sla_clock`,
		} {
			if _, err := tx.Exec(ctx, q); err != nil {
				return err
			}
		}
		return nil
	}))
	super, err := pgx.Connect(ctx, d.superDSN)
	require.NoError(t, err)
	defer super.Close(ctx)
	_, err = super.Exec(ctx, `INSERT INTO platform.app (id, key, name, status, created_by, created_at, test_env_status) VALUES ($1, $2, $2, 'active', $3, now(), 'ready')`,
		uuid.New(), key, store.SystemUserID)
	require.NoError(t, err)

	args := []string{"upgrade", "--config", d.configPath, "--admin-url", d.adminURL, "--admin-db-password-file", filepath.Join(d.dir, "admin_db_pw")}
	out, err := runCmd(t, &deps{environ: []string{}}, append(args, "--dry-run")...)
	require.NoError(t, err, out)
	assert.Contains(t, out, "将升级应用 "+ref+" 的系统表", out)

	out, err = runCmd(t, &deps{environ: []string{}}, args...)
	require.NoError(t, err, out)
	assert.Contains(t, out, "已升级应用 "+ref+" 的系统表", out)
	var hasKind, hasSLA bool
	require.NoError(t, super.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = $1::regclass
		AND attname = 'kind' AND NOT attisdropped)`, tn.SysSchema+".approval_task").Scan(&hasKind))
	assert.True(t, hasKind, "测试环境 approval_task 补齐 kind")
	require.NoError(t, super.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, tn.SysSchema+".sla_clock").Scan(&hasSLA))
	assert.True(t, hasSLA, "测试环境补齐 sla_clock")
}
