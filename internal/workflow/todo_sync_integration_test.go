package workflow

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// memTodos 是内存中的 TodoWriter（平台表由 platform 包的集成测试覆盖）。
type memTodos struct {
	mu    sync.Mutex
	items map[string]ApprovalTodo // app|env|source|ref|user
	envs  map[string]contract.Env
}

func todoKey(app string, env contract.Env, src, ref string, u uuid.UUID) string {
	return app + "|" + env.String() + "|" + src + "|" + ref + "|" + u.String()
}

func (m *memTodos) UpsertApprovalTodos(_ context.Context, app string, env contract.Env, items []ApprovalTodo) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = map[string]ApprovalTodo{}
	}
	for _, it := range items {
		if it.Source == "" { // 关闭已不存在的任务的待办
			for _, src := range []string{"approval", "cc"} {
				k := todoKey(app, env, src, it.RefID, it.UserID)
				if old, ok := m.items[k]; ok && old.Status == "open" {
					old.Status = it.Status
					m.items[k] = old
				}
			}
			continue
		}
		m.items[todoKey(app, env, it.Source, it.RefID, it.UserID)] = it
	}
	return nil
}

func (m *memTodos) OpenApprovalTodos(_ context.Context, app string, env contract.Env) (map[string][]uuid.UUID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string][]uuid.UUID{}
	for k, it := range m.items {
		if it.Status == "open" && k[:len(app)+1] == app+"|" && k[len(app)+1:len(app)+1+len(env.String())] == env.String() {
			out[it.RefID] = append(out[it.RefID], it.UserID)
		}
	}
	return out, nil
}

// of 返回用户的待办（按状态计数）与最近一条。
func (m *memTodos) of(u uuid.UUID) (map[string]int, *ApprovalTodo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cnt := map[string]int{}
	var last *ApprovalTodo
	for _, it := range m.items {
		if it.UserID == u {
			cnt[it.Status]++
			c := it
			last = &c
		}
	}
	return cnt, last
}

func newTodoFixture(t *testing.T, env contract.Env) (*approvalFixture, *memTodos) {
	t.Helper()
	f := newApprovalFixtureIn(t, env, approvalResource("big", "apv_big", twoSteps))
	todos := &memTodos{}
	f.deps.Todos = todos
	f.rebuild(t)
	return f, todos
}

func TestTodoSyncFollowsApprovalTasks(t *testing.T) {
	f, todos := newTodoFixture(t, contract.EnvProd)
	id, _ := f.start(t, "big", map[string]any{"total": 10.0, "name": "小单"})
	f.runJobs(t, 5)
	c1, it := todos.of(f.a1)
	c2, _ := todos.of(f.a2)
	if c1["open"] != 1 || c2["open"] != 1 {
		t.Fatalf("两位财务各有一条待办: %v %v", c1, c2)
	}
	if it.Source != "approval" || it.Title == "" || len(it.Link) == 0 || it.Summary == "" {
		t.Fatalf("待办内容: %+v", it)
	}

	// any 模式：一人通过后两条待办都关闭（本人 done，另一人 canceled）
	f.decide(t, id, f.a1, true)
	f.runJobs(t, 5)
	c1, _ = todos.of(f.a1)
	c2, _ = todos.of(f.a2)
	if c1["done"] != 1 || c1["open"] != 0 || c2["canceled"] != 1 || c2["open"] != 0 {
		t.Fatalf("处理后: %v %v", c1, c2)
	}

	// 转交：原审批人 canceled，新审批人 open
	id2, _ := f.start(t, "big", map[string]any{"total": 5.0})
	to := uuid.New()
	if err := f.e.Transfer(context.Background(), f.pr(f.a2), f.app, f.taskFor(t, id2, f.a2), to, ""); err != nil {
		t.Fatal(err)
	}
	f.runJobs(t, 5)
	if c, _ := todos.of(to); c["open"] != 1 {
		t.Fatalf("转交后新审批人: %v", c)
	}
	if c, _ := todos.of(f.a2); c["canceled"] != 2 || c["open"] != 0 {
		t.Fatalf("转交后原审批人: %v", c)
	}

	// 撤回：全部关闭
	if err := f.e.Withdraw(context.Background(), f.pr(f.initiator), f.app, id2); err != nil {
		t.Fatal(err)
	}
	f.runJobs(t, 5)
	if c, _ := todos.of(to); c["open"] != 0 {
		t.Fatalf("撤回后: %v", c)
	}
}

