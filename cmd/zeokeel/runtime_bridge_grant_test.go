package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// grantBridgeTaskSource 在任务快照之外提供 GrantToken（生产为 *platform.Service.LoadAgentGrant）。
type grantBridgeTaskSource struct {
	*fakeBridgeTaskSource
	grant *platform.AgentGrant
	err   error
}

func (g *grantBridgeTaskSource) LoadAgentGrant(context.Context, uuid.UUID) (*platform.AgentGrant, error) {
	return g.grant, g.err
}

// 沙箱内 zeokeel-call 与助理直接调用同样校验 GrantToken（ADR-476）：令牌不覆盖时 Principal.AgentGrantExcluded = true。
func TestRuntimeBridgeHandlerGrant(t *testing.T) {
	ctx := context.Background()
	taskID, userID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	base := newFakeBridgeTaskSource()
	base.put(&platform.BridgeTaskInfo{TaskID: taskID, UserID: userID, State: "running",
		Origin: contract.AgentOriginUserDirective, AllowedCaps: []string{contract.AgentAllCaps}})
	src := &grantBridgeTaskSource{fakeBridgeTaskSource: base}
	inv := &fakeBridgeInvoker{}
	adapter := newRuntimeBridgeAdapter(shortBridgeDir(t), src, inv)
	defer adapter.Close()

	call := func() *contract.Principal {
		t.Helper()
		_, err := adapter.handle(ctx, taskID.String(), "crm.customer.create", []byte(`{}`))
		require.NoError(t, err)
		calls := inv.snapshot()
		return calls[len(calls)-1].Principal
	}
	future := time.Now().Add(time.Hour)
	src.grant = &platform.AgentGrant{Caps: []string{contract.AgentAllCaps}, ExpiresAt: future}
	assert.False(t, call().AgentGrantExcluded, "有效令牌覆盖：不排除")

	src.grant = &platform.AgentGrant{Caps: []string{"crm.order.create"}, ExpiresAt: future}
	assert.True(t, call().AgentGrantExcluded, "范围外：排除")

	revoked := time.Now()
	src.grant = &platform.AgentGrant{Caps: []string{contract.AgentAllCaps}, ExpiresAt: future, RevokedAt: &revoked}
	assert.True(t, call().AgentGrantExcluded, "已撤销：排除")

	src.grant, src.err = nil, errors.New("db down")
	assert.True(t, call().AgentGrantExcluded, "读取失败：落在安全侧")

	src.err = nil
	assert.False(t, call().AgentGrantExcluded, "没有令牌（升级前的任务）：不排除")
}
