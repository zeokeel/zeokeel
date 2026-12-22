package registry

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Check 与 Build 规则相同但不保留编译结果，按定义内容缓存（大应用每次保存的第 8 步，ADR-511）。
func TestCheckMatchesBuild(t *testing.T) {
	good := querySpec("crm", "crm.o.query")
	bad := querySpec("crm", "crm.o.find")
	bad.Input = json.RawMessage(`{"type":"object","properties":{"a":{"type":"nope"}}}`)
	noHandler := querySpec("crm", "crm.o.list")
	noHandler.Handler = nil
	for _, sp := range []contract.CapabilitySpec{good, bad, noHandler} {
		_, berr := Build(sp)
		for i := 0; i < 2; i++ {
			cerr := Check(sp)
			if fmt.Sprint(berr) != fmt.Sprint(cerr) {
				t.Fatalf("%s 第 %d 次：Check = %v，Build = %v", sp.ID, i+1, cerr, berr)
			}
		}
	}
	before := schemaCompiles.Load()
	for i := 0; i < 100; i++ {
		if err := Check(good); err != nil {
			t.Fatal(err)
		}
	}
	if n := schemaCompiles.Load() - before; n != 0 {
		t.Fatalf("定义不变时不应重新编译 schema：%d 次", n)
	}
	// 集合级检查与 BuildAppSet 一致：工具名重复。
	a, b := querySpec("crm", "crm.a_b.query"), querySpec("crm", "crm.a.b_query")
	ac := AppCapabilities{App: "crm", SnapshotNo: 1, Specs: []contract.CapabilitySpec{a, b}}
	_, berr := BuildAppSet(ac)
	if cerr := CheckAppSet(ac); berr == nil || fmt.Sprint(berr) != fmt.Sprint(cerr) {
		t.Fatalf("CheckAppSet = %v，BuildAppSet = %v", cerr, berr)
	}
	ac.Specs = []contract.CapabilitySpec{good}
	if err := CheckAppSet(ac); err != nil {
		t.Fatal(err)
	}
}

// CheckAppSetSummaries：能力已逐个通过 Check 时，只用 Summarize 得到的摘要做集合级检查，结论与 CheckAppSet 相同（ADR-512）。
func TestCheckAppSetSummariesMatch(t *testing.T) {
	cases := [][]contract.CapabilitySpec{
		{querySpec("crm", "crm.a_b.query"), querySpec("crm", "crm.a.b_query")}, // 工具名重复
		{querySpec("crm", "crm.o.query"), querySpec("crm", "crm.o.query")},     // ID 重复
		{querySpec("crm", "crm.o.query"), querySpec("other", "other.o.query")}, // 不属于本应用
		{querySpec("crm", "crm.o.query"), querySpec("crm", "crm.p.query")},
	}
	for i, specs := range cases {
		ac := AppCapabilities{App: "crm", SnapshotNo: 1, Specs: specs, ToolNames: map[string]string{"crm.x.query": "x"}}
		if i == 3 {
			ac.ToolNames = nil
		}
		want := CheckAppSet(ac)
		var sums []Summary
		for _, sp := range specs {
			sums = append(sums, Summarize(sp))
		}
		ac.Specs = nil
		if got := CheckAppSetSummaries(ac, sums); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("第 %d 组：摘要 %v，完整 %v", i, got, want)
		}
	}
}
