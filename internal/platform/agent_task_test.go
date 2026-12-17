package platform

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 本文件是 Agent 任务核心（第 20.3 节）的纯逻辑单测：状态机、来源推导、等待条件、
// 恢复点选择（restart / checkpoint）、崩溃恢复决策与工具调用副作用判定。不访问数据库。

var taskNow = time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

func mustWaitingFor(t *testing.T, typ WaitingType, id string, ttl time.Duration, now time.Time) *WaitingFor {
	t.Helper()
	w, err := NewWaitingFor(typ, id, ttl, now)
	if err != nil {
		t.Fatalf("NewWaitingFor(%s): %v", typ, err)
	}
	return &w
}

func TestAgentTaskStateMethods(t *testing.T) {
	all := []TaskState{TaskQueued, TaskRunning, TaskWaitingUser, TaskWaitingApproval, TaskWaitingExternal, TaskBlocked, TaskDone, TaskFailed, TaskCancelled}
	for _, s := range all {
		if !s.Valid() {
			t.Errorf("%s 应为合法状态", s)
		}
	}
	for _, s := range []TaskState{"", "pending", "waiting", "running2"} {
		if s.Valid() {
			t.Errorf("%q 不应为合法状态", s)
		}
	}
	for _, s := range []TaskState{TaskDone, TaskFailed, TaskCancelled} {
		if !s.IsTerminal() || s.IsWaiting() || s.IsActive() {
			t.Errorf("%s 应为终态、非 waiting、非活跃", s)
		}
	}
	for _, s := range []TaskState{TaskWaitingUser, TaskWaitingApproval, TaskWaitingExternal} {
		if s.IsTerminal() || !s.IsWaiting() || !s.IsActive() {
			t.Errorf("%s 应为 waiting 且活跃、非终态", s)
		}
	}
	for _, s := range []TaskState{TaskQueued} {
		if s.IsTerminal() || s.IsWaiting() || s.IsActive() {
			t.Errorf("%s 应为非终态、非 waiting、非活跃", s)
		}
	}
	for _, s := range []TaskState{TaskRunning, TaskBlocked} {
		if s.IsTerminal() || s.IsWaiting() || !s.IsActive() {
			t.Errorf("%s 应为活跃、非终态、非 waiting", s)
		}
	}
}

