package main

// 本文件装配企业知识库（第 22 章，ADR-355～358）：资料文字抽取（internal/files）与整理后台任务（platform.kb_compile）。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/workflow"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// kbExtractText 用附件文本抽取器（第 13.1.6 节）抽取知识库资料的文字；知识库单份资料文字上限放宽到 2 MB。
func kbExtractText(ctx context.Context, mime string, data []byte) (string, error) {
	text, status, err := files.ExtractText(ctx, mime, bytes.NewReader(data), int64(len(data)), files.ExtractLimits{MaxText: 2 << 20})
	if err != nil {
		return "", err
	}
	if status == files.TextUnsupported {
		return "", platform.ErrKBUnsupported
	}
	return text, nil
}

// registerKBJobs 在 worker 中登记知识库整理任务：同一库已有整理进行中时稍后再试（不计失败次数）；整理本身失败时
// 整理已标记失败，不再重试；认领事务等暂时错误交给队列重试（ADR-474）。
func (w *wiring) registerKBJobs() {
	w.worker.Handle(platform.JobKindKBCompile, queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
		res, wait, err := w.platform.HandleKBCompileJob(ctx, j.Payload)
		return kbJobOutcome(j, res, wait, err)
	}})
	w.registerJobRowReconcile(w.platform)
}

// taskJobRowReconcile 是业务状态行与后台任务的对账任务（ADR-474）。
const taskJobRowReconcile = "job_row_reconcile"

type jobRowReconciler interface {
	ReconcileJobRows(ctx context.Context) (int, error)
}

// registerJobRowReconcile 登记对账系统任务（每 10 分钟）：知识库整理 / 离职交接行仍为 queued / running 但关联任务已结束或
// 不存在时改为 failed（写原因），之后可以重新排队。
func (w *wiring) registerJobRowReconcile(r jobRowReconciler) {
	w.wf.AddSystemTask(workflow.SystemTask{Name: taskJobRowReconcile, Cron: "*/10 * * * *", Run: func(ctx context.Context) error {
		n, err := r.ReconcileJobRows(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			slog.WarnContext(ctx, "任务对账：业务行的后台任务已结束，已改为失败", "rows", n)
		}
		return nil
	}})
}

// kbJobOutcome 把 HandleKBCompileJob 的返回值转换为队列结果。
func kbJobOutcome(j *queue.Job, res json.RawMessage, wait time.Duration, err error) (queue.Outcome, error) {
	if err != nil {
		if errors.Is(err, platform.ErrKBCompileFailed) {
			return queue.Outcome{}, queue.Permanent(err)
		}
		return queue.Outcome{}, err // 暂时错误 / worker 退出 / 租约丢失：由队列重试
	}
	if wait > 0 {
		return queue.Outcome{Continue: &queue.Continuation{RunAt: time.Now().Add(wait), UniqueKey: j.UniqueKey}}, nil
	}
	return queue.Outcome{Result: res}, nil
}
