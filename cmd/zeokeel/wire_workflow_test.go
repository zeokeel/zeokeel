package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/federation"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

type fakeTransitionApprovals struct {
	lockedArgs []string
	started    []workflow.TransitionApprovalRequest
}

func (f *fakeTransitionApprovals) RecordLocked(_ context.Context, _ pgx.Tx, app, objectID string, id uuid.UUID) (bool, error) {
	f.lockedArgs = append(f.lockedArgs, app, objectID, id.String())
	return true, nil
}

func (f *fakeTransitionApprovals) StartTransitionApproval(_ context.Context, _ pgx.Tx, r workflow.TransitionApprovalRequest) (uuid.UUID, error) {
	f.started = append(f.started, r)
	return uuid.MustParse("01900000-0000-7000-8000-0000000000aa"), nil
}

func TestDataApprovalsAdapter(t *testing.T) {
	f := &fakeTransitionApprovals{}
	a := dataApprovals{f}
	app := &model.App{Key: "crm"}
	rid := uuid.New()
	locked, err := a.Locked(context.Background(), nil, app, "obj_1", rid)
	require.NoError(t, err)
	assert.True(t, locked)
	assert.Equal(t, []string{"crm", "obj_1", rid.String()}, f.lockedArgs)

	user := uuid.New()
	id, err := a.StartTransition(context.Background(), nil, &data.TransitionApproval{
		App: app, Object: &model.Object{ID: "obj_1", Name: "leave", Fields: []*model.Field{{Name: "days", Type: "decimal"}}}, RecordID: rid,
		Transition: &model.Transition{Name: "submit", Approval: "leave_approval"},
		Input:      map[string]any{"reason": "x"}, Initiator: user, Record: map[string]any{"days": 3},
	})
	require.NoError(t, err)
	assert.Equal(t, "01900000-0000-7000-8000-0000000000aa", id.String())
	require.Len(t, f.started, 1)
	assert.Equal(t, workflow.TransitionApprovalRequest{App: "crm", ApprovalName: "leave_approval", ObjectID: "obj_1", ObjectName: "leave",
		RecordID: rid, Record: map[string]any{"days": 3}, Transition: "submit", Input: map[string]any{"reason": "x"}, Initiator: user,
		// 审批条件按字段类型求值：与写入管道的 condition 使用同一记录结构（calc.Record）。
		RecordFields: append(expr.SystemFields(), expr.Field{Name: "days", Type: "decimal"})}, f.started[0])
}

type fakeApprovedRunner struct {
	got    data.ApprovedTransition
	fields data.ApproverFields
}

func (f *fakeApprovedRunner) RunApprovedTransition(_ context.Context, at data.ApprovedTransition) error {
	f.got = at
	return nil
}

func TestTransitionRunnerAdapter(t *testing.T) {
	r := &fakeApprovedRunner{}
	m := &model.App{Key: "crm"}
	tr := wfTransitions{run: r, model: func(_ context.Context, app string) (*model.App, error) {
		if app != "crm" {
			return nil, errors.New("no app")
		}
		return m, nil
	}}
	claimed := false
	at := workflow.ApprovedTransition{App: "crm", ObjectID: "obj_1", RecordID: uuid.New(), Transition: "submit",
		Input: json.RawMessage(`{}`), Initiator: uuid.New(), ApprovalInstanceID: uuid.New(),
		Claim: func(context.Context, pgx.Tx) (bool, error) { claimed = true; return true, nil }}
	require.NoError(t, tr.RunApprovedTransition(context.Background(), at))
	assert.Same(t, m, r.got.App)
	assert.Equal(t, at.ObjectID, r.got.ObjectID)
	assert.Equal(t, at.RecordID, r.got.RecordID)
	assert.Equal(t, at.Transition, r.got.Transition)
	assert.Equal(t, at.Initiator, r.got.Initiator)
	assert.Equal(t, at.ApprovalInstanceID, r.got.ApprovalInstanceID)
	_, _ = r.got.Claim(context.Background(), nil)
	assert.True(t, claimed)

	at.App = "other"
	assert.Error(t, tr.RunApprovedTransition(context.Background(), at))
}

