// Package queue 是基于 platform.job 的任务队列（规格第 11.1 节）：入队去重、领取、租约与续约、
// 重试退避、取消、续推进、清理，以及 worker 循环。
package queue

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/sqlfile"
)

//go:embed queries.sql
var queriesSQL string

var sq = sqlfile.Parse(queriesSQL)

// 任务状态。
const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
)

// 队列名（第 11.1.1 节）。
const (
	QueueDefault     = "default"
	QueueOutbox      = "outbox"
	QueueWebhook     = "webhook"
	QueueWorkflow    = "workflow"
	QueueBackfill    = "backfill"
	QueueImport      = "import"
	QueueMaintenance = "maintenance"
)

// DefaultMaxAttempts 是 max_attempts 的默认值。
const DefaultMaxAttempts = 10

// Lease 是租约时长；RenewEvery 是续约间隔（第 11.1.2 节）。
const (
	Lease      = 60 * time.Second
	RenewEvery = 20 * time.Second
)

// ErrNotFound 表示任务不存在。
var ErrNotFound = errors.New("任务不存在")

// Job 是 platform.job 的一行。
type Job struct {
	ID          uuid.UUID
	Queue       string
	Kind        string
	AppKey      string
	Payload     json.RawMessage
	Priority    int16
	RunAt       time.Time
	Attempts    int
	MaxAttempts int
	Status      string
	LockedBy    *uuid.UUID
	LockedUntil *time.Time
	LastError   string
	UniqueKey   string
	CreatedBy   uuid.UUID // NULL 时为 uuid.Nil
	Progress    json.RawMessage
	Result      json.RawMessage
	CreatedAt   time.Time
	FinishedAt  *time.Time
	// Env 是任务所属环境（v2，platform.job.env，第 4.5.7 节）；AppKey 始终是应用 key。
	Env contract.Env
}

// Ref 返回任务所属应用的环境限定引用（"<key>" 或 "<key>@test"）；平台任务为空。
func (j *Job) Ref() string {
	if j.AppKey == "" {
		return ""
	}
	return store.AppRef(j.AppKey, j.Env)
}

// Progress 是 platform.job.progress（第 11.1.1 节）。
type Progress struct {
	Done    int64  `json:"done"`
	Total   int64  `json:"total,omitempty"`
	Message string `json:"message,omitempty"`
}

// NewJob 是入队参数。
type NewJob struct {
	ID          uuid.UUID // 为空时生成 UUIDv7
	Queue       string
	Kind        string
	AppKey      string          // 平台任务为空；可以是测试环境的应用引用 "<key>@test"（env = 'test'，unique_key 加 "test:" 前缀）
	Payload     json.RawMessage // 为空时为 {}
	Priority    int16
	RunAt       time.Time // 为零时取当前时间
	MaxAttempts int       // 0 表示默认 10
	UniqueKey   string    // 为空表示不去重
	CreatedBy   uuid.UUID // 为空时为 system 用户
}

// Enqueue 以第 11.1.3 节的语句入队，并 NOTIFY zeokeel_jobs '<queue>'（随事务提交送达）。
// q 可以是 zeokeel_platform_rw 或 zeokeel_app_<key>_rw 的事务（后者只有 INSERT 与列 unique_key、status 的 SELECT）。
// inserted = false 表示被 unique_key 去重。
func Enqueue(ctx context.Context, q store.DBTX, j NewJob) (id uuid.UUID, inserted bool, err error) {
	if j.Queue == "" || j.Kind == "" {
		return uuid.Nil, false, fmt.Errorf("入队: queue 与 kind 必填")
	}
	id = j.ID
	if id == uuid.Nil {
		id = uuid.Must(uuid.NewV7())
	}
	payload := j.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	runAt := j.RunAt
	if runAt.IsZero() {
		runAt = time.Now()
	}
	maxAttempts := j.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = DefaultMaxAttempts
	}
	createdBy := j.CreatedBy
	if createdBy == uuid.Nil {
		createdBy = uuid.MustParse(store.SystemUserID)
	}
	key, env := store.SplitAppRef(j.AppKey)
	unique := j.UniqueKey
	if env.IsTest() && unique != "" {
		unique = TestUniquePrefix + unique
	}
	tag, err := q.Exec(ctx, sq.Q("enqueue"), id, j.Queue, j.Kind, nullStr(key), []byte(payload), j.Priority, runAt,
		maxAttempts, nullStr(unique), createdBy, env.String())
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("入队 %s/%s: %w", j.Queue, j.Kind, err)
	}
	if tag.RowsAffected() == 0 {
		return uuid.Nil, false, nil
	}
	if err := store.Notify(ctx, q, store.ChannelJobs, j.Queue); err != nil {
		return uuid.Nil, false, err
	}
	return id, true, nil
}