func TestTodoReconcileRepairs(t *testing.T) {
	f, todos := newTodoFixture(t, contract.EnvProd)
	id, _ := f.start(t, "big", map[string]any{"total": 10.0})
	f.runJobs(t, 5)
	// 丢失一条，另有一条已不存在的任务仍为 open
	todos.mu.Lock()
	for k, it := range todos.items {
		if it.UserID == f.a1 {
			delete(todos.items, k)
		}
	}
	ghost := uuid.New()
	todos.items[todoKey(f.key, contract.EnvProd, "approval", ghost.String(), f.a2)] = ApprovalTodo{Source: "approval", RefID: ghost.String(),
		UserID: f.a2, Title: "幽灵", Status: "open"}
	todos.mu.Unlock()

	// 共用部署中还有其他测试的应用：整体对账不出错，本应用的修正条数单独断言
	if _, err := f.e.ReconcileTodos(context.Background()); err != nil {
		t.Fatal(err)
	}
	todos.mu.Lock()
	for k, it := range todos.items { // 恢复到对账前的状态，再单独对账本应用
		if it.UserID == f.a1 {
			delete(todos.items, k)
		}
	}
	todos.items[todoKey(f.key, contract.EnvProd, "approval", ghost.String(), f.a2)] = ApprovalTodo{Source: "approval", RefID: ghost.String(),
		UserID: f.a2, Title: "幽灵", Status: "open"}
	todos.mu.Unlock()
	fixed, err := f.e.reconcileApp(context.Background(), f.app)
	if err != nil {
		t.Fatal(err)
	}
	if fixed != 2 {
		t.Fatalf("修正条数 = %d", fixed)
	}
	if c, _ := todos.of(f.a1); c["open"] != 1 {
		t.Fatalf("补回: %v", c)
	}
	if c, _ := todos.of(f.a2); c["open"] != 1 || c["canceled"] != 1 {
		t.Fatalf("关闭幽灵待办: %v", c)
	}
	_ = id
	// 一致时不再修正
	if fixed, _ := f.e.reconcileApp(context.Background(), f.app); fixed != 0 {
		t.Fatalf("第二次对账修正 %d 条", fixed)
	}
}

func TestTodoSyncTestEnv(t *testing.T) {
	f, todos := newTodoFixture(t, contract.EnvTest)
	f.start(t, "big", map[string]any{"total": 10.0})
	f.runJobs(t, 5)
	todos.mu.Lock()
	defer todos.mu.Unlock()
	n := 0
	for k, it := range todos.items {
		if k[:len(f.key)+6] != f.key+"|test|" {
			t.Fatalf("测试环境待办的键: %s", k)
		}
		if string(it.Link) == "" || !jsonHas(it.Link, "env", "test") {
			t.Fatalf("测试环境链接应带 env: %s", it.Link)
		}
		n++
	}
	if n != 2 {
		t.Fatalf("测试环境待办 %d 条", n)
	}
}

// 同一事务中多次变更只入队一次同步任务；未注入 TodoWriter 时不入队。
func TestTodoSyncEnqueueDedupPerTx(t *testing.T) {
	f, _ := newTodoFixture(t, contract.EnvProd)
	inst := uuid.New()
	f.appTx(t, func(ctx context.Context, tx pgx.Tx) error {
		for range 3 {
			if err := f.e.syncTodos(ctx, tx, f.names, inst); err != nil {
				return err
			}
		}
		return nil
	})
	var n int
	f.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.job WHERE kind = $1 AND payload->>'instanceId' = $2`, KindTodoSync, inst.String()).Scan(&n)
	})
	if n != 1 {
		t.Fatalf("入队 %d 次", n)
	}
	f.deps.Todos = nil
	f.rebuild(t)
	inst2 := uuid.New()
	f.appTx(t, func(ctx context.Context, tx pgx.Tx) error { return f.e.syncTodos(ctx, tx, f.names, inst2) })
	f.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.job WHERE kind = $1 AND payload->>'instanceId' = $2`, KindTodoSync, inst2.String()).Scan(&n)
	})
	if n != 0 {
		t.Fatalf("未注入 TodoWriter 时入队 %d 次", n)
	}
}
