package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// AuditLink 是一条记录在链上的位置。
type AuditLink struct {
	Seq      int64
	PrevHash string
	Hash     string
}

// AppendAudit 在调用方事务 tx 中写入一条审计记录并接到链 c 的末尾（第 10.8.1 节）。
// tx 的当前角色须为 c.RWRole。链顺序由链头行的行锁（SELECT … FOR UPDATE）保证：并发写入同一条链的事务
// 在此排队，直到前一个事务提交或回滚；回滚的事务不留下空号。REPEATABLE READ 及以上隔离级别下
// 并发写入会得到序列化错误（由调用方重试），不会产生分叉。
// args 与 result_summary 先经 PG 的 jsonb 规范化（与校验时读出的值一致）再参与哈希。
func AppendAudit(ctx context.Context, tx pgx.Tx, c AuditChain, e AuditEntry) (AuditLink, error) {
	e.At = AuditTime(e.At)
	if _, err := tx.Exec(ctx, `INSERT INTO `+c.Head+` (chain, seq, hash, updated_at) VALUES ($1, 0, $2, now())
ON CONFLICT (chain) DO NOTHING`, c.Name, GenesisHash); err != nil {
		return AuditLink{}, fmt.Errorf("初始化审计链头 %s: %w", c.Name, err)
	}
	var prevSeq int64
	var prev string
	var args, sum *string
	if err := tx.QueryRow(ctx, `SELECT seq, hash, $2::jsonb::text, $3::jsonb::text FROM `+c.Head+` WHERE chain = $1 FOR UPDATE`,
		c.Name, rawText(e.Args), rawText(e.ResultSummary)).Scan(&prevSeq, &prev, &args, &sum); err != nil {
		return AuditLink{}, fmt.Errorf("锁定审计链头 %s: %w", c.Name, err)
	}
	e.Args, e.ResultSummary = textRaw(args), textRaw(sum)
	l := AuditLink{Seq: prevSeq + 1, PrevHash: prev}
	var err error
	if l.Hash, err = AuditHash(c.Name, l.Seq, prev, e); err != nil {
		return AuditLink{}, err
	}
	cols := `id, at, user_id, client_id, channel, capability_id, outcome, args, result_summary, trace_id, duration_ms, chain_seq, prev_hash, hash`
	vals := `$1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9::jsonb, $10, $11, $12, $13, $14`
	params := []any{e.ID, e.At, e.UserID, e.ClientID, e.Channel, e.CapabilityID, e.Outcome, args, sum, e.TraceID, e.DurationMS, l.Seq, l.PrevHash, l.Hash}
	if c.App {
		cols += `, object_id, record_ids, field_reads`
		vals += `, $15, $16, $17`
		var ids []uuid.UUID
		var fs []string
		if len(e.RecordIDs) > 0 {
			ids = e.RecordIDs
		}
		if len(e.FieldReads) > 0 {
			fs = e.FieldReads
		}
		params = append(params, e.ObjectID, ids, fs)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO `+c.Table+` (`+cols+`) VALUES (`+vals+`)`, params...); err != nil {
		return AuditLink{}, fmt.Errorf("写审计 %s: %w", c.Name, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE `+c.Head+` SET seq = $2, hash = $3, updated_at = now() WHERE chain = $1`, c.Name, l.Seq, l.Hash); err != nil {
		return AuditLink{}, fmt.Errorf("更新审计链头 %s: %w", c.Name, err)
	}
	return l, nil
}

func rawText(r json.RawMessage) *string {
	if len(r) == 0 {
		return nil
	}
	s := string(r)
	return &s
}

func textRaw(s *string) json.RawMessage {
	if s == nil {
		return nil
	}
	return json.RawMessage(*s)
}

// 校验发现的问题类型。
const (
	ProblemHash    = "hash"    // 记录内容与 hash 不符（记录被修改）
	ProblemLink    = "link"    // prev_hash 不等于前一条的 hash（前一条被修改、删除或替换）
	ProblemSeq     = "seq"     // 序号不连续或重复（记录被删除或插入）
	ProblemGenesis = "genesis" // 序号 1 的 prev_hash 不是全 0
	ProblemHead    = "head"    // 链头与最后一条记录不一致（末尾记录被删除）
)

// maxProblems 是一次校验最多报告的问题数。
const maxProblems = 100

// ChainProblem 是校验发现的一个问题。
type ChainProblem struct {
	Kind   string    `json:"kind"`
	Seq    int64     `json:"seq"`
	ID     uuid.UUID `json:"id,omitzero"`
	Detail string    `json:"detail"`
}

