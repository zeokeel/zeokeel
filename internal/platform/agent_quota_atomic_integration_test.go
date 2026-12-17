package platform

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// agentFakeAtomicQuota 模拟 AgentQuotaAtomic（调用前预占、响应后结算），并支持注入错误。
type agentFakeAtomicQuota struct {
	mu           sync.Mutex
	used         int64
	limit        int64
	reserved     []int64
	settles      []struct{ Reserved, Actual int64 }
	reserveErr   error
	busyTimes    int // 前 N 次预占返回「在途占满」（rate_limited，ADR-197）
	settleErr    error
	checks       int
	reserveCalls int
	lastTokens   int64
}

func (q *agentFakeAtomicQuota) TokensToday(context.Context, time.Time) (int64, int64, error) {
	return q.used, q.limit, nil
}
func (q *agentFakeAtomicQuota) AddTokens(_ context.Context, _ time.Time, n int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.used += n
	return nil
}
func (q *agentFakeAtomicQuota) ReserveTokens(_ context.Context, _ time.Time, tokens int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.checks++
	q.reserveCalls++
	q.lastTokens = tokens
	if q.reserveErr != nil {
		return q.reserveErr
	}
	if q.busyTimes > 0 {
		q.busyTimes--
		e := contract.Errorf(contract.CodeRateLimited, "在途占满")
		e.Retryable, e.RetryAfterMs = true, 10
		return e
	}
	if q.limit > 0 && q.used+tokens > q.limit {
		return contract.Errorf(contract.CodeBudgetExceeded, "今日模型 token 用量将超过上限（%d），已拒绝本次调用", q.limit)
	}
	q.used += tokens
	q.reserved = append(q.reserved, tokens)
	return nil
}
func (q *agentFakeAtomicQuota) SettleTokens(_ context.Context, _ time.Time, reserved, actual int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.settles = append(q.settles, struct{ Reserved, Actual int64 }{reserved, actual})
	if q.settleErr != nil {
		return q.settleErr
	}
	q.used = q.used - reserved + actual
	if q.used < 0 {
		q.used = 0
	}
	return nil
}

func (q *agentFakeAtomicQuota) snapshot() (used int64, reserves []int64, settles int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.used, append([]int64(nil), q.reserved...), len(q.settles)
}

