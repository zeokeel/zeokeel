package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 迁移 0078_partition_billing（ADR-528）：已有的 usage_record、billing_ledger 改为按月分区。原表改名为 <表>_legacy
// 作为历史分区挂上（不复制数据），覆盖到升级当月月底；之后的数据进按月分区。数据、主键序列、权限、行锁都照常。
func TestBillingPartitionMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	all, err := PlatformMigrations()
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(all, func(m Migration) bool { return m.Name == "partition_billing" })
	if idx < 0 || all[idx].Version != 78 {
		t.Fatal("缺少迁移 0078_partition_billing")
	}
	c := newCluster(t)
	ctx := context.Background()
	admin := mustConnect(t, c.adminDSN)
	defer admin.Close(ctx)
	opts := testBootstrapOptions()
	opts.Migrations = all[:idx]
	res, err := Bootstrap(ctx, admin, opts)
	if err != nil {
		t.Fatal(err)
	}
	sdb := mustConnect(t, withUser(t, c.superDSN, "postgres", "postgres", c.db))
	defer sdb.Close(ctx)

	now := time.Now().UTC()
	account := uuid.New()
	if _, err := sdb.Exec(ctx, `INSERT INTO platform.billing_account (id, owner_type, owner_id, period, budget, updated_at)
VALUES ($1, 'org', $1, date_trunc('month', now())::date, 100, now())`, account); err != nil {
		t.Fatal(err)
	}
	var lastUsage int64
	for _, at := range []time.Time{now.AddDate(-2, 0, 0), now.AddDate(0, -1, 0), now} {
		if err := sdb.QueryRow(ctx, `INSERT INTO platform.usage_record (at, user_id, purpose, model_id, currency, price_snapshot)
VALUES ($1, $2, 'personal', 'm', 'CNY', '{}') RETURNING id`, at, res.AdminUserID).Scan(&lastUsage); err != nil {
			t.Fatal(err)
		}
		if _, err := sdb.Exec(ctx, `INSERT INTO platform.billing_ledger (at, account_id, kind, amount, actor) VALUES ($1, $2, 'topup', 1, $3)`,
			at, account, res.AdminUserID); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := UpgradePlatform(ctx, admin, all); err != nil {
		t.Fatalf("升级: %v", err)
	}

	nextMonth := time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	for _, tbl := range []string{"usage_record", "billing_ledger"} {
		ok, err := IsPartitioned(ctx, sdb, "platform."+tbl)
		if err != nil || !ok {
			t.Fatalf("%s 应为分区表: %v", tbl, err)
		}
		var total, legacy int
		if err := sdb.QueryRow(ctx, `SELECT count(*) FROM platform.`+tbl).Scan(&total); err != nil {
			t.Fatal(err)
		}
		if err := sdb.QueryRow(ctx, `SELECT count(*) FROM platform.`+tbl+`_legacy`).Scan(&legacy); err != nil {
			t.Fatal(err)
		}
		if total != 3 || legacy != 3 {
			t.Fatalf("%s：数据应原样保留在历史分区：共 %d，历史分区 %d", tbl, total, legacy)
		}
		upper, ok, err := LegacyUpperBound(ctx, sdb, PartitionTable{Schema: PlatformSchema, Table: tbl, Monthly: true})
		// 迁移按升级时的数据库当前月计算上界；测试的 now 与 UpgradePlatform 之间恰好跨月时，上界会再晚一个月（仍是月初）。
		if err != nil || !ok || (!upper.Equal(nextMonth) && !upper.Equal(nextMonth.AddDate(0, 1, 0))) {
			t.Fatalf("%s：历史分区应覆盖到升级当月的下月初（%v 或 %v）：%v %v %v", tbl, nextMonth, nextMonth.AddDate(0, 1, 0), upper, ok, err)
		}
		if !regExistsOn(t, sdb, "platform."+tbl+"_"+nextMonth.Format("200601")) || !regExistsOn(t, sdb, "platform."+tbl+"_default") {
			t.Fatalf("%s：应预建下月分区与兜底分区", tbl)
		}
	}

	// 以运行时角色写入：本月的行进历史分区，下月的行进按月分区；主键序列延续；按 id 加行锁、结算更新照常
	err = pgx.BeginFunc(ctx, sdb, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+RolePlatformRW); err != nil {
			return err
		}
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO platform.usage_record (at, user_id, purpose, model_id, currency, price_snapshot)
VALUES ($1, $2, 'personal', 'm', 'CNY', '{}') RETURNING id`, nextMonth.Add(time.Hour), res.AdminUserID).Scan(&id); err != nil {
			return err
		}
		if id <= lastUsage {
			t.Errorf("主键序列应延续：新 id %d，原最大 %d", id, lastUsage)
		}
		var settled bool
		if err := tx.QueryRow(ctx, `SELECT settled FROM platform.usage_record WHERE id = $1 FOR UPDATE`, lastUsage).Scan(&settled); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.usage_record SET settled = true WHERE id = $1`, lastUsage); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM platform.usage_record WHERE id = $1`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.billing_ledger (at, account_id, kind, amount, actor) VALUES ($1, $2, 'topup', 1, $3)`,
			nextMonth.Add(time.Hour), account, res.AdminUserID)
		return err
	})
	if err != nil {
		t.Fatalf("以运行时角色读写: %v", err)
	}
	var n int
	if err := sdb.QueryRow(ctx, `SELECT count(*) FROM platform.billing_ledger_`+nextMonth.Format("200601")).Scan(&n); err != nil || n != 1 {
		t.Fatalf("下月的流水应写进按月分区: %d %v", n, err)
	}
	// 用途约束仍在
	if _, err := sdb.Exec(ctx, `INSERT INTO platform.usage_record (at, user_id, purpose, model_id, currency, price_snapshot)
VALUES (now(), $1, 'other', 'm', 'CNY', '{}')`, res.AdminUserID); err == nil {
		t.Fatal("未知 purpose 应被拒绝")
	}
	// 以后的迁移按惯例在父表上替换 purpose 约束（新增用途）：历史分区与按月分区一起生效
	if _, err := sdb.Exec(ctx, `ALTER TABLE platform.usage_record DROP CONSTRAINT usage_record_purpose_check;
ALTER TABLE platform.usage_record ADD CONSTRAINT usage_record_purpose_check CHECK (purpose IN ('personal', 'zk_new'))`); err != nil {
		t.Fatalf("替换 purpose 约束: %v", err)
	}
	if _, err := sdb.Exec(ctx, `INSERT INTO platform.usage_record (at, user_id, purpose, model_id, currency, price_snapshot)
VALUES (now(), $1, 'zk_new', 'm', 'CNY', '{}')`, res.AdminUserID); err != nil {
		t.Fatalf("新用途写入历史分区: %v", err)
	}
	// doctor 的分区检查不把历史分区覆盖的月份报为缺失
	mig := newPool(t, withUser(t, c.superDSN, RoleMigrator, res.MigratorPassword, c.db))
	cs, err := Doctor(ctx, mig, DoctorOptions{Migrations: all, Now: now, PlatformRole: RolePlatformOwner})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range checkByID(t, cs, "partitions").Details {
		if d == "platform.usage_record_"+now.Format("200601") || d == "platform.billing_ledger_"+now.Format("200601") {
			t.Errorf("历史分区覆盖的月份不应报缺失: %s", d)
		}
	}
}

