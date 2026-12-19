package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/workflow"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 知识库整理任务的错误分类（ADR-474）：整理本身失败（已标记为失败）不再重试；认领事务等暂时错误交给队列重试，
// 不能包成永久失败，否则任务 failed 而整理行仍是 queued。
func TestKBJobOutcomeErrorClassification(t *testing.T) {
	j := &queue.Job{UniqueKey: "kb_compile:x"}
	_, err := kbJobOutcome(j, nil, 0, fmt.Errorf("开始整理: %w", errors.New("连接中断")))
	if err == nil || queue.IsPermanent(err) {
		t.Fatalf("暂时错误应交给队列重试: %v", err)
	}
	_, err = kbJobOutcome(j, nil, 0, fmt.Errorf("x: %w", platform.ErrKBCompileFailed))
	if !queue.IsPermanent(err) {
		t.Fatalf("整理失败应为永久失败: %v", err)
	}
	_, err = kbJobOutcome(j, nil, 0, context.Canceled)
	if !errors.Is(err, context.Canceled) || queue.IsPermanent(err) {
		t.Fatalf("取消应由队列重试: %v", err)
	}
	out, err := kbJobOutcome(j, nil, 5, nil)
	if err != nil || out.Continue == nil || out.Continue.UniqueKey != j.UniqueKey {
		t.Fatalf("等待应续推进: %+v %v", out, err)
	}
}

type fakeJobReconciler struct{ calls int }

func (f *fakeJobReconciler) ReconcileJobRows(context.Context) (int, error) {
	f.calls++
	return 2, nil
}

// TestRegisterJobRowReconcile：登记 job_row_reconcile 系统任务（每 10 分钟），把关联任务已结束的整理 / 交接行改为失败（ADR-474）。
func TestRegisterJobRowReconcile(t *testing.T) {
	w := &wiring{wf: &workflow.Engine{}}
	f := &fakeJobReconciler{}
	w.registerJobRowReconcile(f)
	found := false
	for _, st := range w.wf.SystemTasks() {
		if st.Name == taskJobRowReconcile {
			found = true
			if st.Cron != "*/10 * * * *" {
				t.Fatalf("cron: %s", st.Cron)
			}
			if err := st.Run(context.Background()); err != nil || f.calls != 1 {
				t.Fatalf("执行: %v %d", err, f.calls)
			}
		}
	}
	if !found {
		t.Fatal("未登记 job_row_reconcile")
	}
}
