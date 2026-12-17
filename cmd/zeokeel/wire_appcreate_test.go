package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/store"
)

// platform.app.create v2 经 AppLifecycle.EnqueueProvision：模板按组名与新 key 改写后随任务传给 schema，
// 并带上 stage、描述、名称与 testEnv（第 6.19.1 节）。
func TestAppLifecycle_EnqueueProvisionV2(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	rt, err := pgxpool.New(ctx, d.runtimeDSN)
	require.NoError(t, err)
	defer rt.Close()
	app := platform.AppRecord{ID: uuid.New(), Key: uniqueKey("lcprov"), Name: "销售"}
	var id uuid.UUID
	require.NoError(t, store.InTx(ctx, rt, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession("")}, func(ctx context.Context, tx pgx.Tx) error {
		id, err = appLifecycle{apiGroup: "corp.example.org"}.EnqueueProvision(ctx, tx, app,
			platform.ProvisionRequest{Template: "crm", Stage: platform.StageDraft, TestEnv: true, Description: "需求"}, uuid.MustParse(store.SystemUserID))
		return err
	}))
	defer superExec(t, d, `DELETE FROM platform.job WHERE id = $1`, id)
	var p schema.ProvisionPayload
	require.NoError(t, json.Unmarshal([]byte(superQuery[string](t, d, `SELECT payload::text FROM platform.job WHERE id = $1`, id)), &p))
	assert.Equal(t, schema.StageDraft, p.Stage)
	assert.Equal(t, "销售", p.Name)
	assert.Equal(t, "需求", p.Description)
	assert.True(t, p.TestEnv)
	assert.Contains(t, p.Template, "apiVersion: corp.example.org/v1")
	assert.Contains(t, p.Template, "name: "+app.Key+"\n")
	assert.False(t, strings.Contains(p.Template, "paas.example.com"))

	// 不存在的模板：invalid_input，不入队
	err = store.InTx(ctx, rt, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession("")}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := appLifecycle{}.EnqueueProvision(ctx, tx, app, platform.ProvisionRequest{Template: "nope"}, uuid.MustParse(store.SystemUserID))
		return err
	})
	assert.Equal(t, contract.CodeInvalidInput, contract.AsError(err).Code)
}
