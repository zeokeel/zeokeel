package store

import (
	"context"
	_ "embed"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// HashPartitions 是按所属对象哈希分区的分区数（ADR-531：用户确认 32 个）。
const HashPartitions = 32

// HashPartitionSpec 是一张按所属对象哈希分区的表。
type HashPartitionSpec struct{ Table, Key string }

// AppHashPartitions 是应用系统 schema 中按所属对象哈希分区的表（ADR-533）：流程步骤按流程实例、审批任务按审批实例、
// 过账台账按源单。建表与升级时由 sysdb 调用 HashPartitionTable（新建时表为空，旧应用复制数据）。
var AppHashPartitions = []HashPartitionSpec{
	{Table: "flow_step", Key: "instance_id"},
	{Table: "approval_task", Key: "instance_id"},
	{Table: "posting_entry", Key: "source_id"},
}

// EnsureAppHashPartitions 对 sysSchema 中的 AppHashPartitions 逐个执行 HashPartitionTable（可重复执行）。
func EnsureAppHashPartitions(ctx context.Context, tx pgx.Tx, sysSchema string) error {
	for _, h := range AppHashPartitions {
		if err := HashPartitionTable(ctx, tx, sysSchema, h.Table, h.Key); err != nil {
			return err
		}
	}
	return nil
}

//go:embed hashpartition.sql
var hashPartitionSQL string

// HashPartitionTable 把普通表 schema.table 改为按 key 哈希分区（HashPartitions 个分区 <表>_p00…），复制数据后删掉原表；
// 主键不含 key 时补上，唯一约束、索引、外键、CHECK、默认值与授权按原表重建。已是分区表时不做任何事（可重复执行，ADR-533）。
// 调用方负责在事务内、以表的 owner 执行；耗时与表的数据量成正比。
func HashPartitionTable(ctx context.Context, tx pgx.Tx, schema, table, key string) error {
	sql := strings.NewReplacer(
		"{{schema}}", quoteLiteral(schema),
		"{{table}}", quoteLiteral(table),
		"{{key}}", quoteLiteral(key),
		"{{parts}}", strconv.Itoa(HashPartitions),
	).Replace(hashPartitionSQL)
	if _, err := tx.Exec(ctx, sql); err != nil {
		return fmt.Errorf("把 %s.%s 改为哈希分区: %w", schema, table, err)
	}
	return nil
}
