package testenv

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Info 是 <app>.testenv.get 的输出（第 6.20.9 节）。
type Info struct {
	Status             string          `json:"status"`
	VersionNo          *int            `json:"versionNo,omitempty"`
	ContentHash        *string         `json:"contentHash,omitempty"`
	DraftHash          *string         `json:"draftHash,omitempty"`
	InSync             bool            `json:"inSync"`
	LastSyncAt         *time.Time      `json:"lastSyncAt,omitempty"`
	LastError          *string         `json:"lastError,omitempty"`
	BlockedBy          []BlockedReason `json:"blockedBy,omitempty"`
	Members            int             `json:"members"`
	Usage              Usage           `json:"usage"`
	Records            map[string]int  `json:"records"`
	InterceptedEffects int             `json:"interceptedEffects"`
	// LoadError 是本实例最近一次注册测试版能力的问题简述（整体失败或有能力被丢弃，ADR-468）；没有问题时省略。
	LoadError *string `json:"loadError,omitempty"`
	// CapabilityErrors 是因定义无效被丢弃、未注册的测试版能力及原因。
	CapabilityErrors []schema.CapabilityLoadIssue `json:"capabilityErrors,omitempty"`
	// snapshotNo 是测试环境当前快照号（不输出）；本实例尚未加载到该快照时 inSync = false。
	snapshotNo int64
}

// applyLoadStatus 把测试版能力注册结果并入 info（ADR-468）：被丢弃的能力列入 capabilityErrors；整体注册失败时
// ready / syncing 改为 failed（测试版能力不可用，不能显示为正常）、inSync = false，lastError 为原因。
func applyLoadStatus(info *Info, st schema.CapabilityLoadStatus, ok bool) {
	if info.snapshotNo > 0 && (!ok || st.SnapshotNo < info.snapshotNo) {
		info.InSync = false // 新快照已写入但本实例尚未加载（快照替换事件异步处理）
	}
	if !ok || !st.HasProblems() {
		return
	}
	if st.Summary != "" {
		msg := st.Summary
		info.LoadError = &msg
	}
	if len(st.Dropped) > 0 {
		info.CapabilityErrors = st.Dropped
	}
	if !st.OK {
		if info.Status == StatusReady || info.Status == StatusSyncing {
			info.Status = StatusFailed
		}
		info.InSync = false
		if info.LastError == nil && info.LoadError != nil {
			info.LastError = info.LoadError
		}
	}
}

// Usage 是测试环境的试用情况（发布前检查的 "是否试用过"，第 6.20.7 节）。
type Usage struct {
	Mutations7d int `json:"mutations7d"`
}

// exactCountLimit 以下的表精确计数，否则用 reltuples 估计。
const exactCountLimit = 10000

// Get 返回测试环境状态（<app>.testenv.get）。测试环境不存在时 status = none、inSync = false。
// 测试环境存在时并入本实例最近一次注册测试版能力的结果（applyLoadStatus）。
func (m *Manager) Get(ctx context.Context, key string) (*Info, error) {
	info, err := m.get(ctx, key)
	if err != nil || info == nil || info.Status == StatusNone || m.d.LoadStatus == nil {
		return info, err
	}
	st, ok := m.d.LoadStatus.CapabilityLoadStatus(key, contract.EnvTest)
	applyLoadStatus(info, st, ok)
	return info, nil
}

func (m *Manager) get(ctx context.Context, key string) (*Info, error) {
	a, err := m.app(ctx, key)
	if err != nil {
		return nil, err
	}
	info := &Info{Status: a.TestStatus, Records: map[string]int{}}
	_, h, err := m.source(ctx, key)
	if err != nil {
		return nil, err
	}
	info.DraftHash = &h
	if err := m.lastJob(ctx, key, info); err != nil {
		return nil, err
	}
	ok, err := m.exists(ctx, key)
	if err != nil || !ok {
		if !ok {
			info.Status = StatusNone
			info.BlockedBy, info.LastError = nil, nil
		}
		return info, err
	}
	if ready, err := m.storageReady(ctx, key); err != nil || !ready {
		// 创建中（或创建失败）时系统表尚未建立：只返回状态，不读取测试环境存储（第 6.20.9 节）
		return info, err
	}
	cur, err := m.current(ctx, key)
	if err != nil {
		return nil, err
	}
	if cur != nil {
		info.VersionNo, info.ContentHash, info.LastSyncAt = cur.VersionNo, &cur.ContentHash, cur.PublishedAt
		info.InSync = cur.ContentHash == h && (info.Status == StatusReady)
	}
	if info.Status == StatusBlocked && len(info.BlockedBy) == 0 {
		// 受阻原因来自测试环境当前草稿的计划（只读）
		if pr, err := m.d.Schema.Plan(ctx, ref(key)); err == nil && !pr.Executable {
			info.BlockedBy = blockedReasons(pr)
		}
	}
	err = m.testTx(ctx, key, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		sys := func(t string) string { return pgx.Identifier{n.SysSchema, t}.Sanitize() }
		st, err := sysdb.GetState(ctx, tx, n)
		if err != nil {
			return fmt.Errorf("读取测试环境快照号: %w", err)
		}
		info.snapshotNo = st.SnapshotNo
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM `+sys("role_binding")+`), (SELECT count(*) FROM `+sys("intercepted_effect")+`),
  (SELECT count(*) FROM `+sys("audit")+` WHERE at > now() - interval '7 days' AND outcome = 'ok' AND capability_id NOT LIKE '%.get' AND capability_id NOT LIKE '%.list' AND capability_id NOT LIKE '%.search')`).
			Scan(&info.Members, &info.InterceptedEffects, &info.Usage.Mutations7d); err != nil {
			return fmt.Errorf("读取测试环境统计: %w", err)
		}
		rows, err := tx.Query(ctx, `SELECT c.relname, c.reltuples::bigint FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace
 WHERE s.nspname = $1 AND c.relkind IN ('r', 'p') AND NOT c.relispartition ORDER BY 1`, n.Schema)
		if err != nil {
			return err
		}
		type rel struct {
			name string
			est  int64
		}
		rels, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (rel, error) {
			var x rel
			return x, r.Scan(&x.name, &x.est)
		})
		if err != nil {
			return err
		}
		for _, r := range rels {
			if r.est >= exactCountLimit {
				info.Records[r.name] = int(r.est)
				continue
			}
			var c int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{n.Schema, r.name}.Sanitize()).Scan(&c); err != nil {
				return fmt.Errorf("统计 %s: %w", r.name, err)
			}
			info.Records[r.name] = c
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return info, nil
}

// storageReady 报告测试环境的系统表是否已建立（第 6.19.1 节第 4 步在同一事务中建全部系统表）。
func (m *Manager) storageReady(ctx context.Context, key string) (bool, error) {
	n, err := testNames(key)
	if err != nil {
		return false, err
	}
	var ok bool
	if err := m.d.Runtime.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace
 WHERE s.nspname = $1 AND c.relname = 'current_state')`, n.SysSchema).Scan(&ok); err != nil {
		return false, fmt.Errorf("检查测试环境系统表: %w", err)
	}
	return ok, nil
}

