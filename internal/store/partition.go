package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// PartitionTable 描述一张按时间范围分区的表（第 4.5.5 节，ADR-525）。
// 分区命名为 <表名>_<yyyymm>（按月）或 <表名>_<yyyymmdd>（按天），另有兜底分区 <表名>_default。
type PartitionTable struct {
	Schema, Table string
	Monthly       bool
	Ahead         int // 预建的未来周期数（月或天）
}

// Qualified 返回带 schema 的表名（未加引号，用于 to_regclass）。
func (p PartitionTable) Qualified() string { return p.Schema + "." + p.Table }

func (p PartitionTable) ident() string { return pgx.Identifier{p.Schema, p.Table}.Sanitize() }

// DefaultPartitionName 是兜底分区名。
func (p PartitionTable) DefaultPartitionName() string { return p.Table + "_default" }

// PlatformPartitions 是平台库的全部分区表（ADR-525：统一登记，安装、升级、启动与每日维护都按此清单预建分区）。
// 不存在的表（旧版本尚未迁移）跳过。
var PlatformPartitions = []PartitionTable{
	{Schema: PlatformSchema, Table: "audit", Monthly: true, Ahead: 3},
	{Schema: PlatformSchema, Table: "call_log", Ahead: 7},
	{Schema: PlatformSchema, Table: "sandbox_egress", Monthly: true, Ahead: 3},
	{Schema: PlatformSchema, Table: "agent_activity", Monthly: true, Ahead: 3},
	// 计费明细与资金流水（迁移 0078，ADR-528）：只分区、不按分区删除（明细按 billing.usage_retention_days 逐行清理，流水永久保留）
	{Schema: PlatformSchema, Table: "usage_record", Monthly: true, Ahead: 3},
	{Schema: PlatformSchema, Table: "billing_ledger", Monthly: true, Ahead: 3},
	// 运行记录（迁移 0079，ADR-530）：保留期满（retention.records_days）按分区删除，历史分区按行删除
	{Schema: PlatformSchema, Table: "notification", Monthly: true, Ahead: 3},
	{Schema: PlatformSchema, Table: "connector_call", Monthly: true, Ahead: 3},
	{Schema: PlatformSchema, Table: "sandbox_exec_result", Monthly: true, Ahead: 3},
	{Schema: PlatformSchema, Table: "user_runtime_event", Monthly: true, Ahead: 3},
	{Schema: PlatformSchema, Table: "agent_auto_rule_hit", Monthly: true, Ahead: 3},
}

// AppPartitions 返回应用系统 schema 的分区表。
func AppPartitions(sysSchema string) []PartitionTable {
	return []PartitionTable{
		{Schema: sysSchema, Table: "audit", Monthly: true, Ahead: 3},
		{Schema: sysSchema, Table: "record_history", Monthly: true, Ahead: 3},
		{Schema: sysSchema, Table: "inbound_log", Monthly: true, Ahead: 3}, // ADR-532
	}
}

