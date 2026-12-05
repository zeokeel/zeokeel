// Go-only test helper: compares Schemastery toJSON documents with uids
// renumbered by rank (independent uid counters), as third_party/schemastery's
// golden test does.

package productanalytics

import (
	"encoding/json"
	"reflect"
	"sort"
	"strconv"
	"testing"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

func rankUIDs(t *testing.T, raw string) any {
	t.Helper()
	var doc struct {
		UID  int64                      `json:"uid"`
		Refs map[string]json.RawMessage `json:"refs"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("toJSON: %v: %s", err, raw)
	}
	uids := make([]int64, 0, len(doc.Refs))
	for key := range doc.Refs {
		uid, _ := strconv.ParseInt(key, 10, 64)
		uids = append(uids, uid)
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	rank := map[float64]float64{}
	for i, uid := range uids {
		rank[float64(uid)] = float64(i)
	}
	refs := make([]any, len(uids))
	for i, uid := range uids {
		var node map[string]any
		_ = json.Unmarshal(doc.Refs[strconv.FormatInt(uid, 10)], &node)
		for _, key := range []string{"inner", "sKey"} {
			if v, ok := node[key].(float64); ok {
				node[key] = rank[v]
			}
		}
		if list, ok := node["list"].([]any); ok {
			for j, v := range list {
				list[j] = rank[v.(float64)]
			}
		}
		if dict, ok := node["dict"].(map[string]any); ok {
			for k, v := range dict {
				dict[k] = rank[v.(float64)]
			}
		}
		refs[i] = node
	}
	return map[string]any{"root": rank[float64(doc.UID)], "refs": refs}
}

func expectSchemaJSON(t *testing.T, schema *schemastery.Schema, want string) {
	t.Helper()
	data, err := json.Marshal(schema)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rankUIDs(t, string(data)), rankUIDs(t, want)) {
		t.Fatalf("schema JSON\n got %s\nwant %s", data, want)
	}
}
