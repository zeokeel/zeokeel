package exec

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/introspect"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// RehearseInput 是一次迁移预演的输入（第 6.6.5 节）。计划与模型都使用正式的 schema 名，由预演改写。
type RehearseInput struct {
	Key      string
	Timezone string
	Cur      *physical.Model // 当前快照的物理模型（据此在临时 schema 中重建结构）
	CurApp   *dsl.App        // 当前发布的 DSL（没有时为 nil）
	Target   *physical.Model // 目标物理模型（预演结束后与临时 schema 的实际结构比对）
	Plan     *plan.Plan      // 要预演的计划
	// SampleRows 是每张表从生产表抽样复制的行数（0 = 只有结构）。抽样数据使有数据依赖的步骤
	// （类型转换、NOT NULL、唯一索引、发布前回填）在预演中真实执行；抽样外的行仍由预检负责。
	SampleRows int
	Suffix     string // 临时 schema 的随机后缀；为空时随机生成（测试可指定）
}

// Rehearsal 是预演报告。
type Rehearsal struct {
	Shadow      string           `json:"shadow"` // 临时业务 schema 名（已删除）
	OK          bool             `json:"ok"`
	DurationMs  int64            `json:"durationMs"`
	SampleRows  map[string]int64 `json:"sampleRows,omitempty"` // 表名 → 抽样复制（去掉悬空引用后）的行数
	Steps       []RehearsalStep  `json:"steps"`
	Differences []string         `json:"differences,omitempty"` // 预演后的结构与目标模型的阻止性差异
	Error       string           `json:"error,omitempty"`
}

// RehearsalStep 是一个计划步骤的预演结果。
type RehearsalStep struct {
	Seq        int             `json:"seq"`
	Kind       string          `json:"kind"`
	Phase      string          `json:"phase"`
	DurationMs int64           `json:"durationMs"`
	Skipped    string          `json:"skipped,omitempty"` // 跳过的原因
	Rows       int64           `json:"rows,omitempty"`    // 回填更新的行数
	Locks      []RehearsalLock `json:"locks,omitempty"`   // 步骤事务持有的表级锁（表名已还原为正式名）
	Statement  string          `json:"statement,omitempty"`
	Error      string          `json:"error,omitempty"`
}

// RehearsalLock 是一个表级锁。
type RehearsalLock struct {
	Table string `json:"table"`
	Mode  string `json:"mode"`
}

// 预演中跳过的步骤及原因（第 6.6.5 节：跳过回填、备份、写快照、NOTIFY）。
// bounded: 只读常量表，初始化后不再写入。
var rehearsalSkips = map[string]string{
	plan.StepBackup:             "预演不备份",
	plan.StepBackfillCalc:       "计算字段回填由数据模块在发布后执行，预演不执行",
	plan.StepBackfillBlindIndex: "盲索引回填需要密钥，预演不执行",
	plan.StepPublish:            "预演不发布、不写快照、不发通知",
	plan.StepBIEnable:           "BI 登录角色为集群级对象，预演不创建",
	plan.StepRestore:            "回收站中的表不复制到临时 schema",
}

type shadow struct {
	names, real store.AppNames
	suffix      string
}

func newShadow(n store.AppNames, suffix string) *shadow {
	base := "app_" + n.SK + "_shadow_" + suffix
	s := n
	s.Schema, s.SysSchema, s.TrashSchema, s.BISchema = base, base+"_sys", base+"_trash", base+"_bi"
	return &shadow{names: s, real: n, suffix: suffix}
}

// randomSuffix 返回 8 位小写字母数字。
func randomSuffix() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