// lastJob 从最近结束的 testenv.* 任务取 lastError / blockedBy。
func (m *Manager) lastJob(ctx context.Context, key string, info *Info) error {
	return m.platformTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var status string
		var result []byte
		var lastErr *string
		err := tx.QueryRow(ctx, `SELECT status, result, last_error FROM platform.job
 WHERE app_key = $1 AND kind = ANY ($2) AND status IN ('succeeded', 'failed', 'dead')
 ORDER BY finished_at DESC NULLS LAST, created_at DESC LIMIT 1`, key, []string{KindProvision, KindSync, KindReset}).Scan(&status, &result, &lastErr)
		if err == pgx.ErrNoRows {
			return nil
		}
		if err != nil {
			return fmt.Errorf("读取测试环境任务: %w", err)
		}
		if status != "succeeded" {
			info.LastError = lastErr
			return nil
		}
		var r SyncResult
		if json.Unmarshal(result, &r) == nil {
			info.BlockedBy = r.BlockedBy
			if r.Skipped != "" {
				info.LastError = &r.Skipped
			}
		}
		return nil
	})
}

// EffectsQuery 是 <app>.testenv.effects 的输入。
type EffectsQuery struct {
	Kind   string `json:"kind,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

// Effect 是一条被拦截的外部副作用。
type Effect struct {
	ID             uuid.UUID       `json:"id"`
	At             time.Time       `json:"at"`
	Kind           string          `json:"kind"`
	Source         string          `json:"source"`
	Target         string          `json:"target"`
	Summary        json.RawMessage `json:"summary"`
	RecordIDs      []uuid.UUID     `json:"recordIds,omitempty"`
	FlowInstanceID *uuid.UUID      `json:"flowInstanceId,omitempty"`
}

// EffectsPage 是 <app>.testenv.effects 的输出。
type EffectsPage struct {
	Items      []Effect `json:"items"`
	HasMore    bool     `json:"hasMore"`
	NextCursor string   `json:"nextCursor,omitempty"`
}

type effectCursor struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

// Effects 列出测试环境中被拦截的外部副作用，按 at 降序（第 6.20.4 节）。
func (m *Manager) Effects(ctx context.Context, key string, q EffectsQuery) (*EffectsPage, error) {
	ok, err := m.exists(ctx, key)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errNotCreated()
	}
	if q.Limit <= 0 || q.Limit > 200 {
		q.Limit = 50
	}
	var cur *effectCursor
	if q.Cursor != "" {
		b, err := base64.RawURLEncoding.DecodeString(q.Cursor)
		cur = &effectCursor{}
		if err != nil || json.Unmarshal(b, cur) != nil {
			return nil, contract.Errorf(contract.CodeInvalidInput, "cursor 无效")
		}
	}
	out := &EffectsPage{Items: []Effect{}}
	err = m.testTx(ctx, key, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		sql := `SELECT id, at, kind, source, target, summary, record_ids, flow_instance_id FROM ` + pgx.Identifier{n.SysSchema, "intercepted_effect"}.Sanitize() +
			` WHERE ($1 = '' OR kind = $1)`
		args := []any{q.Kind}
		if cur != nil {
			sql += ` AND (at, id) < ($3, $4)`
			args = append(args, q.Limit+1, cur.At, cur.ID)
		} else {
			sql += ` AND $2::int > 0`
			args = append(args, q.Limit+1)
		}
		rows, err := tx.Query(ctx, sql+` ORDER BY at DESC, id DESC LIMIT $2`, args...)
		if err != nil {
			return err
		}
		out.Items, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Effect, error) {
			var e Effect
			return e, r.Scan(&e.ID, &e.At, &e.Kind, &e.Source, &e.Target, &e.Summary, &e.RecordIDs, &e.FlowInstanceID)
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取拦截记录: %w", err)
	}
	if len(out.Items) > q.Limit {
		out.Items, out.HasMore = out.Items[:q.Limit], true
		last := out.Items[q.Limit-1]
		b, _ := json.Marshal(effectCursor{At: last.At, ID: last.ID})
		out.NextCursor = base64.RawURLEncoding.EncodeToString(b)
	}
	return out, nil
}