// 新装（表为空）不留历史分区。
func TestBillingPartitionFreshInstall(t *testing.T) {
	now := testBootstrapOptions().Now.UTC()
	d := newDeploymentWithNow(t, now)
	ctx := context.Background()
	sdb := mustConnect(t, withUser(t, d.superDSN, "postgres", "postgres", d.db))
	defer sdb.Close(ctx)
	for _, tbl := range []string{"usage_record", "billing_ledger"} {
		ok, err := IsPartitioned(ctx, sdb, "platform."+tbl)
		if err != nil || !ok {
			t.Fatalf("%s 应为分区表: %v", tbl, err)
		}
		if regExistsOn(t, sdb, "platform."+tbl+"_legacy") {
			t.Fatalf("新装的 %s 不应有历史分区", tbl)
		}
		// 断言与安装时间（固定 2026-12-10）同月，不能用真实当前月：跨月后安装预建的分区不包含当前月。
		if !regExistsOn(t, sdb, "platform."+tbl+"_"+now.Format("200601")) {
			t.Fatalf("新装的 %s 应有当月分区", tbl)
		}
	}
}

func regExistsOn(t *testing.T, conn *pgx.Conn, name string) bool {
	t.Helper()
	var ok bool
	if err := conn.QueryRow(context.Background(), `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}
