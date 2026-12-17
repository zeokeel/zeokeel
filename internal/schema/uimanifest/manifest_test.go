package uimanifest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/schema/uimanifest"
)

// 夹具：客户（反向关系 opportunities）、带状态机的商机、不可读的产品，以及视图、表单与菜单。
func fixture(t *testing.T) *dsl.App {
	t.Helper()
	opp := schematest.Replace(schematest.Opportunity, "  indexes:\n", `  stateMachine:
    field: stage
    initial: lead
    transitions:
      - {name: win, title: 赢单, from: [lead], to: won, requiredFields: [amount]}
      - {name: lose, title: 输单, from: ["*"], to: lost}
  indexes:
`)
	cust := schematest.Replace(schematest.Customer, "  titleField: name\n", "  titleField: name\n  relations:\n    opportunities: {object: opportunity, field: customer, title: 商机}\n")
	product := `apiVersion: paas.example.com/v1
kind: Object
metadata: {name: product, title: 产品}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 产品名称}
`
	views := `apiVersion: paas.example.com/v1
kind: View
metadata: {name: pipeline, title: 销售漏斗}
spec:
  object: opportunity
  type: kanban
  kanban: {groupBy: stage}
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: products, title: 产品列表}
spec:
  object: product
  type: table
---
apiVersion: paas.example.com/v1
kind: Form
metadata: {name: opp_form, title: 商机表单}
spec:
  object: opportunity
  uischema:
    type: VerticalLayout
    elements:
      - {type: Control, scope: "#/properties/name"}
---
apiVersion: paas.example.com/v1
kind: Form
metadata: {name: product_form, title: 产品表单}
spec:
  object: product
  uischema:
    type: VerticalLayout
    elements:
      - {type: Control, scope: "#/properties/name"}
---
apiVersion: paas.example.com/v1
kind: Navigation
metadata: {name: main, title: 主菜单}
spec:
  items:
    - title: 销售
      children:
        - {view: pipeline}
        - {object: customer}
    - title: 产品
      children:
        - {object: product}
        - {view: products}
    - {title: 我的待办, builtin: my_tasks}
`
	return schematest.App(t, schematest.Join(schematest.Application, cust, opp, product, views))
}

// perms 是测试用的 ObjectPerms：可读对象集合与字段权限表（缺省为 read）。
type perms struct {
	readable map[string]bool
	fields   map[string]uimanifest.Access // "<对象>.<字段>"
}

func (p perms) Readable(object string) bool { return p.readable[object] }

func (p perms) ActionAllowed(string, string) bool { return false }

func (p perms) VerbAllowed(string, string) bool { return false }

func (p perms) FieldAccess(object, field string) uimanifest.Access {
	if a, ok := p.fields[object+"."+field]; ok {
		return a
	}
	return uimanifest.AccessRead
}

type fakePermissions struct {
	viewer *uimanifest.Viewer
	err    error
	calls  int
}

func (f *fakePermissions) Viewer(_ context.Context, app string, p *contract.Principal) (*uimanifest.Viewer, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.viewer, nil
}

type fakeViews struct {
	items []uimanifest.SavedView
	err   error
}

func (f *fakeViews) List(context.Context, *contract.Principal, string) ([]uimanifest.SavedView, error) {
	return f.items, f.err
}

var userID = uuid.MustParse("0193a5c0-0000-7000-8000-000000000101")

func salesViewer() *uimanifest.Viewer {
	return &uimanifest.Viewer{
		User:    uimanifest.User{ID: userID.String(), Roles: []string{"sales"}, Departments: []string{"d1"}, PrimaryDepartment: "d1"},
		RoleIDs: []string{schematest.RoleSalesID},
		Perms: perms{
			readable: map[string]bool{"customer": true, "opportunity": true},
			fields: map[string]uimanifest.Access{
				"customer.name": uimanifest.AccessWrite, "customer.level": uimanifest.AccessWrite,
				"opportunity.name": uimanifest.AccessWrite, "opportunity.amount": uimanifest.AccessNone,
			},
		},
	}
}

func principal() *contract.Principal {
	return &contract.Principal{UserID: userID, Channel: contract.ChannelUI}
}