// ChainReport 是一条链的校验结果。
type ChainReport struct {
	Chain     string         `json:"chain"`
	Enabled   bool           `json:"enabled"`   // 审计表已启用哈希链（链头表存在）
	Checked   int64          `json:"checked"`   // 校验的记录数
	FirstSeq  int64          `json:"firstSeq"`  // 校验起点（保留期删除旧分区后起点大于 1，起点的 prev_hash 无法校验）
	LastSeq   int64          `json:"lastSeq"`   // 校验到的最后序号
	HeadSeq   int64          `json:"headSeq"`   // 链头记录的序号
	Unchained int64          `json:"unchained"` // 未入链的记录（chain_seq 为空，例如启用哈希链之前写入的）
	Problems  []ChainProblem `json:"problems,omitempty"`
	Truncated bool           `json:"truncated,omitempty"` // 问题超过上限，只报告了前 maxProblems 个
}

// OK 表示未发现问题（未入链的记录不算问题，由调用方决定是否提示）。
func (r *ChainReport) OK() bool { return len(r.Problems) == 0 }

func (r *ChainReport) add(p ChainProblem) {
	if len(r.Problems) >= maxProblems {
		r.Truncated = true
		return
	}
	r.Problems = append(r.Problems, p)
}

// VerifyOptions 是校验参数。
type VerifyOptions struct {
	// Tail > 0 时只校验链头之前的最后 Tail 条（doctor 使用）；否则从现存最小序号校验到链头。
	Tail int64
}