func isIdentByte(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// rewrite 把 SQL 中对应用四个 schema 的引用（加引号或不加）改写到临时 schema。角色名（zeokeel_app_<key>_*）
// 与 round_half_even（不可变函数，只读引用）不改写。
func (s *shadow) rewrite(sql string) string {
	prefix := "app_" + s.real.SK
	var b strings.Builder
	for i := 0; i < len(sql); {
		j := strings.Index(sql[i:], prefix)
		if j < 0 {
			b.WriteString(sql[i:])
			break
		}
		j += i
		b.WriteString(sql[i:j])
		end := j + len(prefix)
		for end < len(sql) && isIdentByte(sql[end]) {
			end++
		}
		word := sql[j:end]
		var repl string
		if j == 0 || !isIdentByte(sql[j-1]) {
			switch word {
			case s.real.Schema:
				repl = s.names.Schema
			case s.real.SysSchema:
				repl = s.names.SysSchema
				if rest := strings.TrimPrefix(sql[end:], `"`); strings.HasPrefix(rest, ".round_half_even") {
					repl = ""
				}
			case s.real.TrashSchema:
				repl = s.names.TrashSchema
			case s.real.BISchema:
				repl = s.names.BISchema
			}
		}
		if repl == "" {
			repl = word
		}
		b.WriteString(repl)
		i = end
	}
	return b.String()
}

func (s *shadow) restore(name string) string {
	switch name {
	case s.names.Schema:
		return s.real.Schema
	case s.names.SysSchema:
		return s.real.SysSchema
	case s.names.TrashSchema:
		return s.real.TrashSchema
	case s.names.BISchema:
		return s.real.BISchema
	}
	return name
}

func (s *shadow) rewriteModel(m *physical.Model) (*physical.Model, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return physical.Unmarshal([]byte(s.rewrite(string(b))))
}

// Rehearse 预演迁移计划（第 6.6.5 节）：在临时 schema 中按当前快照重建结构（含系统表的空副本）、从生产表抽样复制
// SampleRows 行，按序号执行计划中的结构步骤（对应用 schema 的引用全部改写到临时 schema；CIC 改为普通建索引），
// 报告每步的耗时、持有的表级锁与失败；全部成功后读取临时 schema 的实际结构与目标模型比对。结束时（无论成败）
// DROP SCHEMA … CASCADE。预演不修改生产 schema 中的任何对象。返回的 error 只表示预演本身无法进行。
func (e *Executor) Rehearse(ctx context.Context, in RehearseInput) (*Rehearsal, error) {
	rn, err := store.AppNamesFor(in.Key)
	if err != nil {
		return nil, err
	}
	suffix := in.Suffix
	if suffix == "" {
		suffix = randomSuffix()
	}
	sh := newShadow(rn, suffix)
	out := &Rehearsal{Shadow: sh.names.Schema, Steps: []RehearsalStep{}}
	start := time.Now()
	defer func() { out.DurationMs = time.Since(start).Milliseconds() }()
	if err := e.createShadow(ctx, sh); err != nil {
		_ = e.dropShadow(ctx, sh)
		return nil, err
	}
	defer func() {
		if err := e.dropShadow(ctx, sh); err != nil {
			out.OK = false
			out.Error = strings.TrimPrefix(out.Error+"；删除临时 schema 失败："+err.Error(), "；")
		}
	}()
	if err := e.buildShadowBase(ctx, sh, in, out); err != nil {
		out.Error = "在临时 schema 中重建当前结构失败：" + err.Error()
		return out, nil
	}
	for _, s := range in.Plan.Steps {
		rs := e.rehearseStep(ctx, sh, s)
		out.Steps = append(out.Steps, rs)
		if rs.Error != "" {
			out.Error = fmt.Sprintf("步骤 #%d %s 失败：%s", rs.Seq, rs.Kind, rs.Error)
			return out, nil
		}
	}
	target, err := sh.rewriteModel(in.Target)
	if err != nil {
		return nil, err
	}
	var actual *physical.Model
	err = e.shadowTx(ctx, sh, func(ctx context.Context, tx pgx.Tx) (err error) {
		if actual, err = introspect.ReadSchemas(ctx, tx, in.Key, sh.names.Schema, sh.names.SysSchema); err != nil {
			return err
		}
		// 策略谓词按 PostgreSQL 规范化后比较（生成文本与 pg_get_expr 反解析文本不同）
		target, err = introspect.CanonicalizePolicies(ctx, tx, target, sh.names.Schema)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取临时 schema 的结构: %w", err)
	}
	for _, d := range introspect.Compare(target, actual) {
		if d.Blocking {
			out.Differences = append(out.Differences, sh.unrewrite(d.String()))
		}
	}
	if len(out.Differences) > 0 {
		out.Error = "预演后的结构与目标模型不一致"
		return out, nil
	}
	out.OK = true
	return out, nil
}

// unrewrite 把报告文本中的临时 schema 名还原为正式名。
func (s *shadow) unrewrite(text string) string {
	for _, p := range [][2]string{{s.names.SysSchema, s.real.SysSchema}, {s.names.TrashSchema, s.real.TrashSchema},
		{s.names.BISchema, s.real.BISchema}, {s.names.Schema, s.real.Schema}} {
		text = strings.ReplaceAll(text, p[0], p[1])
	}
	return text
}

func (e *Executor) shadowTx(ctx context.Context, sh *shadow, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.MigratorTx(ctx, e.Pool, store.MigratorTxOptions{Role: sh.real.OwnerRole, LockTimeout: DDLLockTimeout,
		StatementTimeout: DDLStatementTimeout}, fn)
}

// createShadow 以 zeokeel_migrator 创建四个临时 schema（AUTHORIZATION 应用 owner），授予与正式 schema 相同的
// USAGE / CREATE（6.19.1 第 3 步，默认权限除外），并在临时系统 schema 中建系统表的空副本（带主键、约束与索引：附件字段的外键引用 files 的主键；计划中的回收站登记等写入它们）。
func (e *Executor) createShadow(ctx context.Context, sh *shadow) error {
	n, r := sh.names, sh.real
	id := func(s string) string { return pgx.Identifier{s}.Sanitize() }
	return store.MigratorTx(ctx, e.Pool, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
		stmts := []string{}
		for _, s := range []string{n.Schema, n.SysSchema, n.TrashSchema, n.BISchema} {
			stmts = append(stmts, "CREATE SCHEMA "+id(s)+" AUTHORIZATION "+id(r.OwnerRole))
		}
		stmts = append(stmts, "SET LOCAL ROLE "+id(r.OwnerRole),
			fmt.Sprintf("GRANT USAGE ON SCHEMA %s, %s TO %s", id(n.Schema), id(n.SysSchema), id(r.RWRole)),
			fmt.Sprintf("GRANT USAGE ON SCHEMA %s, %s, %s TO %s", id(n.Schema), id(n.SysSchema), id(n.TrashSchema), id(r.MigratorRole)),
			fmt.Sprintf("GRANT CREATE ON SCHEMA %s TO %s", id(n.SysSchema), id(r.MigratorRole)),
			fmt.Sprintf("GRANT USAGE ON SCHEMA %s TO %s", id(n.BISchema), id(r.BIRole)))
		for _, t := range sysdb.Tables {
			stmts = append(stmts, fmt.Sprintf("CREATE TABLE %s.%s (LIKE %s.%s INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING INDEXES)", id(n.SysSchema), id(t), id(r.SysSchema), id(t)))
		}
		for _, s := range stmts {
			if _, err := tx.Exec(ctx, s); err != nil {
				return fmt.Errorf("创建临时 schema: %w", err)
			}
		}
		return nil
	})
}

// dropShadow 以应用 owner 删除临时 schema（不受调用方取消影响）。
func (e *Executor) dropShadow(ctx context.Context, sh *shadow) error {
	ctx = context.WithoutCancel(ctx)
	n := sh.names
	return store.MigratorTx(ctx, e.Pool, store.MigratorTxOptions{Role: sh.real.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "DROP SCHEMA IF EXISTS "+pgx.Identifier{n.Schema}.Sanitize()+", "+pgx.Identifier{n.SysSchema}.Sanitize()+", "+
			pgx.Identifier{n.TrashSchema}.Sanitize()+", "+pgx.Identifier{n.BISchema}.Sanitize()+" CASCADE")
		return err
	})
}

