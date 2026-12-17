package platform

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// fakeMetrics 记录平台打点（第 15.7 节，ADR-248）。
type fakeMetrics struct {
	mu        sync.Mutex
	rejects   map[string]int
	turns     map[string]int
	execs     map[string]int
	egressOut int64
	egressIn  int64
}

func newFakeMetrics() *fakeMetrics {
	return &fakeMetrics{rejects: map[string]int{}, turns: map[string]int{}, execs: map[string]int{}}
}

func (f *fakeMetrics) BudgetRejected(reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rejects[reason]++
}

func (f *fakeMetrics) AgentTurn(outcome string, _ time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.turns[outcome]++
}

func (f *fakeMetrics) SandboxExec(outcome string, _ time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execs[outcome]++
}

func (f *fakeMetrics) SandboxEgress(out, in int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.egressOut += out
	f.egressIn += in
}

func TestBudgetRejectReason(t *testing.T) {
	r, ok := budgetRejectReason(billingBudgetExceeded("user_daily", "x"))
	assert.True(t, ok)
	assert.Equal(t, "user_daily", r)
	r, ok = budgetRejectReason(contract.Errorf(contract.CodePriceMissing, "无价目"))
	assert.True(t, ok)
	assert.Equal(t, "price_missing", r)
	_, ok = budgetRejectReason(contract.Errorf(contract.CodeInvalidInput, "x"))
	assert.False(t, ok)
	_, ok = budgetRejectReason(errors.New("db"))
	assert.False(t, ok)
	_, ok = budgetRejectReason(nil)
	assert.False(t, ok)
	// 原因缺失或不在规格枚举内时归为 other，避免标签基数失控
	e := contract.Errorf(contract.CodeBudgetExceeded, "x")
	r, ok = budgetRejectReason(e)
	assert.True(t, ok)
	assert.Equal(t, "other", r)
}

func TestSandboxExecOutcome(t *testing.T) {
	assert.Equal(t, "error", sandboxExecOutcome(nil, errors.New("x")))
	assert.Equal(t, "ok", sandboxExecOutcome(&RuntimeExecResult{}, nil))
	assert.Equal(t, "nonzero", sandboxExecOutcome(&RuntimeExecResult{ExitCode: 2}, nil))
	assert.Equal(t, "timeout", sandboxExecOutcome(&RuntimeExecResult{TimedOut: true, ExitCode: -1}, nil))
	assert.Equal(t, "canceled", sandboxExecOutcome(&RuntimeExecResult{Canceled: true, ExitCode: -1}, nil))
}

func TestAgentTurnOutcome(t *testing.T) {
	o, ok := agentTurnOutcome(nil, errors.New("x"))
	assert.True(t, ok)
	assert.Equal(t, "error", o)
	_, ok = agentTurnOutcome(&AgentAdvanceResult{}, nil)
	assert.False(t, ok, "没有回合（预算前置失败等）不计入回合耗时")
	o, ok = agentTurnOutcome(&AgentAdvanceResult{Turn: &TurnRecord{State: TurnDone}}, nil)
	assert.True(t, ok)
	assert.Equal(t, "done", o)
	o, _ = agentTurnOutcome(&AgentAdvanceResult{Turn: &TurnRecord{State: TurnFailed}}, nil)
	assert.Equal(t, "failed", o)
}

func TestNilMetricsIsNoop(t *testing.T) {
	s := &Service{}
	m := s.metrics()
	m.BudgetRejected("org")
	m.AgentTurn("done", time.Second)
	m.SandboxExec("ok", time.Second)
	m.SandboxEgress(1, 2)
}

func TestHealthStatus(t *testing.T) {
	assert.Equal(t, "off", assistantHealthStatus(false, AgentHealthCounts{}))
	assert.Equal(t, "ok", assistantHealthStatus(true, AgentHealthCounts{Blocked24h: 3}))
	assert.Equal(t, "degraded", assistantHealthStatus(true, AgentHealthCounts{Blocked24h: 21}))
	assert.Equal(t, "off", runtimeHealthStatus(false, 0))
	assert.Equal(t, "ok", runtimeHealthStatus(true, 0))
	assert.Equal(t, "degraded", runtimeHealthStatus(true, 1))
	assert.Equal(t, "ok", billingHealthStatus(BillingReadiness{}))
	assert.Equal(t, "degraded", billingHealthStatus(BillingReadiness{Problems: []string{"x"}}))
}
