package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/mcpserver"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

type fakeProgress struct {
	got  []queue.Progress
	keep bool
}

func (f *fakeProgress) UpdateProgress(_ context.Context, _, _ uuid.UUID, p queue.Progress) (bool, error) {
	f.got = append(f.got, p)
	return f.keep, nil
}

func TestDataJobHandler(t *testing.T) {
	app := &model.App{}
	pr := &fakeProgress{keep: true}
	var gotJob data.Job
	h := dataJobHandler{
		snapshot: func(_ context.Context, key string) (*model.App, error) {
			if key != "crm" {
				return nil, errors.New("无快照")
			}
			return app, nil
		},
		run: func(ctx context.Context, a *model.App, j data.Job) (json.RawMessage, error) {
			assert.Same(t, app, a)
			gotJob = j
			ok, err := j.Progress(ctx, 5, 10)
			require.NoError(t, err)
			assert.True(t, ok)
			return json.RawMessage(`{"ok":1}`), nil
		},
		progress: pr, instance: uuid.New(),
	}.handler()
	j := &queue.Job{ID: uuid.New(), Kind: data.KindExport, AppKey: "crm", Payload: json.RawMessage(`{}`)}
	out, err := h.Run(context.Background(), j)
	require.NoError(t, err)
	assert.JSONEq(t, `{"ok":1}`, string(out.Result))
	assert.Equal(t, j.ID, gotJob.ID)
	assert.Equal(t, data.KindExport, gotJob.Kind)
	assert.Equal(t, []queue.Progress{{Done: 5, Total: 10}}, pr.got)

	// 应用快照不可用：永久性错误。
	_, err = h.Run(context.Background(), &queue.Job{ID: uuid.New(), Kind: data.KindExport, AppKey: "gone"})
	assert.True(t, queue.IsPermanent(err))
}

func TestDataJobHandler_Cancelled(t *testing.T) {
	h := dataJobHandler{
		snapshot: func(context.Context, string) (*model.App, error) { return &model.App{}, nil },
		run: func(context.Context, *model.App, data.Job) (json.RawMessage, error) {
			return nil, data.ErrJobCancelled
		},
		progress: &fakeProgress{}, instance: uuid.New(),
	}.handler()
	out, err := h.Run(context.Background(), &queue.Job{ID: uuid.New(), Kind: data.KindBulkDelete, AppKey: "crm"})
	require.NoError(t, err, "任务已取消：处理器停止，不再完成或重试")
	assert.True(t, out.Done)
}

type fakeInvoker struct {
	calls []string
	out   map[string]any
	err   error
}

func (f *fakeInvoker) Invoke(_ context.Context, _ *contract.Principal, id string, args json.RawMessage) (*contract.Result, error) {
	f.calls = append(f.calls, id+" "+string(args))
	if f.err != nil {
		return nil, f.err
	}
	if strings.HasSuffix(id, ".job.cancel") {
		return &contract.Result{Value: map[string]any{"status": f.out["status"]}}, nil
	}
	return &contract.Result{Value: f.out}, nil
}

func TestMCPJobs(t *testing.T) {
	inv := &fakeInvoker{out: map[string]any{"id": "j1", "status": "running", "progress": map[string]any{"done": 3, "total": 10},
		"createdAt": "2026-12-10T08:00:00Z"}}
	var js mcpserver.JobService = mcpJobs{inv}
	j, err := js.GetJob(context.Background(), nil, "crm", "j1")
	require.NoError(t, err)
	assert.Equal(t, []string{`crm.job.get {"id":"j1"}`}, inv.calls)
	assert.Equal(t, mcpserver.JobRunning, j.Status)
	assert.Equal(t, &mcpserver.JobProgress{Done: 3, Total: 10}, j.Progress)
	assert.Equal(t, time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC), j.CreatedAt)

	inv.out = map[string]any{"id": "j1", "status": "succeeded", "result": map[string]any{"fileId": "f"},
		"createdAt": "2026-12-10T08:00:00Z", "finishedAt": "2026-12-10T08:01:00Z"}
	j, err = js.GetJob(context.Background(), nil, "crm", "j1")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"fileId": "f"}, j.Result.Value)
	assert.Equal(t, time.Date(2026, 12, 10, 8, 1, 0, 0, time.UTC), j.UpdatedAt)

	inv.out = map[string]any{"id": "j1", "status": "failed", "lastError": "坏行", "createdAt": "2026-12-10T08:00:00Z"}
	j, err = js.GetJob(context.Background(), nil, "crm", "j1")
	require.NoError(t, err)
	assert.Equal(t, "坏行", j.Error.Message)

	// 取消已结束的任务：conflict。
	inv.calls = nil
	_, err = js.CancelJob(context.Background(), nil, "crm", "j1")
	assert.Equal(t, contract.CodeConflict, contract.AsError(err).Code)
	inv.out["status"] = "cancelled"
	j, err = js.CancelJob(context.Background(), nil, "crm", "j1")
	require.NoError(t, err)
	assert.Equal(t, mcpserver.JobStatus("cancelled"), j.Status)

	inv.err = contract.Errorf(contract.CodeNotFound, "任务不存在")
	_, err = js.GetJob(context.Background(), nil, "crm", "j9")
	assert.Equal(t, contract.CodeNotFound, contract.AsError(err).Code)
}