func build(t *testing.T, svc *uimanifest.Service, a *dsl.App) map[string]any {
	t.Helper()
	m, err := svc.Build(context.Background(), a, 7, principal())
	require.NoError(t, err)
	b, err := json.Marshal(m)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(b, &out))
	return out
}

func TestBuildObjectsAnnotatedWithFieldAccess(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}})
	out := build(t, svc, fixture(t))

	objects := out["objects"].(map[string]any)
	assert.Len(t, objects, 2, "不可读的对象不返回")
	assert.NotContains(t, objects, "product")
	opp := objects["opportunity"].(map[string]any)
	assert.Equal(t, schematest.OppID, opp["id"])
	assert.Equal(t, "商机", opp["title"])
	assert.Equal(t, "name", opp["titleField"])
	assert.Equal(t, true, opp["history"], "history 默认继承应用设置（开启）")
	props := opp["schema"].(map[string]any)["properties"].(map[string]any)
	access := map[string]any{}
	for name, p := range props {
		access[name] = p.(map[string]any)["x-zeokeel-access"]
	}
	assert.Equal(t, map[string]any{"name": "write", "customer": "read", "amount": "none", "quantity": "read", "stage": "read"}, access)
	assert.Equal(t, schematest.OppAmountID, props["amount"].(map[string]any)["x-zeokeel-id"], "保留 DSL 中的字段定义")
	assert.Equal(t, "object", opp["schema"].(map[string]any)["type"])

	// 对象稳定 ID → api_name（审批列表的 objectId 映射到记录链接）。
	assert.Equal(t, map[string]any{schematest.CustomerID: "customer", schematest.OppID: "opportunity"}, out["objectIds"])
	assert.Equal(t, float64(7), out["snapshot"])
	assert.Equal(t, "Asia/Shanghai", out["timeZone"])
	assert.Equal(t, map[string]any{"id": userID.String(), "roles": []any{"sales"}, "departments": []any{"d1"}, "primaryDepartment": "d1"}, out["user"])
}

func TestBuildKeepsPropertyOrder(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}})
	m, err := svc.Build(context.Background(), fixture(t), 7, principal())
	require.NoError(t, err)
	b, err := json.Marshal(m)
	require.NoError(t, err)
	s := string(b)
	// 字段顺序决定默认列与表单顺序；对象按 DSL 顺序。
	idx := func(sub string) int { return bytes.Index(b, []byte(sub)) }
	assert.Less(t, idx(`"name":{`), idx(`"level":{`), s)
	assert.Less(t, idx(`"quantity":{`), idx(`"stage":{`), s)
	assert.Less(t, idx(`"customer":{"id"`), idx(`"opportunity":{"id"`), s)
}

func TestBuildStateMachineAndRelations(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}})
	out := build(t, svc, fixture(t))
	objects := out["objects"].(map[string]any)
	sm := objects["opportunity"].(map[string]any)["stateMachine"].(map[string]any)
	assert.Equal(t, "stage", sm["field"])
	assert.Equal(t, "lead", sm["initial"])
	tr := sm["transitions"].([]any)
	require.Len(t, tr, 2)
	win := tr[0].(map[string]any)
	assert.Equal(t, "win", win["name"])
	assert.Equal(t, "赢单", win["title"])
	assert.Equal(t, []any{"lead"}, win["from"])
	assert.Equal(t, "won", win["to"])
	assert.Equal(t, []any{"amount"}, win["requiredFields"])
	assert.Equal(t, []any{"lead", "won"}, tr[1].(map[string]any)["from"], `"*" 展开为除 to 以外的全部状态`)

	rel := objects["customer"].(map[string]any)["relations"].(map[string]any)
	assert.Equal(t, map[string]any{"opportunities": map[string]any{"object": "opportunity", "field": "customer", "title": "商机"}}, rel)
}

func TestBuildRelationToUnreadableObjectOmitted(t *testing.T) {
	v := salesViewer()
	v.Perms = perms{readable: map[string]bool{"customer": true}}
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: v}})
	out := build(t, svc, fixture(t))
	assert.NotContains(t, out["objects"].(map[string]any)["customer"], "relations")
}