// VerifyAuditChain 在 q（当前角色可读审计表与链头表，建议只读事务）上校验链 c（第 10.8.1 节）：
// 逐条按序号重算哈希，检查序号连续、prev_hash 衔接与链头一致。链头表不存在时返回 Enabled = false。
func VerifyAuditChain(ctx context.Context, q DBTX, c AuditChain, opts VerifyOptions) (*ChainReport, error) {
	r := &ChainReport{Chain: c.Name}
	var headReg *string
	if err := q.QueryRow(ctx, `SELECT to_regclass($1)::text`, c.Head).Scan(&headReg); err != nil {
		return nil, fmt.Errorf("检查审计链头表: %w", err)
	}
	if headReg == nil {
		return r, nil
	}
	r.Enabled = true
	headHash := GenesisHash
	err := q.QueryRow(ctx, `SELECT seq, hash FROM `+c.Head+` WHERE chain = $1`, c.Name).Scan(&r.HeadSeq, &headHash)
	if err != nil && err != pgx.ErrNoRows {
		return nil, fmt.Errorf("读取审计链头 %s: %w", c.Name, err)
	}
	if err := q.QueryRow(ctx, `SELECT count(*) FROM `+c.Table+` WHERE chain_seq IS NULL`).Scan(&r.Unchained); err != nil {
		return nil, fmt.Errorf("统计未入链审计: %w", err)
	}
	// 只校验链头读出时已提交的记录（之后并发写入的记录序号大于 HeadSeq，不误报）。
	from := int64(0)
	if opts.Tail > 0 {
		from = r.HeadSeq - opts.Tail + 1
	}
	extra := `NULL::text, NULL::uuid[], NULL::text[]`
	if c.App {
		extra = `object_id, record_ids, field_reads`
	}
	rows, err := q.Query(ctx, `SELECT chain_seq, prev_hash, hash, id, at, user_id, client_id, channel, capability_id, outcome,
  args::text, result_summary::text, trace_id, duration_ms, `+extra+`
FROM `+c.Table+` WHERE chain_seq IS NOT NULL AND chain_seq >= $1 AND chain_seq <= $2 ORDER BY chain_seq, id`, from, r.HeadSeq)
	if err != nil {
		return nil, fmt.Errorf("读取审计 %s: %w", c.Name, err)
	}
	defer rows.Close()
	var lastHash string
	for rows.Next() {
		var seq int64
		var prevHash, hash *string
		var e AuditEntry
		var args, sum *string
		if err := rows.Scan(&seq, &prevHash, &hash, &e.ID, &e.At, &e.UserID, &e.ClientID, &e.Channel, &e.CapabilityID, &e.Outcome,
			&args, &sum, &e.TraceID, &e.DurationMS, &e.ObjectID, &e.RecordIDs, &e.FieldReads); err != nil {
			return nil, fmt.Errorf("读取审计 %s: %w", c.Name, err)
		}
		e.Args, e.ResultSummary = textRaw(args), textRaw(sum)
		ph, h := deref(prevHash), deref(hash)
		switch {
		case r.Checked == 0:
			r.FirstSeq = seq
			if seq == 1 && ph != GenesisHash {
				r.add(ChainProblem{Kind: ProblemGenesis, Seq: seq, ID: e.ID, Detail: "第一条记录的 prev_hash 不是全 0"})
			}
		case seq == r.LastSeq:
			r.add(ChainProblem{Kind: ProblemSeq, Seq: seq, ID: e.ID, Detail: "序号重复"})
		case seq != r.LastSeq+1:
			r.add(ChainProblem{Kind: ProblemSeq, Seq: seq, ID: e.ID, Detail: fmt.Sprintf("序号不连续：前一条为 %d", r.LastSeq)})
		}
		if r.Checked > 0 && ph != lastHash {
			r.add(ChainProblem{Kind: ProblemLink, Seq: seq, ID: e.ID, Detail: "prev_hash 与前一条记录的 hash 不一致"})
		}
		want, err := AuditHash(c.Name, seq, ph, e)
		if err != nil {
			r.add(ChainProblem{Kind: ProblemHash, Seq: seq, ID: e.ID, Detail: "无法计算哈希: " + err.Error()})
		} else if want != h {
			r.add(ChainProblem{Kind: ProblemHash, Seq: seq, ID: e.ID, Detail: "记录内容与 hash 不符"})
		}
		r.Checked++
		r.LastSeq, lastHash = seq, h
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("读取审计 %s: %w", c.Name, err)
	}
	if r.LastSeq != r.HeadSeq || (r.HeadSeq > 0 && lastHash != headHash) {
		r.add(ChainProblem{Kind: ProblemHead, Seq: r.HeadSeq,
			Detail: fmt.Sprintf("链头为 %d，最后一条记录为 %d（末尾记录被删除或链头被修改）", r.HeadSeq, r.LastSeq)})
	}
	return r, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// VerifyAllAuditChains 是定时校验任务（audit.chain_verify，第 10.8.1 节）的入口：db 为 runtime 连接池，
// 依次以 zeokeel_platform_rw 校验平台链、以 zeokeel_app_<key>_rw 校验每个 active 应用的链（各一个只读事务）。
// 返回的第一项为平台链，其余按应用 key 排序。
func VerifyAllAuditChains(ctx context.Context, db Beginner, opts VerifyOptions) ([]*ChainReport, error) {
	var out []*ChainReport
	var keys []string
	err := InTx(ctx, db, TxOptions{Role: RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		r, err := VerifyAuditChain(ctx, tx, PlatformAuditChain(), opts)
		if err != nil {
			return err
		}
		out = append(out, r)
		rows, err := tx.Query(ctx, `SELECT key FROM platform.app WHERE status = 'active' ORDER BY key`)
		if err != nil {
			return fmt.Errorf("列出应用: %w", err)
		}
		keys, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		c, err := AppAuditChain(k)
		if err != nil {
			return nil, err
		}
		err = InTx(ctx, db, TxOptions{Role: c.RWRole, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
			r, err := VerifyAuditChain(ctx, tx, c, opts)
			if err != nil {
				return err
			}
			out = append(out, r)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// doctorChainTail 是 doctor 校验平台审计链末尾的记录数（完整校验由定时任务执行）。
const doctorChainTail = 10000

// checkAuditChain 是 doctor 检查项 audit_chain（第 15.2.1 节）：校验平台审计链末尾 doctorChainTail 条。
func checkAuditChain(ctx context.Context, q pgx.Tx, _ DoctorOptions) Check {
	r, err := VerifyAuditChain(ctx, q, PlatformAuditChain(), VerifyOptions{Tail: doctorChainTail})
	if err != nil {
		return failed(err)
	}
	return chainCheck(r)
}

func chainCheck(r *ChainReport) Check {
	switch {
	case !r.Enabled:
		return Check{Status: StatusInfo, Message: "审计哈希链未启用（平台库迁移 0004 尚未执行）"}
	case !r.OK():
		c := Check{Status: StatusError, Message: fmt.Sprintf("审计哈希链校验失败：%d 个问题，审计记录可能被篡改", len(r.Problems))}
		for _, p := range r.Problems {
			c.Details = append(c.Details, fmt.Sprintf("%s #%d %s", p.Kind, p.Seq, p.Detail))
		}
		return c
	case r.Unchained > 0:
		return Check{Status: StatusWarning, Message: fmt.Sprintf("已校验 %d 条；另有 %d 条审计记录未入链", r.Checked, r.Unchained)}
	}
	return Check{Status: StatusOK, Message: fmt.Sprintf("已校验末尾 %d 条（链头 %d）", r.Checked, r.HeadSeq)}
}