// PeriodStart 返回 t 所在周期（月或天，UTC）的起点。
func PeriodStart(t time.Time, monthly bool) time.Time {
	u := t.UTC()
	if monthly {
		return time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

func periodAdd(t time.Time, monthly bool, k int) time.Time {
	if monthly {
		return t.AddDate(0, k, 0)
	}
	return t.AddDate(0, 0, k)
}

func (p PartitionTable) layout() string {
	if p.Monthly {
		return "200601"
	}
	return "20060102"
}

// PartitionName 返回从 start 开始的周期分区名。
func (p PartitionTable) PartitionName(start time.Time) string {
	return p.Table + "_" + start.Format(p.layout())
}

// IsPartitioned 报告表是否存在且为分区表。
func IsPartitioned(ctx context.Context, q DBTX, qualified string) (bool, error) {
	var ok bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_partitioned_table WHERE partrelid = to_regclass($1))`, qualified).Scan(&ok); err != nil {
		return false, fmt.Errorf("检查分区表 %s: %w", qualified, err)
	}
	return ok, nil
}

// partitionKey 返回分区表的分区列名（单列范围分区）。
func partitionKey(ctx context.Context, q DBTX, p PartitionTable) (string, error) {
	var col string
	err := q.QueryRow(ctx, `SELECT a.attname FROM pg_partitioned_table pt
JOIN pg_attribute a ON a.attrelid = pt.partrelid AND a.attnum = pt.partattrs[0]
WHERE pt.partrelid = to_regclass($1)`, p.Qualified()).Scan(&col)
	if err != nil {
		return "", fmt.Errorf("读取 %s 的分区列: %w", p.Qualified(), err)
	}
	return col, nil
}

// EnsurePartitions 创建兜底分区，以及 now 所在周期起之后 ahead 个周期的分区（可重复执行）。
// 兜底分区里落在新分区范围内的行（维护任务曾长期未运行）在同一事务内搬进新分区后再挂上，不丢行（ADR-525）。
// 调用方以表 owner 身份在事务中执行（搬行与挂分区要么都成功、要么都不生效）；表不存在或不是分区表时返回错误。
func EnsurePartitions(ctx context.Context, q DBTX, p PartitionTable, now time.Time, ahead int) error {
	def := pgx.Identifier{p.Schema, p.DefaultPartitionName()}.Sanitize()
	if _, err := q.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+def+` PARTITION OF `+p.ident()+` DEFAULT`); err != nil {
		return fmt.Errorf("创建兜底分区 %s: %w", def, err)
	}
	key, err := partitionKey(ctx, q, p)
	if err != nil {
		return err
	}
	legacyUpper, hasLegacy, err := LegacyUpperBound(ctx, q, p)
	if err != nil {
		return err
	}
	// 先锁住兜底分区：否则把行搬走之后、挂上新分区之前，新写入的同范围的行又落进兜底分区，挂分区时报约束冲突。
	// 只阻塞落进兜底分区的写入（正常写入落在各自的分区上），到事务结束释放。
	if _, err := q.Exec(ctx, `LOCK TABLE `+def+` IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return fmt.Errorf("锁定兜底分区 %s: %w", def, err)
	}
	periods := map[time.Time]bool{}
	start := PeriodStart(now, p.Monthly)
	for k := 0; k <= ahead; k++ {
		periods[periodAdd(start, p.Monthly, k)] = true
	}
	// 维护停摆期间落进兜底分区的过去周期，也补建分区把行搬过去（过期的随后由维护删除）
	unit := "day"
	if p.Monthly {
		unit = "month"
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT date_trunc('`+unit+`', `+pgx.Identifier{key}.Sanitize()+` AT TIME ZONE 'UTC') FROM `+def)
	if err != nil {
		return fmt.Errorf("读取兜底分区 %s: %w", def, err)
	}
	stray, err := pgx.CollectRows(rows, pgx.RowTo[time.Time])
	if err != nil {
		return fmt.Errorf("读取兜底分区 %s: %w", def, err)
	}
	for _, t := range stray {
		periods[time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)] = true
	}
	ordered := make([]time.Time, 0, len(periods))
	for t := range periods {
		ordered = append(ordered, t)
	}
	slices.SortFunc(ordered, func(a, b time.Time) int { return a.Compare(b) })
	for _, from := range ordered {
		if hasLegacy && from.Before(legacyUpper) {
			continue // 历史分区已覆盖（ADR-528）
		}
		if err := ensurePartition(ctx, q, p, key, from, periodAdd(from, p.Monthly, 1)); err != nil {
			return err
		}
	}
	return nil
}

const partitionBoundLayout = "2006-01-02 15:04:05+00"

func ensurePartition(ctx context.Context, q DBTX, p PartitionTable, key string, from, to time.Time) error {
	name := p.PartitionName(from)
	part := pgx.Identifier{p.Schema, name}.Sanitize()
	var exists bool
	if err := q.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, part).Scan(&exists); err != nil {
		return fmt.Errorf("检查分区 %s: %w", part, err)
	}
	if exists {
		return nil
	}
	def := pgx.Identifier{p.Schema, p.DefaultPartitionName()}.Sanitize()
	col := pgx.Identifier{key}.Sanitize()
	bounds := fmt.Sprintf("FOR VALUES FROM (%s) TO (%s)", quoteLiteral(from.Format(partitionBoundLayout)), quoteLiteral(to.Format(partitionBoundLayout)))
	var stray bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+def+` WHERE `+col+` >= $1 AND `+col+` < $2)`, from, to).Scan(&stray); err != nil {
		return fmt.Errorf("检查兜底分区 %s: %w", def, err)
	}
	if !stray {
		if _, err := q.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+part+` PARTITION OF `+p.ident()+` `+bounds); err != nil {
			return fmt.Errorf("创建分区 %s: %w", part, err)
		}
		return nil
	}
	cols, err := partitionColumns(ctx, q, p)
	if err != nil {
		return err
	}
	stmts := []string{
		`CREATE TABLE ` + part + ` (LIKE ` + p.ident() + ` INCLUDING DEFAULTS INCLUDING CONSTRAINTS)`,
		`WITH moved AS (DELETE FROM ` + def + ` WHERE ` + col + ` >= ` + quoteLiteral(from.Format(partitionBoundLayout)) +
			` AND ` + col + ` < ` + quoteLiteral(to.Format(partitionBoundLayout)) + ` RETURNING ` + cols + `) INSERT INTO ` + part + ` (` + cols + `) SELECT ` + cols + ` FROM moved`,
		`ALTER TABLE ` + p.ident() + ` ATTACH PARTITION ` + part + ` ` + bounds,
	}
	for _, s := range stmts {
		if _, err := q.Exec(ctx, s); err != nil {
			return fmt.Errorf("把兜底分区的行搬进新分区 %s: %w", part, err)
		}
	}
	return nil
}

// LegacyPartitionName 是已有表改为分区表时原表挂成的历史分区名（ADR-528）。
func (p PartitionTable) LegacyPartitionName() string { return p.Table + "_legacy" }

// LegacyUpperBound 返回历史分区 <表>_legacy 的上界（FOR VALUES FROM (MINVALUE) TO (上界)）；没有历史分区时 ok 为 false。
func LegacyUpperBound(ctx context.Context, q DBTX, p PartitionTable) (upper time.Time, ok bool, err error) {
	var t *time.Time
	err = q.QueryRow(ctx, `SELECT (regexp_match(pg_get_expr(c.relpartbound, c.oid), 'TO \(''([^'']+)''\)'))[1]::timestamptz
FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
WHERE i.inhparent = to_regclass($1) AND c.relname = $2`, p.Qualified(), p.LegacyPartitionName()).Scan(&t)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("读取 %s 的历史分区上界: %w", p.Qualified(), err)
	}
	if t == nil {
		return time.Time{}, false, nil
	}
	return t.UTC(), true, nil
}

// partitionColumns 返回父表的全部普通列（已加引号、逗号分隔，按列号）。
func partitionColumns(ctx context.Context, q DBTX, p PartitionTable) (string, error) {
	rows, err := q.Query(ctx, `SELECT attname FROM pg_attribute
WHERE attrelid = to_regclass($1) AND attnum > 0 AND NOT attisdropped AND attgenerated = '' ORDER BY attnum`, p.Qualified())
	if err != nil {
		return "", fmt.Errorf("读取 %s 的列: %w", p.Qualified(), err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", fmt.Errorf("读取 %s 的列: %w", p.Qualified(), err)
	}
	if len(names) == 0 {
		return "", fmt.Errorf("%s 没有列", p.Qualified())
	}
	for i, n := range names {
		names[i] = pgx.Identifier{n}.Sanitize()
	}
	return strings.Join(names, ", "), nil
}

// ExpiredPartitions 返回整个周期都早于 cutoff 的分区名（不含兜底分区与命名不合规则的分区）。
func ExpiredPartitions(ctx context.Context, q DBTX, p PartitionTable, cutoff time.Time) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
WHERE i.inhparent = to_regclass($1) ORDER BY c.relname`, p.Qualified())
	if err != nil {
		return nil, fmt.Errorf("列出 %s 的分区: %w", p.Qualified(), err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("列出 %s 的分区: %w", p.Qualified(), err)
	}
	var out []string
	for _, name := range names {
		suffix, ok := strings.CutPrefix(name, p.Table+"_")
		if !ok {
			continue
		}
		from, err := time.Parse(p.layout(), suffix)
		if err != nil {
			continue
		}
		if !periodAdd(from, p.Monthly, 1).After(cutoff) {
			out = append(out, name)
		}
	}
	return out, nil
}