// EnqueueMany 以一条语句入队一批任务，并 NOTIFY 本批出现的每个队列（随事务提交送达，ADR-537）。
// 去重规则与 Enqueue 相同（批内重复的 unique_key 只入队第一条）；不返回各任务是否入队。
func EnqueueMany(ctx context.Context, q store.DBTX, jobs []NewJob) error {
	if len(jobs) == 0 {
		return nil
	}
	n := len(jobs)
	ids, creators := make([]uuid.UUID, n), make([]uuid.UUID, n)
	queues, kinds, payloads, envs := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	apps, uniques := make([]*string, n), make([]*string, n)
	prios, attempts := make([]int16, n), make([]int32, n)
	runAts := make([]time.Time, n)
	now := time.Now()
	for i, j := range jobs {
		if j.Queue == "" || j.Kind == "" {
			return fmt.Errorf("入队: queue 与 kind 必填")
		}
		ids[i] = j.ID
		if ids[i] == uuid.Nil {
			ids[i] = uuid.Must(uuid.NewV7())
		}
		queues[i], kinds[i], prios[i] = j.Queue, j.Kind, j.Priority
		payloads[i] = string(j.Payload)
		if payloads[i] == "" {
			payloads[i] = "{}"
		}
		runAts[i] = j.RunAt
		if runAts[i].IsZero() {
			runAts[i] = now
		}
		attempts[i] = int32(j.MaxAttempts)
		if attempts[i] <= 0 {
			attempts[i] = DefaultMaxAttempts
		}
		creators[i] = j.CreatedBy
		if creators[i] == uuid.Nil {
			creators[i] = uuid.MustParse(store.SystemUserID)
		}
		key, env := store.SplitAppRef(j.AppKey)
		envs[i] = env.String()
		if key != "" {
			apps[i] = &key
		}
		if u := j.UniqueKey; u != "" {
			if env.IsTest() {
				u = TestUniquePrefix + u
			}
			uniques[i] = &u
		}
	}
	if _, err := q.Exec(ctx, sq.Q("enqueue_many"), ids, queues, kinds, apps, payloads, prios, runAts, attempts,
		uniques, creators, envs, store.ChannelJobs); err != nil {
		return fmt.Errorf("批量入队 %d 个任务: %w", n, err)
	}
	return nil
}

// TestUniquePrefix 是测试环境任务 unique_key 的前缀（第 4.5.7 节）。
const TestUniquePrefix = "test:"

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// DB 在 zeokeel_platform_rw 的短事务中执行队列操作。
type DB struct {
	pool store.Beginner
}

// NewDB 创建 DB；pool 以 zeokeel_runtime 连接（worker 池）。
func NewDB(pool store.Beginner) *DB { return &DB{pool: pool} }

// Pool 返回底层连接池。
func (d *DB) Pool() store.Beginner { return d.pool }

// InTx 在 zeokeel_platform_rw 的系统事务中执行 fn。
func (d *DB) InTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return store.InTx(ctx, d.pool, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession("")}, fn)
}

func (d *DB) exec(ctx context.Context, sql string, args ...any) (bool, error) {
	var n int64
	err := d.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, sql, args...)
		n = tag.RowsAffected()
		return err
	})
	return n > 0, err
}

