package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

type fakeKeyMaintainer struct{ deks []string }

func (f *fakeKeyMaintainer) MaintainSigningKeys(_ context.Context, dek string) error {
	f.deks = append(f.deks, dek)
	return nil
}

// TestSigningKeyHook：签名密钥轮换检查（第 9.3.5 节）以 dek_platform_secrets 调用 oauth；oauth 尚未创建时跳过。
func TestSigningKeyHook(t *testing.T) {
	f := &fakeKeyMaintainer{}
	require.NoError(t, signingKeyHook(func() signingKeyMaintainer { return f })(context.Background()))
	assert.Equal(t, []string{dekPlatformSecrets}, f.deks)
	require.NoError(t, signingKeyHook(func() signingKeyMaintainer { return nil })(context.Background()))
}

// TestTrashCleanupHook：每天的回收站清理同时入队字段 / 对象回收站清理与软删除记录清理（第 11.6、7.8 节）。
func TestTrashCleanupHook(t *testing.T) {
	var got []string
	hook := trashCleanupHook(func(_ context.Context, q, kind string, payload func(app string) any) error {
		b, _ := json.Marshal(payload("crm"))
		got = append(got, q+"/"+kind+"/"+string(b))
		return nil
	})
	require.NoError(t, hook(context.Background()))
	assert.Equal(t, []string{
		schema.PurgeJobQueue + "/" + schema.PurgeJobKind + `/{"app":"crm"}`,
		data.PurgeJobQueue + "/" + data.PurgeJobKind + `/{"app":"crm"}`,
	}, got)

	boom := errors.New("boom")
	err := trashCleanupHook(func(context.Context, string, string, func(string) any) error { return boom })(context.Background())
	assert.ErrorIs(t, err, boom)
}

// TestDataPurgeHandler：data.purge_deleted 任务按应用 key 取当前快照后调用 data.PurgeDeleted。
func TestDataPurgeHandler(t *testing.T) {
	m := &model.App{Key: "crm"}
	var purged *model.App
	h := dataPurgeHandler(func(_ context.Context, app string) (*model.App, error) {
		if app != "crm" {
			return nil, errors.New("no app")
		}
		return m, nil
	}, func(_ context.Context, a *model.App) (int64, error) { purged = a; return 3, nil })
	out, err := h.Run(context.Background(), &queue.Job{Kind: data.PurgeJobKind, AppKey: "crm", Payload: json.RawMessage(`{"app":"crm"}`)})
	require.NoError(t, err)
	assert.Same(t, m, purged)
	assert.JSONEq(t, `{"purged":3}`, string(out.Result))

	_, err = h.Run(context.Background(), &queue.Job{Kind: data.PurgeJobKind, Payload: json.RawMessage(`{"app":"x"}`)})
	assert.Error(t, err)
}