// TestAgentTaskStateTransitions 覆盖 20.3.4 的全部合法迁移与非法迁移（表驱动）。
func TestAgentTaskStateTransitions(t *testing.T) {
	userWait := func() *WaitingFor { return mustWaitingFor(t, WaitingUser, "q-1", 0, taskNow) }
	approvalWait := func() *WaitingFor { return mustWaitingFor(t, WaitingApproval, "conf-1", 0, taskNow) }
	externalWait := func() *WaitingFor { return mustWaitingFor(t, WaitingExternal, "exec-1", 0, taskNow) }
	extLongWait := func() *WaitingFor {
		return mustWaitingFor(t, WaitingExternal, "exec-2", 24*time.Hour, taskNow)
	}
	legal := []struct {
		name string
		req  TransitionRequest
	}{
		{"queued→running claim", TransitionRequest{From: TaskQueued, To: TaskRunning, Trigger: TriggerClaim, Now: taskNow}},
		{"queued→cancelled", TransitionRequest{From: TaskQueued, To: TaskCancelled, Trigger: TriggerCancel, Now: taskNow}},
		{"running→waiting_user", TransitionRequest{From: TaskRunning, To: TaskWaitingUser, Trigger: TriggerAskUser, Waiting: userWait(), Now: taskNow}},
		{"running→waiting_approval", TransitionRequest{From: TaskRunning, To: TaskWaitingApproval, Trigger: TriggerNeedApproval, Waiting: approvalWait(), Now: taskNow}},
		{"running→waiting_external", TransitionRequest{From: TaskRunning, To: TaskWaitingExternal, Trigger: TriggerWaitExternal, Waiting: externalWait(), Now: taskNow}},
		{"running→waiting_external 24h", TransitionRequest{From: TaskRunning, To: TaskWaitingExternal, Trigger: TriggerWaitExternal, Waiting: extLongWait(), Now: taskNow}},
		{"running→blocked stalled", TransitionRequest{From: TaskRunning, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}, Now: taskNow}},
		{"running→blocked incomplete_effect", TransitionRequest{From: TaskRunning, To: TaskBlocked, Trigger: TriggerIncompleteEffect, Err: &TaskError{Reason: ReasonIncompleteEffect}, Now: taskNow}},
		{"running→blocked runtime_reset", TransitionRequest{From: TaskRunning, To: TaskBlocked, Trigger: TriggerRuntimeReset, Err: &TaskError{Reason: ReasonRuntimeReset}, Now: taskNow}},
		{"running→blocked 无 trigger 任意原因", TransitionRequest{From: TaskRunning, To: TaskBlocked, Err: &TaskError{Reason: "external_failure"}, Now: taskNow}},
		{"running→blocked budget_exhausted（ADR-308 优雅收尾）", TransitionRequest{From: TaskRunning, To: TaskBlocked, Trigger: TriggerBudgetExhausted, Err: &TaskError{Reason: ReasonBudgetExhausted}, Now: taskNow}},
		{"running→done", TransitionRequest{From: TaskRunning, To: TaskDone, Trigger: TriggerComplete, Now: taskNow}},
		{"running→failed", TransitionRequest{From: TaskRunning, To: TaskFailed, Trigger: TriggerFail, Err: &TaskError{Reason: ReasonBudgetExhausted}, Now: taskNow}},
		{"running→cancelled", TransitionRequest{From: TaskRunning, To: TaskCancelled, Trigger: TriggerCancel, Now: taskNow}},
		{"waiting_user→running", TransitionRequest{From: TaskWaitingUser, To: TaskRunning, Trigger: TriggerWaitResolved, Now: taskNow}},
		{"waiting_user→blocked timeout", TransitionRequest{From: TaskWaitingUser, To: TaskBlocked, Trigger: TriggerTimeout, Err: &TaskError{Reason: ReasonTimeout}, Now: taskNow}},
		{"waiting_user→cancelled", TransitionRequest{From: TaskWaitingUser, To: TaskCancelled, Trigger: TriggerCancel, Now: taskNow}},
		{"waiting_approval→running", TransitionRequest{From: TaskWaitingApproval, To: TaskRunning, Trigger: TriggerWaitResolved, Now: taskNow}},
		{"waiting_approval→blocked timeout", TransitionRequest{From: TaskWaitingApproval, To: TaskBlocked, Trigger: TriggerTimeout, Err: &TaskError{Reason: ReasonTimeout}, Now: taskNow}},
		{"waiting_approval→cancelled", TransitionRequest{From: TaskWaitingApproval, To: TaskCancelled, Trigger: TriggerCancel, Now: taskNow}},
		{"waiting_external→running", TransitionRequest{From: TaskWaitingExternal, To: TaskRunning, Trigger: TriggerWaitResolved, Now: taskNow}},
		{"waiting_external→blocked timeout", TransitionRequest{From: TaskWaitingExternal, To: TaskBlocked, Trigger: TriggerTimeout, Err: &TaskError{Reason: ReasonTimeout}, Now: taskNow}},
		{"waiting_external→blocked runtime_reset", TransitionRequest{From: TaskWaitingExternal, To: TaskBlocked, Trigger: TriggerRuntimeReset, Err: &TaskError{Reason: ReasonRuntimeReset}, Now: taskNow}},
		{"waiting_external→cancelled", TransitionRequest{From: TaskWaitingExternal, To: TaskCancelled, Trigger: TriggerCancel, Now: taskNow}},
		{"blocked→running continue", TransitionRequest{From: TaskBlocked, To: TaskRunning, Trigger: TriggerContinue, Now: taskNow}},
		{"blocked→queued continue", TransitionRequest{From: TaskBlocked, To: TaskQueued, Trigger: TriggerContinue, Now: taskNow}},
		{"blocked→cancelled", TransitionRequest{From: TaskBlocked, To: TaskCancelled, Trigger: TriggerCancel, Now: taskNow}},
		{"无 trigger 的合法边 queued→running", TransitionRequest{From: TaskQueued, To: TaskRunning, Now: taskNow}},
		{"无 trigger 的合法边 running→done", TransitionRequest{From: TaskRunning, To: TaskDone, Now: taskNow}},
	}
	for _, tc := range legal {
		t.Run("合法/"+tc.name, func(t *testing.T) {
			if !CanTransition(tc.req.From, tc.req.To) {
				t.Fatalf("CanTransition(%s, %s) = false，want true", tc.req.From, tc.req.To)
			}
			if err := ValidateTransition(tc.req); err != nil {
				t.Fatalf("ValidateTransition: %v", err)
			}
		})
	}

	illegal := []struct {
		name string
		req  TransitionRequest
	}{
		{"终态 done 不可逆→cancelled", TransitionRequest{From: TaskDone, To: TaskCancelled, Trigger: TriggerCancel, Now: taskNow}},
		{"终态 done 不可逆→running", TransitionRequest{From: TaskDone, To: TaskRunning, Trigger: TriggerContinue, Now: taskNow}},
		{"终态 done 不可逆→queued", TransitionRequest{From: TaskDone, To: TaskQueued, Now: taskNow}},
		{"终态 failed 不可逆→cancelled", TransitionRequest{From: TaskFailed, To: TaskCancelled, Trigger: TriggerCancel, Now: taskNow}},
		{"终态 failed 不可逆→running", TransitionRequest{From: TaskFailed, To: TaskRunning, Trigger: TriggerContinue, Now: taskNow}},
		{"终态 cancelled 不可逆→running", TransitionRequest{From: TaskCancelled, To: TaskRunning, Trigger: TriggerContinue, Now: taskNow}},
		{"终态 cancelled 不可逆→cancelled", TransitionRequest{From: TaskCancelled, To: TaskCancelled, Trigger: TriggerCancel, Now: taskNow}},
		{"queued→blocked", TransitionRequest{From: TaskQueued, To: TaskBlocked, Err: &TaskError{Reason: ReasonStalled}, Now: taskNow}},
		{"queued→waiting_user", TransitionRequest{From: TaskQueued, To: TaskWaitingUser, Waiting: userWait(), Now: taskNow}},
		{"queued→done", TransitionRequest{From: TaskQueued, To: TaskDone, Now: taskNow}},
		{"queued→failed", TransitionRequest{From: TaskQueued, To: TaskFailed, Err: &TaskError{Reason: "x"}, Now: taskNow}},
		{"queued→queued", TransitionRequest{From: TaskQueued, To: TaskQueued, Now: taskNow}},
		{"running→queued 只允许崩溃恢复", TransitionRequest{From: TaskRunning, To: TaskQueued, Now: taskNow}},
		{"running→running 不是迁移", TransitionRequest{From: TaskRunning, To: TaskRunning, Now: taskNow}},
		{"blocked→done", TransitionRequest{From: TaskBlocked, To: TaskDone, Now: taskNow}},
		{"blocked→failed", TransitionRequest{From: TaskBlocked, To: TaskFailed, Err: &TaskError{Reason: "x"}, Now: taskNow}},
		{"blocked→waiting_user", TransitionRequest{From: TaskBlocked, To: TaskWaitingUser, Waiting: userWait(), Now: taskNow}},
		{"blocked→waiting_approval", TransitionRequest{From: TaskBlocked, To: TaskWaitingApproval, Waiting: approvalWait(), Now: taskNow}},
		{"blocked→waiting_external", TransitionRequest{From: TaskBlocked, To: TaskWaitingExternal, Waiting: externalWait(), Now: taskNow}},
		{"waiting_user→waiting_approval", TransitionRequest{From: TaskWaitingUser, To: TaskWaitingApproval, Waiting: approvalWait(), Now: taskNow}},
		{"waiting_user→waiting_external", TransitionRequest{From: TaskWaitingUser, To: TaskWaitingExternal, Waiting: externalWait(), Now: taskNow}},
		{"waiting_user→done", TransitionRequest{From: TaskWaitingUser, To: TaskDone, Now: taskNow}},
		{"waiting_user→queued", TransitionRequest{From: TaskWaitingUser, To: TaskQueued, Now: taskNow}},
		{"waiting_approval→failed", TransitionRequest{From: TaskWaitingApproval, To: TaskFailed, Err: &TaskError{Reason: "x"}, Now: taskNow}},
		{"waiting_external→waiting_external", TransitionRequest{From: TaskWaitingExternal, To: TaskWaitingExternal, Waiting: externalWait(), Now: taskNow}},
	}
	for _, tc := range illegal {
		t.Run("非法/"+tc.name, func(t *testing.T) {
			if CanTransition(tc.req.From, tc.req.To) {
				t.Fatalf("CanTransition(%s, %s) = true，want false", tc.req.From, tc.req.To)
			}
			wantCode(t, ValidateTransition(tc.req), contract.CodeConflict)
		})
	}
}

