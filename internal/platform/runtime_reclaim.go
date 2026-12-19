package platform

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 沙盒生命周期（第六轮 r6sandbox，第 20.2.2/20.2.4 节，ADR-315～318）：
//
//   - 每用户固定 host_uid（platform.runtime_uid）：同一用户的所有运行时、重置与重建都用本人 uid，
//     工作区属主稳定，不再在两个对话之间来回递归 chown（旧实现同用户并发时会 EACCES）。
//   - 空闲回收：运行时没有排队/执行中的任务、不在执行命令，且 last_active_at 早于 now-IdleTimeout（默认 30 分钟）
//     → 停止（expire 事件 reason=idle），释放端口、/30 网段、cgroup 与改动层；工作区与 .home 不动。
//   - 每用户至多保留一个空闲运行时：同一用户还有更近使用过的空闲运行时时，较早的立即回收（reason=superseded）。
//   - 对话删除：同事务写 release_reason=conversation_deleted，回收循环随即停止；任务进入终态时唤醒回收循环。
//
// 回收逐行短事务（锁定 → 复核 → expireRuntimeTx），不在一个大事务里锁全部活跃行。

//go:embed runtime_reclaim.sql
var runtimeReclaimSQLText string

var runtimeReclaimSQL = parseNamedSQL(runtimeReclaimSQLText)

func runtimeReclaimQ(name string) string {
	return namedQ(runtimeReclaimSQL, "runtime_reclaim.sql", name)
}

// 运行时释放原因（写入 expire 事件 detail.reason；管理端业务化显示）。
const (
	RuntimeReleaseTTL                 = "ttl"
	RuntimeReleaseIdle                = "idle"
	RuntimeReleaseSuperseded          = "superseded"
	RuntimeReleaseConversationDeleted = "conversation_deleted"
)

// RuntimeReclaimInterval 是 serve 内空闲回收循环的周期（任务终态/对话删除会提前唤醒）。
const RuntimeReclaimInterval = time.Minute

// runtimeReclaimKickDelay 是唤醒后等待的时间：唤醒发生在调用方事务提交前，稍等再读，才能看到提交后的状态。
const runtimeReclaimKickDelay = 2 * time.Second

//
// ---- 每用户固定 uid（ADR-315） ----
//

// runtimeUserUIDTx 返回用户的固定 host_uid；没有登记（或已不在当前 uid 区间内）时分配并登记。
// 分配时跳过他人已登记的 uid 与他人仍在使用的存量活跃行 uid。并发首次分配由唯一约束兜底（调用方重试）。
func runtimeUserUIDTx(ctx context.Context, tx pgx.Tx, settings RuntimeSettings, userID uuid.UUID, now time.Time) (uint32, error) {
	var cur int
	err := tx.QueryRow(ctx, runtimeReclaimQ("user_uid"), userID).Scan(&cur)
	switch {
	case err == nil:
		if cur > 0 && uint32(cur) >= settings.UIDBounds.Min && uint32(cur) <= settings.UIDBounds.Max {
			return uint32(cur), nil
		}
	case errors.Is(err, pgx.ErrNoRows):
	default:
		return 0, fmt.Errorf("读取用户固定 uid: %w", err)
	}
	rows, err := tx.Query(ctx, runtimeReclaimQ("taken_uids"), userID)
	if err != nil {
		return 0, fmt.Errorf("读取已占用 uid: %w", err)
	}
	taken, err := pgx.CollectRows(rows, pgx.RowTo[int])
	if err != nil {
		return 0, fmt.Errorf("读取已占用 uid: %w", err)
	}
	used := make(map[uint32]bool, len(taken))
	for _, u := range taken {
		if u > 0 {
			used[uint32(u)] = true
		}
	}
	uid, ok := allocateRuntimeUID(settings.UIDBounds, used, nil)
	if !ok {
		return 0, runtimeUIDExhausted(settings)
	}
	if _, err := tx.Exec(ctx, runtimeReclaimQ("upsert_uid"), userID, int(uid), now); err != nil {
		return 0, fmt.Errorf("登记用户固定 uid: %w", err)
	}
	return uid, nil
}

// runtimeUserUIDRead 只读查询用户已登记的固定 uid；没有登记返回 0。
func (s *Service) runtimeUserUIDRead(ctx context.Context, userID uuid.UUID) (int, error) {
	var uid int
	err := s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		e := tx.QueryRow(ctx, runtimeReclaimQ("user_uid_read"), userID).Scan(&uid)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		return e
	})
	return uid, err
}

//
// ---- 回收决策（纯函数） ----
//

