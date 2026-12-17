package registry

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第 6.20.3 节：测试环境只注册允许的能力（去掉 dsl / migration / trash / bi / sql / secret / assistant / testenv 领域）。
func TestTestEnvExcludedDomains(t *testing.T) {
	ids := []string{"crm.dsl.draft.save", "crm.migration.get", "crm.trash.list", "crm.bi.credentials.reset", "crm.sql.query",
		"crm.secret.set", "crm.assistant.chat", "crm.testenv.get",
		"crm.opportunity.query", "crm.ui.manifest", "crm.search", "crm.approval.decide", "crm.file.upload", "crm.job.get",
		"crm.catalog.search", "crm.role.bind", "crm.flow.list", "crm.comment.add", "crm.view.save"}
	want := map[string]bool{"crm.opportunity.query": true, "crm.ui.manifest": true, "crm.search": true, "crm.approval.decide": true,
		"crm.file.upload": true, "crm.job.get": true, "crm.catalog.search": true, "crm.role.bind": true, "crm.flow.list": true,
		"crm.comment.add": true, "crm.view.save": true}
	for _, id := range ids {
		if got := TestEnvAllowed("crm", id); got != want[id] {
			t.Errorf("TestEnvAllowed(%s) = %v", id, got)
		}
	}
	// 能力 ID 前缀不是本应用的（防御）不允许
	if TestEnvAllowed("crm", "crmx.opportunity.query") {
		t.Error("其他应用的能力不允许")
	}
}

func TestRegistryTestEnvPartition(t *testing.T) {
	e := stdEnv(t)
	specs := []contract.CapabilitySpec{
		querySpec("crm", "crm.opportunity.query"),
		mutationSpec("crm", "crm.opportunity.create", contract.VerbCreate),
		mutationSpec("crm", "crm.dsl.publish", contract.VerbOther),
		mutationSpec("crm", "crm.testenv.sync", contract.VerbOther),
	}
	testOnly := querySpec("crm", "crm.lead.query") // 只在草稿（测试环境）中存在的对象
	var seen *contract.Call
	testOnly.Handler = func(c context.Context, call *contract.Call) (*contract.Result, error) {
		seen = call
		return echoHandler(c, call)
	}
	specs = append(specs, testOnly)
	if err := e.reg.PutApp(AppCapabilities{App: "crm", Env: contract.EnvTest, SnapshotNo: 3, Specs: specs,
		ToolNames: map[string]string{"crm.dsl.publish": "publish_it"}}); err != nil {
		t.Fatal(err)
	}
	snap := e.reg.Snapshot()
	// 正式版不受影响
	if _, ok := snap.CapabilityIn(contract.EnvProd, "crm.lead.query"); ok {
		t.Fatal("测试环境的能力不应出现在正式版")
	}
	if c, ok := snap.CapabilityIn(contract.EnvProd, "crm.opportunity.delete"); !ok || c.Env != contract.EnvProd {
		t.Fatal("正式版能力")
	}
	// 测试环境：被排除的领域不存在；同一能力 ID 各有一份
	for _, id := range []string{"crm.dsl.publish", "crm.testenv.sync", "crm.opportunity.delete"} {
		if _, ok := snap.CapabilityIn(contract.EnvTest, id); ok {
			t.Errorf("测试环境不应有 %s", id)
		}
	}
	tq, ok := snap.CapabilityIn(contract.EnvTest, "crm.opportunity.query")
	pq, _ := snap.CapabilityIn(contract.EnvProd, "crm.opportunity.query")
	if !ok || tq == pq || tq.Env != contract.EnvTest {
		t.Fatal("同一能力 ID 在两个环境中各有一份")
	}
	// 平台能力不受 Env 影响
	if _, ok := snap.CapabilityIn(contract.EnvTest, "platform.user.me"); !ok {
		t.Fatal("平台能力在测试环境中照常可用")
	}
	if no, ok := snap.AppSnapshotNoIn("crm", contract.EnvTest); !ok || no != 3 {
		t.Fatalf("测试环境快照号 = %d %v", no, ok)
	}
	if no, _ := snap.AppSnapshotNoIn("crm", contract.EnvProd); no != 42 {
		t.Fatalf("正式版快照号 = %d", no)
	}
	// 测试环境端点（应用引用 crm@test）的工具与能力列表
	if id, ok := snap.Resolve("crm@test", "lead_query"); !ok || id != "crm.lead.query" {
		t.Fatal("测试环境端点的工具名")
	}
	if _, ok := snap.Resolve("crm@test", "publish_it"); ok {
		t.Fatal("被排除能力的 mcp.names 应一并去掉")
	}
	if len(snap.Capabilities("crm@test")) != 3 {
		t.Fatalf("测试环境能力数 = %d", len(snap.Capabilities("crm@test")))
	}
	for _, c := range snap.All() {
		if c.Env.IsTest() {
			t.Fatal("All 只含平台与正式版能力")
		}
	}

	// 调用：Principal.Env 选择环境
	p := &contract.Principal{UserID: contract.SystemUserID, Channel: contract.ChannelUI, Env: contract.EnvTest}
	if _, err := e.reg.Invoke(ctx, p, "crm.lead.query", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("测试环境调用: %v", err)
	}
	if seen == nil || seen.SnapshotNo != 3 || seen.Principal.Env != contract.EnvTest {
		t.Fatalf("测试环境调用 = %+v", seen)
	}
	p.Env = contract.EnvProd
	if _, err := e.reg.Invoke(ctx, p, "crm.lead.query", json.RawMessage(`{}`)); !isCode(err, contract.CodeNotFound) {
		t.Fatalf("正式版没有该能力: %v", err)
	}
	p.Env = contract.EnvTest
	if _, err := e.reg.Invoke(ctx, p, "crm.dsl.publish", json.RawMessage(`{"name":"x"}`)); !isCode(err, contract.CodeNotFound) {
		t.Fatalf("测试环境调用被排除的能力应为 not_found: %v", err)
	}
	// 列表
	list, err := e.reg.ListFor(ctx, p, "crm@test")
	if err != nil || len(list) != 3 {
		t.Fatalf("ListFor 测试环境 = %d %v", len(list), err)
	}
	// 移除测试环境不影响正式版；移除应用两个环境都移除
	e.reg.RemoveAppEnv("crm", contract.EnvTest)
	if _, ok := e.reg.Snapshot().CapabilityIn(contract.EnvTest, "crm.opportunity.query"); ok {
		t.Fatal("RemoveAppEnv 应移除测试环境")
	}
	if _, ok := e.reg.Snapshot().CapabilityIn(contract.EnvProd, "crm.opportunity.query"); !ok {
		t.Fatal("RemoveAppEnv(test) 不影响正式版")
	}
	_ = e.reg.PutApp(AppCapabilities{App: "crm", Env: contract.EnvTest, SnapshotNo: 4, Specs: []contract.CapabilitySpec{querySpec("crm", "crm.opportunity.query")}})
	e.reg.RemoveApp("crm")
	if _, ok := e.reg.Snapshot().CapabilityIn(contract.EnvTest, "crm.opportunity.query"); ok {
		t.Fatal("RemoveApp 应同时移除测试环境")
	}
}

func isCode(err error, code contract.Code) bool {
	ce, ok := err.(*contract.Error)
	return ok && ce.Code == code
}