// 审计 H3 原子配额：调用前原子预占（检查上限+累加），响应后按实际结算；预占超限/故障、结算失败均失败关闭。
func TestAgentRuntimeAtomicQuota(t *testing.T) {
	t.Run("预占超限则模型不调用", func(t *testing.T) {
		e := newTestEnv(t)
		q := &agentFakeAtomicQuota{used: 90, limit: 100}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("不应调用"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Quota: q})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskFailed || res.Task.Error == nil || res.Task.Error.Reason != ReasonBudgetExhausted {
			t.Fatalf("预占超限应 failed budget_exhausted: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if model.callCount() != 0 || q.reserveCalls != 1 {
			t.Fatalf("模型不应调用: modelCalls=%d reserveCalls=%d", model.callCount(), q.reserveCalls)
		}
		used, _, settles := q.snapshot()
		if used != 90 || settles != 0 {
			t.Fatalf("超限不得累加/结算: used=%d settles=%d", used, settles)
		}
	})
	t.Run("预占故障失败关闭", func(t *testing.T) {
		e := newTestEnv(t)
		q := &agentFakeAtomicQuota{limit: 10000000, reserveErr: errors.New("db down")}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("不应调用"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Quota: q})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskFailed || res.Task.Error == nil || res.Task.Error.Reason != ReasonBudgetExhausted || !strings.Contains(res.Task.Error.Message, "暂时无法确认今天助理的使用量") {
			t.Fatalf("预占故障应失败关闭: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if model.callCount() != 0 {
			t.Fatalf("模型不应调用: %d", model.callCount())
		}
	})
	t.Run("成功调用后按实际结算", func(t *testing.T) {
		e := newTestEnv(t)
		q := &agentFakeAtomicQuota{used: 10, limit: 100000}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("完成"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Quota: q})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil || res.Task.State != TaskDone {
			t.Fatalf("RunTask: state=%v err=%v taskErr=%+v lastTokens=%d", res.Task.State, err, res.Task.Error, q.lastTokens)
		}
		used, reserves, settles := q.snapshot()
		if len(reserves) != 1 || reserves[0] <= 0 {
			t.Fatalf("应预占一次且为正: %v", reserves)
		}
		if settles != 1 {
			t.Fatalf("应结算一次: %d", settles)
		}
		if used != 10+15 { // agentTextResponse: 10+5；预占被实际替换
			t.Fatalf("结算后 used = %d，want 25", used)
		}
	})
	t.Run("模型失败释放预占", func(t *testing.T) {
		e := newTestEnv(t)
		q := &agentFakeAtomicQuota{used: 10, limit: 10000000}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return nil, contract.Errorf(contract.CodeUnavailable, "模型暂不可用")
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Quota: q})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskFailed {
			t.Fatalf("模型错误应 failed: %s", res.Task.State)
		}
		used, _, settles := q.snapshot()
		if settles < 1 {
			t.Fatalf("失败路径应释放预占: %+v", settles)
		}
		if used != 10 {
			t.Fatalf("失败释放后 used 应回到 10，实际 %d", used)
		}
	})
	t.Run("结算失败失败关闭且不重复释放", func(t *testing.T) {
		e := newTestEnv(t)
		q := &agentFakeAtomicQuota{used: 10, limit: 10000000, settleErr: errors.New("db down")}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("完成"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Quota: q})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskFailed || res.Task.Error == nil || res.Task.Error.Reason != ReasonModelUnavailable || !strings.Contains(res.Task.Error.Message, "记录每日 token 用量失败") {
			t.Fatalf("结算失败应失败关闭: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		_, _, settles := q.snapshot()
		if settles != 1 {
			t.Fatalf("结算失败不应再由 defer 按 0 释放: settles=%d", settles)
		}
	})
	t.Run("非原子实现读取失败失败关闭", func(t *testing.T) {
		e := newTestEnv(t)
		q := &agentFakeQuota{limit: 10000000, checkErr: errors.New("db down")}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("不应调用"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Quota: q})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskFailed || res.Task.Error == nil || res.Task.Error.Reason != ReasonBudgetExhausted || !strings.Contains(res.Task.Error.Message, "暂时无法确认今天助理的使用量") {
			t.Fatalf("读取失败应失败关闭: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if model.callCount() != 0 {
			t.Fatalf("模型不应调用: %d", model.callCount())
		}
	})
}

// ADR-197：每日配额只是被在途预占占满时，任务短暂等待后继续，而不是判为「今日用完」失败。
func TestAgentRuntimeQuotaBusyRetries(t *testing.T) {
	e := newTestEnv(t)
	q := &agentFakeAtomicQuota{limit: 1_000_000, busyTimes: 1}
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("完成"), nil
		},
	}}
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Quota: q})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil || res.Task.State != TaskDone {
		t.Fatalf("在途占满后应重试完成: state=%v err=%v taskErr=%+v", res.Task.State, err, res.Task.Error)
	}
	if u := parseAgentUsedCounters(res.Task.Used); u.ModelCalls != 1 {
		t.Fatalf("等待不应消耗模型调用次数: %+v", u)
	}

	q2 := &agentFakeAtomicQuota{limit: 1_000_000, busyTimes: 100}
	task2, cat2 := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat2, Quota: q2})
	res2, err := e.svc.RunTask(context.Background(), task2.ID)
	if err != nil || res2.Task.State != TaskFailed || res2.Task.Error == nil || strings.Contains(res2.Task.Error.Message, "明天") {
		t.Fatalf("持续占满应失败且提示稍后重试: state=%v err=%v taskErr=%+v", res2.Task.State, err, res2.Task.Error)
	}
}