// buildShadowBase 用 "空模型 → 当前模型" 的计划在临时 schema 中重建当前结构：先建表、函数、触发器，
// 再抽样复制数据（去掉引用了未抽中行的行），最后加外键。
func (e *Executor) buildShadowBase(ctx context.Context, sh *shadow, in RehearseInput, out *Rehearsal) error {
	ops := diff.Diff(diff.Input{Cur: physical.Empty(in.Key), Target: in.Cur, TargetApp: in.CurApp})
	base, err := plan.Build(ops, in.Cur, plan.Options{Key: in.Key, Timezone: in.Timezone, NoPublish: true, MigrationID: in.Plan.MigrationID})
	if err != nil {
		return fmt.Errorf("生成当前结构的建表计划: %w", err)
	}
	var fks []plan.Step
	for _, s := range base.Steps {
		if s.Kind == plan.StepAddForeignKey {
			fks = append(fks, s)
			continue
		}
		if rs := e.rehearseStep(ctx, sh, s); rs.Error != "" {
			return fmt.Errorf("#%d %s: %s", rs.Seq, rs.Kind, rs.Error)
		}
	}
	if in.SampleRows > 0 {
		if out.SampleRows, err = e.sample(ctx, sh, in.Cur, in.SampleRows); err != nil {
			return fmt.Errorf("抽样复制数据: %w", err)
		}
	}
	for _, s := range fks {
		if rs := e.rehearseStep(ctx, sh, s); rs.Error != "" {
			return fmt.Errorf("#%d %s: %s", rs.Seq, rs.Kind, rs.Error)
		}
	}
	return nil
}