func scanJob(row pgx.Row) (*Job, error) {
	var j Job
	var lockedBy, createdBy pgtype.UUID
	var payload, progress, result []byte
	var env string
	if err := row.Scan(&j.ID, &j.Queue, &j.Kind, &j.AppKey, &payload, &j.Priority, &j.RunAt, &j.Attempts, &j.MaxAttempts,
		&j.Status, &lockedBy, &j.LockedUntil, &j.LastError, &j.UniqueKey, &createdBy, &progress, &result, &j.CreatedAt,
		&j.FinishedAt, &env); err != nil {
		return nil, err
	}
	if env == "test" {
		j.Env = contract.EnvTest
	}
	if lockedBy.Valid {
		u := uuid.UUID(lockedBy.Bytes)
		j.LockedBy = &u
	}
	if createdBy.Valid {
		j.CreatedBy = uuid.UUID(createdBy.Bytes)
	}
	j.Payload, j.Progress, j.Result = payload, progress, result
	return &j, nil
}

// Get 读取任务。
func (d *DB) Get(ctx context.Context, id uuid.UUID) (*Job, error) {
	var j *Job
	err := d.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		j, err = scanJob(tx.QueryRow(ctx, sq.Q("get"), id))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return j, err
}

// Claim 领取队列中最多 n 个到期任务（第 11.1.2 节），租约 60 秒。
func (d *DB) Claim(ctx context.Context, queue string, instance uuid.UUID, n int) ([]*Job, error) {
	var out []*Job
	err := d.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sq.Q("claim"), queue, instance, n)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			j, err := scanJob(rows)
			if err != nil {
				return err
			}
			out = append(out, j)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("领取任务 %s: %w", queue, err)
	}
	// UPDATE … RETURNING 的顺序不确定，按领取顺序排序。
	sortClaimed(out)
	return out, nil
}

// Renew 续约；false 表示租约已丢失或任务已取消，处理器必须立即停止。
func (d *DB) Renew(ctx context.Context, id, instance uuid.UUID) (bool, error) {
	return d.exec(ctx, sq.Q("renew"), id, instance)
}

// Complete 标记成功；false 表示租约已丢失，丢弃本次结果。
func (d *DB) Complete(ctx context.Context, id, instance uuid.UUID, result json.RawMessage) (bool, error) {
	return CompleteTx(ctx, nil, d, id, instance, result)
}

// CompleteTx 在给定的平台事务中标记成功（只写平台表的处理器把业务写入与完成放在同一事务，第 11.1.3 节）。
// tx 为 nil 时使用 d 的新事务。
func CompleteTx(ctx context.Context, tx store.DBTX, d *DB, id, instance uuid.UUID, result json.RawMessage) (bool, error) {
	var res any
	if len(result) > 0 {
		res = []byte(result)
	}
	if tx == nil {
		return d.exec(ctx, sq.Q("complete"), id, instance, res)
	}
	tag, err := tx.Exec(ctx, sq.Q("complete"), id, instance, res)
	return tag.RowsAffected() > 0, err
}

// Fail 标记一次失败：未达上限时改回 queued、run_at = now() + backoff；达到上限时为 failed（final = true）。
func (d *DB) Fail(ctx context.Context, id, instance uuid.UUID, msg string, backoff time.Duration) (ok, final bool, err error) {
	err = d.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var st string
		e := tx.QueryRow(ctx, sq.Q("fail"), id, instance, truncate(msg, 4096), backoff).Scan(&st)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		ok, final = e == nil, st == StatusFailed
		return e
	})
	return ok, final, err
}

// FailNow 直接标记为 failed（永久性错误，不再重试）。
func (d *DB) FailNow(ctx context.Context, id, instance uuid.UUID, msg string) (bool, error) {
	return d.exec(ctx, sq.Q("fail_now"), id, instance, truncate(msg, 4096))
}

// Continue 把当前任务行改回 queued 以续推进（第 11.4.2 节）：payload.seq = nextSeq，unique_key 换为新键。
// 新键已被另一条排队中或运行中的任务占用（同一步已有人入队）时，本任务直接完成（ADR-507）：否则 UPDATE 失败、
// 任务停在 running，要等租约过期被回收后重跑一遍。
func (d *DB) Continue(ctx context.Context, id, instance uuid.UUID, runAt time.Time, nextSeq int, uniqueKey string) (bool, error) {
	ok, err := d.exec(ctx, sq.Q("continue"), id, instance, runAt, nextSeq, uniqueKey)
	var pe *pgconn.PgError
	if err != nil && errors.As(err, &pe) && pe.Code == pgerrcode.UniqueViolation && pe.ConstraintName == "ux_job_unique" {
		return d.Complete(ctx, id, instance, json.RawMessage(`{"continuedBy":"existing"}`))
	}
	return ok, err
}

