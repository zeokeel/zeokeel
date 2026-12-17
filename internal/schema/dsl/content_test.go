package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestContentSorted(t *testing.T) {
	docs, _ := Parse([]byte(m1App))
	c := Content(docs)
	var v struct {
		Resources []struct {
			Kind     string
			Metadata struct{ Name string }
		}
	}
	if err := json.Unmarshal(c, &v); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range v.Resources {
		got = append(got, r.Kind+"/"+r.Metadata.Name)
	}
	if strings.Join(got, ",") != "Application/crm,Object/customer,Object/opportunity,Role/sales" {
		t.Fatal(got)
	}
}

func TestSources(t *testing.T) {
	docs, _ := Parse([]byte(m1App))
	s, err := Sources(docs)
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 4 || !strings.Contains(s["obj_01JF8Z6X3T8ZK4MNT9Q2W7E401"], "kind: Object") {
		t.Fatal(s)
	}
	// JSON 资源转换为 YAML，重新解析后与原资源一致
	js := `{"apiVersion":"paas.example.com/v1","kind":"Role","metadata":{"name":"r","id":"rol_01JF8Z6X3T8ZK4MNT9Q2W7E431","title":"R"},"spec":{"permissions":[{"objects":["a"],"actions":["read"]}]}}`
	docs, _ = Parse([]byte(js))
	s, err = Sources(docs)
	if err != nil {
		t.Fatal(err)
	}
	y := s["rol_01JF8Z6X3T8ZK4MNT9Q2W7E431"]
	if strings.HasPrefix(y, "{") {
		t.Fatalf("应转换为 YAML: %s", y)
	}
	again, _ := Parse([]byte(y))
	if string(again[0].JSON) != string(docs[0].JSON) {
		t.Fatalf("%s\n%s", again[0].JSON, docs[0].JSON)
	}
	docs, _ = Parse([]byte("apiVersion: a.b/v1\nkind: Role\nmetadata: {name: r}\n"))
	if _, err := Sources(docs); err == nil {
		t.Fatal("缺少 id 应报错")
	}
}

func TestNormalizeCalls(t *testing.T) {
	src := `apiVersion: paas.example.com/v1
kind: Workflow
metadata: {name: f, title: F}
spec:
  do:
    - a:
        call: zeokeel   # 简写
        with: {capability: crm.x.get}
    - b:
        call: "zeokeel"
    - c:
        call: zeokeel:1.0.0@default
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: r, title: zeokeel}
spec: {}
`
	out, ds := NormalizeCalls([]byte(src))
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	s := string(out)
	if strings.Count(s, "zeokeel:1.0.0@default") != 3 || !strings.Contains(s, "call: zeokeel:1.0.0@default   # 简写") ||
		!strings.Contains(s, "title: zeokeel}") {
		t.Fatal(s)
	}
}