func TestBuildViewsFormsNavigationTrimmed(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}})
	out := build(t, svc, fixture(t))
	views := out["views"].(map[string]any)
	assert.Equal(t, []string{"pipeline"}, keys(views), "对象不可读的视图不返回")
	pv := views["pipeline"].(map[string]any)
	assert.Equal(t, "销售漏斗", pv["title"])
	assert.Equal(t, map[string]any{"object": "opportunity", "type": "kanban", "kanban": map[string]any{"groupBy": "stage"}}, pv["spec"])
	forms := out["forms"].(map[string]any)
	assert.Equal(t, []string{"opp_form"}, keys(forms))
	assert.Equal(t, "opportunity", forms["opp_form"].(map[string]any)["spec"].(map[string]any)["object"])

	// 菜单按权限过滤（第 5.12 节）：不可读的对象、视图不显示，空分组去掉，内置页面保留。
	nav := out["navigation"].(map[string]any)
	assert.Equal(t, []any{
		map[string]any{"title": "销售", "children": []any{map[string]any{"view": "pipeline"}, map[string]any{"object": "customer"}}},
		map[string]any{"title": "我的待办", "builtin": "my_tasks"},
	}, nav["items"])
}

func TestBuildWithoutNavigation(t *testing.T) {
	a := schematest.App(t, schematest.Join(schematest.Application, schematest.Customer))
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: &uimanifest.Viewer{
		User: uimanifest.User{ID: userID.String()}, RoleIDs: []string{"rol_admin"}, Perms: perms{readable: map[string]bool{"customer": true}}}}})
	out := build(t, svc, a)
	assert.NotContains(t, out, "navigation")
	assert.Equal(t, map[string]any{}, out["views"])
	assert.Equal(t, map[string]any{}, out["forms"])
	assert.Equal(t, []any{}, out["savedViews"])
	assert.Equal(t, map[string]any{"id": userID.String(), "roles": []any{}, "departments": []any{}}, out["user"])
}

func TestBuildHistoryFlag(t *testing.T) {
	v := &uimanifest.Viewer{User: uimanifest.User{ID: userID.String()}, Perms: perms{readable: map[string]bool{"customer": true}}}
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: v}})
	for name, src := range map[string]string{
		"history: false": schematest.Replace(schematest.Customer, "  titleField: name\n", "  titleField: name\n  history: false\n"),
		"禁用 history 能力":  schematest.Replace(schematest.Customer, "  titleField: name\n", "  titleField: name\n  capabilities: {disabled: [history]}\n"),
	} {
		out := build(t, svc, schematest.App(t, schematest.Join(schematest.Application, src)))
		assert.Equal(t, false, out["objects"].(map[string]any)["customer"].(map[string]any)["history"], name)
	}
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestBuildSavedViews(t *testing.T) {
	base := "pipeline"
	sv := []uimanifest.SavedView{{ID: uuid.MustParse("0193a5c0-0000-7000-8000-000000000901"), Object: "opportunity", BaseView: &base,
		Name: "我的", Spec: json.RawMessage(`{"pageSize":20}`), IsDefault: true, UpdatedAt: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)}}
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}, SavedViews: &fakeViews{items: sv}})
	out := build(t, svc, fixture(t))
	assert.Equal(t, []any{map[string]any{"id": "0193a5c0-0000-7000-8000-000000000901", "object": "opportunity", "baseView": "pipeline",
		"name": "我的", "spec": map[string]any{"pageSize": float64(20)}, "isDefault": true, "updatedAt": "2026-12-01T08:00:00Z"}}, out["savedViews"])
}

func TestBuildErrors(t *testing.T) {
	forbidden := contract.Errorf(contract.CodeForbidden, "没有角色")
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{err: forbidden}})
	_, err := svc.Build(context.Background(), fixture(t), 7, principal())
	assert.Equal(t, contract.CodeForbidden, contract.AsError(err).Code)

	svc = uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}, SavedViews: &fakeViews{err: assert.AnError}})
	_, err = svc.Build(context.Background(), fixture(t), 7, principal())
	assert.ErrorIs(t, err, assert.AnError)
}

