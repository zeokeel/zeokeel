package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestBootstrapFullFlow(t *testing.T) {
	d := newDeployment(t)
	ctx := context.Background()
	super := mustConnect(t, d.superDSN)
	defer super.Close(ctx)
	sdb := mustConnect(t, withUser(t, d.superDSN, "postgres", "postgres", d.db))
	defer sdb.Close(ctx)

	t.Run("登录角色属性", func(t *testing.T) {
		type attrs struct{ login, createrole, bypass, createdb, super bool }
		want := map[string]attrs{
			RoleAdmin:         {true, true, true, false, false},
			RoleMigrator:      {true, true, true, false, false},
			RoleRuntime:       {true, false, false, false, false},
			RolePlatformOwner: {false, false, false, false, false},
			RolePlatformRW:    {false, false, false, false, false},
		}
		for r, w := range want {
			var a attrs
			err := super.QueryRow(ctx, `SELECT rolcanlogin, rolcreaterole, rolbypassrls, rolcreatedb, rolsuper FROM pg_roles WHERE rolname = $1`, r).
				Scan(&a.login, &a.createrole, &a.bypass, &a.createdb, &a.super)
			if err != nil || a != w {
				t.Errorf("%s 属性 = %+v, want %+v (%v)", r, a, w, err)
			}
		}
	})

	t.Run("SCRAM 密码可登录", func(t *testing.T) {
		for _, dsn := range []string{d.migratorDSN, d.runtimeDSN} {
			c := mustConnect(t, dsn)
			c.Close(ctx)
		}
		var pw string
		_ = super.QueryRow(ctx, `SELECT rolpassword FROM pg_authid WHERE rolname = 'zeokeel_runtime'`).Scan(&pw)
		if !strings.HasPrefix(pw, "SCRAM-SHA-256$4096:") {
			t.Fatalf("runtime 密码不是 SCRAM 校验串: %q", pw)
		}
		if strings.Contains(pw, d.res.RuntimePassword) {
			t.Fatal("明文不得出现")
		}
	})

	t.Run("成员关系", func(t *testing.T) {
		type m struct {
			role, member     string
			inherit, setRole bool
		}
		rows, _ := super.Query(ctx, `SELECT r.rolname, u.rolname, m.inherit_option, m.set_option
FROM pg_auth_members m JOIN pg_roles r ON r.oid = m.roleid JOIN pg_roles u ON u.oid = m.member
WHERE NOT m.admin_option`)
		got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (m, error) {
			var x m
			return x, r.Scan(&x.role, &x.member, &x.inherit, &x.setRole)
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range []m{
			{RoleMigrator, RoleAdmin, false, true},
			{RolePlatformOwner, RoleAdmin, false, true},
			{RolePlatformOwner, RoleMigrator, false, true},
			{RolePlatformRW, RoleRuntime, false, true},
			{"pg_read_all_stats", RoleMigrator, true, true},
		} {
			if !slices.Contains(got, w) {
				t.Errorf("缺少成员关系 %+v；实际 %+v", w, got)
			}
		}
	})

	t.Run("schema 与对象属主", func(t *testing.T) {
		var owner string
		_ = sdb.QueryRow(ctx, `SELECT nspowner::regrole::text FROM pg_namespace WHERE nspname = 'platform'`).Scan(&owner)
		if owner != RolePlatformOwner {
			t.Fatalf("platform 属主 = %s", owner)
		}
		bad := queryStrings(t, sdb, `SELECT relname::text FROM pg_class WHERE relnamespace = 'platform'::regnamespace AND relowner <> 'zeokeel_platform_owner'::regrole`)
		if len(bad) > 0 {
			t.Fatalf("属主不是 platform_owner 的对象: %v", bad)
		}
		var pubUsage bool
		_ = sdb.QueryRow(ctx, `SELECT has_schema_privilege('zeokeel_runtime', 'public', 'USAGE')`).Scan(&pubUsage)
		if pubUsage {
			t.Fatal("public schema 应撤销 PUBLIC 的 USAGE")
		}
		var dbCreate bool
		_ = sdb.QueryRow(ctx, `SELECT has_database_privilege('zeokeel_migrator', current_database(), 'CREATE')`).Scan(&dbCreate)
		if !dbCreate {
			t.Fatal("migrator 应有 CREATE ON DATABASE")
		}
	})

	t.Run("全部平台表与 rw 权限", func(t *testing.T) {
		tables := queryStrings(t, sdb, `SELECT relname::text FROM pg_class WHERE relnamespace = 'platform'::regnamespace AND relkind IN ('r','p') AND NOT relispartition ORDER BY 1`)
		want := []string{"agent_activity", "agent_auto_rule", "agent_auto_rule_hit", "agent_blackboard", "agent_checkpoint", "agent_conversation_presence", "agent_file_cleanup", "agent_file_origin", "agent_file_version", "agent_grant_token", "agent_memory", "agent_profile",
			"agent_routine", "agent_routine_run", "agent_shell_job", "agent_task", "agent_task_event", "agent_task_session_executing", "agent_task_spawn_key", "agent_turn_record", "agent_wechat_binding", "agent_wechat_inbound", "agent_wechat_outbox", "agent_wechat_pending", "agent_workspace_state",
			"ai_channel", "ai_model", "api_token", "app", "approval_delegate", "assistant_conversation", "assistant_feedback", "assistant_message", "audit", "audit_chain", "billing_account",
			"billing_daily", "billing_ledger", "bot", "bot_channel", "bot_conversation", "bot_conversation_key", "bot_message", "bot_message_external", "browser_confirmation", "browser_device", "browser_pairing", "browser_presence",
			"browser_relay", "calendar", "calendar_day", "call_log", "connector_account", "connector_call", "connector_grant", "connector_option", "connector_package", "connector_session_off",
			"data_key", "department", "department_closure", "enterprise_app_credential", "fed_credential", "fed_oauth_state", "fed_personal_oauth_flow", "fed_personal_server", "fed_personal_session_off", "fed_server",
			"fed_tool", "group_member", "groups", "handover", "idempotency", "idp", "instance", "job", "kb", "kb_admin",
			"kb_compile", "kb_grant", "kb_page", "kb_page_version", "kb_source", "kb_source_blob", "login_failure", "mcp_grant", "model_price", "notification",
			"notify_pref", "oauth_auth_request", "oauth_client", "oauth_consent", "oauth_grant", "pending_confirmation", "position", "quota_usage", "role_binding", "runtime_uid",
			"sandbox_egress", "sandbox_exec_result", "schedule_state", "schema_migration", "setting", "signing_key", "skill", "skill_grant", "skill_user_pref", "todo",
			"ui_appearance", "usage_daily", "usage_record", "user_closure", "user_department", "user_identity", "user_position", "user_runtime", "user_runtime_event", "user_runtime_limit", "users", "web_session",
			"webauthn_credential"}
		if !slices.Equal(tables, want) {
			t.Fatalf("平台表 = %v", tables)
		}
		for _, tb := range want {
			var sel, ins, upd, del bool
			_ = sdb.QueryRow(ctx, `SELECT has_table_privilege('zeokeel_platform_rw', $1, 'SELECT'), has_table_privilege('zeokeel_platform_rw', $1, 'INSERT'),
  has_table_privilege('zeokeel_platform_rw', $1, 'UPDATE'), has_table_privilege('zeokeel_platform_rw', $1, 'DELETE')`, "platform."+tb).
				Scan(&sel, &ins, &upd, &del)
			switch tb {
			case "schema_migration":
				if !sel || ins || upd || del {
					t.Errorf("%s: rw 只应有 SELECT", tb)
				}
			case "audit_chain":
				if !sel || !ins || !upd || del {
					t.Errorf("%s: rw 应有 SELECT, INSERT, UPDATE（链头只前进，不删除）", tb)
				}
			case "api_token":
				if !sel || !ins || !upd || del {
					t.Errorf("%s: rw 应有 SELECT, INSERT, UPDATE（令牌只吊销不删除）", tb)
				}
			case "audit", "call_log":
				if !sel || !ins || upd || del {
					t.Errorf("%s: rw 只应有 SELECT, INSERT（审计只能追加）", tb)
				}
			case "usage_daily":
				if !sel || !ins || upd || !del {
					t.Errorf("%s: rw 应有 SELECT, INSERT, DELETE（日账本按日删除后重算，ADR-282）", tb)
				}
			case "usage_record":
				if !sel || !ins || !upd || !del {
					t.Errorf("%s: rw 应有 DML（明细按保留期清理，ADR-282）", tb)
				}
			case "model_price", "billing_account", "billing_daily":
				if !sel || !ins || !upd || del {
					t.Errorf("%s: rw 应有 SELECT, INSERT, UPDATE（计费数据不删除）", tb)
				}
			case "agent_task_session_executing", "agent_task_spawn_key", "bot_message_external":
				if !sel || !ins || upd || !del {
					t.Errorf("%s: rw 应有 SELECT, INSERT, DELETE（唯一约束辅助表只增删，ADR-534）", tb)
				}
			case "billing_ledger":
				if !sel || !ins || upd || del {
					t.Errorf("%s: rw 只应有 SELECT, INSERT（资金流水只增）", tb)
				}
			default:
				if !sel || !ins || !upd || !del {
					t.Errorf("%s: rw 应有 DML", tb)
				}
			}
		}
		var rls int
		_ = sdb.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relnamespace = 'platform'::regnamespace AND relrowsecurity`).Scan(&rls)
		if rls != 0 {
			t.Fatal("平台表不启用 RLS")
		}
	})

	t.Run("分区", func(t *testing.T) {
		parts := queryStrings(t, sdb, `SELECT c.relname::text FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
WHERE i.inhparent = 'platform.audit'::regclass ORDER BY 1`)
		if !slices.Equal(parts, []string{"audit_202612", "audit_202701", "audit_202702", "audit_202703", "audit_default"}) {
			t.Fatalf("audit 分区 = %v", parts)
		}
		parts = queryStrings(t, sdb, `SELECT c.relname::text FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
WHERE i.inhparent = 'platform.call_log'::regclass ORDER BY 1`)
		if len(parts) != 9 || parts[0] != "call_log_20261210" || parts[7] != "call_log_20261217" || parts[8] != "call_log_default" {
			t.Fatalf("call_log 分区 = %v", parts)
		}
	})

	t.Run("种子数据", func(t *testing.T) {
		rt := newPool(t, d.runtimeDSN)
		err := InTx(ctx, rt, TxOptions{Role: RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
			sys, err := GetUser(ctx, tx, SystemUserID)
			if err != nil {
				return err
			}
			if sys.Username != "system" || !sys.IsService || sys.PasswordHash != nil || sys.Status != "active" {
				t.Errorf("system 用户错误: %+v", sys)
			}
			adm, err := GetUser(ctx, tx, d.res.AdminUserID)
			if err != nil {
				return err
			}
			if adm.Username != "admin" || adm.IsService || adm.PasswordHash == nil {
				t.Errorf("首个管理员错误: %+v", adm)
			}
			var n int
			_ = tx.QueryRow(ctx, `SELECT count(*) FROM platform.role_binding WHERE role = 'platform_admin' AND subject_type = 'user' AND subject_id = $1`, d.res.AdminUserID).Scan(&n)
			if n != 1 {
				t.Error("首个管理员应绑定 platform_admin")
			}
			g, err := GetSettingString(ctx, tx, SettingAPIGroup)
			if err != nil || g != "zeokeel.com" {
				t.Errorf("dsl.api_group = %q %v", g, err)
			}
			dep, err := GetSettingString(ctx, tx, SettingDeploymentID)
			if err != nil || len(dep) != 26 || dep != d.res.DeploymentID {
				t.Errorf("deployment_id = %q %v", dep, err)
			}
			keys, err := ListDataKeys(ctx, tx)
			if err != nil || len(keys) != 1 || keys[0].ID != PlatformHMACKeyID {
				t.Errorf("data_key = %+v %v", keys, err)
			}
			var ver int
			_ = tx.QueryRow(ctx, `SELECT max(version) FROM platform.schema_migration`).Scan(&ver)
			if ver != d.res.SchemaVersion || ver < 1 {
				t.Errorf("schema_migration 版本 = %d", ver)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("二次 init 拒绝", func(t *testing.T) {
		admin := mustConnect(t, d.adminDSN)
		defer admin.Close(ctx)
		_, err := Bootstrap(ctx, admin, testBootstrapOptions())
		if !errors.Is(err, ErrAlreadyInitialized) {
			t.Fatalf("二次 init 应返回 ErrAlreadyInitialized, got %v", err)
		}
	})

	t.Run("启动检查", func(t *testing.T) {
		rt := newPool(t, d.runtimeDSN)
		bin, _ := PlatformMigrations()
		if err := VerifyStartup(ctx, rt, bin); err != nil {
			t.Fatal(err)
		}
		more := append(slices.Clone(bin), Migration{Version: len(bin) + 1, Name: "x", SQL: "SELECT 1", Checksum: "c"})
		if err := VerifyStartup(ctx, rt, more); !errors.Is(err, ErrSchemaTooOld) {
			t.Fatalf("二进制更新时应要求 upgrade, got %v", err)
		}
	})
}

func TestBootstrapRejectsAndRollsBack(t *testing.T) {
	c := newCluster(t)
	ctx := context.Background()
	admin := mustConnect(t, c.adminDSN)
	defer admin.Close(ctx)

	bad := testBootstrapOptions()
	bad.APIGroup = "nodot"
	if _, err := Bootstrap(ctx, admin, bad); err == nil {
		t.Fatal("非法 api-group 应拒绝")
	}
	bad = testBootstrapOptions()
	bad.DataKeys = nil
	if _, err := Bootstrap(ctx, admin, bad); err == nil {
		t.Fatal("缺少 dek_platform_hmac 应拒绝")
	}

	failing := testBootstrapOptions()
	failing.Seed = func(ctx context.Context, tx pgx.Tx) error { return errors.New("boom") }
	if _, err := Bootstrap(ctx, admin, failing); err == nil {
		t.Fatal("种子失败应返回错误")
	}
	roles := queryStrings(t, admin, `SELECT rolname::text FROM pg_roles WHERE rolname LIKE 'zeokeel\_%' AND rolname <> 'zeokeel_admin'`)
	if len(roles) != 0 {
		t.Fatalf("失败后应整体回滚，残留角色: %v", roles)
	}
	var schemaExists bool
	_ = admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'platform')`).Scan(&schemaExists)
	if schemaExists {
		t.Fatal("失败后不应残留 platform schema")
	}

	// 回滚后可以重新 init
	if _, err := Bootstrap(ctx, admin, testBootstrapOptions()); err != nil {
		t.Fatalf("回滚后重新 init: %v", err)
	}
}

func TestBootstrapRequiresAdminConnection(t *testing.T) {
	c := newCluster(t)
	ctx := context.Background()
	super := mustConnect(t, withUser(t, c.superDSN, "postgres", "postgres", c.db))
	defer super.Close(ctx)
	if _, err := Bootstrap(ctx, super, testBootstrapOptions()); err == nil || !strings.Contains(err.Error(), RoleAdmin) {
		t.Fatalf("非 zeokeel_admin 连接应拒绝, got %v", err)
	}
}

func TestUpgradePlatform(t *testing.T) {
	now := time.Now().UTC()
	// 用当前时间安装，预建分区与随后 UpgradePlatform 的 time.Now() 处于同一周期；
	// 否则测试固定 BootstrapOptions.Now=2026-12-10 与真实时间跨月后，要删除的“远期分区”根本不存在。
	d := newDeploymentWithNow(t, now)
	ctx := context.Background()
	admin := mustConnect(t, d.adminDSN)
	defer admin.Close(ctx)
	bin, _ := PlatformMigrations()
	// 升级也预建分区（ADR-525）：去掉兜底分区与远期分区后升级应补齐
	// +2 个月留一个月余量，测试跨月运行时仍落在安装与升级两边的预建范围内。
	future := time.Date(now.Year(), now.Month()+2, 1, 0, 0, 0, 0, time.UTC).Format("200601")
	gone := []string{"call_log_default", "audit_default", "sandbox_egress_" + future, "agent_activity_" + future}
	{
		sdb := mustConnect(t, withUser(t, d.superDSN, "postgres", "postgres", d.db))
		for _, p := range gone {
			if _, err := sdb.Exec(ctx, `DROP TABLE platform.`+p); err != nil {
				t.Fatal(err)
			}
		}
		sdb.Close(ctx)
	}

	done, err := UpgradePlatform(ctx, admin, bin)
	if err != nil || len(done) != 0 {
		t.Fatalf("无新迁移时应为空: %v %v", done, err)
	}
	chk := mustConnect(t, withUser(t, d.superDSN, "postgres", "postgres", d.db))
	defer chk.Close(ctx)
	for _, p := range gone {
		var ok bool
		if err := chk.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, "platform."+p).Scan(&ok); err != nil || !ok {
			t.Errorf("升级后应补齐分区 platform.%s", p)
		}
	}
	next := Migration{Version: len(bin) + 1, Name: "add_x", SQL: "CREATE TABLE platform.upgrade_probe (id int PRIMARY KEY);", Checksum: "sum"}
	more := append(slices.Clone(bin), next)
	pend, err := PendingMigrations(ctx, admin, more)
	if err != nil || len(pend) != 1 || pend[0].Version != next.Version {
		t.Fatalf("PendingMigrations = %v %v", pend, err)
	}
	done, err = UpgradePlatform(ctx, admin, more)
	if err != nil || len(done) != 1 {
		t.Fatalf("UpgradePlatform: %v %v", done, err)
	}
	sdb := mustConnect(t, withUser(t, d.superDSN, "postgres", "postgres", d.db))
	defer sdb.Close(ctx)
	var owner string
	if err := sdb.QueryRow(ctx, `SELECT relowner::regrole::text FROM pg_class WHERE oid = 'platform.upgrade_probe'::regclass`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if owner != RolePlatformOwner {
		t.Fatalf("升级创建的对象属主 = %s", owner)
	}
	// 旧二进制（同一大版本）仍可启动
	rt := newPool(t, d.runtimeDSN)
	if err := VerifyStartup(ctx, rt, bin); err != nil {
		t.Fatalf("同一大版本的旧二进制应允许启动: %v", err)
	}
	// 已执行迁移内容被修改
	changed := slices.Clone(more)
	changed[0].Checksum = "tampered"
	if _, err := UpgradePlatform(ctx, admin, changed); !errors.Is(err, ErrSchemaChecksum) {
		t.Fatalf("校验和不符应报错, got %v", err)
	}
}
