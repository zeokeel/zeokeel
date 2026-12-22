package assistant

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func capInfo(id string, kind contract.Kind) CapabilityInfo {
	return CapabilityInfo{ID: id, Title: id, Description: "说明 " + id, Kind: kind, Input: json.RawMessage(`{"type":"object"}`)}
}

func TestToolName(t *testing.T) {
	assert.Equal(t, "dsl_draft_save", ToolName("crm", "crm.dsl.draft.save"))
	assert.Equal(t, "customer_query", ToolName("crm", "crm.customer.query"))
	assert.Equal(t, "ui_manifest", ToolName("crm", "crm.ui.manifest"))
}

func TestInToolsetAllowsOnlySpecListedCapabilities(t *testing.T) {
	allowed := []string{
		"crm.dsl.get", "crm.dsl.schema", "crm.dsl.versions", "crm.dsl.draft.get",
		"crm.dsl.draft.validate", "crm.dsl.draft.plan",
		"crm.migration.get", "crm.migration.list", "crm.ui.manifest",
		"crm.customer.query", "crm.customer.aggregate",
	}
	allowed = append(allowed, "crm.testenv.get", "crm.migration.drift_check", "crm.dsl.load_status",
		"crm.dsl.outline", "crm.dsl.read", "crm.dsl.search", "crm.dsl.refs")
	for _, id := range allowed {
		assert.True(t, InToolset("crm", id, contract.KindQuery, ToolsetOptions{AllowData: true}), id)
	}

	// v2：没有任何 mutation（draft.save 也不在工具集中）
	denied := []struct {
		id   string
		kind contract.Kind
	}{
		{"crm.dsl.draft.save", contract.KindMutation},
		{"crm.dsl.draft.revert", contract.KindMutation},
		{"crm.testenv.reset", contract.KindMutation},
		{"crm.testenv.clear", contract.KindMutation},
		{"crm.testenv.sync", contract.KindMutation},
		{"crm.dsl.publish", contract.KindMutation},
		{"crm.migration.resume", contract.KindMutation},
		{"crm.migration.abort", contract.KindMutation},
		{"crm.migration.drift_repair", contract.KindMutation},
		{"crm.migration.drift_accept", contract.KindMutation},
		{"crm.testenv.reset", contract.KindJob},
		{"crm.testenv.seed", contract.KindJob},
		{"crm.customer.create", contract.KindMutation},
		{"crm.customer.get", contract.KindQuery},
		{"crm.customer.update", contract.KindMutation},
		{"crm.assistant.chat", contract.KindMutation},
		{"crm.secret.list", contract.KindQuery},
		{"crm.approval.query", contract.KindQuery}, // 领域名不是对象
		{"crm.role.list", contract.KindQuery},
		{"oa.dsl.get", contract.KindQuery}, // 其他应用
		{"platform.confirmation.view", contract.KindQuery},
		{"platform.settings.get", contract.KindQuery},
		{"crm.dsl.get", contract.KindMutation}, // 类别不符视为不在工具集
		{"crm.a.b.query", contract.KindQuery},
	}
	for _, d := range denied {
		assert.False(t, InToolset("crm", d.id, d.kind, ToolsetOptions{AllowData: true}), d.id)
	}
}

// 窄例外（ADR-468）：构建助手可调用 <app>.testenv.sync（job）在改完草稿后重试测试版同步；数据问答不含它，
// 测试版的 reset / clear / seed 与正式发布 dsl.publish 仍不在工具集中。
func TestInToolsetTestEnvSyncException(t *testing.T) {
	assert.True(t, InToolset("crm", "crm.testenv.sync", contract.KindJob, ToolsetOptions{}))
	assert.False(t, InToolset("crm", "crm.testenv.sync", contract.KindMutation, ToolsetOptions{}))
	assert.False(t, InToolset("crm", "crm.testenv.sync", contract.KindJob, ToolsetOptions{Data: true}))
	assert.False(t, InToolset("crm", "crm.dsl.publish", contract.KindMutation, ToolsetOptions{}))
	ts := NewToolset("crm", []CapabilityInfo{capInfo("crm.testenv.sync", contract.KindJob), capInfo("crm.testenv.reset", contract.KindJob),
		capInfo("crm.dsl.publish", contract.KindMutation), capInfo("crm.migration.drift_check", contract.KindQuery), capInfo("crm.dsl.load_status", contract.KindQuery)}, ToolsetOptions{})
	id, ok := ts.Resolve("testenv_sync")
	assert.True(t, ok)
	assert.Equal(t, "crm.testenv.sync", id)
	assert.False(t, ts.TestEnv("testenv_sync"), "testenv.sync 是正式版能力，不以 Env = test 调用")
	for _, n := range []string{"testenv_reset", "dsl_publish"} {
		_, ok := ts.Resolve(n)
		assert.False(t, ok, n)
	}
	for _, n := range []string{"migration_drift_check", "dsl_load_status"} {
		_, ok := ts.Resolve(n)
		assert.True(t, ok, n)
	}
}