func TestRegistryCapabilityInfo(t *testing.T) {
	reg, err := registry.New(registry.Deps{Apps: noApps{}, Decider: allowAll{}, Confirmations: nilConfirm{}}, registry.Options{})
	require.NoError(t, err)
	q := contract.CapabilitySpec{ID: "platform.user.me", Scope: contract.ScopePlatform, Kind: contract.KindQuery, Title: "我", Description: "我",
		Input: json.RawMessage(`{"type":"object"}`), Output: json.RawMessage(`{"type":"object"}`), Risk: contract.RiskLow,
		Examples: []contract.Example{{Title: "e", Input: json.RawMessage(`{}`)}}, Tier: contract.TierCore, Expose: contract.Exposure{UI: true},
		Handler: func(context.Context, *contract.Call) (*contract.Result, error) { return &contract.Result{}, nil }}
	m := q
	m.ID, m.Kind, m.Idempotent = "platform.user.create", contract.KindMutation, true
	m.Input = json.RawMessage(`{"type":"object","properties":{"idempotency_key":{"type":"string"}}}`)
	require.NoError(t, reg.SetPlatform([]contract.CapabilitySpec{q, m}))
	info := regCapInfo{func() *registry.Registry { return reg }}
	k, idem, ok := info.CapabilityKind("platform.user.me")
	assert.True(t, ok)
	assert.Equal(t, contract.KindQuery, k)
	assert.False(t, idem)
	k, idem, ok = info.CapabilityKind("platform.user.create")
	assert.True(t, ok && idem && k == contract.KindMutation)
	_, _, ok = info.CapabilityKind("x.y")
	assert.False(t, ok)
	_, _, ok = regCapInfo{func() *registry.Registry { return nil }}.CapabilityKind("platform.user.me")
	assert.False(t, ok)
}

type noApps struct{}

func (noApps) AppState(context.Context, string) (registry.AppState, error) {
	return registry.AppState{}, contract.Errorf(contract.CodeNotFound, "无")
}
func (noApps) ClientStageLimit(context.Context, string, string) (registry.MCPStage, error) {
	return registry.StageWrite, nil
}
func (noApps) GrantLimit(context.Context, uuid.UUID, string) (registry.GrantLimit, error) {
	return registry.GrantLimit{Stage: registry.StageWrite}, nil
}

type allowAll struct{}

func (allowAll) CanInvoke(context.Context, *contract.Principal, string) (bool, error) {
	return true, nil
}

type nilConfirm struct{ registry.ConfirmStore }

type fakeFedCaller struct{ got federation.MCPCall }

func (f *fakeFedCaller) CallMCP(_ context.Context, _ *contract.Principal, c federation.MCPCall) (*contract.Result, error) {
	f.got = c
	return &contract.Result{Value: map[string]any{"ok": true}}, nil
}

func TestWorkflowMCPAdapter(t *testing.T) {
	f := &fakeFedCaller{}
	m := wfMCP{func() fedCaller { return f }}
	in := workflow.MCPCall{Endpoint: "https://mcp.example.com/mcp", Method: "tools/call", Parameters: json.RawMessage(`{"name":"x"}`), IdempotencyKey: "k"}
	res, err := m.CallMCP(context.Background(), &contract.Principal{}, in)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"ok": true}, res.Value)
	assert.Equal(t, federation.MCPCall{Endpoint: in.Endpoint, Method: in.Method, Parameters: in.Parameters, IdempotencyKey: "k"}, f.got)

	_, err = wfMCP{func() fedCaller { return nil }}.CallMCP(context.Background(), &contract.Principal{}, in)
	assert.Equal(t, contract.CodeUnavailable, contract.AsError(err).Code)
}