// TestAgentTaskTransitionConstraints 覆盖 waiting_* 需要 waiting_for、blocked/failed 需要 error 等附加约束。
func TestAgentTaskTransitionConstraints(t *testing.T) {
	userWait := mustWaitingFor(t, WaitingUser, "q-1", 0, taskNow)
	approvalWait := mustWaitingFor(t, WaitingApproval, "conf-1", 0, taskNow)

	t.Run("waiting_* 缺少 waiting_for", func(t *testing.T) {
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingUser, Trigger: TriggerAskUser, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingApproval, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingExternal, Now: taskNow}), contract.CodeConflict)
	})
	t.Run("waiting_for 类型必须与 waiting 状态一致", func(t *testing.T) {
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingUser, Waiting: approvalWait, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingApproval, Waiting: userWait, Now: taskNow}), contract.CodeConflict)
	})
	t.Run("非 waiting 状态不得带 waiting_for", func(t *testing.T) {
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskDone, Waiting: userWait, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskBlocked, To: TaskRunning, Trigger: TriggerContinue, Waiting: userWait, Now: taskNow}), contract.CodeConflict)
	})
	t.Run("waiting_* 离开时不得带 waiting_for（由调用方清除）", func(t *testing.T) {
		if err := ValidateTransition(TransitionRequest{From: TaskWaitingUser, To: TaskRunning, Trigger: TriggerWaitResolved, Now: taskNow}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("blocked/failed 必须带 error.reason", func(t *testing.T) {
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskBlocked, Trigger: TriggerStalled, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskBlocked, Err: &TaskError{}, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskBlocked, Err: &TaskError{Reason: "  "}, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskFailed, Trigger: TriggerFail, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskFailed, Err: &TaskError{Reason: ""}, Now: taskNow}), contract.CodeConflict)
	})
	t.Run("其他状态不得携带 error", func(t *testing.T) {
		e := &TaskError{Reason: "x"}
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskDone, Trigger: TriggerComplete, Err: e, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskCancelled, Trigger: TriggerCancel, Err: e, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskQueued, To: TaskRunning, Trigger: TriggerClaim, Err: e, Now: taskNow}), contract.CodeConflict)
	})
	t.Run("waiting_for 过期或超过上限", func(t *testing.T) {
		expired := WaitingFor{Type: WaitingUser, ID: "q", ExpiresAt: taskNow}
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingUser, Waiting: &expired, Now: taskNow}), contract.CodeValidationFailed)
		past := WaitingFor{Type: WaitingUser, ID: "q", ExpiresAt: taskNow.Add(-time.Second)}
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingUser, Waiting: &past, Now: taskNow}), contract.CodeValidationFailed)
		tooLong := WaitingFor{Type: WaitingUser, ID: "q", ExpiresAt: taskNow.Add(8*time.Hour + time.Minute)}
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingUser, Waiting: &tooLong, Now: taskNow}), contract.CodeValidationFailed)
		tooLongApproval := WaitingFor{Type: WaitingApproval, ID: "c", ExpiresAt: taskNow.Add(24*time.Hour + time.Second)}
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingApproval, Waiting: &tooLongApproval, Now: taskNow}), contract.CodeValidationFailed)
		tooLongExternal := WaitingFor{Type: WaitingExternal, ID: "e", ExpiresAt: taskNow.Add(25 * time.Hour)}
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingExternal, Waiting: &tooLongExternal, Now: taskNow}), contract.CodeValidationFailed)
		unknownType := WaitingFor{Type: "browser", ID: "b", ExpiresAt: taskNow.Add(time.Minute)}
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingUser, Waiting: &unknownType, Now: taskNow}), contract.CodeValidationFailed)
	})
	t.Run("trigger 与迁移/原因不匹配", func(t *testing.T) {
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskQueued, To: TaskRunning, Trigger: TriggerComplete, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskDone, Trigger: TriggerFail, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskBlocked, Trigger: TriggerTimeout, Err: &TaskError{Reason: ReasonTimeout}, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskWaitingUser, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskWaitingUser, To: TaskBlocked, Trigger: TriggerTimeout, Err: &TaskError{Reason: ReasonStalled}, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonTimeout}, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingUser, Trigger: TriggerNeedApproval, Waiting: userWait, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskRunning, Trigger: TriggerClaim, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskBlocked, To: TaskQueued, Trigger: TriggerComplete, Now: taskNow}), contract.CodeConflict)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskDone, Trigger: "unknown_trigger", Now: taskNow}), contract.CodeValidationFailed)
	})
	t.Run("未知状态与超长 error 字段", func(t *testing.T) {
		wantCode(t, ValidateTransition(TransitionRequest{From: "bogus", To: TaskRunning, Now: taskNow}), contract.CodeValidationFailed)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskQueued, To: "bogus", Now: taskNow}), contract.CodeValidationFailed)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskBlocked, Err: &TaskError{Reason: strings.Repeat("x", 65)}, Now: taskNow}), contract.CodeValidationFailed)
		wantCode(t, ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskFailed, Err: &TaskError{Reason: "x", Message: strings.Repeat("y", 2001)}, Now: taskNow}), contract.CodeValidationFailed)
	})
	t.Run("Now 为零时按当前时间校验", func(t *testing.T) {
		w := WaitingFor{Type: WaitingUser, ID: "q", ExpiresAt: time.Now().Add(10 * time.Minute)}
		if err := ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingUser, Waiting: &w}); err != nil {
			t.Fatalf("未来 10 分钟的 waiting_for 应合法: %v", err)
		}
	})
}

