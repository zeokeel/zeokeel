package main

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/store"
)

// 未配置嵌入接口（维度 0）时 app.provision 的建表钩子为空操作。
func TestProvisionSemanticTable_Disabled(t *testing.T) {
	require.NoError(t, (&wiring{}).provisionSemanticTable(t.Context(), "crm"))
}

// 第 13.3 节：app.provision 建系统表后按配置建语义检索向量表（pgvector 不可用时为空操作）。
func TestProvisionSemanticTable_Provision(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	key := uniqueKey("semprov")
	// 登记为 active 应用（建角色、schema、系统表）：共享部署中不留下不属于任何应用的角色（doctor 检查）
	n := newOpsApp(t, d, key, "active")
	mig, err := pgxpool.New(ctx, d.migratorDSN)
	require.NoError(t, err)
	defer mig.Close()

	w := &wiring{pools: &store.Pools{Migrator: mig}, semDims: 8}
	for range 2 { // 可重复执行
		require.NoError(t, w.provisionSemanticTable(ctx, key))
	}
	pgvector := superQuery[bool](t, d, `SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'vector')`)
	vec := superQuery[bool](t, d, `SELECT to_regclass($1) IS NOT NULL`, n.SysSchema+".search_vec")
	assert.Equal(t, pgvector, vec)
}
