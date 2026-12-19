package platform

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 出网流量记录与每任务代理接线（第 20.2.6 节；迁移 0015 的 platform.sandbox_egress）。
//
// 已完成（本文件 + SandboxEngine）：
//   - 每任务分配一个宿主环回代理监听端口（SandboxEngine.StartTaskProxy；sandbox.EgressProxy 提供 CONNECT/HTTP 代理、
//     按 (task,host,port) 聚合、不 TLS 解密、不设白名单）；
//   - TaskID→user_id 映射（从 platform.agent_task 解析，带进程内缓存）；任务终态 StopTaskEgress → 强制 flush；
//   - Flush 回调 EgressFlush 写 platform.sandbox_egress（逐条写入新行；读取能力 platform.runtime.egress 再按
//     (task,user,host,port) 求和）；保留期清理由 GC/PurgeExpiredEgress 负责（retention_days）。
//
// 显式每任务环回代理（StartTaskEgress 等路径）仍保留；默认 Exec 的强制出网由会话级网络接入（runtime_network.go，task-20）完成。
// 未完成/注意（不声称已上线）：
//   - 每沙箱 veth 对、宿主 nftables 按 veth 把出站 TCP 重定向到代理端口、沙箱内 HTTP_PROXY/HTTPS_PROXY 注入、
//     透明 TCP 的原始目标恢复（SO_ORIGINAL_DST）；因此当前**不能声称「强制经代理」已闭环**（doctor 会告警）。

// runtimeEgressUserCacheMax 是 taskID → user_id 缓存的项数上限。
const runtimeEgressUserCacheMax = 4096

// runtimeEgressUserCache 缓存 taskID → user_id（任务创建后用户不变；避免每次 flush 重复查 agent_task）。
// bounded: LRU，最多 runtimeEgressUserCacheMax 项；StopTaskEgress 时删除该任务的项。
var runtimeEgressUserCache = newLRUCache[runtimeEgressUserKey, uuid.UUID](runtimeEgressUserCacheMax)

type runtimeEgressUserKey struct {
	svc  *Service
	task uuid.UUID
}

// egressTaskUser 解析任务所属用户；任务不存在返回 ok=false（flush 跳过该记录，避免 FK 失败导致无限重试）。
func (s *Service) egressTaskUser(ctx context.Context, taskID uuid.UUID) (uuid.UUID, bool, error) {
	key := runtimeEgressUserKey{svc: s, task: taskID}
	if v, ok := runtimeEgressUserCache.Get(key); ok {
		return v, true, nil
	}
	var uid uuid.UUID
	err := s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		e := tx.QueryRow(ctx, `SELECT user_id FROM platform.agent_task WHERE id = $1`, taskID).Scan(&uid)
		if errors.Is(e, pgx.ErrNoRows) {
			return errTaskGoneForEgress
		}
		return e
	})
	if errors.Is(err, errTaskGoneForEgress) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, err
	}
	runtimeEgressUserCache.Put(key, uid)
	return uid, true, nil
}

var errTaskGoneForEgress = errors.New("任务已不存在")