// runtimeReclaimCandidate 是一条运行中的运行时与其占用情况。
type runtimeReclaimCandidate struct {
	ID            uuid.UUID
	UserID        uuid.UUID
	LastActiveAt  time.Time
	Busy          bool   // 有排队/执行中的任务，或本进程正在执行命令（含命令型连接的在途调用）
	ReleaseReason string // 待释放标记（对话已删除）
	// Purpose 是运行时用途：空或 session = 对话的会话运行时；mcp = 命令型连接专用（ADR-415，不参与取代规则）。
	Purpose string
}

// 运行时用途（platform.user_runtime.purpose，迁移 0058）。
const (
	RuntimePurposeSession = "session"
	RuntimePurposeMCP     = "mcp"
)

// planRuntimeReclaim 计算应回收的运行时及原因（见文件头规则）。idle<=0 时取默认 30 分钟。
func planRuntimeReclaim(cands []runtimeReclaimCandidate, now time.Time, idle time.Duration) map[uuid.UUID]string {
	if idle <= 0 {
		idle = RuntimeIdleTimeout
	}
	out := map[uuid.UUID]string{}
	byUser := map[uuid.UUID][]runtimeReclaimCandidate{}
	for _, c := range cands {
		if c.ReleaseReason != "" {
			out[c.ID] = c.ReleaseReason
			continue
		}
		if c.Busy {
			continue
		}
		if c.Purpose == RuntimePurposeMCP {
			// 员工的 MCP 运行时：只按空闲回收（每员工一个，不取代也不挤掉对话运行时）。
			if now.Sub(c.LastActiveAt) >= idle {
				out[c.ID] = RuntimeReleaseIdle
			}
			continue
		}
		byUser[c.UserID] = append(byUser[c.UserID], c)
	}
	for _, list := range byUser {
		sort.Slice(list, func(i, j int) bool {
			if !list[i].LastActiveAt.Equal(list[j].LastActiveAt) {
				return list[i].LastActiveAt.After(list[j].LastActiveAt)
			}
			return list[i].ID.String() > list[j].ID.String()
		})
		for i, c := range list {
			switch {
			case i > 0:
				out[c.ID] = RuntimeReleaseSuperseded
			case now.Sub(c.LastActiveAt) >= idle:
				out[c.ID] = RuntimeReleaseIdle
			}
		}
	}
	return out
}

// runtimeExecInflight 报告本进程是否正在（或排队）在该运行时上执行命令。
// 命令型连接的长驻进程不占执行锁、不算在途（否则永远不会空闲回收）；进程里有调用在途才算（ADR-415）。
func runtimeExecInflight(id uuid.UUID) bool {
	runtimeExecMu.Lock()
	n := len(runtimeExecCancels[id]) + runtimeMCPCalls[id]
	runtimeExecMu.Unlock()
	if n > 0 {
		return true
	}
	sharedRuntimeExecLocks.mu.Lock()
	defer sharedRuntimeExecLocks.mu.Unlock()
	return sharedRuntimeExecLocks.m[id] != nil
}

// runtimeMCPCalls：运行时 → 进程里在途的调用数（受 runtimeExecMu 保护；同一运行时里所有命令型连接合计）。
// bounded: 按进行中的 MCP 调用计数，计数归零时删除。
var runtimeMCPCalls = map[uuid.UUID]int{}

// beginRuntimeMCPCall 登记一个在途调用（期间不空闲回收）；返回的函数结束登记（只能调用一次）。
func beginRuntimeMCPCall(id uuid.UUID) func() {
	runtimeExecMu.Lock()
	runtimeMCPCalls[id]++
	runtimeExecMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			runtimeExecMu.Lock()
			if runtimeMCPCalls[id]--; runtimeMCPCalls[id] <= 0 {
				delete(runtimeMCPCalls, id)
			}
			runtimeExecMu.Unlock()
		})
	}
}

//
// ---- 回收执行 ----
//

// ReclaimIdleRuntimes 回收空闲、被更新运行时取代与待释放（对话已删除）的运行时，返回回收数量。
// 引擎未注入时什么也不做。单条失败不影响其余，返回第一个错误。
func (s *Service) ReclaimIdleRuntimes(ctx context.Context) (int, error) {
	return s.reclaimRuntimes(ctx, nil)
}

