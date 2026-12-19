package schema_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

type fakeLoads map[contract.Env]schema.CapabilityLoadStatus

func (f fakeLoads) CapabilityLoadStatus(_ string, env contract.Env) (schema.CapabilityLoadStatus, bool) {
	s, ok := f[env]
	return s, ok
}

// <app>.dsl.load_status 返回正式版与测试版最近一次能力注册结果与被丢弃的能力（ADR-468）。
func TestDSLLoadStatus(t *testing.T) {
	at := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	loads := fakeLoads{
		contract.EnvProd: {Env: "prod", SnapshotNo: 9, LoadedAt: at, OK: true, Capabilities: 40},
		contract.EnvTest: {Env: "test", SnapshotNo: 3, LoadedAt: at, OK: true, Capabilities: 30,
			Dropped: []schema.CapabilityLoadIssue{{Capability: "crm.material_price.bulk_update", Reason: "示例 0（批量修改）的输入不符合 inputSchema"}},
			Summary: "以下能力定义无效、未注册：crm.material_price.bulk_update（…）"},
	}
	svc := schema.New(schema.Deps{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll, LoadStatus: loads,
		AuthorizeAdmin: func(context.Context, *contract.Principal, string) error { return nil }})
	var spec *contract.CapabilitySpec
	for _, s := range svc.AppSpecs("crm") {
		if s.ID == "crm.dsl.load_status" {
			spec = &s
		}
	}
	if spec == nil {
		t.Fatal("缺少 crm.dsl.load_status")
	}
	if errs := contracttest.CheckSpecStatic(*spec); len(errs) > 0 {
		t.Fatalf("能力定义: %v", errs)
	}
	if spec.Kind != contract.KindQuery || !spec.Annotations.ReadOnly || spec.Authorize == nil {
		t.Fatalf("应为只读查询且需要应用管理员: %+v", spec)
	}
	res, err := spec.Handler(context.Background(), &contract.Call{Principal: &contract.Principal{UserID: uuid.New()}, Args: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Value)
	var out struct {
		Prod, Test *struct {
			SnapshotNo int64
			OK         bool
			Dropped    []struct{ Capability, Reason string }
			Summary    string
		}
		HasProblems bool
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Prod == nil || out.Prod.SnapshotNo != 9 || out.Test == nil || len(out.Test.Dropped) != 1 || !out.HasProblems ||
		!strings.Contains(out.Test.Summary, "bulk_update") {
		t.Fatalf("输出: %s", b)
	}
	// 未注入来源时返回空结果，不报错
	empty := schema.New(schema.Deps{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll})
	for _, s := range empty.AppSpecs("crm") {
		if s.ID == "crm.dsl.load_status" {
			res, err := s.Handler(context.Background(), &contract.Call{Args: json.RawMessage(`{}`)})
			if err != nil {
				t.Fatal(err)
			}
			if b, _ := json.Marshal(res.Value); string(b) != `{"hasProblems":false}` {
				t.Fatalf("空结果: %s", b)
			}
		}
	}
}
