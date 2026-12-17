package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/registry"
)

type allowAll struct{}

func (allowAll) CanInvoke(context.Context, *contract.Principal, string) (bool, error) {
	return true, nil
}

type activeApps struct{}

func (activeApps) AppState(context.Context, string) (registry.AppState, error) {
	return registry.AppState{Status: registry.AppStatusActive, MCPStage: registry.StageWrite}, nil
}
func (activeApps) ClientStageLimit(context.Context, string, string) (registry.MCPStage, error) {
	return registry.StageWrite, nil
}
func (activeApps) GrantLimit(context.Context, uuid.UUID, string) (registry.GrantLimit, error) {
	return registry.GrantLimit{Stage: registry.StageWrite}, nil
}

type memConfirms struct {
	created []*registry.PendingConfirmation
}

func (m *memConfirms) CreateConfirmation(_ context.Context, c *registry.PendingConfirmation) error {
	m.created = append(m.created, c)
	return nil
}
func (m *memConfirms) GetConfirmation(context.Context, uuid.UUID) (*registry.PendingConfirmation, error) {
	return nil, nil
}
func (m *memConfirms) ExpireConfirmation(context.Context, uuid.UUID) error { return nil }
func (m *memConfirms) GetIdempotency(context.Context, string, registry.IdempotencyKey) (*registry.IdempotencyRow, error) {
	return nil, nil
}
func (m *memConfirms) InsertConfirmingIdempotency(context.Context, string, registry.IdempotencyRow) (*registry.IdempotencyRow, error) {
	return nil, nil
}
func (m *memConfirms) DeleteIdempotency(context.Context, string, registry.IdempotencyKey, uuid.UUID) error {
	return nil
}

func TestEndToEndWithRegistry(t *testing.T) {
	confirms := &memConfirms{}
	reg, err := registry.New(registry.Deps{Apps: activeApps{}, Decider: allowAll{}, Confirmations: confirms},
		registry.Options{PublicURL: site, APIGroup: "paas.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	h := func(_ context.Context, call *contract.Call) (*contract.Result, error) {
		return &contract.Result{Value: map[string]any{"id": "r1"}}, nil
	}
	in := json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"idempotency_key":{"type":"string"}},"required":["name"]}`)
	out := json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`)
	ex := []contract.Example{{Title: "例", Input: json.RawMessage(`{"name":"x"}`)}}
	specs := []contract.CapabilitySpec{
		{ID: "crm.opportunity.create", Scope: contract.ScopeApp, App: "crm", Kind: contract.KindMutation, Verb: contract.VerbCreate,
			Title: "新建", Description: "新建", Input: in, Output: out, Examples: ex, Idempotent: true,
			Expose: contract.Exposure{MCP: true, UI: true}, Handler: h},
		{ID: "crm.opportunity.export", Scope: contract.ScopeApp, App: "crm", Kind: contract.KindJob, Verb: contract.VerbExport,
			Title: "导出", Description: "导出", Input: in, Output: out, Examples: ex, Idempotent: true,
			Expose: contract.Exposure{MCP: true, UI: true}, Handler: h},
	}
	if err := reg.PutApp(registry.AppCapabilities{App: "crm", SnapshotNo: 1, Specs: specs}); err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Registry: reg, Sessions: fakeSessions{}, PublicURL: site})
	if err != nil {
		t.Fatal(err)
	}
	resp, m, raw := do(t, s, http.MethodPost, "/api/call/crm.opportunity.create", `{"name":"甲"}`)
	if resp.StatusCode != 200 || m["id"] != "r1" {
		t.Fatalf("%d %s", resp.StatusCode, raw)
	}
	resp, m, _ = do(t, s, http.MethodPost, "/api/call/crm.opportunity.create", `{}`)
	if resp.StatusCode != 400 || len(m["fieldErrors"].([]any)) != 1 {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}
	resp, m, _ = do(t, s, http.MethodPost, "/api/call/crm.opportunity.export", `{"name":"全部"}`)
	if resp.StatusCode != 428 || !strings.HasPrefix(m["confirmUrl"].(string), site+"/confirm/") || len(confirms.created) != 1 {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}
	if confirms.created[0].Channel != contract.ChannelUI || confirms.created[0].ClientID != contract.ClientWebConsole {
		t.Fatal("冻结的 Principal 为界面会话")
	}
	resp, _, _ = do(t, s, http.MethodPost, "/api/call/crm.nope", `{}`)
	if resp.StatusCode != 404 {
		t.Fatal(resp.StatusCode)
	}
	resp, m, _ = do(t, s, http.MethodGet, "/api/capabilities?app=crm", "")
	if resp.StatusCode != 200 || len(m["capabilities"].([]any)) != 2 {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}
}
