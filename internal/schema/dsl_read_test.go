package schema_test

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// 大应用的按需读取与重构（ADR-511）：dsl.outline / dsl.read / dsl.search / dsl.refs，以及候选与保存的 renames。
func TestDSLReadTools(t *testing.T) {
	a := newSvcApp(t)
	a.publish(st.Join(st.Application, st.Customer, st.Opportunity), schema.PublishOptions{})

	o, err := a.invoke("dsl.outline", `{}`)
	if err != nil || o["source"] != "published" {
		t.Fatalf("大纲：%v %v", o, err)
	}
	var custHash string
	for _, it := range o["items"].([]any) {
		m := it.(map[string]any)
		if m["kind"] == "Object" && m["name"] == "customer" {
			custHash, _ = m["hash"].(string)
		}
	}
	if custHash == "" || o["total"].(float64) != 3 {
		t.Fatalf("大纲项：%v", o)
	}
	if p, err := a.invoke("dsl.outline", `{"kind":"Object","limit":1}`); err != nil || len(p["items"].([]any)) != 1 || p["nextOffset"].(float64) != 1 {
		t.Fatalf("分页：%v %v", p, err)
	}

	r, err := a.invoke("dsl.read", `{"resource":"Object/opportunity","path":"/spec/schema/properties/customer","deps":true}`)
	if err != nil || !strings.Contains(r["text"].(string), "x-zeokeel-ref") || r["startLine"].(float64) <= 0 {
		t.Fatalf("读路径：%v %v", r, err)
	}
	deps := r["deps"].([]any)
	if len(deps) != 1 || !strings.Contains(deps[0].(map[string]any)["signature"].(string), "level: enum") {
		t.Fatalf("依赖签名：%v", deps)
	}
	if r, err := a.invoke("dsl.read", `{"resource":"Object/customer"}`); err != nil || r["hash"] != custHash {
		t.Fatalf("读整个资源：%v %v", r, err)
	}
	if _, err := a.invoke("dsl.read", `{"resource":"Object/nope"}`); !isCode(err, contract.CodeNotFound) {
		t.Fatalf("资源不存在：%v", err)
	}

	s, err := a.invoke("dsl.search", `{"query":"商机名称"}`)
	if err != nil || len(s["hits"].([]any)) != 1 {
		t.Fatalf("搜索：%v %v", s, err)
	}

	refs, err := a.invoke("dsl.refs", `{"target":"Object/customer#level"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs["sites"].([]any)) != 0 {
		t.Fatalf("level 没有引用：%v", refs)
	}
	refs, err = a.invoke("dsl.refs", `{"target":"Object/customer"}`)
	if err != nil || len(refs["sites"].([]any)) == 0 {
		t.Fatalf("customer 的引用：%v %v", refs, err)
	}

	// 重构：字段改名，引用处一并改写；不保存。
	v, err := a.invoke("dsl.draft.validate", jsonArgs(map[string]any{"renames": []any{map[string]any{"target": "Object/customer#name", "to": "full_name"}}}))
	if err != nil || v["valid"] != true {
		t.Fatalf("改名候选：%v %v", v, err)
	}
	after := ""
	for _, ch := range v["candidate"].(map[string]any)["changes"].([]any) {
		if m := ch.(map[string]any); m["name"] == "customer" {
			after = m["after"].(string)
		}
	}
	if !strings.Contains(after, "full_name:") || !strings.Contains(after, "titleField: full_name") || !strings.Contains(after, st.CustNameID) {
		t.Fatalf("改名结果应保留稳定 ID 并改写 titleField：\n%s", after)
	}
	if _, err := a.invoke("dsl.draft.validate", jsonArgs(map[string]any{"renames": []any{map[string]any{"target": "Object/customer#name", "to": "level"}}})); !isCode(err, contract.CodeInvalidInput) {
		t.Fatalf("改成已有名字应 invalid_input：%v", err)
	}
}
