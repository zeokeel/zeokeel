package dsl

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKindSchemaShape(t *testing.T) {
	b, err := KindSchema(KindObject, "corp.acme.io")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
		t.Fatalf("$schema = %v", m["$schema"])
	}
	props := m["properties"].(map[string]any)
	enum := props["apiVersion"].(map[string]any)["enum"].([]any)
	if len(enum) != 2 || enum[0] != "corp.acme.io/v1alpha1" || enum[1] != "corp.acme.io/v1" {
		t.Fatalf("apiVersion enum = %v", enum)
	}
	if props["kind"].(map[string]any)["const"] != "Object" {
		t.Fatal("kind const")
	}
	if m["additionalProperties"] != false {
		t.Fatal("根对象应禁止未知键")
	}
	if _, err := KindSchema("Foo", "a.b"); err == nil {
		t.Fatal("未知 kind")
	}
}

func TestKindSchemasCompile(t *testing.T) {
	vs, err := kindValidators("corp.acme.io")
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != len(AllKinds) {
		t.Fatal(len(vs))
	}
}

// TestCommittedSchemasUpToDate 保证 dsl/schemas/ 中提交的文件与生成结果一致。
// 更新：go generate ./internal/schema/dsl（即 go run ./tools/dslschema）。
func TestCommittedSchemasUpToDate(t *testing.T) {
	files, err := GenerateSchemaFiles(ExampleAPIGroup)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join("..", "..", "..", "dsl", "schemas")
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Errorf("缺少 %s，请运行 go generate ./internal/schema/dsl: %v", name, err)
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s 与生成结果不一致，请运行 go generate ./internal/schema/dsl", name)
		}
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".json" {
			if _, ok := files[e.Name()]; !ok {
				t.Errorf("多余的文件 %s", e.Name())
			}
		}
	}
}

func TestTranslateMessages(t *testing.T) {
	src := m1App + `---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: v, title: V}
spec:
  object: opportunity
  type: table
  table: {pageSize: 500, columns: [name, {field: x, width: 0}]}
  sort: [{field: a}, {field: b}, {field: c}, {field: d}]
---
apiVersion: paas.example.com/v1
kind: Approval
metadata: {name: ap, title: A}
spec:
  object: opportunity
  steps: [{name: s, title: S, assignees: [{role: a, user: b}]}]
`
	r := validate(t, src, Options{Features: FeaturesAll})
	for _, want := range []string{"大于最大值 200", "最多 3 项", "最多 1 个键", "width: 0 小于最小值 1"} {
		if !strings.Contains(r.Diagnostics.Error(), want) {
			t.Errorf("缺少 %q：\n%s", want, r.Diagnostics.Error())
		}
	}
	if strings.Contains(r.Diagnostics.Error(), "应为字符串") {
		t.Errorf("oneOf 只报告最可能的分支：\n%s", r.Diagnostics.Error())
	}
	r = validate(t, replace(src, "columns: [name, {field: x, width: 0}]", "columns: [name, 3]"), Options{Features: FeaturesAll})
	if !strings.Contains(r.Diagnostics.Error(), "不符合任何一种允许的写法") {
		t.Errorf("%s", r.Diagnostics.Error())
	}
}