func TestWaitingForTTLAndJSON(t *testing.T) {
	if d, err := WaitingTTL(WaitingUser); err != nil || d != 8*time.Hour { // ADR-244
		t.Fatalf("waiting_user 默认 TTL = %v, %v", d, err)
	}
	if d, err := WaitingTTL(WaitingApproval); err != nil || d != 24*time.Hour {
		t.Fatalf("waiting_approval 默认 TTL = %v, %v", d, err)
	}
	if d, err := WaitingTTL(WaitingExternal); err != nil || d != 30*time.Minute {
		t.Fatalf("waiting_external 默认 TTL = %v, %v", d, err)
	}
	if _, err := WaitingTTL("bogus"); err == nil {
		t.Fatal("未知等待类型应报错")
	}
	for typ, want := range map[WaitingType]TaskState{WaitingUser: TaskWaitingUser, WaitingApproval: TaskWaitingApproval, WaitingExternal: TaskWaitingExternal} {
		got, err := WaitingStateFor(typ)
		if err != nil || got != want {
			t.Fatalf("WaitingStateFor(%s) = %s, %v", typ, got, err)
		}
		if back, ok := WaitingTypeForState(want); !ok || back != typ {
			t.Fatalf("WaitingTypeForState(%s) = %s, %v", want, back, ok)
		}
	}
	if _, ok := WaitingTypeForState(TaskRunning); ok {
		t.Fatal("running 不是 waiting 状态")
	}

	// 默认 TTL 与 external 覆盖
	w := mustWaitingFor(t, WaitingUser, "q-1", 0, taskNow)
	if w.Type != WaitingUser || w.ID != "q-1" || !w.ExpiresAt.Equal(taskNow.Add(8*time.Hour)) {
		t.Fatalf("user waiting_for = %+v", w)
	}
	ext5 := mustWaitingFor(t, WaitingExternal, "exec-1", 5*time.Minute, taskNow)
	if !ext5.ExpiresAt.Equal(taskNow.Add(5 * time.Minute)) {
		t.Fatalf("external 覆盖 TTL = %+v", ext5)
	}
	// 显式给出默认 TTL 也合法
	if _, err := NewWaitingFor(WaitingApproval, "c", 24*time.Hour, taskNow); err != nil {
		t.Fatalf("approval 给出默认 TTL 应合法: %v", err)
	}
	// 非 external 不允许覆盖
	if _, err := NewWaitingFor(WaitingUser, "q", time.Hour, taskNow); err == nil {
		t.Fatal("waiting_user 不允许覆盖 TTL")
	}
	if _, err := NewWaitingFor(WaitingApproval, "c", time.Hour, taskNow); err == nil {
		t.Fatal("waiting_approval 不允许覆盖 TTL")
	}
	// external 覆盖上限 24 小时
	if _, err := NewWaitingFor(WaitingExternal, "e", 24*time.Hour+time.Second, taskNow); err == nil {
		t.Fatal("external 覆盖超过 24 小时应报错")
	}
	// id 长度上限
	if _, err := NewWaitingFor(WaitingUser, strings.Repeat("x", 201), 0, taskNow); err == nil {
		t.Fatal("waiting_for.id 超过 200 字符应报错")
	}
	// 未知类型
	if _, err := NewWaitingFor("bogus", "", 0, taskNow); err == nil {
		t.Fatal("未知等待类型应报错")
	}

	// JSON：expiresAt 固定宽度 UTC 格式，便于 ix_task_waiting_expiry 的文本比较
	b, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON := `{"type":"user","id":"q-1","expiresAt":"2026-12-14T18:00:00.000000000Z"}`
	if string(b) != wantJSON {
		t.Fatalf("waiting_for JSON = %s，want %s", b, wantJSON)
	}
	var back WaitingFor
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.Type != w.Type || back.ID != w.ID || !back.ExpiresAt.Equal(w.ExpiresAt) {
		t.Fatalf("waiting_for roundtrip = %+v", back)
	}
	// 不带 id 时不输出 id
	noID := mustWaitingFor(t, WaitingExternal, "", 0, taskNow.Add(time.Minute))
	b, _ = json.Marshal(noID)
	if string(b) != `{"type":"external","expiresAt":"2026-12-14T10:31:00.000000000Z"}` {
		t.Fatalf("无 id waiting_for JSON = %s", b)
	}
	// 兼容解析标准 RFC3339（外部直接写入的 jsonb）
	var standard WaitingFor
	if err := json.Unmarshal([]byte(`{"type":"user","id":"q","expiresAt":"2026-12-14T10:30:00Z"}`), &standard); err != nil {
		t.Fatalf("解析标准 RFC3339 失败: %v", err)
	}
	if !standard.ExpiresAt.Equal(time.Date(2026, 12, 14, 10, 30, 0, 0, time.UTC)) {
		t.Fatalf("标准 RFC3339 解析 = %v", standard.ExpiresAt)
	}

	// Expired：到期时刻本身算过期
	if w.Expired(taskNow.Add(8*time.Hour - time.Minute)) {
		t.Fatal("未到期不应过期")
	}
	if !w.Expired(taskNow.Add(8 * time.Hour)) {
		t.Fatal("到期时刻应算过期")
	}
	if !w.Expired(taskNow.Add(8*time.Hour + time.Minute)) {
		t.Fatal("过期后应为过期")
	}
}

