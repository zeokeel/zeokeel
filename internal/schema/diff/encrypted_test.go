package diff_test

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/diff"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// 加密字段（第 5.5.10 节）：新增时建盲索引列与索引；已有字段开启 / 关闭加密、修改加密字段的类型不支持自动迁移。
func TestEncryptedFieldDiff(t *testing.T) {
	plain := base + "      phone: {type: string, title: 电话, x-zeokeel-type: phone, x-zeokeel-sensitive: true, x-zeokeel-id: " + st.CustPhoneID + "}\n"
	enc := strings.Replace(plain, "x-zeokeel-sensitive: true,", "x-zeokeel-sensitive: true, x-zeokeel-encrypted: true,", 1)
	short := strings.ToLower(st.CustPhoneID[len(st.CustPhoneID)-10:])
	check(t, base, enc, "add_column customer.phone", "add_column customer._bidx_"+short, "create_index customer bx_"+strings.ToLower(st.CustomerID[len(st.CustomerID)-10:])+"_"+short)

	unsupported := func(ops []diff.Op) bool {
		for _, o := range ops {
			if o.Kind == diff.Unsupported && strings.Contains(o.Message, "加密") {
				return true
			}
		}
		return false
	}
	for name, pair := range map[string][2]string{
		"开启加密": {plain, enc},
		"关闭加密": {enc, plain},
		"改类型":  {enc, strings.Replace(enc, "x-zeokeel-type: phone", "x-zeokeel-type: text", 1)},
	} {
		if !unsupported(diff.Diff(input(t, pair[0], pair[1]))) {
			t.Errorf("%s 应为不支持的变更", name)
		}
	}
	// 未加密字段之间的类型变化不受影响。
	if unsupported(diff.Diff(input(t, plain, strings.Replace(plain, "x-zeokeel-type: phone", "x-zeokeel-type: text", 1)))) {
		t.Error("未加密字段不应受影响")
	}
}
