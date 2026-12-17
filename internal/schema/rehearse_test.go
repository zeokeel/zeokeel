package schema_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// dsl.draft.plan 的 rehearse 选项（第 6.6.5 节）：在临时 schema 中预演草稿的计划并在结果中返回预演报告。
func TestPlanWithRehearsal(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	saved, err := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(t, a.svc, a.key, st.Join(st.Application, st.Customer+phoneField))))
	if err != nil || !saved.Valid {
		t.Fatal(err)
	}
	var spec func(ctx context.Context, args string) map[string]any
	for _, s := range a.svc.AppSpecs(a.key) {
		if s.ID == a.key+".dsl.draft.plan" {
			spec = func(ctx context.Context, args string) map[string]any {
				res, err := s.Handler(ctx, a.call("dsl.draft.plan", args))
				if err != nil {
					t.Fatal(err)
				}
				b, _ := json.Marshal(res.Value)
				var m map[string]any
				_ = json.Unmarshal(b, &m)
				return m
			}
		}
	}
	if out := spec(ctx, `{}`); out["rehearsal"] != nil {
		t.Fatal("未要求时不预演")
	}
	out := spec(ctx, `{"rehearse":true}`)
	r, _ := out["rehearsal"].(map[string]any)
	if r == nil || r["ok"] != true || len(r["steps"].([]any)) == 0 {
		t.Fatalf("预演结果 = %v", out["rehearsal"])
	}
}