func TestNormalizeWaitingFor(t *testing.T) {
	// 零 ExpiresAt 按 TTL / 默认值补齐
	n, err := NormalizeWaitingFor(&WaitingFor{Type: WaitingExternal, ID: "e", TTL: 5 * time.Minute}, taskNow)
	if err != nil {
		t.Fatal(err)
	}
	if !n.ExpiresAt.Equal(taskNow.Add(5 * time.Minute)) {
		t.Fatalf("normalize = %+v", n)
	}
	n, err = NormalizeWaitingFor(&WaitingFor{Type: WaitingUser}, taskNow)
	if err != nil {
		t.Fatal(err)
	}
	if !n.ExpiresAt.Equal(taskNow.Add(8 * time.Hour)) {
		t.Fatalf("normalize 默认 = %+v", n)
	}
	// 显式 expiresAt 保留
	exp := taskNow.Add(10 * time.Minute)
	n, err = NormalizeWaitingFor(&WaitingFor{Type: WaitingExternal, ID: "e", ExpiresAt: exp}, taskNow)
	if err != nil || !n.ExpiresAt.Equal(exp) {
		t.Fatalf("normalize 显式 expiresAt = %+v, %v", n, err)
	}
	// 显式 expiresAt 超过 24 小时
	if _, err := NormalizeWaitingFor(&WaitingFor{Type: WaitingExternal, ExpiresAt: taskNow.Add(25 * time.Hour)}, taskNow); err == nil {
		t.Fatal("显式 expiresAt 超过 24 小时应报错")
	}
	// 显式 expiresAt 已在过去
	if _, err := NormalizeWaitingFor(&WaitingFor{Type: WaitingUser, ExpiresAt: taskNow}, taskNow); err == nil {
		t.Fatal("显式 expiresAt 不晚于当前时间应报错")
	}
	// 同时给出 ExpiresAt 与 TTL
	if _, err := NormalizeWaitingFor(&WaitingFor{Type: WaitingExternal, ExpiresAt: taskNow.Add(time.Minute), TTL: time.Minute}, taskNow); err == nil {
		t.Fatal("同时给出 expiresAt 与 TTL 应报错")
	}
}

func TestDeriveOrigin(t *testing.T) {
	allSources := []string{
		SourceConsoleInput, SourceConsolePaste, SourcePageContext, SourceMCPInbound, SourceInboundWebhook,
		SourceInboundEmail, SourceIMMessage, SourceFileContent, SourceBrowserPage, SourceSkillPrompt, SourceScheduled,
	}
	for _, s := range allSources {
		if !ValidMessageSource(s) {
			t.Errorf("%s 应为合法消息来源", s)
		}
		want := TaskOriginAutonomous
		if s == SourceConsoleInput {
			want = TaskOriginUserDirective
		}
		got, err := DeriveOrigin([]string{s})
		if err != nil || got != want {
			t.Errorf("DeriveOrigin(%s) = %s, %v；want %s", s, got, err, want)
		}
	}
	if ValidMessageSource("web_chat") || ValidMessageSource("") {
		t.Fatal("未登记的来源不合法")
	}
	// 只有唯一 console_input 才是 user_directive
	if got, err := DeriveOrigin([]string{SourceConsolePaste}); err != nil || got != TaskOriginAutonomous {
		t.Fatalf("粘贴内容必须 autonomous: %s, %v", got, err)
	}
	// 混合来源取最保守
	if got, err := DeriveOrigin([]string{SourceConsoleInput, SourceIMMessage}); err != nil || got != TaskOriginAutonomous {
		t.Fatalf("混合来源必须 autonomous: %s, %v", got, err)
	}
	// 重复来源去重后，仍是唯一 console_input
	norm, err := NormalizeSources([]string{SourceConsoleInput, SourceConsoleInput})
	if err != nil {
		t.Fatal(err)
	}
	if len(norm) != 1 || norm[0] != SourceConsoleInput {
		t.Fatalf("NormalizeSources 去重 = %v", norm)
	}
	if got, err := DeriveOrigin([]string{SourceConsoleInput, SourceConsoleInput}); err != nil || got != TaskOriginUserDirective {
		t.Fatalf("重复 console_input 去重后应为 user_directive: %s, %v", got, err)
	}
	// 保留顺序
	norm, err = NormalizeSources([]string{SourceIMMessage, SourceConsoleInput, SourceIMMessage})
	if err != nil {
		t.Fatal(err)
	}
	if len(norm) != 2 || norm[0] != SourceIMMessage || norm[1] != SourceConsoleInput {
		t.Fatalf("NormalizeSources 顺序 = %v", norm)
	}
	// 非法输入
	if _, err := DeriveOrigin(nil); err == nil {
		t.Fatal("空来源应报错")
	} else {
		wantCode(t, err, contract.CodeValidationFailed)
	}
	if _, err := DeriveOrigin([]string{"web_chat"}); err == nil {
		t.Fatal("未知来源应报错")
	}
}

func turnRec(seq int, state TurnState, calls ...TurnToolCall) TurnRecord {
	return TurnRecord{Seq: seq, State: state, ToolCalls: calls}
}

