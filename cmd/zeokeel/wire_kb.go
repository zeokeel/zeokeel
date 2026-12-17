package main

// 本文件装配企业知识库（第 22 章，ADR-355～358）：资料文字抽取（internal/files）与整理后台任务（platform.kb_compile）。

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/platform"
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

// registerKBJobs 在 worker 中登记知识库整理任务：同一库已有整理进行中时稍后再试（不计失败次数）；失败时整理已标记失败，不再重试。
func (w *wiring) registerKBJobs() {
	w.worker.Handle(platform.JobKindKBCompile, queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
		res, wait, err := w.platform.HandleKBCompileJob(ctx, j.Payload)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return queue.Outcome{}, err // worker 退出 / 租约丢失：由队列重试
			}
			return queue.Outcome{}, queue.Permanent(err)
		}
		if wait > 0 {
			return queue.Outcome{Continue: &queue.Continuation{RunAt: time.Now().Add(wait), UniqueKey: j.UniqueKey}}, nil
		}
		return queue.Outcome{Result: res}, nil
	}})
}
