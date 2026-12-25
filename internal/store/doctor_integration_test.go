package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func checkByID(t *testing.T, cs []Check, id string) Check {
	t.Helper()
	for _, c := range cs {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("缺少检查项 %s", id)
	return Check{}
}

func TestDoctor(t *testing.T) {
	d := newDeployment(t)
	ctx := context.Background()
	mig := newPool(t, d.migratorDSN)
	rt := newPool(t, d.runtimeDSN)
	provisionApp(t, mig, "crm")
	provisionApp(t, mig, "crm@test") // 测试环境的三个功能角色与授权（第 4.1、6.20.1 节）
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	err := InTx(ctx, rt, TxOptions{Role: RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.app (id, key, name, status, created_by, created_at)
VALUES ('0193b2c4-0000-7000-8000-0000000000c1', 'crm', 'CRM', 'active', $1, now())`, SystemUserID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.app SET test_env_status = 'ready' WHERE key = 'crm'`); err != nil {
			return err
		}
		return RegisterInstance(ctx, tx, Instance{ID: "0193b2c4-0000-7000-8000-0000000000e1", Hostname: "h", Version: "v",
			Roles: []string{"api", "worker"}, Pools: PoolLimitsFor(PoolSizes{}, 1, true), StartedAt: time.Now(), LastSeen: time.Now()})
	})
	if err != nil {
		t.Fatal(err)
	}
	bin, _ := PlatformMigrations()
	opts := DoctorOptions{Migrations: bin, Now: now}

	all := []string{"pg_version", "schema_version", "scram", "role_attributes", "role_membership", "single_deployment",
		"connection_budget", "clock_skew", "settings", "pg_upgrade", "partitions", "bloat"}

	for _, db := range []struct {
		name string
		b    Beginner
		role string
	}{{"migrator", mig, RolePlatformOwner}, {"runtime", rt, RolePlatformRW}} {
		t.Run("健康部署全部通过/"+db.name, func(t *testing.T) {
			o := opts
			o.PlatformRole = db.role
			cs, err := Doctor(ctx, db.b, o)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range all {
				c := checkByID(t, cs, id)
				if c.Status != StatusOK {
					t.Errorf("%s: %s %s %v", id, c.Status, c.Message, c.Details)
				}
			}
			// PG 参数建议只是提示：测试容器 random_page_cost 为默认的 4，应给出建议（ADR-538）
			if c := checkByID(t, cs, "pg_tuning"); c.Status != StatusInfo || !strings.Contains(strings.Join(c.Details, "\n"), "random_page_cost") {
				t.Errorf("pg_tuning: %s %s %v", c.Status, c.Message, c.Details)
			}
			// 预算计入 worker 实例的全部独立锁连接名额（迁移锁 + 测试环境锁，第 4.3 节、ADR-034）
			if c := checkByID(t, cs, "connection_budget"); !strings.Contains(c.Message, "1 个实例的连接池上限 25 ") {
				t.Errorf("connection_budget 应按 8+8+4+1+4 = 25 计: %s", c.Message)
			}
		})
	}

	// 注入故障
	super := mustConnect(t, d.superDSN)
	defer super.Close(ctx)
	sdb := mustConnect(t, withUser(t, d.superDSN, "postgres", "postgres", d.db))
	defer sdb.Close(ctx)
	for _, s := range []string{
		`ALTER ROLE zeokeel_runtime CREATEDB`,
		`ALTER ROLE zeokeel_app_crm_rw BYPASSRLS`,
		`GRANT zeokeel_platform_owner TO zeokeel_runtime`,
		`CREATE ROLE zeokeel_app_zzz_rw NOLOGIN`,
		`CREATE DATABASE zeokeel_other OWNER zeokeel_admin`,
	} {
		if _, err := super.Exec(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		c := mustConnect(t, d.superDSN)
		defer c.Close(context.Background())
		_, _ = c.Exec(context.Background(), `DROP DATABASE IF EXISTS zeokeel_other`)
	})
	for _, s := range []string{
		`REVOKE zeokeel_migrator FROM zeokeel_admin GRANTED BY zeokeel_admin`,
		`DELETE FROM platform.setting WHERE key = 'dsl.api_group'`,
		`DELETE FROM platform.data_key`,
		`DROP TABLE platform.audit_202703`,
		`DROP TABLE platform.call_log_default`,
		`INSERT INTO platform.audit (id, at, capability_id, outcome) VALUES (gen_random_uuid(), '2099-01-01', 'probe', 'ok')`,
		`UPDATE platform.instance SET pools = '{"runtime": 100000}'`,
		`UPDATE platform.setting SET value = '18' WHERE key = 'pg.last_major_version'`,
	} {
		if _, err := sdb.Exec(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	// 统计信息异步刷新：等兜底分区的行数出现在 pg_stat_all_tables 中
	for i := 0; i < 50; i++ {
		var n int64
		if err := sdb.QueryRow(ctx, `SELECT coalesce((SELECT n_live_tup FROM pg_stat_all_tables WHERE schemaname = 'platform' AND relname = 'audit_default'), 0)`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	o := opts
	o.PlatformRole = RolePlatformOwner
	cs, err := Doctor(ctx, mig, o)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Status{
		"role_attributes":   StatusError,
		"role_membership":   StatusError,
		"single_deployment": StatusError,
		"settings":          StatusError,
		"partitions":        StatusWarning,
		"connection_budget": StatusWarning,
		"pg_version":        StatusOK,
		"schema_version":    StatusOK,
	}
	for id, st := range want {
		c := checkByID(t, cs, id)
		if c.Status != st {
			t.Errorf("%s: status = %s, want %s (%s %v)", id, c.Status, st, c.Message, c.Details)
		}
	}
	// 兜底分区（ADR-525）：缺少时提示；兜底分区里有行说明分区维护没有及时运行
	pc := checkByID(t, cs, "partitions")
	joined := strings.Join(pc.Details, "\n")
	if !strings.Contains(joined, "platform.call_log_default") || !strings.Contains(joined, "platform.audit_default") {
		t.Errorf("分区检查应列出缺少的兜底分区与有数据的兜底分区: %v", pc.Details)
	}
	// datlocprovider：测试镜像为 libc，不提示
	if c := checkByID(t, cs, "pg_upgrade"); c.Status != StatusOK {
		t.Errorf("libc provider 不应提示: %+v", c)
	}
	t.Log(FormatChecks(cs))
}
