package workflow

import (
	"context"
	"errors"
	"testing"
)

// 审计第十轮高 1：auth_cleanup 必须走注入的 ConfirmCleanup（platform.CleanupConfirmations），
// 而不是旧 SQL confirmation_stuck 直接置 failed（绕过幂等恢复/agent_result）。
func TestCleanAuthUsesConfirmCleanupHook(t *testing.T) {
	te := newTestEnv(t)
	called := 0
	te.e.d.ConfirmCleanup = func(ctx context.Context) error {
		called++
		return nil
	}
	if err := te.e.cleanAuth(context.Background()); err != nil {
		t.Fatalf("cleanAuth: %v", err)
	}
	if called != 1 {
		t.Fatalf("ConfirmCleanup 应被调用一次，实际 %d", called)
	}
	// 钩子失败时 cleanAuth 返回错误（供定时任务记录/重试），但其余清理仍会执行。
	te.e.d.ConfirmCleanup = func(ctx context.Context) error { return errors.New("confirm cleanup failed") }
	if err := te.e.cleanAuth(context.Background()); err == nil {
		t.Fatal("ConfirmCleanup 错误应向上返回")
	}
}
