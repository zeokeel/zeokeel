package data

import (
	"encoding/json"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

// 外部对象（第 10.9.6 节）的能力差异：只有 query、get、aggregate（其余由 capabilities.disabled 禁用）；
// 记录 id 是来源主键的文本形式；没有 updated_at、owner_id 等系统列。

// queryExamples 返回 query 能力的示例。
func queryExamples(o *model.Object) []contract.Example {
	if o.IsExternal() {
		return []contract.Example{{Title: "取前 10 条", Input: json.RawMessage(`{"limit":10}`)}}
	}
	return []contract.Example{
		{Title: "按更新时间倒序取前 10 条", Input: json.RawMessage(`{"sort":[{"field":"updated_at","dir":"desc"}],"limit":10}`)},
		{Title: "只看我负责的", Input: json.RawMessage(`{"filter":{"field":"owner_id","op":"eq","value":"$me"},"limit":20}`)},
	}
}

// exampleRecordID 返回示例中的记录 ID。
func exampleRecordID(o *model.Object) string {
	if o.IsExternal() && o.External.KeyCast() != "uuid" {
		return "1"
	}
	return exampleID
}

// getIDSchema 返回 get 输入中 id 的 Schema：外部对象的非 uuid 主键不限定格式。
func getIDSchema(o *model.Object) obj {
	if o.IsExternal() && o.External.KeyCast() != "uuid" {
		return obj{"type": "string", "minLength": 1, "title": "记录 ID"}
	}
	return obj{"type": "string", "format": "uuid", "title": "记录 ID"}
}
