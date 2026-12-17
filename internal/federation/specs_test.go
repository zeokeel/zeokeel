package federation

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
)

func TestStaticSpecsInvariants(t *testing.T) {
	svc, err := New(Deps{DB: nilBeginner{}, HTTP: testDoer(t), Cipher: nopCipher{}})
	if err != nil {
		t.Fatal(err)
	}
	specs := svc.Specs()
	want := []string{"platform.federation.list", "platform.federation.get", "platform.federation.register", "platform.federation.update",
		"platform.federation.disable", "platform.federation.enable", "platform.federation.sync", "platform.federation.tool.approve",
		"platform.federation.tool.disable", "platform.federation.connections", "platform.federation.connect",
		"platform.federation.connect_finish", "platform.federation.disconnect", "platform.federation.set_api_key"}
	got := map[string]contract.CapabilitySpec{}
	for _, s := range specs {
		// 联邦能力全部是平台能力（与其它领域包的应用能力区分，规格第 10.14 节）。
		if s.Scope != contract.ScopePlatform || s.App != "" {
			t.Errorf("%s 必须是平台能力", s.ID)
		}
		for _, e := range contracttest.CheckSpecStatic(s) {
			t.Error(e)
		}
		// 个人 MCP 连接的能力另见 personal_test.go（TestPersonalMCPSpecsUIOnly）
		if strings.HasPrefix(s.ID, "platform.federation.mine.") || strings.HasPrefix(s.ID, "platform.federation.personal.") {
			continue
		}
		got[s.ID] = s
	}
	if len(got) != len(want) {
		t.Fatalf("能力数 %d，期望 %d", len(got), len(want))
	}
	for _, id := range want {
		s, ok := got[id]
		if !ok {
			t.Errorf("缺少 %s", id)
			continue
		}
		self := strings.Contains(id, "connect") || strings.HasSuffix(id, "set_api_key")
		switch {
		case s.Kind == contract.KindQuery:
			if s.Risk != contract.RiskLow {
				t.Errorf("%s: query 应为 low", id)
			}
		case self:
			if s.Risk != contract.RiskLow || s.Confirm != contract.ConfirmNone || len(s.Scopes) != 1 || s.Scopes[0] != "platform:write" {
				t.Errorf("%s: 本人能力应为 low/none、platform:write", id)
			}
		default:
			if s.Risk != contract.RiskHigh || s.Confirm != contract.ConfirmHuman {
				t.Errorf("%s: 管理能力应为 high/human", id)
			}
		}
	}
}

func TestNewRequiresDeps(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Fatal("缺少依赖应报错")
	}
}