// sample 以应用 owner（BYPASSRLS）从每张生产表复制至多 n 行到临时表，然后反复删除引用了临时表中不存在的行的行，
// 使之后添加的外键成立。返回各表最终的行数。
func (e *Executor) sample(ctx context.Context, sh *shadow, m *physical.Model, n int) (map[string]int64, error) {
	tables := allModelTables(m)
	out := map[string]int64{}
	err := e.shadowTx(ctx, sh, func(ctx context.Context, tx pgx.Tx) error {
		for _, t := range tables {
			cols := make([]string, len(t.Columns))
			for i, c := range t.Columns {
				cols[i] = pgx.Identifier{c.Name}.Sanitize()
			}
			list := strings.Join(cols, ", ")
			if _, err := tx.Exec(ctx, fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s LIMIT %d",
				pgx.Identifier{sh.names.Schema, t.Name}.Sanitize(), list, list, pgx.Identifier{sh.real.Schema, t.Name}.Sanitize(), n)); err != nil {
				return fmt.Errorf("复制 %s: %w", t.Name, err)
			}
		}
		for range len(tables) + 1 {
			var deleted int64
			for _, t := range tables {
				for _, fk := range t.ForeignKeys {
					if fk.RefSchema != sh.real.Schema || len(fk.Columns) != len(fk.RefColumns) {
						continue
					}
					var conds []string
					for i := range fk.Columns {
						conds = append(conds, "r."+pgx.Identifier{fk.RefColumns[i]}.Sanitize()+" = c."+pgx.Identifier{fk.Columns[i]}.Sanitize())
					}
					tag, err := tx.Exec(ctx, fmt.Sprintf("DELETE FROM %s c WHERE c.%s IS NOT NULL AND NOT EXISTS (SELECT 1 FROM %s r WHERE %s)",
						pgx.Identifier{sh.names.Schema, t.Name}.Sanitize(), pgx.Identifier{fk.Columns[0]}.Sanitize(),
						pgx.Identifier{sh.names.Schema, fk.RefTable}.Sanitize(), strings.Join(conds, " AND ")))
					if err != nil {
						return fmt.Errorf("去掉 %s 的悬空引用: %w", t.Name, err)
					}
					deleted += tag.RowsAffected()
				}
			}
			if deleted == 0 {
				break
			}
		}
		for _, t := range tables {
			var c int64
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+pgx.Identifier{sh.names.Schema, t.Name}.Sanitize()).Scan(&c); err != nil {
				return err
			}
			out[t.Name] = c
		}
		return nil
	})
	return out, err
}

