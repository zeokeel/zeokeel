package main

import (
	"context"
	"errors"
	"testing"

	"github.com/zeokeel/zeokeel/internal/platform"
)

type fakeOffboardPurger struct {
	calls int
	err   error
}

func (f *fakeOffboardPurger) PurgeOffboardedAgentData(context.Context) (platform.OffboardPurgeResult, error) {
	f.calls++
	return platform.OffboardPurgeResult{TasksStopped: 1}, f.err
}

// 离职清理系统任务（ADR-476）：调用平台清理，错误原样返回由调度器记录；未接平台时什么都不做。
func TestAgentOffboardHook(t *testing.T) {
	if err := agentOffboardHook(nil, nil)(context.Background()); err != nil {
		t.Fatalf("未接平台时应跳过：%v", err)
	}
	f := &fakeOffboardPurger{}
	if err := agentOffboardHook(f, nil)(context.Background()); err != nil || f.calls != 1 {
		t.Fatalf("calls=%d err=%v", f.calls, err)
	}
	f.err = errors.New("db down")
	if err := agentOffboardHook(f, nil)(context.Background()); err == nil {
		t.Fatal("清理失败应返回错误")
	}
	if taskAgentOffboard != "agent_offboard_purge" {
		t.Fatalf("系统任务名 = %s", taskAgentOffboard)
	}
}
