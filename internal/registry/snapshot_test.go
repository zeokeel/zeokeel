package registry

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func crmSpecs() []contract.CapabilitySpec {
	hidden := mutationSpec("crm", "crm.secret.set", contract.VerbOther)
	hidden.Risk = contract.RiskHigh
	hidden.Tier = contract.TierHidden
	hidden.Expose = contract.Exposure{UI: true}
	return []contract.CapabilitySpec{
		querySpec("crm", "crm.opportunity.query"),
		mutationSpec("crm", "crm.opportunity.create", contract.VerbCreate),
		hidden,
	}
}

func TestBuildAppSetToolNames(t *testing.T) {
	set, err := BuildAppSet(AppCapabilities{App: "crm", SnapshotNo: 7, Specs: crmSpecs(),
		ToolNames: map[string]string{"crm.opportunity.create": "new_opportunity"}})
	if err != nil {
		t.Fatal(err)
	}
	if set.App() != "crm" || set.SnapshotNo() != 7 || len(set.Capabilities()) != 3 {
		t.Fatalf("set %+v", set)
	}
	if id, ok := set.Resolve("opportunity_query"); !ok || id != "crm.opportunity.query" {
		t.Fatal("默认工具名")
	}
	if id, ok := set.Resolve("new_opportunity"); !ok || id != "crm.opportunity.create" {
		t.Fatal("mcp.names 覆盖")
	}
	if _, ok := set.Resolve("opportunity_create"); ok {
		t.Fatal("被覆盖的默认名不应存在")
	}
	if _, ok := set.Resolve("secret_set"); ok {
		t.Fatal("不暴露给 MCP 的能力没有工具名")
	}
	if n, ok := set.ToolName("crm.opportunity.create"); !ok || n != "new_opportunity" {
		t.Fatal("ToolName")
	}
}

func TestBuildAppSetErrors(t *testing.T) {
	long := querySpec("crm", "crm."+strings.Repeat("x", 30)+"."+strings.Repeat("y", 30))
	dup1 := querySpec("crm", "crm.a_b.c")
	dup2 := querySpec("crm", "crm.a.b_c")
	cases := map[string]AppCapabilities{
		"bad spec":         {App: "crm", Specs: []contract.CapabilitySpec{func() contract.CapabilitySpec { s := querySpec("crm", "crm.x.y"); s.Title = ""; return s }()}},
		"other app":        {App: "crm", Specs: []contract.CapabilitySpec{querySpec("hr", "hr.x.query")}},
		"platform cap":     {App: "crm", Specs: []contract.CapabilitySpec{platformSpec("platform.user.me", contract.KindQuery, 0)}},
		"dup id":           {App: "crm", Specs: []contract.CapabilitySpec{querySpec("crm", "crm.x.query"), querySpec("crm", "crm.x.query")}},
		"too long":         {App: "crm", Specs: []contract.CapabilitySpec{long}},
		"dup tool":         {App: "crm", Specs: []contract.CapabilitySpec{dup1, dup2}},
		"bad override":     {App: "crm", Specs: []contract.CapabilitySpec{querySpec("crm", "crm.x.query")}, ToolNames: map[string]string{"crm.x.query": "X-Q"}},
		"unknown override": {App: "crm", Specs: []contract.CapabilitySpec{querySpec("crm", "crm.x.query")}, ToolNames: map[string]string{"crm.nope": "nope"}},
		"bad app":          {App: "", Specs: nil},
	}
	for name, ac := range cases {
		if _, err := BuildAppSet(ac); err == nil {
			t.Errorf("%s: 应当失败", name)
		}
	}
	// 用 mcp.names 解决冲突与超长
	if _, err := BuildAppSet(AppCapabilities{App: "crm", Specs: []contract.CapabilitySpec{long, dup1, dup2},
		ToolNames: map[string]string{long.ID: "long_one", dup2.ID: "a_b_c2"}}); err != nil {
		t.Fatal(err)
	}
}

