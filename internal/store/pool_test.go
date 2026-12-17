package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestPoolLimitsDefaults(t *testing.T) {
	l := PoolLimitsFor(PoolSizes{}, 2, true)
	if l.Runtime != 8 || l.Worker != 8 || l.Migrator != 4 || l.Listen != 1 || l.MigratorLock != 4 {
		t.Fatalf("worker 实例默认值错误: %+v", l)
	}
	l = PoolLimitsFor(PoolSizes{}, 16, false)
	if l.Runtime != 64 || l.Worker != 0 || l.Migrator != 1 || l.MigratorLock != 0 {
		t.Fatalf("非 worker 实例默认值错误: %+v", l)
	}
	l = PoolLimitsFor(PoolSizes{RuntimeMax: 20, WorkerMax: 3, MigratorMax: 2}, 16, true)
	if l.Runtime != 20 || l.Worker != 3 || l.Migrator != 2 {
		t.Fatalf("配置值应覆盖默认: %+v", l)
	}
	if l.Total() != 20+3+2+1+4 {
		t.Fatalf("Total = %d", l.Total())
	}
}

func TestBuildPoolConfig(t *testing.T) {
	c, err := buildPoolConfig("postgres://zeokeel_runtime@db:5432/zeokeel?sslmode=disable", "pw", "inst1", PoolRuntime, 12)
	if err != nil {
		t.Fatal(err)
	}
	if c.MaxConns != 12 || c.MinConns != 0 ||
		c.MaxConnLifetime != 30*time.Minute || c.MaxConnLifetimeJitter != 5*time.Minute ||
		c.MaxConnIdleTime != 5*time.Minute || c.HealthCheckPeriod != time.Minute ||
		c.ConnConfig.ConnectTimeout != 5*time.Second {
		t.Fatalf("连接池设置与第 4.3 节不一致: %+v", c)
	}
	if c.ConnConfig.RuntimeParams["application_name"] != "zeokeel/inst1/runtime" {
		t.Fatalf("application_name = %q", c.ConnConfig.RuntimeParams["application_name"])
	}
	if c.ConnConfig.Password != "pw" {
		t.Fatal("密码应来自密码文件")
	}
	if c.ConnConfig.DefaultQueryExecMode != pgx.QueryExecModeCacheDescribe {
		t.Fatal("runtime 池应使用 CacheDescribe")
	}
	m, _ := buildPoolConfig("postgres://zeokeel_migrator@db/zeokeel", "", "inst1", PoolMigrator, 4)
	// migrator 池执行 DDL 并在 DDL 之间运行同一文本、结果类型不同的预检查询：不缓存语句与描述
	if m.ConnConfig.DefaultQueryExecMode != pgx.QueryExecModeDescribeExec {
		t.Fatalf("migrator 池应使用 DescribeExec，实际 %v", m.ConnConfig.DefaultQueryExecMode)
	}
	if _, err := buildPoolConfig("::bad", "", "i", PoolRuntime, 1); err == nil {
		t.Fatal("非法 URL 应报错")
	}
}

func TestPoolLimitsLockBudget(t *testing.T) {
	// migrator-lock 预算 = 迁移锁名额 + 测试环境锁名额（第 4.3 节、ADR-034），与队列并发无关
	if MigrationLockSlots+TestEnvLockSlots != 4 {
		t.Fatalf("独立锁连接名额 = %d + %d，应共 4", MigrationLockSlots, TestEnvLockSlots)
	}
	l := PoolLimitsFor(PoolSizes{}, 1, true)
	if l.MigratorLock != MigrationLockSlots+TestEnvLockSlots {
		t.Fatalf("worker 实例 migrator-lock 预算 = %d", l.MigratorLock)
	}
	if l.Total() != 8+8+4+1+4 {
		t.Fatalf("Total = %d", l.Total())
	}
}

func TestLockSlotsQueue(t *testing.T) {
	s := newLockSlots(2)
	r1, err := s.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	// 名额用尽：排队等待，取消即返回
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("名额用尽时应等待至取消, got %v", err)
	}
	got := make(chan error, 1)
	go func() {
		_, err := s.acquire(context.Background())
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("名额用尽时不应立即返回: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	r1() // 释放一个名额，排队者继续
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("释放名额后排队者仍在等待")
	}
	r1() // 重复释放无效
	ctx2, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	if _, err := s.acquire(ctx2); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("重复释放不应多出名额, got %v", err)
	}
}
