package uisidebardocumentpreview

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// schemaTree resolves a Schemastery `toJSON()` document into a tree (uids
// differ between builds; the graph does not).
func schemaTree(t *testing.T, raw []byte) any {
	t.Helper()
	var doc struct {
		UID  json.Number                `json:"uid"`
		Refs map[string]json.RawMessage `json:"refs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("toJSON: %v: %s", err, raw)
	}
	var resolve func(uid string) any
	resolve = func(uid string) any {
		var node map[string]any
		if err := json.Unmarshal(doc.Refs[uid], &node); err != nil {
			t.Fatalf("ref %s: %v", uid, err)
		}
		ref := func(v any) any { return resolve(json.Number(fmtNumber(v)).String()) }
		for _, key := range []string{"inner", "sKey"} {
			if v, ok := node[key]; ok {
				node[key] = ref(v)
			}
		}
		if dict, ok := node["dict"].(map[string]any); ok {
			for k, v := range dict {
				dict[k] = ref(v)
			}
		}
		if list, ok := node["list"].([]any); ok {
			for i, v := range list {
				list[i] = ref(v)
			}
		}
		return node
	}
	return resolve(doc.UID.String())
}

func fmtNumber(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// TestConfigSchemaMatchesDSH compares `Config.toJSON()` with the published
// npm build's (testdata/dsh-config.json, dumped from
// frontend/node_modules/@deepseek-ai/dsh-client-ui-sidebar-documentpreview/lib/index.js).
func TestConfigSchemaMatchesDSH(t *testing.T) {
	want, err := os.ReadFile("testdata/dsh-config.json")
	if err != nil {
		t.Fatal(err)
	}
	if got, exp := schemaTree(t, Config.ToJSON()), schemaTree(t, want); !reflect.DeepEqual(got, exp) {
		g, _ := json.Marshal(got)
		e, _ := json.Marshal(exp)
		t.Fatalf("toJSON tree\n got %s\nwant %s", g, e)
	}
}
