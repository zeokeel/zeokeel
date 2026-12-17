package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/mcpserver"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// dataJobKinds 是 data 的异步任务（批量操作、导入、导出，第 7.9 节）。
var dataJobKinds = []string{data.KindBulkUpdate, data.KindBulkTransition, data.KindBulkDelete, data.KindImport, data.KindExport}

type progressUpdater interface {
	UpdateProgress(ctx context.Context, id, instance uuid.UUID, p queue.Progress) (bool, error)
}

// dataJobHandler 把 platform.job 的一行交给 data.RunJob：按应用 key 取当前快照，进度写回任务行并续约。
type dataJobHandler struct {
	snapshot func(ctx context.Context, app string) (*model.App, error)
	run      func(ctx context.Context, app *model.App, j data.Job) (json.RawMessage, error)
	progress progressUpdater
	instance uuid.UUID
}

func (h dataJobHandler) handler() queue.Handler {
	return queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
		app, err := h.snapshot(ctx, j.Ref()) // 测试环境任务取 "<key>@test" 的快照
		if err != nil {
			return queue.Outcome{}, queue.Permanent(fmt.Errorf("应用 %s 的快照不可用: %w", j.Ref(), err))
		}
		res, err := h.run(ctx, app, data.Job{ID: j.ID, Kind: j.Kind, Payload: j.Payload,
			Progress: func(ctx context.Context, done, total int64) (bool, error) {
				return h.progress.UpdateProgress(ctx, j.ID, h.instance, queue.Progress{Done: done, Total: total})
			}})
		if errors.Is(err, data.ErrJobCancelled) {
			return queue.Outcome{Done: true}, nil // 已取消或租约丢失：不再改动任务行
		}
		if err != nil {
			return queue.Outcome{}, err
		}
		return queue.Outcome{Result: res}, nil
	}}
}

// capabilityInvoker 是调用管道（*registry.Registry）。
type capabilityInvoker interface {
	Invoke(ctx context.Context, p *contract.Principal, capabilityID string, args json.RawMessage) (*contract.Result, error)
}

// mcpJobs 用调用管道实现 mcpserver.JobService（<app>.job.get / <app>.job.cancel，所有权检查在能力中，第 11.1.1 节）。
type mcpJobs struct{ inv capabilityInvoker }

func (m mcpJobs) GetJob(ctx context.Context, p *contract.Principal, app, jobID string) (*mcpserver.Job, error) {
	args, _ := json.Marshal(map[string]string{"id": jobID})
	res, err := m.inv.Invoke(ctx, p, app+".job.get", args)
	if err != nil {
		return nil, err
	}
	return toMCPJob(res.Value)
}

func (m mcpJobs) CancelJob(ctx context.Context, p *contract.Principal, app, jobID string) (*mcpserver.Job, error) {
	args, _ := json.Marshal(map[string]string{"id": jobID})
	if _, err := m.inv.Invoke(ctx, p, app+".job.cancel", args); err != nil {
		return nil, err
	}
	j, err := m.GetJob(ctx, p, app, jobID)
	if err != nil {
		return nil, err
	}
	if j.Status != mcpserver.JobCancelled {
		return nil, contract.Errorf(contract.CodeConflict, "任务已结束（%s），不能取消", j.Status)
	}
	return j, nil
}

// toMCPJob 转换 <app>.job.get 的结果（workflow jobOut）。
func toMCPJob(v any) (*mcpserver.Job, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var o struct {
		ID         string                 `json:"id"`
		Status     string                 `json:"status"`
		LastError  string                 `json:"lastError"`
		Progress   *mcpserver.JobProgress `json:"progress"`
		Result     json.RawMessage        `json:"result"`
		CreatedAt  time.Time              `json:"createdAt"`
		FinishedAt *time.Time             `json:"finishedAt"`
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return nil, fmt.Errorf("解析任务详情: %w", err)
	}
	j := &mcpserver.Job{ID: o.ID, Status: mcpserver.JobStatus(o.Status), Progress: o.Progress, CreatedAt: o.CreatedAt, UpdatedAt: o.CreatedAt}
	if o.FinishedAt != nil {
		j.UpdatedAt = *o.FinishedAt
	}
	switch j.Status {
	case mcpserver.JobSucceeded:
		var rv any
		if len(o.Result) > 0 {
			_ = json.Unmarshal(o.Result, &rv)
		}
		j.Result = &contract.Result{Value: rv}
	case mcpserver.JobFailed:
		if o.LastError != "" {
			j.Error = contract.Errorf(contract.CodeInternal, "%s", o.LastError)
		}
	}
	return j, nil
}