func allModelTables(m *physical.Model) []*physical.Table {
	var out []*physical.Table
	for _, ts := range []map[string]*physical.Table{m.Tables, m.M2M} {
		for _, t := range ts {
			out = append(out, t)
		}
	}
	return out
}

// rehearseStep 在一个事务中执行一个计划步骤的改写后语句，记录耗时与事务结束前持有的表级锁。
func (e *Executor) rehearseStep(ctx context.Context, sh *shadow, s plan.Step) RehearsalStep {
	rs := RehearsalStep{Seq: s.Seq, Kind: s.Kind, Phase: string(s.Phase)}
	if why, ok := rehearsalSkips[s.Kind]; ok {
		rs.Skipped = why
		return rs
	}
	start := time.Now()
	defer func() { rs.DurationMs = time.Since(start).Milliseconds() }()
	stmts := make([]string, len(s.Statements))
	for i, q := range s.Statements {
		q = sh.rewrite(q)
		if s.Kind == plan.StepCIC || s.Kind == plan.StepDropIndex || s.Kind == plan.StepSwapIndex {
			q = strings.Replace(q, " CONCURRENTLY", "", 1) // 预演中 CIC 改为普通建索引
		}
		stmts[i] = q
	}
	err := e.shadowTx(ctx, sh, func(ctx context.Context, tx pgx.Tx) error {
		switch s.Kind {
		case plan.StepCheckDuplicates, plan.StepCheckDangling, plan.StepCheckNulls, plan.StepCheckEnum, plan.StepCheckConversion, plan.StepCheckValues:
			rs.Statement = stmts[0]
			rows, err := tx.Query(ctx, stmts[0])
			if err != nil {
				return err
			}
			found := rows.Next()
			rows.Close()
			if found {
				return fmt.Errorf("抽样数据中%s", s.Message)
			}
			return rows.Err()
		case plan.StepBackfill:
			return rehearseBackfill(ctx, tx, stmts, &rs)
		}
		for _, q := range stmts {
			rs.Statement = q
			if _, err := tx.Exec(ctx, q); err != nil {
				return err
			}
		}
		rs.Statement = ""
		locks, err := shadowLocks(ctx, tx, sh)
		rs.Locks = locks
		return err
	})
	if err != nil {
		rs.Error = err.Error()
	}
	return rs
}

// rehearseBackfill 在抽样数据上执行发布前回填（Statements = [取一批 ID, 按 ID 更新]）。
func rehearseBackfill(ctx context.Context, tx pgx.Tx, stmts []string, rs *RehearsalStep) error {
	if len(stmts) < 2 {
		return nil
	}
	cursor := [16]byte{}
	for {
		rows, err := tx.Query(ctx, stmts[0], cursor, 1000)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[[16]byte])
		if err != nil || len(ids) == 0 {
			return err
		}
		tag, err := tx.Exec(ctx, stmts[1], ids)
		if err != nil {
			return err
		}
		rs.Rows += tag.RowsAffected()
		cursor = ids[len(ids)-1]
	}
}

// shadowLocks 返回当前事务在临时 schema 中持有的表级锁（每个表与模式一条，表名还原为正式名；索引等非表对象忽略）。
func shadowLocks(ctx context.Context, tx pgx.Tx, sh *shadow) ([]RehearsalLock, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT n.nspname, c.relname, l.mode
  FROM pg_locks l JOIN pg_class c ON c.oid = l.relation JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE l.pid = pg_backend_pid() AND l.locktype = 'relation' AND c.relkind IN ('r', 'p') AND n.nspname = ANY ($1)
 ORDER BY 1, 2, 3`, []string{sh.names.Schema, sh.names.SysSchema, sh.names.TrashSchema, sh.names.BISchema})
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RehearsalLock
	for rows.Next() {
		var nsp, rel, mode string
		if err := rows.Scan(&nsp, &rel, &mode); err != nil {
			return nil, err
		}
		if nsp != sh.names.Schema {
			rel = sh.restore(nsp) + "." + rel
		}
		out = append(out, RehearsalLock{Table: rel, Mode: mode})
	}
	return out, rows.Err()
}