// EgressFlush 是 sandbox.EgressProxy 的 Flush 回调：把聚合记录写入 platform.sandbox_egress。
//   - 记录由代理按 (task,host,port) 在 flush 窗口内聚合；本函数再对同一批内相同 (task,user,host,port) 的记录合并
//     （请求数/字节求和，first_at 取最小、last_at 取最大），每批每个键写一行（表无序列且按 (id, first_at) 分区，
//     id 以事务级 advisory lock + max(id)+1 生成）；跨 flush 窗口的行读取时再按 (task,user,host,port) 求和；
//   - 未知/已删除任务的记录跳过（FK 约束）；非法记录（host/port/计数）返回错误，由代理回滚重试；
//   - 错误返回时调用方（EgressProxy）把记录合并回内存缓冲等待下次 flush（不丢数据）。
func (s *Service) EgressFlush(ctx context.Context, records []sandbox.EgressRecord) error {
	if len(records) == 0 {
		return nil
	}
	type egressRow struct {
		taskID, userID        uuid.UUID
		host                  string
		port                  int
		requestCount, out, in int64
		firstAt, lastAt       time.Time
	}
	type egressAggKey struct {
		taskID, userID uuid.UUID
		host           string
		port           int
	}
	agg := map[egressAggKey]*egressRow{}
	order := make([]egressAggKey, 0, len(records))
	now := s.d.Now()
	for i, rec := range records {
		tid, err := uuid.Parse(rec.TaskID)
		if err != nil {
			return fmt.Errorf("出网记录[%d] taskId 非法: %w", i, err)
		}
		if rec.Host == "" || rec.Port < 1 || rec.Port > 65535 {
			return fmt.Errorf("出网记录[%d] 目标非法: %q:%d", i, rec.Host, rec.Port)
		}
		if rec.RequestCount < 0 || rec.BytesOut < 0 || rec.BytesIn < 0 {
			return fmt.Errorf("出网记录[%d] 计数为负", i)
		}
		uid, ok, err := s.egressTaskUser(ctx, tid)
		if err != nil {
			return err
		}
		if !ok {
			continue // 任务已删除：跳过
		}
		first, last := rec.FirstAt, rec.LastAt
		if first.IsZero() {
			first = now
		}
		if last.Before(first) {
			last = first
		}
		k := egressAggKey{taskID: tid, userID: uid, host: rec.Host, port: rec.Port}
		if cur, ok := agg[k]; ok {
			// 同一批内相同 (task,user,host,port)：请求数/字节求和，first_at 取最小、last_at 取最大。
			cur.requestCount += rec.RequestCount
			cur.out += rec.BytesOut
			cur.in += rec.BytesIn
			if first.Before(cur.firstAt) {
				cur.firstAt = first
			}
			if last.After(cur.lastAt) {
				cur.lastAt = last
			}
			continue
		}
		agg[k] = &egressRow{taskID: tid, userID: uid, host: rec.Host, port: rec.Port,
			requestCount: rec.RequestCount, out: rec.BytesOut, in: rec.BytesIn, firstAt: first, lastAt: last}
		order = append(order, k)
	}
	if len(order) == 0 {
		return nil
	}
	rows := make([]egressRow, 0, len(order))
	for _, k := range order {
		rows = append(rows, *agg[k])
	}
	err := s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		// 分区表无序列：以事务级 advisory lock 串行化 id 分配（跨实例安全；sandbox_egress 写入频率低）。
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('zeokeel.sandbox_egress_id'))`); err != nil {
			return fmt.Errorf("出网记录 id 互斥锁: %w", err)
		}
		var maxID int64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(id), 0) FROM platform.sandbox_egress`).Scan(&maxID); err != nil {
			return fmt.Errorf("读取 sandbox_egress 最大 id: %w", err)
		}
		for _, r := range rows {
			maxID++
			if _, err := tx.Exec(ctx, `INSERT INTO platform.sandbox_egress
(id, task_id, user_id, host, port, request_count, bytes_out, bytes_in, first_at, last_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
				maxID, r.taskID, r.userID, r.host, r.port, r.requestCount, r.out, r.in, r.firstAt, r.lastAt); err != nil {
				return fmt.Errorf("写出网记录: %w", err)
			}
		}
		return nil
	})
	if err == nil {
		var out, in int64
		for _, r := range rows {
			out += r.out
			in += r.in
		}
		s.metrics().SandboxEgress(out, in) // zeokeel_sandbox_egress_bytes_total（第 15.7 节）：只计已落库的
	}
	return err
}

// runtimeEgress 返回引擎的出网能力（未实现 RuntimeEgress 时返回 unavailable）。
func (s *Service) requireRuntimeEgress() (RuntimeEngine, RuntimeEgress, RuntimeSettings, error) {
	eng, st, err := s.requireRuntimeAvailable()
	if err != nil {
		return nil, nil, st, err
	}
	eg, ok := eng.(RuntimeEgress)
	if !ok {
		return nil, nil, st, runtimeUnavailable("出网代理未接入（运行时引擎未实现 RuntimeEgress）", "使用 SandboxEngine 并通过 setupRuntime 接线")
	}
	return eng, eg, st, nil
}

// StartTaskEgress 为任务启动出网代理：校验任务存在且未终态、解析 TaskID→user_id 映射、分配宿主代理监听端口
// 并返回接入信息（任务执行期间由 Agent 循环/调度器调用；任务终态必须调用 StopTaskEgress 强制 flush）。
// 说明：本函数分配宿主环回端口（ProxyURL=http://127.0.0.1:<port>），用于显式每任务代理/诊断路径；默认 Exec 的强制出网走
// 会话级网关双端口（RunRuntimeNetwork/EnsureRuntimeNetwork，task-20），不再使用环回端口作为沙箱 HTTP_PROXY。
func (s *Service) StartTaskEgress(ctx context.Context, taskID uuid.UUID) (RuntimeEgressEndpoint, error) {
	if taskID == uuid.Nil {
		return RuntimeEgressEndpoint{}, contract.Errorf(contract.CodeInvalidInput, "taskId 必填")
	}
	_, eg, _, err := s.requireRuntimeEgress()
	if err != nil {
		return RuntimeEgressEndpoint{}, err
	}
	var userID uuid.UUID
	var state string
	err = s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		e := tx.QueryRow(ctx, `SELECT user_id, state FROM platform.agent_task WHERE id = $1`, taskID).Scan(&userID, &state)
		if errors.Is(e, pgx.ErrNoRows) {
			return notFound("任务")
		}
		return e
	})
	if err != nil {
		return RuntimeEgressEndpoint{}, err
	}
	if runtimeTerminalTaskStates[state] {
		return RuntimeEgressEndpoint{}, contract.Errorf(contract.CodeConflict, "任务已进入终态 %s，不能启动出网代理", state)
	}
	ep, err := eg.StartTaskProxy(ctx, taskID)
	if err != nil {
		return RuntimeEgressEndpoint{}, mapRuntimeEngineError(err, "启动任务出网代理失败")
	}
	ep.TaskID, ep.UserID = taskID, userID
	return ep, nil
}

// StopTaskEgress 在任务终态停止出网代理并强制 flush（FlushNow）；幂等（未启动过也执行一次 flush 以收尾）。
func (s *Service) StopTaskEgress(ctx context.Context, taskID uuid.UUID) error {
	if taskID == uuid.Nil {
		return contract.Errorf(contract.CodeInvalidInput, "taskId 必填")
	}
	_, eg, _, err := s.requireRuntimeEgress()
	if err != nil {
		return err
	}
	if err := eg.StopTaskProxy(ctx, taskID); err != nil {
		return mapRuntimeEngineError(err, "停止任务出网代理并 flush 失败")
	}
	runtimeEgressUserCache.Delete(runtimeEgressUserKey{svc: s, task: taskID}) // 终态已 flush，不再需要映射
	return nil
}

// FlushTaskEgress 强制 flush 当前出网聚合记录（不停止监听；任务进入终态前/定时落库使用）。
func (s *Service) FlushTaskEgress(ctx context.Context, taskID uuid.UUID) error {
	if taskID == uuid.Nil {
		return contract.Errorf(contract.CodeInvalidInput, "taskId 必填")
	}
	_, eg, _, err := s.requireRuntimeEgress()
	if err != nil {
		return err
	}
	if err := eg.FlushTaskProxy(ctx, taskID); err != nil {
		return mapRuntimeEngineError(err, "flush 出网记录失败")
	}
	return nil
}

// runtimeEgressItem 是 platform.runtime.egress 的项（10.13：{taskId, userId, host, port, requestCount, bytesOut, bytesIn, firstAt, lastAt}）。
type runtimeEgressItem struct {
	TaskID       uuid.UUID `json:"taskId"`
	UserID       uuid.UUID `json:"userId"`
	Host         string    `json:"host"`
	Port         int       `json:"port"`
	RequestCount int64     `json:"requestCount"`
	BytesOut     int64     `json:"bytesOut"`
	BytesIn      int64     `json:"bytesIn"`
	FirstAt      time.Time `json:"firstAt"`
	LastAt       time.Time `json:"lastAt"`
}

// runtimeEgressFilter 是读取出网流量的过滤条件（from 含、to 不含，按 first_at 过滤）。
type runtimeEgressFilter struct {
	TaskID *uuid.UUID
	UserID *uuid.UUID
	Host   string
	From   *time.Time
	To     *time.Time
	Limit  int
	Cursor string
}

type runtimeEgressCursor struct {
	At     time.Time `json:"at"`
	TaskID uuid.UUID `json:"taskId"`
	Host   string    `json:"host"`
	Port   int       `json:"port"`
}

func encodeRuntimeEgressCursor(c runtimeEgressCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeRuntimeEgressCursor(s string) (runtimeEgressCursor, error) {
	var c runtimeEgressCursor
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil || c.At.IsZero() || c.TaskID == uuid.Nil || c.Host == "" || c.Port <= 0 {
		return c, errors.New("cursor 非法")
	}
	return c, nil
}

// queryRuntimeEgress 聚合读取 sandbox_egress（按 task_id,user_id,host,port 求和；按 MAX(last_at) 降序、task_id 降序、
// host 升序、port 升序；游标分页）。from 含、to 不含，按 first_at 过滤。
func (s *Service) queryRuntimeEgress(ctx context.Context, f runtimeEgressFilter) ([]runtimeEgressItem, string, error) {
	if f.From != nil && f.To != nil && !f.From.Before(*f.To) {
		return nil, "", contract.Errorf(contract.CodeInvalidInput, "from 必须早于 to")
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var cur *runtimeEgressCursor
	if f.Cursor != "" {
		c, err := decodeRuntimeEgressCursor(f.Cursor)
		if err != nil {
			return nil, "", contract.Errorf(contract.CodeInvalidInput, "cursor 无效")
		}
		cur = &c
	}
	var curAt *time.Time
	var curTask *uuid.UUID
	var curHost string
	var curPort int
	if cur != nil {
		curAt, curTask, curHost, curPort = &cur.At, &cur.TaskID, cur.Host, cur.Port
	}
	var items []runtimeEgressItem
	var next string
	err := s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT task_id, user_id, host, port,
       COALESCE(SUM(request_count), 0)::bigint, COALESCE(SUM(bytes_out), 0)::bigint, COALESCE(SUM(bytes_in), 0)::bigint,
       MIN(first_at), MAX(last_at)
FROM platform.sandbox_egress
WHERE ($1::uuid IS NULL OR task_id = $1) AND ($2::uuid IS NULL OR user_id = $2) AND ($3 = '' OR host = $3)
  AND ($4::timestamptz IS NULL OR first_at >= $4) AND ($5::timestamptz IS NULL OR first_at < $5)
GROUP BY task_id, user_id, host, port
HAVING ($6::timestamptz IS NULL
   OR MAX(last_at) < $6
   OR (MAX(last_at) = $6 AND task_id < $7::uuid)
   OR (MAX(last_at) = $6 AND task_id = $7::uuid AND host > $8)
   OR (MAX(last_at) = $6 AND task_id = $7::uuid AND host = $8 AND port > $9))
ORDER BY MAX(last_at) DESC, task_id DESC, host ASC, port ASC
LIMIT $10`,
			f.TaskID, f.UserID, f.Host, f.From, f.To, curAt, curTask, curHost, curPort, limit+1)
		if err != nil {
			return fmt.Errorf("读取出网流量: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var it runtimeEgressItem
			if err := rows.Scan(&it.TaskID, &it.UserID, &it.Host, &it.Port, &it.RequestCount, &it.BytesOut, &it.BytesIn, &it.FirstAt, &it.LastAt); err != nil {
				return err
			}
			items = append(items, it)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(items) > limit {
			items = items[:limit]
			last := items[len(items)-1]
			next = encodeRuntimeEgressCursor(runtimeEgressCursor{At: last.LastAt, TaskID: last.TaskID, Host: last.Host, Port: last.Port})
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if items == nil {
		items = []runtimeEgressItem{}
	}
	return items, next, nil
}