func TestTurnRecordHelpers(t *testing.T) {
	// HasResult：缺省、空、null 都算无结果；false / 0 / 空字符串是合法结果
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"", false}, {"   ", false}, {"null", false}, {" null ", false},
		{"false", true}, {"0", true}, {`""`, true}, {`{}`, true}, {`[]`, true}, {`{"ok":true}`, true},
	} {
		c := TurnToolCall{Result: json.RawMessage(tc.raw)}
		if tc.raw == "" {
			c.Result = nil
		}
		if got := c.HasResult(); got != tc.want {
			t.Errorf("HasResult(%q) = %v，want %v", tc.raw, got, tc.want)
		}
	}

	writeCall := TurnToolCall{ID: "call-1", CapabilityID: "crm.customer.create", SideEffect: true}
	readCall := TurnToolCall{ID: "call-2", CapabilityID: "crm.customer.query"}
	doneWrite := TurnToolCall{ID: "call-3", CapabilityID: "crm.customer.create", SideEffect: true, Result: json.RawMessage(`{"id":"c1"}`)}

	if (TurnRecord{}).HasSideEffect() {
		t.Fatal("无工具调用不应有副作用")
	}
	if (TurnRecord{ToolCalls: []TurnToolCall{readCall}}).HasSideEffect() {
		t.Fatal("只读调用不应有副作用")
	}
	if !(TurnRecord{ToolCalls: []TurnToolCall{readCall, writeCall}}).HasSideEffect() {
		t.Fatal("应识别有副作用调用")
	}
	if got := (TurnRecord{ToolCalls: []TurnToolCall{readCall, doneWrite}}).UnresolvedSideEffectIndex(); got != -1 {
		t.Fatalf("全部有结果时 UnresolvedSideEffectIndex = %d，want -1", got)
	}
	tr := TurnRecord{ToolCalls: []TurnToolCall{readCall, writeCall, doneWrite}}
	if got := tr.UnresolvedSideEffectIndex(); got != 1 {
		t.Fatalf("UnresolvedSideEffectIndex = %d，want 1", got)
	}
	if !tr.HasUnresolvedSideEffect() {
		t.Fatal("应报告未记录结果的副作用")
	}
	if (TurnRecord{ToolCalls: []TurnToolCall{readCall}}).HasUnresolvedSideEffect() {
		t.Fatal("只读调用无结果不算未记录的副作用")
	}
}

func TestPlanResume(t *testing.T) {
	writeCall := TurnToolCall{ID: "call-1", SideEffect: true}
	resolvedWrite := TurnToolCall{ID: "call-1", SideEffect: true, Result: json.RawMessage(`{"id":"c1"}`)}
	readCall := TurnToolCall{ID: "call-2", CapabilityID: "crm.customer.query"}

	t.Run("非 blocked 状态不可继续", func(t *testing.T) {
		for _, st := range []TaskState{TaskQueued, TaskRunning, TaskWaitingUser, TaskWaitingApproval, TaskWaitingExternal} {
			_, err := PlanResume(st, 0, nil)
			wantCode(t, err, contract.CodeConflict)
		}
		for _, st := range []TaskState{TaskDone, TaskFailed, TaskCancelled} {
			_, err := PlanResume(st, 2, []TurnRecord{turnRec(1, TurnDone), turnRec(2, TurnDone)})
			if err == nil {
				t.Fatalf("终态 %s 不可继续", st)
			}
			wantCode(t, err, contract.CodeConflict)
		}
	})

	t.Run("无检查点退回 queued 重头开始", func(t *testing.T) {
		for _, turns := range [][]TurnRecord{nil, {turnRec(1, TurnFailed)}, {turnRec(1, TurnStreaming, readCall)}} {
			p, err := PlanResume(TaskBlocked, 0, turns)
			if err != nil {
				t.Fatalf("PlanResume: %v", err)
			}
			if p.To != TaskQueued || !p.Restarted || p.CheckpointTurnSeq != 0 || p.ResumeFromTurn != 1 {
				t.Fatalf("无检查点恢复计划 = %+v", p)
			}
		}
	})

	t.Run("从最新检查点下一回合继续，已完成回合不重跑", func(t *testing.T) {
		p, err := PlanResume(TaskBlocked, 2, []TurnRecord{turnRec(1, TurnDone), turnRec(2, TurnDone), turnRec(3, TurnFailed)})
		if err != nil {
			t.Fatal(err)
		}
		if p.To != TaskRunning || p.Restarted || p.CheckpointTurnSeq != 2 || p.ResumeFromTurn != 3 {
			t.Fatalf("检查点恢复计划 = %+v", p)
		}
		// 检查点之后只有无副作用的未完成回合：可安全重做
		p, err = PlanResume(TaskBlocked, 2, []TurnRecord{turnRec(1, TurnDone), turnRec(2, TurnDone), turnRec(3, TurnStreaming, readCall)})
		if err != nil || p.To != TaskRunning || p.ResumeFromTurn != 3 {
			t.Fatalf("无副作用回合可重做: %+v, %v", p, err)
		}
		// 检查点之后未完成但已发起副作用（即使结果已记录）：不能从旧检查点重放（审计 B2）。
		if _, err := PlanResume(TaskBlocked, 2, []TurnRecord{turnRec(1, TurnDone), turnRec(2, TurnDone), turnRec(3, TurnStreaming, resolvedWrite)}); err == nil {
			t.Fatal("检查点后未完成且有副作用的回合应 conflict，不能自动重放")
		}
		// 检查点覆盖的回合含副作用结果：从检查点之后继续是安全的。
		p, err = PlanResume(TaskBlocked, 2, []TurnRecord{turnRec(1, TurnDone), turnRec(2, TurnDone, resolvedWrite), turnRec(3, TurnFailed, readCall)})
		if err != nil || p.To != TaskRunning || p.ResumeFromTurn != 3 {
			t.Fatalf("检查点已覆盖副作用回合: %+v, %v", p, err)
		}
		// 输入乱序也能得到相同计划
		p, err = PlanResume(TaskBlocked, 2, []TurnRecord{turnRec(3, TurnFailed), turnRec(1, TurnDone), turnRec(2, TurnDone)})
		if err != nil || p.ResumeFromTurn != 3 {
			t.Fatalf("乱序回合恢复计划 = %+v, %v", p, err)
		}
	})

	t.Run("不能自动重做有副作用无结果的回合", func(t *testing.T) {
		cases := [][]TurnRecord{
			{turnRec(1, TurnDone), turnRec(2, TurnDone), turnRec(3, TurnStreaming, writeCall)},
			{turnRec(1, TurnDone), turnRec(2, TurnDone), turnRec(3, TurnPending, writeCall)},
			{turnRec(1, TurnDone), turnRec(2, TurnDone), turnRec(3, TurnDone, writeCall)},      // 已完成但缺结果（记录不一致）
			{turnRec(1, TurnDone), turnRec(2, TurnDone), turnRec(3, TurnFailed, writeCall)},    // 失败但缺结果
			{turnRec(1, TurnStreaming, writeCall), turnRec(2, TurnDone), turnRec(3, TurnDone)}, // 尚无检查点（CP=0）
		}
		for i, turns := range cases {
			cp := 0
			if i < 4 {
				cp = 2
			}
			_, err := PlanResume(TaskBlocked, cp, turns)
			wantCode(t, err, contract.CodeConflict)
		}
	})

	t.Run("检查点落后于已完成回合时拒绝（避免已完成回合重跑）", func(t *testing.T) {
		_, err := PlanResume(TaskBlocked, 2, []TurnRecord{turnRec(1, TurnDone), turnRec(2, TurnDone), turnRec(3, TurnDone)})
		wantCode(t, err, contract.CodeConflict)
		_, err = PlanResume(TaskBlocked, 0, []TurnRecord{turnRec(1, TurnDone)})
		wantCode(t, err, contract.CodeConflict)
	})

	t.Run("负数检查点视为非法输入", func(t *testing.T) {
		_, err := PlanResume(TaskBlocked, -1, nil)
		wantCode(t, err, contract.CodeValidationFailed)
	})
}