func TestBuildPlatformSet(t *testing.T) {
	set, err := BuildPlatformSet([]contract.CapabilitySpec{platformSpec("platform.user.me", contract.KindQuery, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := set.Resolve("user_me"); !ok || id != "platform.user.me" {
		t.Fatal("平台工具名")
	}
	if _, err := BuildPlatformSet([]contract.CapabilitySpec{querySpec("crm", "crm.x.query")}); err == nil {
		t.Fatal("平台集合不接受应用能力")
	}
}

func TestSnapshotLookupAndEndpoints(t *testing.T) {
	plat, err := BuildPlatformSet([]contract.CapabilitySpec{
		platformSpec("platform.user.me", contract.KindQuery, 0),
		platformSpec("platform.confirmation.get", contract.KindQuery, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	crm, err := BuildAppSet(AppCapabilities{App: "crm", SnapshotNo: 3, Specs: crmSpecs()})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := NewSnapshot(plat, crm)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := snap.Capability("crm.opportunity.query"); !ok || c.App != "crm" {
		t.Fatal("按 ID 查找应用能力")
	}
	if _, ok := snap.Capability("platform.user.me"); !ok {
		t.Fatal("按 ID 查找平台能力")
	}
	if _, ok := snap.Capability("nope.x"); ok {
		t.Fatal("不存在")
	}
	if id, ok := snap.Resolve("crm", "confirmation_get"); !ok || id != "platform.confirmation.get" {
		t.Fatal("应用端点提供 confirmation_get")
	}
	if _, ok := snap.Resolve("crm", "user_me"); ok {
		t.Fatal("应用端点不提供其他平台能力")
	}
	if id, ok := snap.Resolve("", "user_me"); !ok || id != "platform.user.me" {
		t.Fatal("平台端点")
	}
	if _, ok := snap.Resolve("hr", "x"); ok {
		t.Fatal("未知应用")
	}
	if n, ok := snap.ToolName("crm", "platform.confirmation.get"); !ok || n != "confirmation_get" {
		t.Fatal("ToolName 反查")
	}
	if no, ok := snap.AppSnapshotNo("crm"); !ok || no != 3 {
		t.Fatal("快照号")
	}
	if got := snap.Apps(); len(got) != 1 || got[0] != "crm" {
		t.Fatalf("apps %v", got)
	}
	caps := snap.Capabilities("crm")
	if len(caps) != 3 || caps[0].ID > caps[1].ID {
		t.Fatal("按 ID 排序")
	}
	if len(snap.Capabilities("")) != 2 {
		t.Fatal("平台能力")
	}
	if snap.Capabilities("hr") != nil {
		t.Fatal("未知应用")
	}
	if len(snap.All()) != 5 {
		t.Fatal("All")
	}
}

func TestSnapshotAliases(t *testing.T) {
	crm, err := BuildAppSet(AppCapabilities{App: "crm", Specs: crmSpecs(),
		Aliases: map[string]map[string]string{"crm.opportunity.create": {"title": "name"}}})
	if err != nil {
		t.Fatal(err)
	}
	if crm.aliases["crm.opportunity.create"]["title"] != "name" {
		t.Fatal("别名")
	}
	if _, err := BuildAppSet(AppCapabilities{App: "crm", Specs: crmSpecs(),
		Aliases: map[string]map[string]string{"crm.nope": {"a": "b"}}}); err == nil {
		t.Fatal("别名引用不存在的能力")
	}
}

func TestNewSnapshotRejectsDuplicateApps(t *testing.T) {
	plat, _ := BuildPlatformSet(nil)
	a, _ := BuildAppSet(AppCapabilities{App: "crm", Specs: crmSpecs()})
	if _, err := NewSnapshot(plat, a, a); err == nil {
		t.Fatal("重复应用")
	}
	if _, err := NewSnapshot(nil); err != nil {
		t.Fatal("空平台集合应当允许")
	}
}

// ADR-505：Snapshot.ValidateArgs 按能力的 inputSchema 校验参数而不执行（含别名映射），返回带字段错误的 invalid_input。
func TestSnapshotValidateArgs(t *testing.T) {
	crm, err := BuildAppSet(AppCapabilities{App: "crm", Specs: crmSpecs(),
		Aliases: map[string]map[string]string{"crm.opportunity.create": {"title": "name"}}})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := NewSnapshot(nil, crm)
	if err != nil {
		t.Fatal(err)
	}
	if err := snap.ValidateArgs("crm.opportunity.create", json.RawMessage(`{"name":"甲"}`)); err != nil {
		t.Fatalf("合法参数：%v", err)
	}
	if err := snap.ValidateArgs("crm.opportunity.create", json.RawMessage(`{"title":"甲"}`)); err != nil {
		t.Fatalf("别名期旧名应接受：%v", err)
	}
	err = snap.ValidateArgs("crm.opportunity.create", json.RawMessage(`{"bogus":1}`))
	ce := contract.AsError(err)
	if err == nil || ce.Code != contract.CodeInvalidInput || len(ce.FieldErrors) == 0 {
		t.Fatalf("应报字段错误：%v", err)
	}
	if err := snap.ValidateArgs("crm.nope", nil); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("不存在的能力：%v", err)
	}
}