func TestETag(t *testing.T) {
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	views := []uimanifest.SavedView{{UpdatedAt: at}, {UpdatedAt: at.Add(-time.Hour)}}
	e := uimanifest.ETag(7, []string{"rol_a", "rol_b"}, []string{"d1"}, views)
	assert.Regexp(t, `^"[0-9a-f]{32}"$`, e, "强 ETag，带引号")
	assert.Equal(t, e, uimanifest.ETag(7, []string{"rol_b", "rol_a"}, []string{"d1"}, []uimanifest.SavedView{views[1], views[0]}), "与顺序无关")
	for name, other := range map[string]string{
		"快照号":       uimanifest.ETag(8, []string{"rol_a", "rol_b"}, []string{"d1"}, views),
		"角色集合":      uimanifest.ETag(7, []string{"rol_a"}, []string{"d1"}, views),
		"部门":        uimanifest.ETag(7, []string{"rol_a", "rol_b"}, []string{"d2"}, views),
		"保存的视图修改时间": uimanifest.ETag(7, []string{"rol_a", "rol_b"}, []string{"d1"}, []uimanifest.SavedView{{UpdatedAt: at.Add(time.Second)}, views[1]}),
		"保存的视图删除":   uimanifest.ETag(7, []string{"rol_a", "rol_b"}, []string{"d1"}, views[:1]),
	} {
		assert.NotEqual(t, e, other, name)
	}
}

func call(t *testing.T, spec contract.CapabilitySpec, args string) (map[string]any, error) {
	t.Helper()
	res, err := spec.Handler(context.Background(), &contract.Call{CapabilityID: spec.ID, Principal: principal(), Args: json.RawMessage(args), SnapshotNo: 7})
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(res.Value)
	require.NoError(t, err)
	validate(t, "output", spec.Output, b)
	var out map[string]any
	require.NoError(t, json.Unmarshal(b, &out))
	return out, nil
}

func validate(t *testing.T, name string, schema json.RawMessage, doc []byte) {
	t.Helper()
	s, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema))
	require.NoError(t, err)
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	require.NoError(t, c.AddResource(name+".json", s))
	sch, err := c.Compile(name + ".json")
	require.NoError(t, err)
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(doc))
	require.NoError(t, err)
	require.NoError(t, sch.Validate(v), string(doc))
}

func TestSpec(t *testing.T) {
	a := fixture(t)
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: salesViewer()}})
	spec := svc.Spec(a, 7)
	assert.Equal(t, "crm.ui.manifest", spec.ID)
	assert.Equal(t, contract.ScopeApp, spec.Scope)
	assert.Equal(t, "crm", spec.App)
	assert.Equal(t, contract.KindQuery, spec.Kind)
	assert.Equal(t, contract.TierExtended, spec.Tier)
	assert.Equal(t, contract.Exposure{MCP: true, UI: true}, spec.Expose)
	assert.True(t, spec.Annotations.ReadOnly)
	assert.Equal(t, contract.ConfirmNone, spec.Confirm)
	require.NotEmpty(t, spec.Examples)
	for _, ex := range spec.Examples {
		validate(t, "input", spec.Input, ex.Input)
	}

	out, err := call(t, spec, `{}`)
	require.NoError(t, err)
	etag := out["etag"].(string)
	assert.NotEmpty(t, etag)
	assert.Contains(t, out, "objects")

	// ifNoneMatch 与当前 ETag 相同：只返回 {etag, notModified: true}。
	out, err = call(t, spec, `{"ifNoneMatch":`+mustJSON(etag)+`}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"etag": etag, "notModified": true}, out)

	out, err = call(t, spec, `{"ifNoneMatch":"\"stale\""}`)
	require.NoError(t, err)
	assert.Contains(t, out, "objects")
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// 公司（ADR-095）：有值时随 user 返回，供前端 CEL 的 user.company / user.companies；没有时省略。
func TestUserCompanyJSON(t *testing.T) {
	b, err := json.Marshal(uimanifest.User{ID: "u", Roles: []string{}, Departments: []string{}, Company: "c1", Companies: []string{"c1", "c2"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"company":"c1"`) || !strings.Contains(string(b), `"companies":["c1","c2"]`) {
		t.Fatalf("user JSON = %s", b)
	}
	b, _ = json.Marshal(uimanifest.User{ID: "u"})
	if strings.Contains(string(b), "compan") {
		t.Fatalf("没有公司时应省略：%s", b)
	}
}
