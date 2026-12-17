package platform

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 确认卡参数守卫的能力清单（N1，ADR-373）：助理可以调用、可能弹确认卡的平台写能力及其参数名，
// 前端守卫测试（web/apps/console/src/confirm/confirmParamGuard.test.ts）逐个检查确认卡不显示原始键名。
// 新增或修改这类能力的参数时本测试失败：用 ZEOKEEL_UPDATE_GOLDEN=1 重新生成清单（再用 biome format --write 整理格式；
// 比较按 JSON 内容，不看格式），并给新参数补中文标题（packages/i18n 的 confirmParam.title / cap / resource）。

const confirmCapsFixture = "../../web/apps/console/src/confirm/knownConfirmCaps.json"

type confirmCapParams struct {
	ID     string   `json:"id"`
	Params []string `json:"params"`
}

func knownConfirmCaps(t *testing.T) []confirmCapParams {
	t.Helper()
	var out []confirmCapParams
	for _, sp := range (&Service{}).Specs() {
		// 只在界面暴露的能力（uiOnly）由员工自己在页面上操作，不经助理弹卡
		if sp.Kind != contract.KindMutation || sp.Tier == contract.TierHidden {
			continue
		}
		var sc struct {
			Properties map[string]map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(sp.Input, &sc); err != nil {
			t.Fatalf("%s 输入 Schema 无法解析: %v", sp.ID, err)
		}
		names := []string{}
		for k, v := range sc.Properties {
			if k == "idempotency_key" || v["x-zeokeel-internal"] == true {
				continue
			}
			names = append(names, k)
		}
		sort.Strings(names)
		out = append(out, confirmCapParams{ID: sp.ID, Params: names})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func TestKnownConfirmCapsFixtureInSync(t *testing.T) {
	want := knownConfirmCaps(t)
	path := filepath.FromSlash(confirmCapsFixture)
	if os.Getenv("ZEOKEEL_UPDATE_GOLDEN") == "1" {
		b, err := json.MarshalIndent(want, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取确认卡能力清单: %v（用 ZEOKEEL_UPDATE_GOLDEN=1 生成）", err)
	}
	var got []confirmCapParams
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("解析确认卡能力清单: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("确认卡能力清单与能力目录不一致：用 ZEOKEEL_UPDATE_GOLDEN=1 go test -run TestKnownConfirmCapsFixtureInSync ./internal/platform 重新生成，" +
			"并给新参数补中文标题（前端守卫 confirmParamGuard.test.ts 会检查）")
	}
}