// allowTestWrites：只多出测试环境的 <obj>.create；不含正式版 query（第 14.9 节）。
func TestInToolsetTestWrites(t *testing.T) {
	o := ToolsetOptions{AllowData: true, AllowTestWrites: true}
	assert.True(t, InToolset("crm", "crm.customer.create", contract.KindMutation, o))
	assert.False(t, InToolset("crm", "crm.customer.create", contract.KindMutation, ToolsetOptions{AllowData: true}))
	assert.False(t, InToolset("crm", "crm.customer.query", contract.KindQuery, o))
	for _, id := range []string{"crm.customer.update", "crm.customer.delete", "crm.dsl.publish", "crm.dsl.draft.save", "crm.approval.create", "crm.file.create"} {
		assert.False(t, InToolset("crm", id, contract.KindMutation, o), id)
	}
	ts := NewToolset("crm", []CapabilityInfo{capInfo("crm.customer.create", contract.KindMutation), capInfo("crm.dsl.get", contract.KindQuery)}, o)
	assert.True(t, ts.TestEnv("customer_create"))
	assert.False(t, ts.TestEnv("dsl_get"))
}

func TestInToolsetDataQueryRequiresExplicitRequest(t *testing.T) {
	assert.False(t, InToolset("crm", "crm.customer.query", contract.KindQuery, ToolsetOptions{}))
	assert.False(t, InToolset("crm", "crm.customer.aggregate", contract.KindQuery, ToolsetOptions{}))
	assert.True(t, InToolset("crm", "crm.dsl.get", contract.KindQuery, ToolsetOptions{}))
}

func TestNewToolsetFiltersCatalogAndResolvesNames(t *testing.T) {
	caps := []CapabilityInfo{
		capInfo("crm.dsl.get", contract.KindQuery),
		capInfo("crm.dsl.draft.save", contract.KindMutation),
		capInfo("crm.dsl.publish", contract.KindMutation),
		capInfo("crm.customer.query", contract.KindQuery),
		capInfo("crm.customer.create", contract.KindMutation),
	}
	ts := NewToolset("crm", caps, ToolsetOptions{AllowAsk: true})
	names := []string{}
	for _, d := range ts.Tools() {
		names = append(names, d.Name)
		assert.NotEmpty(t, d.Description)
		if d.Name == "dsl_get" {
			assert.JSONEq(t, `{"type":"object"}`, string(d.InputSchema))
		} else {
			assert.True(t, json.Valid(d.InputSchema))
		}
	}
	assert.Equal(t, []string{"ask_user", "dsl_get", "propose_changes"}, names, "内部工具 + 工具集中的能力")
	assert.True(t, ts.Internal("propose_changes"))
	_, ok := ts.Resolve("propose_changes")
	assert.False(t, ok, "内部工具不是能力")
	_, ok = ts.Resolve("dsl_draft_save")
	assert.False(t, ok)
	names = nil
	for _, d := range NewToolset("crm", caps, ToolsetOptions{}).Tools() {
		names = append(names, d.Name)
	}
	assert.Equal(t, []string{"dsl_get", "propose_changes"}, names, "澄清达到上限时没有 ask_user")

	id, ok := ts.Resolve("dsl_get")
	require.True(t, ok)
	assert.Equal(t, "crm.dsl.get", id)
	_, ok = ts.Resolve("dsl_publish")
	assert.False(t, ok)
	_, ok = ts.Resolve("customer_query")
	assert.False(t, ok)

	ts = NewToolset("crm", caps, ToolsetOptions{AllowData: true})
	id, ok = ts.Resolve("customer_query")
	require.True(t, ok)
	assert.Equal(t, "crm.customer.query", id)
	assert.Equal(t, []string{"customer"}, ts.Objects())
}

func TestAssistantPrincipal(t *testing.T) {
	uid := uuid.New()
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	ui := &contract.Principal{UserID: uid, ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI, AuthTime: at, Scopes: []string{"x"}}
	p := AssistantPrincipal(ui)
	assert.Equal(t, uid, p.UserID)
	assert.Equal(t, contract.ClientAssistant, p.ClientID)
	assert.Equal(t, contract.ChannelAssistant, p.Channel)
	assert.Equal(t, at, p.AuthTime)
	assert.Empty(t, p.App)
	// 不修改原 Principal
	assert.Equal(t, contract.ChannelUI, ui.Channel)
}
