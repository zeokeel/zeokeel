package platform

import (
	"testing"
	"time"
)

// ADR-295：本人确认是独立的等待类型 confirmation，与审批流 approval 区分；两者都对应 waiting_approval 状态。
func TestWaitingConfirmationType(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	if !WaitingConfirmation.Valid() {
		t.Fatal("confirmation 应是合法等待类型")
	}
	if ttl, err := WaitingTTL(WaitingConfirmation); err != nil || ttl != 8*time.Hour {
		t.Fatalf("confirmation TTL = %v, %v；期望 8 小时", ttl, err)
	}
	if st, err := WaitingStateFor(WaitingConfirmation); err != nil || st != TaskWaitingApproval {
		t.Fatalf("confirmation 状态 = %v, %v；期望 waiting_approval", st, err)
	}
	w, err := NewWaitingFor(WaitingConfirmation, "cf-1", 0, now)
	if err != nil || !w.ExpiresAt.Equal(now.Add(8*time.Hour)) {
		t.Fatalf("NewWaitingFor(confirmation) = %+v, %v", w, err)
	}
	// 显式到期时间不得超过 8 小时
	if _, err := NormalizeWaitingFor(&WaitingFor{Type: WaitingConfirmation, ID: "cf-1", ExpiresAt: now.Add(9 * time.Hour)}, now); err == nil {
		t.Fatal("confirmation 超过 8 小时的到期时间应被拒绝")
	}
	// 进入 waiting_approval 时 confirmation 与 approval 都合法；进入 waiting_user 时 confirmation 不合法
	for _, typ := range []WaitingType{WaitingConfirmation, WaitingApproval} {
		err := ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
			Waiting: &WaitingFor{Type: typ, ID: "x", ExpiresAt: now.Add(time.Hour)}, Now: now})
		if err != nil {
			t.Fatalf("running → waiting_approval（%s）应合法: %v", typ, err)
		}
	}
	err = ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingUser, Trigger: TriggerAskUser,
		Waiting: &WaitingFor{Type: WaitingConfirmation, ID: "x", ExpiresAt: now.Add(time.Hour)}, Now: now})
	if err == nil {
		t.Fatal("waiting_user 不应接受 confirmation 类型")
	}
	if !w.IsSelfConfirmation() || (WaitingFor{Type: WaitingApproval}).IsSelfConfirmation() {
		t.Fatal("IsSelfConfirmation 判断错误")
	}
}