// DropPartition 分离并删除一个分区。表有兜底分区时 PG 不允许 DETACH … CONCURRENTLY，
// 这里用普通 DETACH（短暂持有父表锁），调用方应设置 lock_timeout，拿不到锁时下次维护再删。
func DropPartition(ctx context.Context, q DBTX, p PartitionTable, name string) error {
	if name == p.DefaultPartitionName() {
		return errors.New("不能删除兜底分区")
	}
	part := pgx.Identifier{p.Schema, name}.Sanitize()
	if _, err := q.Exec(ctx, `ALTER TABLE `+p.ident()+` DETACH PARTITION `+part); err != nil {
		return fmt.Errorf("分离分区 %s: %w", part, err)
	}
	if _, err := q.Exec(ctx, `DROP TABLE `+part); err != nil {
		return fmt.Errorf("删除分区 %s: %w", part, err)
	}
	return nil
}

// AnalyzePartitionedParents 对 schema 中全部顶层分区表执行 ANALYZE (SKIP_LOCKED) ONLY（ADR-538）：autovacuum
// 只分析各分区，不分析分区表的父表，父表的统计（跨分区查询的行数估计）要定期手动收集。ONLY 只更新父表的统计
// （仍对全部分区采样），不重复分析各分区。调用方以表 owner 身份在事务中执行。返回已分析的表名。
func AnalyzePartitionedParents(ctx context.Context, q DBTX, schema string) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relkind = 'p' AND NOT c.relispartition ORDER BY c.relname`, schema)
	if err != nil {
		return nil, fmt.Errorf("列出 %s 的分区表: %w", schema, err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("列出 %s 的分区表: %w", schema, err)
	}
	for _, name := range names {
		t := pgx.Identifier{schema, name}.Sanitize()
		if _, err := q.Exec(ctx, `ANALYZE (SKIP_LOCKED) ONLY `+t); err != nil {
			return nil, fmt.Errorf("分析 %s: %w", t, err)
		}
	}
	return names, nil
}