// MaxFreeReleases 是归还不计入尝试次数的上限（ADR-474）：超过后归还也计数，达到 max_attempts 时改为 failed。
const MaxFreeReleases = 3

// Release 归还持有的任务（优雅退出）：前 MaxFreeReleases 次本次尝试不计数；之后计数，达到上限时为 failed（final = true）。
func (d *DB) Release(ctx context.Context, id, instance uuid.UUID) (ok, final bool, err error) {
	err = d.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var st string
		e := tx.QueryRow(ctx, sq.Q("release"), id, instance, MaxFreeReleases).Scan(&st)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		ok, final = e == nil, st == StatusFailed
		return e
	})
	return ok, final, err
}

// Cancel 取消 queued 或 running 的任务（第 11.1.3 节）；false 表示任务已结束。
func (d *DB) Cancel(ctx context.Context, id uuid.UUID) (bool, error) {
	return d.exec(ctx, sq.Q("cancel"), id)
}

// UpdateProgress 更新进度；false 表示租约已丢失或任务已取消，处理器应停止。
func (d *DB) UpdateProgress(ctx context.Context, id, instance uuid.UUID, p Progress) (bool, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return false, err
	}
	return d.exec(ctx, sq.Q("progress"), id, instance, b)
}

// Reaped 是清理器处理的一个租约过期任务。
type Reaped struct {
	ID     uuid.UUID
	Failed bool // attempts 已达上限，改为 failed
}

// ReapExpired 把租约过期的任务改回 queued（attempts 已达上限时改为 failed），返回处理的数量。
func (d *DB) ReapExpired(ctx context.Context) (int, error) {
	r, err := d.ReapExpiredJobs(ctx)
	return len(r), err
}

// ReapExpiredJobs 同 ReapExpired，返回明细（失败的任务需要通知）。
func (d *DB) ReapExpiredJobs(ctx context.Context) ([]Reaped, error) {
	var out []Reaped
	err := d.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sq.Q("reap"))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r Reaped
			var st string
			if err := rows.Scan(&r.ID, &st); err != nil {
				return err
			}
			r.Failed = st == StatusFailed
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// PurgeFinished 删除过期的已结束任务（succeeded、cancelled 7 天，failed 30 天），返回删除数。
func (d *DB) PurgeFinished(ctx context.Context) (int64, error) {
	var n int64
	err := d.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, sq.Q("purge"))
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// 按 UTF-8 字符边界截断
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

// Health 是队列健康统计（doctor，ADR-474）。
type Health struct {
	Failed24h        int            // 近 24 小时最终失败的任务数
	FailedByKind     map[string]int // 同上，按 kind
	OldestQueuedWait time.Duration  // 最老的到期排队任务已等待的时长
}

// HealthStats 读取队列健康统计（以 zeokeel_platform_rw 执行）。
func HealthStats(ctx context.Context, q store.DBTX) (Health, error) {
	h := Health{FailedByKind: map[string]int{}}
	rows, err := q.Query(ctx, sq.Q("health_failed"))
	if err != nil {
		return h, fmt.Errorf("统计失败任务: %w", err)
	}
	for rows.Next() {
		var kind string
		var n int
		if err := rows.Scan(&kind, &n); err != nil {
			rows.Close()
			return h, fmt.Errorf("统计失败任务: %w", err)
		}
		h.FailedByKind[kind] = n
		h.Failed24h += n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return h, fmt.Errorf("统计失败任务: %w", err)
	}
	var secs float64
	if err := q.QueryRow(ctx, sq.Q("health_oldest_queued")).Scan(&secs); err != nil {
		return h, fmt.Errorf("统计排队等待: %w", err)
	}
	h.OldestQueuedWait = time.Duration(secs * float64(time.Second))
	return h, nil
}
