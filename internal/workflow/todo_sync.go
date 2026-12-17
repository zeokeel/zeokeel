package workflow

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/sqlfile"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 统一待办同步（第 11.13 节，ADR-092）：审批引擎在改变任务的同一应用事务中只入队 todo.sync（platform.job 允许应用角色写入），
// 处理器以应用 rw 角色只读该实例的全部任务，再经 TodoWriter（platform 实现）upsert platform.todo；每小时对账一次兜底。

// KindTodoSync 是按审批实例同步待办的任务类型。
const KindTodoSync = "todo.sync"

// TodoReconcileTask 是每小时的待办对账系统任务名。
const TodoReconcileTask = "todo_reconcile"

//go:embed todo.sql
var todoSQLText string

var tdq = sqlfile.Parse(todoSQLText)

func todoq(name string, n store.AppNames) string {
	return strings.ReplaceAll(tdq.Q(name), "{{sys}}", n.SysSchema)
}

// 待办状态（platform.todo.status）。
const (
	todoOpen     = "open"
	todoDone     = "done"
	todoCanceled = "canceled"
)

// ApprovalTodo 是一条审批或抄送待办（cmd/zeokeel 转换为 platform.ApprovalTodo）。
// Source 与 Title 为空表示关闭该任务 ID 上该用户仍为 open 的待办（对账时任务已不存在）。
type ApprovalTodo struct {
	Source        string // approval | cc
	RefID         string // 审批任务 ID
	UserID        uuid.UUID
	Title         string
	Summary       string
	Link          json.RawMessage
	Status        string // open | done | canceled
	DueAt         *time.Time
	DelegatedFrom *uuid.UUID
	CreatedAt     time.Time
}

// TodoWriter 写入平台待办索引（platform 实现，规格 3.3 workflow → platform）。app 为应用 key。
type TodoWriter interface {
	UpsertApprovalTodos(ctx context.Context, app string, env contract.Env, items []ApprovalTodo) error
	// OpenApprovalTodos 返回仍为 open 的审批与抄送待办：任务 ID → 待办人（对账使用）。
	OpenApprovalTodos(ctx context.Context, app string, env contract.Env) (map[string][]uuid.UUID, error)
}

type todoSyncPayload struct {
	InstanceID uuid.UUID `json:"instanceId"`
}

// syncTodos 在审批任务变更的同一应用事务中入队该实例的待办同步。unique_key 含事务 ID：
// 同一事务的多次调用只入队一次，后续事务的变更总会另起任务（不会因前一个任务正在执行而丢失）。
func (e *Engine) syncTodos(ctx context.Context, tx pgx.Tx, n store.AppNames, instanceID uuid.UUID) error {
	if e.d.Todos == nil {
		return nil
	}
	var xid string
	if err := tx.QueryRow(ctx, todoq("todo_xact", n)).Scan(&xid); err != nil {
		return fmt.Errorf("读取事务 ID: %w", err)
	}
	b, _ := json.Marshal(todoSyncPayload{InstanceID: instanceID})
	key, _ := store.SplitAppRef(n.Ref)
	if _, _, err := queue.Enqueue(ctx, tx, queue.NewJob{Queue: queue.QueueDefault, Kind: KindTodoSync, AppKey: n.Ref, Payload: b,
		UniqueKey: "todo:" + key + ":" + instanceID.String() + ":" + xid}); err != nil {
		return fmt.Errorf("入队待办同步: %w", err)
	}
	return nil
}

func (e *Engine) handleTodoSync(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
	var p todoSyncPayload
	if err := decodePayload(j, &p); err != nil {
		return queue.Outcome{}, err
	}
	if e.d.Todos == nil {
		return queue.Outcome{}, nil
	}
	return queue.Outcome{}, e.syncInstanceTodos(ctx, j.Ref(), []uuid.UUID{p.InstanceID}, nil)
}

