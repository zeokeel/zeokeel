package store

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/run"
)

// PoolName 是连接池名，用于 application_name 与实例登记（第 4.3 节）。
type PoolName string

// 第 4.3 节的连接池与独立连接。
const (
	PoolRuntime      PoolName = "runtime"
	PoolWorker       PoolName = "worker"
	PoolMigrator     PoolName = "migrator"
	PoolListen       PoolName = "listen"
	PoolMigratorLock PoolName = "migrator_lock"
)

// PoolSizes 是配置 database.pool.*；0 表示默认值。
type PoolSizes struct {
	RuntimeMax  int
	WorkerMax   int
	MigratorMax int
}

// PoolLimits 是本实例各连接池的上限，写入 platform.instance.pools 用于连接预算检查。
type PoolLimits struct {
	Runtime      int `json:"runtime"`
	Worker       int `json:"worker"`
	Migrator     int `json:"migrator"`
	Listen       int `json:"listen"`
	MigratorLock int `json:"migrator_lock"`
}

// Total 返回连接数之和。
func (l PoolLimits) Total() int { return l.Runtime + l.Worker + l.Migrator + l.Listen + l.MigratorLock }

// 每个实例同时持有的 migrator-lock 独立连接上限（第 4.3 节、ADR-034）。迁移锁与测试环境锁名额分开：
// 测试环境操作持有测试环境锁期间还要执行迁移（再取一条迁移锁连接），共用名额时测试环境操作可占满名额而自锁。
// 超过上限的操作排队等待（可取消），不失败。
const (
	MigrationLockSlots = 2
	TestEnvLockSlots   = 2
)

// PoolLimitsFor 按第 4.3 节计算默认值：runtime = max(8, 4 × CPU)；worker 8（仅 worker 实例）；
// migrator 4（不含 worker 的实例为 1）；listen 1；migrator-lock = 迁移锁名额 + 测试环境锁名额（仅 worker 实例）。
func PoolLimitsFor(s PoolSizes, numCPU int, worker bool) PoolLimits {
	l := PoolLimits{Runtime: s.RuntimeMax, Listen: 1}
	if l.Runtime <= 0 {
		l.Runtime = max(8, 4*numCPU)
	}
	if worker {
		l.Worker = s.WorkerMax
		if l.Worker <= 0 {
			l.Worker = 8
		}
		l.Migrator = s.MigratorMax
		if l.Migrator <= 0 {
			l.Migrator = 4
		}
		l.MigratorLock = MigrationLockSlots + TestEnvLockSlots
	} else {
		l.Migrator = 1
	}
	return l
}

func buildPoolConfig(url, password, instanceID string, name PoolName, maxConns int) (*pgxpool.Config, error) {
	c, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("解析数据库 URL（%s 池）: %w", name, err)
	}
	if password != "" {
		c.ConnConfig.Password = password
	}
	c.MaxConns = int32(maxConns)
	c.MinConns = 0
	c.MaxConnLifetime = 30 * time.Minute
	c.MaxConnLifetimeJitter = 5 * time.Minute
	c.MaxConnIdleTime = 5 * time.Minute
	c.HealthCheckPeriod = time.Minute
	c.ConnConfig.ConnectTimeout = 5 * time.Second
	c.ConnConfig.RuntimeParams["application_name"] = ApplicationName(instanceID, name)
	c.ConnConfig.DefaultQueryExecMode = QueryExecModeFor(name)
	return c, nil
}

// QueryExecModeFor 返回连接池的语句执行模式（第 4.3 节）：runtime、worker 池只缓存结果描述（快照变化后 Reset）；
// migrator 类连接在 DDL 前后执行文本相同、结果类型不同的查询（迁移预检），既不缓存语句也不缓存描述，
// 否则会出现 "cached plan must not change result type"。
func QueryExecModeFor(name PoolName) pgx.QueryExecMode {
	switch name {
	case PoolRuntime, PoolWorker:
		return pgx.QueryExecModeCacheDescribe
	case PoolMigrator, PoolMigratorLock:
		return pgx.QueryExecModeDescribeExec
	}
	return pgx.QueryExecModeCacheStatement
}

// ApplicationName 返回 zeokeel/<实例 ID>/<池名>。
func ApplicationName(instanceID string, name PoolName) string {
	return "zeokeel/" + instanceID + "/" + string(name)
}

// PoolConfig 是建立连接池所需的配置。
type PoolConfig struct {
	RuntimeURL       string
	RuntimePassword  string
	MigratorURL      string
	MigratorPassword string
	InstanceID       string
	Sizes            PoolSizes
	NumCPU           int
	Worker           bool // server.roles 含 worker
}

// Pools 是本实例的连接池。
type Pools struct {
	Runtime  *pgxpool.Pool
	Worker   *pgxpool.Pool // 不含 worker 角色时为 nil
	Migrator *pgxpool.Pool
	Limits   PoolLimits

	listenCfg *pgx.ConnConfig
	lockCfg   *pgx.ConnConfig
	migSlots  lockSlots // 迁移锁名额
	envSlots  lockSlots // 测试环境锁名额
}

// lockSlots 是独立锁连接的名额（计数信号量）；nil 表示不限。
type lockSlots chan struct{}

func newLockSlots(n int) lockSlots { return make(lockSlots, n) }

// acquire 等待一个名额（ctx 取消即返回错误），返回只生效一次的释放函数。
func (s lockSlots) acquire(ctx context.Context) (func(), error) {
	if s == nil {
		return func() {}, nil
	}
	select {
	case s <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("等待 migrator-lock 连接名额: %w", ctx.Err())
	}
	var once sync.Once
	return func() { once.Do(func() { <-s }) }, nil
}

