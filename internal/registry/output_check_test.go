package registry

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 生产环境对记录读取能力（应用的 get / query）跳过运行时输出 Schema 校验（ADR-251，性能建议 3）；
// 写能力与平台能力照常校验；默认（测试、契约测试）全部校验。
func TestSkipRecordReadOutputCheck(t *testing.T) {
	bad := func(_ context.Context, _ *contract.Call) (*contract.Result, error) {
		return &contract.Result{Value: map[string]any{"id": 5}}, nil // id 应为字符串
	}
	q := querySpec("crm", "crm.customer.query")
	q.Handler = bad
	m := mutationSpec("crm", "crm.customer.create", contract.VerbCreate)
	m.Handler = bad
	e := newEnv(t, nil, AppCapabilities{App: "crm", SnapshotNo: 1, Specs: []contract.CapabilitySpec{q, m}})

	_, err := e.reg.Invoke(ctx, uiP(), "crm.customer.query", json.RawMessage(`{"limit":1}`))
	if err == nil {
		t.Fatalf("默认应校验输出: %v", err)
	}
	e.reg.opts.SkipRecordReadOutputCheck = true
	if _, err := e.reg.Invoke(ctx, uiP(), "crm.customer.query", json.RawMessage(`{"limit":1}`)); err != nil {
		t.Fatalf("开启后记录读取能力不再校验输出: %v", err)
	}
	_, err = e.reg.Invoke(ctx, uiP(), "crm.customer.create", json.RawMessage(`{"name":"甲","idempotency_key":"k"}`))
	if err == nil {
		t.Fatalf("写能力仍须校验输出: %v", err)
	}
}