// reclaimRuntimes 是 ReclaimIdleRuntimes 的实现；onlyUser 非空时只处理该用户（测试隔离用）。
func (s *Service) reclaimRuntimes(ctx context.Context, onlyUser *uuid.UUID) (int, error) {
	eng := s.runtimeEngine()
	if eng == nil {
		return 0, nil
	}
	settings := eng.Settings().Normalize()
	var cands []runtimeReclaimCandidate
	err := s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, runtimeReclaimQ("candidates"), onlyUser)
		if err != nil {
			return fmt.Errorf("读取运行中的运行时: %w", err)
		}
		cands, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (runtimeReclaimCandidate, error) {
			var c runtimeReclaimCandidate
			err := r.Scan(&c.ID, &c.UserID, &c.LastActiveAt, &c.ReleaseReason, &c.Busy, &c.Purpose)
			return c, err
		})
		return err
	})
	if err != nil {
		return 0, err
	}
	lastSeen := make(map[uuid.UUID]time.Time, len(cands))
	for i := range cands {
		if runtimeExecInflight(cands[i].ID) {
			cands[i].Busy = true
		}
		lastSeen[cands[i].ID] = cands[i].LastActiveAt
	}
	plan := planRuntimeReclaim(cands, s.d.Now(), settings.IdleTimeout)
	ids := make([]uuid.UUID, 0, len(plan))
	for id := range plan {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	n := 0
	var firstErr error
	for _, id := range ids {
		done, err := s.reclaimRuntime(ctx, eng, settings, id, plan[id], lastSeen[id])
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if done {
			n++
		}
	}
	return n, firstErr
}

// reclaimRuntime 以短事务锁定并复核后回收单个运行时；复核不通过（已被使用/已停止）时跳过。
func (s *Service) reclaimRuntime(ctx context.Context, eng RuntimeEngine, settings RuntimeSettings, id uuid.UUID, reason string, seen time.Time) (bool, error) {
	done := false
	err := s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		row, err := getRuntimeRow(ctx, tx, id, true)
		if err != nil || row == nil || row.State != RuntimeStateRunning {
			return err
		}
		var release string
		var busy bool
		if err := tx.QueryRow(ctx, runtimeReclaimQ("recheck"), id).Scan(&release, &busy); err != nil {
			return fmt.Errorf("复核运行时占用: %w", err)
		}
		if release == "" {
			if busy || runtimeExecInflight(id) || row.LastActiveAt.After(seen) {
				return nil // 规划之后又被使用了
			}
			if reason == RuntimeReleaseIdle && s.d.Now().Sub(row.LastActiveAt) < settings.IdleTimeout {
				return nil
			}
		} else {
			reason = release
		}
		if err := s.expireRuntimeTx(ctx, tx, eng, row, nil, reason); err != nil {
			return err
		}
		done = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("回收运行时 %s: %w", id, err)
	}
	return done, nil
}

// markConversationRuntimesTx 在删除对话的事务内标记其运行时待释放，并唤醒回收循环。
func (s *Service) markConversationRuntimesTx(ctx context.Context, tx pgx.Tx, convID uuid.UUID) error {
	tag, err := tx.Exec(ctx, runtimeReclaimQ("mark_conversation"), convID, RuntimeReleaseConversationDeleted, s.d.Now())
	if err != nil {
		return fmt.Errorf("标记对话的运行时待释放: %w", err)
	}
	if tag.RowsAffected() > 0 {
		s.kickRuntimeReclaim()
	}
	return nil
}

//
// ---- 唤醒与循环 ----
//

var (
	runtimeReclaimMu sync.Mutex
	// bounded: 按 *Service 实例一项（进程内只有一个 Service）。
	runtimeReclaimSignals = map[*Service]chan struct{}{}
)

// runtimeReclaimSignal 返回该服务的回收唤醒通道（容量 1，多次唤醒合并）。
func (s *Service) runtimeReclaimSignal() chan struct{} {
	runtimeReclaimMu.Lock()
	defer runtimeReclaimMu.Unlock()
	ch := runtimeReclaimSignals[s]
	if ch == nil {
		ch = make(chan struct{}, 1)
		runtimeReclaimSignals[s] = ch
	}
	return ch
}

// kickRuntimeReclaim 唤醒回收循环（不阻塞）。任务进入终态、对话删除时调用。
func (s *Service) kickRuntimeReclaim() {
	select {
	case s.runtimeReclaimSignal() <- struct{}{}:
	default:
	}
}

// RunRuntimeReclaimLoop 每 interval（<=0 取 RuntimeReclaimInterval）或被唤醒时执行一次 ReclaimIdleRuntimes，
// 直到 ctx 结束。由 cmd/zeokeel 用 run 包托管。
func (s *Service) RunRuntimeReclaimLoop(ctx context.Context, interval time.Duration) error {
	if interval <= 0 {
		interval = RuntimeReclaimInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	sig := s.runtimeReclaimSignal()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-sig:
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(runtimeReclaimKickDelay):
			}
		}
		n, err := s.ReclaimIdleRuntimes(ctx)
		if s.d.Logger == nil {
			continue
		}
		if err != nil {
			s.d.Logger.Warn("沙箱空闲回收失败（下一轮重试）", "error", err)
		}
		if n > 0 {
			s.d.Logger.Info("已回收空闲沙箱", "count", n)
		}
	}
}