// syncInstanceTodos 读取实例的全部任务并写入待办；gone 中的（任务 ID → 待办人）是已不存在的任务，关闭其待办。
func (e *Engine) syncInstanceTodos(ctx context.Context, ref string, instances []uuid.UUID, gone map[string][]uuid.UUID) error {
	var items []ApprovalTodo
	err := appTx(ctx, e.d.DB, ref, true, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		for _, id := range instances {
			row, err := scanApproval(tx.QueryRow(ctx, sqlq("approval_get", n), id))
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return fmt.Errorf("读取审批实例: %w", err)
			}
			rows, err := tx.Query(ctx, sqlq("task_list", n), id)
			if err != nil {
				return err
			}
			tasks, err := scanTasks(rows)
			if err != nil {
				return err
			}
			title, steps := row.ApprovalID, map[string]string{}
			if defs, err := e.d.Defs.Version(ctx, ref, row.DSLVersion); err == nil {
				if def := e.approvalDef(defs, row); def != nil {
					title = cmpOr(def.Title, def.Name)
					for _, s := range effectiveSteps(def, row) {
						steps[s.Name] = s.Title
					}
				}
			}
			items = append(items, approvalTodoItems(ref, row, title, steps, tasks)...)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for ref, users := range gone {
		for _, u := range users {
			items = append(items, ApprovalTodo{RefID: ref, UserID: u, Status: todoCanceled}) // 来源为空：按任务 ID 关闭
		}
	}
	key, env := store.SplitAppRef(ref)
	return e.d.Todos.UpsertApprovalTodos(ctx, key, env, items)
}

// approvalTodoItems 把实例的任务换算为待办（纯函数）：
//   - 审批任务：实例进行中、任务待处理且未作废 → open；已通过 / 拒绝 / 退回 → done；其余（转交、取消、作废、实例已结束）→ canceled；
//   - 抄送：未读 → open，已读 → done。
func approvalTodoItems(app string, row *approvalRow, approvalTitle string, stepTitles map[string]string, tasks []taskRow) []ApprovalTodo {
	title := row.Purpose.Title
	if title == "" {
		title = approvalTitle
	}
	link := approvalLink(app, row.ID)
	out := make([]ApprovalTodo, 0, len(tasks))
	for i := range tasks {
		t := &tasks[i]
		it := ApprovalTodo{RefID: t.ID.String(), UserID: t.Assignee, Title: title, Link: link, CreatedAt: t.CreatedAt, DelegatedFrom: t.DelegatedFrom}
		if t.Kind == TaskKindCC {
			it.Source, it.Summary, it.Status = "cc", "抄送 · "+approvalTitle, todoOpen
			if t.ReadAt != nil {
				it.Status = todoDone
			}
			out = append(out, it)
			continue
		}
		it.Source = "approval"
		it.Summary = approvalTitle + " · " + cmpOr(stepTitles[t.Step], t.Step)
		switch {
		case t.Status == TaskPending && t.SupersededAt == nil && row.Status == ApprovalRunning:
			it.Status, it.DueAt = todoOpen, t.DueAt
		case t.Status == TaskApproved || t.Status == TaskRejected || t.Status == TaskReturned:
			it.Status = todoDone
		default:
			it.Status = todoCanceled
		}
		out = append(out, it)
	}
	return out
}

// ReconcileTodos 是每小时的对账（ADR-092）：比对各应用（含测试环境）应为 open 的任务与 platform.todo 中 open 的待办，
// 重新同步不一致的实例，关闭已不存在的任务的待办。返回修正的条数。
func (e *Engine) ReconcileTodos(ctx context.Context) (int, error) {
	if e.d.Todos == nil {
		return 0, nil
	}
	apps, err := e.ActiveApps(ctx)
	if err != nil {
		return 0, err
	}
	fixed := 0
	var errs []error
	for _, ref := range apps {
		n, err := e.reconcileApp(ctx, ref)
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == pgerrcode.UndefinedTable {
			continue // 应用尚未完成迁移
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", ref, err))
			continue
		}
		fixed += n
	}
	if fixed > 0 {
		e.d.Logger.Warn("待办对账修正了不一致的条目", "fixed", fixed)
	}
	return fixed, errors.Join(errs...)
}

func (e *Engine) reconcileApp(ctx context.Context, ref string) (int, error) {
	key, env := store.SplitAppRef(ref)
	open, err := e.d.Todos.OpenApprovalTodos(ctx, key, env)
	if err != nil {
		return 0, err
	}
	want := map[string]uuid.UUID{} // 任务 ID → 待办人
	taskInst := map[string]uuid.UUID{}
	var stale []uuid.UUID
	err = appTx(ctx, e.d.DB, ref, true, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		rows, err := tx.Query(ctx, todoq("todo_open_tasks", n))
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, inst, user uuid.UUID
			if err := rows.Scan(&id, &inst, &user); err != nil {
				rows.Close()
				return err
			}
			want[id.String()], taskInst[id.String()] = user, inst
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for ref := range open {
			if _, ok := want[ref]; !ok {
				if id, err := uuid.Parse(ref); err == nil {
					stale = append(stale, id)
				}
			}
		}
		if len(stale) == 0 {
			return nil
		}
		rows, err = tx.Query(ctx, todoq("todo_task_instances", n), stale)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, inst uuid.UUID
			if err := rows.Scan(&id, &inst); err != nil {
				return err
			}
			taskInst[id.String()] = inst
		}
		return rows.Err()
	})
	if err != nil {
		return 0, err
	}
	fixed := 0
	insts := map[uuid.UUID]bool{}
	for task, user := range want {
		if !containsUUID(open[task], user) {
			fixed++
			insts[taskInst[task]] = true
		}
	}
	gone := map[string][]uuid.UUID{}
	for task, users := range open {
		for _, u := range users {
			if want[task] == u {
				continue
			}
			fixed++
			if inst, ok := taskInst[task]; ok {
				insts[inst] = true
			} else {
				gone[task] = append(gone[task], u)
			}
		}
	}
	if fixed == 0 {
		return 0, nil
	}
	list := make([]uuid.UUID, 0, len(insts))
	for id := range insts {
		list = append(list, id)
	}
	return fixed, e.syncInstanceTodos(ctx, ref, list, gone)
}

func containsUUID(xs []uuid.UUID, x uuid.UUID) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
