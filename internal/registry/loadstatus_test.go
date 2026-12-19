package registry

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 一个能力无效时只丢弃该能力（ADR-468）：其余能力照常组装，被丢弃能力的 mcp.names 与别名一并去掉，
// 原因逐个返回；同一 ID 重复时后者丢弃。
func TestSplitValidDropsInvalid(t *testing.T) {
	bad := mutationSpec("crm", "crm.price.bulk_update", contract.VerbBulkUpdate)
	bad.Examples = []contract.Example{{Title: "批量修改", Input: json.RawMessage(`{"nope":1}`)}}
	ac := AppCapabilities{App: "crm", Env: contract.EnvTest, SnapshotNo: 3, Specs: []contract.CapabilitySpec{
		querySpec("crm", "crm.price.query"), bad, querySpec("crm", "crm.price.query"),
	},
		ToolNames: map[string]string{"crm.price.bulk_update": "price_bulk", "crm.price.query": "price_q"},
		Aliases:   map[string]map[string]string{"crm.price.bulk_update": {"a": "b"}},
	}
	got, issues := SplitValid(ac)
	if len(got.Specs) != 1 || got.Specs[0].ID != "crm.price.query" {
		t.Fatalf("应只保留有效能力: %+v", got.Specs)
	}
	if _, ok := got.ToolNames["crm.price.bulk_update"]; ok || got.ToolNames["crm.price.query"] != "price_q" {
		t.Fatalf("工具名: %v", got.ToolNames)
	}
	if len(got.Aliases) != 0 {
		t.Fatalf("别名: %v", got.Aliases)
	}
	if len(issues) != 2 || issues[0].Capability != "crm.price.bulk_update" || !strings.Contains(issues[0].Reason, "inputSchema") ||
		issues[1].Capability != "crm.price.query" || !strings.Contains(issues[1].Reason, "重复") {
		t.Fatalf("丢弃原因: %+v", issues)
	}
	if issues[0].Title != "写入" {
		t.Fatalf("丢弃项应带能力标题（界面显示标题，不显示能力 ID）: %+v", issues[0])
	}
	if _, err := BuildAppSet(got); err != nil {
		t.Fatalf("过滤后应能组装: %v", err)
	}
}

// LoadStatusBook 按应用 + 环境保存最近一次加载结果；AppLoadError 给出简述（整体失败或被丢弃的能力），正常时为空。
func TestLoadStatusBook(t *testing.T) {
	b := NewLoadStatusBook()
	if b.AppLoadError("crm", contract.EnvProd) != "" {
		t.Fatal("没有记录时应为空")
	}
	at := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	b.Record(LoadStatus{App: "crm", Env: contract.EnvTest, SnapshotNo: 3, At: at, OK: true, Capabilities: 10,
		Dropped: []LoadIssue{{Capability: "crm.price.bulk_update", Reason: "示例不符合 inputSchema"}}})
	b.Record(LoadStatus{App: "crm", Env: contract.EnvProd, SnapshotNo: 9, At: at, OK: true, Capabilities: 12})
	st, ok := b.Get("crm", contract.EnvTest)
	if !ok || st.SnapshotNo != 3 || len(st.Dropped) != 1 {
		t.Fatalf("Get: %+v %v", st, ok)
	}
	if msg := b.AppLoadError("crm", contract.EnvTest); !strings.Contains(msg, "crm.price.bulk_update") || !strings.Contains(msg, "示例不符合") {
		t.Fatalf("测试版加载问题: %q", msg)
	}
	if b.AppLoadError("crm", contract.EnvProd) != "" {
		t.Fatal("正式版没有问题")
	}
	b.Record(LoadStatus{App: "crm", Env: contract.EnvProd, SnapshotNo: 10, At: at, OK: false, Error: "工具名重复"})
	if msg := b.AppLoadError("crm", contract.EnvProd); !strings.Contains(msg, "工具名重复") {
		t.Fatalf("整体失败: %q", msg)
	}
	b.Remove("crm", contract.EnvTest)
	if _, ok := b.Get("crm", contract.EnvTest); ok {
		t.Fatal("Remove 后不应存在")
	}
}

type appsWithLoadErrors struct {
	*fakeApps
	msg map[string]string
}

func (a appsWithLoadErrors) AppLoadError(app string, env contract.Env) string {
	return a.msg[appRef(app, env)]
}

// 能力不存在时，若该应用（该环境）有加载问题，details 附带 appLoadError（第 10.5.1 节，ADR-468）。
func TestNotFoundCarriesAppLoadError(t *testing.T) {
	apps := appsWithLoadErrors{fakeApps: &fakeApps{states: map[string]AppState{}}, msg: map[string]string{"crm@test": "能力 crm.price.bulk_update 已丢弃：示例不符合 inputSchema"}}
	reg, err := New(Deps{Apps: apps, Decider: &fakeDecider{deny: map[string]bool{}}, Confirmations: newFakeStore()}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	p := uiP()
	p.Env = contract.EnvTest
	_, err = reg.Invoke(context.Background(), p, "crm.price.bulk_update", nil)
	nf := wantCode(t, err, contract.CodeNotFound)
	if nf.Details["reason"] != ReasonCapabilityNotFound || !strings.Contains(nf.Details["appLoadError"].(string), "示例不符合") {
		t.Fatalf("details: %+v", nf.Details)
	}
	_, err = reg.Invoke(context.Background(), uiP(), "crm.price.bulk_update", nil)
	nf = wantCode(t, err, contract.CodeNotFound)
	if _, has := nf.Details["appLoadError"]; has {
		t.Fatalf("正式版没有加载问题: %+v", nf.Details)
	}
}

// appLoadError 只给界面与平台内助手（ui / assistant / agent），不给开放 API 与 MCP 外部客户端（ADR-470）。
func TestNotFoundAppLoadErrorOnlyInternalChannels(t *testing.T) {
	apps := appsWithLoadErrors{fakeApps: &fakeApps{states: map[string]AppState{}}, msg: map[string]string{"crm@test": "示例不符合 inputSchema"}}
	reg, err := New(Deps{Apps: apps, Decider: &fakeDecider{deny: map[string]bool{}}, Confirmations: newFakeStore()}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []*contract.Principal{mcpP("crm"), apiP("crm")} {
		p.Env = contract.EnvTest
		_, err := reg.Invoke(context.Background(), p, "crm.price.bulk_update", nil)
		nf := wantCode(t, err, contract.CodeNotFound)
		if _, has := nf.Details["appLoadError"]; has {
			t.Fatalf("%s 通道不应看到加载问题: %+v", p.Channel, nf.Details)
		}
	}
}
