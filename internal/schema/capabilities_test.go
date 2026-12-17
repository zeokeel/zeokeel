package schema_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// capCatalog 是测试用的能力目录（dsl.CapabilityCatalog）。
type capCatalog map[string]dsl.CapabilityInfo

func (c capCatalog) CapabilityInfo(id string) (dsl.CapabilityInfo, bool) {
	i, ok := c[id]
	return i, ok
}

func flowSource(key, capability string) string {
	return `---
apiVersion: paas.example.com/v1
kind: Workflow
metadata: {name: notify, title: 通知, annotations: {paas.example.com/run-as: initiator}}
spec:
  document: {dsl: '1.1.0', namespace: ` + key + `, name: notify, version: '1.0.0'}
  evaluate: {language: cel}
  do:
    - a:
        call: zeokeel:1.0.0@default
        with: {capability: ` + capability + `, args: {}}
`
}

// schema.Deps.Capabilities 传入 dsl.Options：草稿校验检查流程 call: zeokeel 调用的其他应用能力（第 5.16 节第 5 步）。
func TestDraftValidationChecksCrossAppCapabilities(t *testing.T) {
	cat := capCatalog{"hr.leave.query": {Kind: "query", MCP: true}}
	env, svc := newService(t, func(d *schema.Deps) { d.Capabilities = cat })
	ctx := context.Background()
	creator := uuid.Must(uuid.NewV7())
	key := newProvisioningApp(t, env, creator)
	if err := svc.Provision(ctx, key, creator, ""); err != nil {
		t.Fatal(err)
	}
	base := appSource(t, svc, key, st.Join(st.Application, st.Customer))
	ok, err := svc.SaveDraft(ctx, key, creator, []byte(base+flowSource(key, "hr.leave.query")))
	if err != nil || !ok.Valid {
		t.Fatalf("存在的能力: %+v %v", ok, err)
	}
	bad, err := svc.SaveDraft(ctx, key, creator, []byte(base+flowSource(key, "hr.nope")))
	if err != nil || bad.Valid || !strings.Contains(bad.Diagnostics[0].Message, "不存在") {
		t.Fatalf("不存在的能力应校验失败: %+v %v", bad, err)
	}
}

// appObjects 是测试用的其他应用对象目录（dsl.AppLookup）。
type appObjects map[string]bool

func (a appObjects) ObjectExists(app, object string) bool { return a[app+"."+object] }

// schema.Deps.Apps 传入 dsl.Options：草稿校验检查跨应用引用的目标应用与对象存在（第 5.5.3 节、第 5.16 节第 5 步）。
func TestDraftValidationChecksCrossAppRef(t *testing.T) {
	env, svc := newService(t, func(d *schema.Deps) { d.Apps = appObjects{"hr.employee": true} })
	ctx := context.Background()
	creator := uuid.Must(uuid.NewV7())
	key := newProvisioningApp(t, env, creator)
	if err := svc.Provision(ctx, key, creator, ""); err != nil {
		t.Fatal(err)
	}
	withRef := func(obj string) string {
		return st.Join(st.Application, strings.Replace(st.Customer, "      level:\n",
			"      contact: {type: string, format: uuid, title: 联系人, x-zeokeel-ref: {app: hr, object: "+obj+"}}\n      level:\n", 1))
	}
	ok, err := svc.SaveDraft(ctx, key, creator, []byte(appSource(t, svc, key, withRef("employee"))))
	if err != nil || !ok.Valid {
		t.Fatalf("存在的目标对象: %+v %v", ok, err)
	}
	bad, err := svc.SaveDraft(ctx, key, creator, []byte(appSource(t, svc, key, withRef("nope"))))
	if err != nil || bad.Valid || !strings.Contains(bad.Diagnostics[0].Message, "nope") {
		t.Fatalf("不存在的目标对象应校验失败: %+v %v", bad, err)
	}
}