func TestPlanOrphanRecovery(t *testing.T) {
	writeCall := TurnToolCall{ID: "call-1", CapabilityID: "crm.customer.create", SideEffect: true}
	writeCall2 := TurnToolCall{ID: "call-2", CapabilityID: "mail.send", SideEffect: true}
	resolvedWrite := TurnToolCall{ID: "call-1", SideEffect: true, Result: json.RawMessage(`{"id":"c1"}`)}
	readCall := TurnToolCall{ID: "call-3", CapabilityID: "crm.customer.query"}
	turn := func(seq int, state TurnState, calls ...TurnToolCall) TurnRecord {
		return TurnRecord{Seq: seq, State: state, ToolCalls: calls}
	}

	// 没有回合 → 退回 queued
	if p := PlanOrphanRecovery(nil, nil); p.Action != OrphanRecoverToQueued || p.ResolvedCallIndex != -1 {
		t.Fatalf("无回合恢复 = %+v", p)
	}
	// 无副作用 streaming / pending / failed / done → running
	for _, st := range []TurnState{TurnStreaming, TurnPending, TurnFailed, TurnDone} {
		if p := PlanOrphanRecovery([]TurnRecord{turn(1, st, readCall)}, nil); p.Action != OrphanRecoverToRunning || p.ResolvedCallIndex != -1 {
			t.Fatalf("%s 无副作用恢复 = %+v", st, p)
		}
		if p := PlanOrphanRecovery([]TurnRecord{turn(1, st)}, nil); p.Action != OrphanRecoverToRunning {
			t.Fatalf("%s 空回合恢复 = %+v", st, p)
		}
	}
	// 有副作用且无结果、查不到幂等结果 → blocked(incomplete_effect)
	tr := []TurnRecord{turn(2, TurnStreaming, readCall, writeCall)}
	p := PlanOrphanRecovery(tr, nil)
	if p.Action != OrphanRecoverToBlocked || p.Err == nil || p.Err.Reason != ReasonIncompleteEffect {
		t.Fatalf("有副作用无结果恢复 = %+v", p)
	}
	// resolved 为 JSON null 视同查不到
	if p := PlanOrphanRecovery(tr, json.RawMessage(`null`)); p.Action != OrphanRecoverToBlocked {
		t.Fatalf("resolved=null 应 blocked: %+v", p)
	}
	// 查到幂等结果 → 补写唯一一条未记录结果的副作用调用，保持 running
	p = PlanOrphanRecovery(tr, json.RawMessage(`{"id":"c1"}`))
	if p.Action != OrphanRecoverToRunning || p.ResolvedCallIndex != 1 || p.ResolvedCallID != "call-1" || p.ResolvedTurnSeq != 2 {
		t.Fatalf("补结果恢复 = %+v", p)
	}
	// 未完成回合中已有结果的副作用：不能自动恢复为 running（否则从旧检查点重放，审计 B2）。
	recorded := []TurnRecord{turn(2, TurnFailed, readCall, resolvedWrite)}
	if p := PlanOrphanRecovery(recorded, nil); p.Action != OrphanRecoverToBlocked || p.Err == nil || p.Err.Reason != ReasonIncompleteEffect {
		t.Fatalf("已记录副作用但未完成应 blocked: %+v", p)
	}
	if p := PlanOrphanRecovery(recorded, json.RawMessage(`{"id":"x"}`)); p.Action != OrphanRecoverToBlocked {
		t.Fatalf("已记录副作用未完成即使给 resolved 也应 blocked: %+v", p)
	}
	// 结果可以是 false / 0 等假值
	if p := PlanOrphanRecovery(tr, json.RawMessage(`false`)); p.Action != OrphanRecoverToRunning || p.ResolvedCallIndex != 1 {
		t.Fatalf("false 结果也应算查到: %+v", p)
	}
	// 未完成回合的副作用全部有结果：仍不能自动恢复为 running（结果未进检查点，重放会重复；审计 B2）。
	resolvedWrite2 := TurnToolCall{ID: "call-2", CapabilityID: "mail.send", SideEffect: true, Result: json.RawMessage(`{"sent":true}`)}
	if p := PlanOrphanRecovery([]TurnRecord{turn(2, TurnStreaming, resolvedWrite, resolvedWrite2, readCall)}, nil); p.Action != OrphanRecoverToBlocked {
		t.Fatalf("未完成回合全部有结果也应 blocked: %+v", p)
	}
	// 副作用结果位于已 done 的回合 → 可继续（检查点/回合已完成）。
	if p := PlanOrphanRecovery([]TurnRecord{turn(2, TurnDone, resolvedWrite, resolvedWrite2, readCall)}, nil); p.Action != OrphanRecoverToRunning || p.ResolvedCallIndex != -1 {
		t.Fatalf("已完成回合有结果应 running = %+v", p)
	}
	// 两条副作用都无结果：只补一条仍不安全 → blocked
	trTwo := []TurnRecord{turn(2, TurnStreaming, writeCall, writeCall2)}
	if p := PlanOrphanRecovery(trTwo, json.RawMessage(`{"ok":true}`)); p.Action != OrphanRecoverToBlocked {
		t.Fatalf("多条副作用只补一条应 blocked: %+v", p)
	}
	// done / failed 回合带未记录结果的副作用 → blocked（不能因为回合已结束就跳过检查）
	for _, st := range []TurnState{TurnDone, TurnFailed} {
		if p := PlanOrphanRecovery([]TurnRecord{turn(1, st, writeCall)}, nil); p.Action != OrphanRecoverToBlocked {
			t.Fatalf("%s 回合未记录副作用应 blocked: %+v", st, p)
		}
		if p := PlanOrphanRecovery([]TurnRecord{turn(1, st, writeCall)}, json.RawMessage(`{"ok":1}`)); p.Action != OrphanRecoverToRunning || p.ResolvedTurnSeq != 1 || p.ResolvedCallIndex != 0 {
			t.Fatalf("%s 回合补写后恢复 = %+v", st, p)
		}
	}
	// 更早回合未记录副作用 + 最后一回合读操作 → 仍 blocked
	if p := PlanOrphanRecovery([]TurnRecord{turn(1, TurnDone, writeCall), turn(2, TurnStreaming, readCall)}, nil); p.Action != OrphanRecoverToBlocked {
		t.Fatalf("更早回合未记录副作用应 blocked: %+v", p)
	}
	// 存在多个未完成回合（无副作用）→ blocked，不能自动确定恢复点
	if p := PlanOrphanRecovery([]TurnRecord{turn(1, TurnStreaming), turn(2, TurnPending)}, nil); p.Action != OrphanRecoverToBlocked {
		t.Fatalf("多活跃回合应 blocked: %+v", p)
	}
	// 未知回合状态保守转 blocked
	if p := PlanOrphanRecovery([]TurnRecord{turn(1, "bogus")}, nil); p.Action != OrphanRecoverToBlocked || p.Err == nil || p.Err.Reason != ReasonIncompleteEffect {
		t.Fatalf("未知回合状态恢复 = %+v", p)
	}
}

