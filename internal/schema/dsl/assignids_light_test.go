package dsl

import (
	"fmt"
	"hash/fnv"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

var stripIDRe = regexp.MustCompile(`(?m)^\s*(x-zeokeel-)?id: (obj|fld|idx|trn|rol|[a-z]{3})_[0-9A-Z]+\s*\n|, (x-zeokeel-)?id: [a-z]{3}_[0-9A-Z]+`)

// 分配 ID 的样本：全部缺 ID、部分缺 ID、流格式、锚点与别名、kind 经别名给出、字段解码失败、语法错误、合并键。
func assignIDSamples(t *testing.T) map[string]string {
	t.Helper()
	kitchen, err := os.ReadFile("../../../cmd/zeokeel/testdata/dslcorpus/valid/kitchen.yaml")
	if err != nil {
		t.Fatal(err)
	}
	k := string(kitchen)
	return map[string]string{
		"idSrc":        idSrc,
		"kitchen":      k,
		"kitchen-noid": stripIDRe.ReplaceAllString(k, ""),
		"flow": `apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: a}
spec:
  schema:
    type: object
    properties: {x: {type: string}, y: {type: integer, x-zeokeel-id: fld_01JF8Z7A00000000A1B2C3D4E5}}
  indexes: [{fields: [x]}]
`,
		"anchors": `apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: b
spec:
  schema:
    type: object
    properties:
      x: &s {type: string, title: X}
      y: *s
      <<: {z: {type: string}}
`,
		"kind-alias": `apiVersion: zeokeel.com/v1
kind: &k Object
metadata:
  name: c
spec:
  schema: {type: object, properties: {x: {type: string}}}
---
apiVersion: zeokeel.com/v1
kind: *k
metadata:
  name: d
`,
		"tagged": `apiVersion: zeokeel.com/v1
kind: !!str Object
metadata:
  name: !!str e
spec:
  schema: {type: object, properties: {"q k": {type: string}, "a/b": {type: string}}}
`,
		"bad-decode": `apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: f
spec:
  schema:
    type: object
    properties:
      x: {type: string}
  indexes: {fields: [x]}
  stateMachine:
    transitions:
      - {name: t1, from: [a], to: b}
`,
		"syntax":          "apiVersion: zeokeel.com/v1\nkind: Object\nmetadata: {name: [\n",
		"dupkey":          "apiVersion: zeokeel.com/v1\nkind: Object\nkind: Role\nmetadata:\n  name: g\n",
		"empty":           "# 只有注释\n",
		"workflow":        "apiVersion: zeokeel.com/v1\nkind: Role\nmetadata:\n  name: r\n---\n# 注释\n---\napiVersion: zeokeel.com/v1\nkind: Unknown\nmetadata:\n  name: u\n",
		"not-a-map":       "- a\n- b\n",
		"all-ids":         "apiVersion: zeokeel.com/v1\nkind: Role\nmetadata:\n  name: r\n  id: rol_01JF8Z7A00000000A1B2C3D4E5\n",
		"complex-key":     "apiVersion: zeokeel.com/v1\nkind: Role\nmetadata:\n  name: r\n? [a, b]\n: 1\n",
		"complex-key-ids": "apiVersion: zeokeel.com/v1\nkind: Role\nmetadata:\n  name: r\n  id: rol_01JF8Z7A00000000A1B2C3D4E5\n? [a, b]\n: 1\n",
		"inf":             "apiVersion: zeokeel.com/v1\nkind: Role\nmetadata:\n  name: r\nextra: .inf\n",
		"inf-ids":         "apiVersion: zeokeel.com/v1\nkind: Role\nmetadata:\n  name: r\n  id: rol_01JF8Z7A00000000A1B2C3D4E5\nextra: .inf\n",
		"quoted-dup":      "apiVersion: zeokeel.com/v1\nkind: Role\nmetadata:\n  name: r\n\"x\": 1\nx: 2\n",
		"name-int":        "apiVersion: zeokeel.com/v1\nkind: Role\nmetadata:\n  name: 5\n",
		"kind-int":        "apiVersion: zeokeel.com/v1\nkind: 5\nmetadata:\n  name: r\n",
		"bad-prop-key":    "apiVersion: zeokeel.com/v1\nkind: Object\nmetadata:\n  name: o\nspec:\n  schema:\n    type: object\n    properties:\n      1: {type: string}\n      true: {type: string}\n",
	}
}

func detPick(_ Kind, name, path, prefix string) string {
	h := fnv.New64a()
	fmt.Fprint(h, name, path)
	return fmt.Sprintf("%s_%026X", prefix, h.Sum64())[:len(prefix)+27]
}

func assignRun(src string, minBytes int64) ([]byte, []AssignedID, []string) {
	defer setCacheMinBytes(minBytes)()
	defer setParseCacheLimit(maxParseCacheBytes)()
	out, assigned, ds := AssignIDsWith([]byte(src), detPick)
	var msgs []string
	for _, d := range ds {
		msgs = append(msgs, fmt.Sprintf("%s|%d|%d|%s", d.Code, d.Doc, d.Line, d.Message))
	}
	return out, assigned, msgs
}

// 大应用分配 ID 先只解析 YAML（ADR-516）：结果须与完整解析的路径逐字节一致，诊断一致。
func TestAssignIDsLightMatchesFull(t *testing.T) {
	for name, src := range assignIDSamples(t) {
		for _, s := range []string{src, strings.Repeat(src+"\n---\n", 3)} {
			o1, a1, d1 := assignRun(s, 1<<62) // 不用缓存：完整解析
			o2, a2, d2 := assignRun(s, 0)     // 用缓存：先只解析 YAML
			if string(o1) != string(o2) || !reflect.DeepEqual(a1, a2) || !reflect.DeepEqual(d1, d2) {
				t.Errorf("%s：两条路径结果不同\n完整：%v %v\n%s\n轻量：%v %v\n%s", name, a1, d1, o1, a2, d2, o2)
			}
		}
	}
}

// 要补 ID 的文档改写后文本变了，原文的完整解析结果用不上：不得为它们做完整解析并写进解析缓存。
func TestAssignIDsSkipsFullParseOfEditedDocs(t *testing.T) {
	defer setCacheMinBytes(0)()
	defer setParseCacheLimit(maxParseCacheBytes)()
	src := []byte(idSrc)
	out, assigned, ds := AssignIDs(src)
	if ds.HasErrors() || len(assigned) == 0 {
		t.Fatalf("%v %v", assigned, ds)
	}
	for _, ch := range splitDocuments(string(src)) {
		if strings.TrimSpace(ch.text) != "" && cachedParse(ch.text) != nil {
			t.Errorf("改写前的文档进了解析缓存：\n%s", ch.text)
		}
	}
	for _, ch := range splitDocuments(string(out)) {
		if strings.TrimSpace(ch.text) != "" && cachedParse(ch.text) == nil {
			t.Errorf("改写后的文档应已解析并缓存（保存流程随后直接用）：\n%s", ch.text)
		}
	}
}

// FuzzAssignIDsLight：任意输入下，分配 ID 的轻量解析路径与完整解析路径结果逐字节一致、诊断一致（ADR-516）。
// 运行：go test -tags ne -run '^$' -fuzz FuzzAssignIDsLight ./internal/schema/dsl/
func FuzzAssignIDsLight(f *testing.F) {
	for _, s := range []string{idSrc, m1App, fullApp(), fullApp() + extraKinds, "", "---\n", "kind: ["} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) > 1<<16 {
			return
		}
		o1, a1, d1 := assignRun(string(src), 1<<62)
		o2, a2, d2 := assignRun(string(src), 0)
		if string(o1) != string(o2) || !reflect.DeepEqual(a1, a2) || !reflect.DeepEqual(d1, d2) {
			t.Fatalf("两条路径结果不同\n完整：%v %v\n%s\n轻量：%v %v\n%s", a1, d1, o1, a2, d2, o2)
		}
	})
}