// OpenPools 建立 runtime、worker、migrator 池（不预先建立连接）。
func OpenPools(ctx context.Context, cfg PoolConfig) (*Pools, error) {
	limits := PoolLimitsFor(cfg.Sizes, cfg.NumCPU, cfg.Worker)
	p := &Pools{Limits: limits, migSlots: newLockSlots(MigrationLockSlots), envSlots: newLockSlots(TestEnvLockSlots)}
	open := func(url, pw string, name PoolName, n int) (*pgxpool.Pool, error) {
		c, err := buildPoolConfig(url, pw, cfg.InstanceID, name, n)
		if err != nil {
			return nil, err
		}
		pool, err := pgxpool.NewWithConfig(ctx, c)
		if err != nil {
			return nil, fmt.Errorf("建立 %s 池: %w", name, err)
		}
		return pool, nil
	}
	var err error
	if p.Runtime, err = open(cfg.RuntimeURL, cfg.RuntimePassword, PoolRuntime, limits.Runtime); err != nil {
		return nil, err
	}
	if cfg.Worker {
		if p.Worker, err = open(cfg.RuntimeURL, cfg.RuntimePassword, PoolWorker, limits.Worker); err != nil {
			p.Close()
			return nil, err
		}
	}
	if p.Migrator, err = open(cfg.MigratorURL, cfg.MigratorPassword, PoolMigrator, limits.Migrator); err != nil {
		p.Close()
		return nil, err
	}
	lc, err := buildPoolConfig(cfg.RuntimeURL, cfg.RuntimePassword, cfg.InstanceID, PoolListen, 1)
	if err != nil {
		p.Close()
		return nil, err
	}
	p.listenCfg = lc.ConnConfig
	mc, err := buildPoolConfig(cfg.MigratorURL, cfg.MigratorPassword, cfg.InstanceID, PoolMigratorLock, 1)
	if err != nil {
		p.Close()
		return nil, err
	}
	p.lockCfg = mc.ConnConfig
	return p, nil
}

// ListenConnConfig 返回 listen 独立连接的配置（zeokeel_runtime）。
func (p *Pools) ListenConnConfig() *pgx.ConnConfig { return p.listenCfg.Copy() }

// ConnectMigratorLock 建立一条持有迁移 advisory lock 的 migrator-lock 独立连接（不来自连接池，第 6.7 节）；
// 调用方负责关闭，关闭即归还名额。名额（MigrationLockSlots）用尽时排队等待。
func (p *Pools) ConnectMigratorLock(ctx context.Context) (*pgx.Conn, error) {
	return p.connectLock(ctx, p.migSlots)
}

// ConnectTestEnvLock 建立一条持有测试环境锁的 migrator-lock 独立连接（第 6.20 节、ADR-034）；
// 调用方负责关闭，关闭即归还名额。名额（TestEnvLockSlots）用尽时排队等待。
func (p *Pools) ConnectTestEnvLock(ctx context.Context) (*pgx.Conn, error) {
	return p.connectLock(ctx, p.envSlots)
}

func (p *Pools) connectLock(ctx context.Context, slots lockSlots) (*pgx.Conn, error) {
	release, err := slots.acquire(ctx)
	if err != nil {
		return nil, err
	}
	c, err := pgx.ConnectConfig(ctx, p.lockCfg.Copy())
	if err != nil {
		release()
		return nil, fmt.Errorf("建立 migrator-lock 连接: %w", err)
	}
	// 连接关闭（调用方 Close 或连接断开）后归还名额
	done := c.PgConn().CleanupDone()
	run.Go(context.WithoutCancel(ctx), "migrator-lock-slot", func(context.Context) error {
		<-done
		release()
		return nil
	}, run.LogError)
	return c, nil
}

// ResetDescribeCache 在 DSL 发布或快照变化后丢弃 runtime、worker 池缓存的语句描述（第 4.3 节）。
func (p *Pools) ResetDescribeCache() {
	p.Runtime.Reset()
	if p.Worker != nil {
		p.Worker.Reset()
	}
}

// Close 关闭全部连接池。
func (p *Pools) Close() {
	for _, pool := range []*pgxpool.Pool{p.Runtime, p.Worker, p.Migrator} {
		if pool != nil {
			pool.Close()
		}
	}
}

// MinServerVersionNum 是支持的最低 PostgreSQL 版本（19.0）。
const MinServerVersionNum = 190000

// CheckServerVersion 检查 PG 版本 ≥ 19.0（启动第 3 步、doctor），返回 server_version_num。
func CheckServerVersion(ctx context.Context, q DBTX) (int, error) {
	var v int
	if err := q.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&v); err != nil {
		return 0, fmt.Errorf("读取 PG 版本: %w", err)
	}
	if v < MinServerVersionNum {
		return v, fmt.Errorf("PostgreSQL 版本 %d 低于要求的 19.0", v)
	}
	return v, nil
}

// VerifyStartup 执行启动第 3 步的检查：PG 版本与平台库结构版本（以 zeokeel_platform_rw 读取）。
func VerifyStartup(ctx context.Context, runtime Beginner, bin []Migration) error {
	return InTx(ctx, runtime, TxOptions{Role: RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := CheckServerVersion(ctx, tx); err != nil {
			return err
		}
		return CheckSchemaVersion(ctx, tx, bin)
	})
}