func TestTurnStateValid(t *testing.T) {
	for _, s := range []TurnState{TurnPending, TurnStreaming, TurnDone, TurnFailed} {
		if !s.Valid() {
			t.Errorf("%s 应为合法回合状态", s)
		}
	}
	for _, s := range []TurnState{"", "success", "running"} {
		if s.Valid() {
			t.Errorf("%q 不应为合法回合状态", s)
		}
	}
}

// 恢复审计边角：多活跃回合 + 单条未决 + resolved 仍 blocked；检查点所在回合未决副作用阻止恢复。
func TestRecoveryAuditEdges(t *testing.T) {
	writeCall := TurnToolCall{ID: "w", CapabilityID: "crm.customer.create", SideEffect: true}
	// 多活跃回合优先于补写分支：即使只有一条未决且给了 resolved，也不能 running。
	turns := []TurnRecord{
		{Seq: 1, State: TurnStreaming},
		{Seq: 2, State: TurnStreaming, ToolCalls: []TurnToolCall{writeCall}},
	}
	if p := PlanOrphanRecovery(turns, json.RawMessage(`{"ok":true}`)); p.Action != OrphanRecoverToBlocked {
		t.Fatalf("多活跃回合 + 单未决 + resolved 应 blocked: %+v", p)
	}
	// 检查点所在回合本身有未记录副作用（历史坏数据）→ 不得恢复。
	_, err := PlanResume(TaskBlocked, 2, []TurnRecord{{Seq: 2, State: TurnDone, ToolCalls: []TurnToolCall{writeCall}}})
	wantCode(t, err, "conflict")
	// 更早回合有未记录副作用 → 不得恢复。
	_, err = PlanResume(TaskBlocked, 2, []TurnRecord{
		{Seq: 1, State: TurnDone, ToolCalls: []TurnToolCall{writeCall}},
		{Seq: 2, State: TurnDone},
	})
	wantCode(t, err, "conflict")
}

// U12（ADR-366）：任务列表区分等待类型——等你回答 / 等你允许命令 / 等你允许网站 / 等你填表 / 等你确认操作。
func TestAgentTaskWaitKind(t *testing.T) {
	cases := []struct {
		state TaskState
		w     *WaitingFor
		want  string
	}{
		{TaskWaitingUser, &WaitingFor{Type: WaitingUser, ID: "ask_3_1"}, "question"},
		{TaskWaitingUser, &WaitingFor{Type: WaitingUser, ID: "approve_bash_ab12"}, "command"},
		{TaskWaitingUser, &WaitingFor{Type: WaitingUser, ID: "approve_browser_cd34"}, "browser"},
		{TaskWaitingUser, &WaitingFor{Type: WaitingUser, ID: "form_2_1"}, "form"},
		{TaskWaitingApproval, &WaitingFor{Type: WaitingConfirmation, ID: "0193a5c0-0000-7000-8000-000000000001"}, "confirm"},
		{TaskWaitingApproval, &WaitingFor{Type: WaitingApproval, ID: "x"}, "approval"},
		{TaskRunning, nil, ""},
		{TaskWaitingUser, nil, "question"},
	}
	for _, c := range cases {
		out := agentTaskItemOf(&Task{State: c.state, WaitingFor: c.w})
		if out.WaitKind != c.want {
			t.Errorf("%s %+v waitKind = %q，want %q", c.state, c.w, out.WaitKind, c.want)
		}
	}
}
