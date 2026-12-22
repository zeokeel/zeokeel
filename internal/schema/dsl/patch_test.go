package dsl

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
)

const patchSrc = `apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: deal   # 商机
  title: 商机
spec:
  # 字段
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 名称}
      amount:
        type: number   # 金额
        title: 金额
      stage:
        type: string
        enum: [new, won]
  indexes:
    - fields: [name]
    - fields: [stage]
`

func TestPatchResource(t *testing.T) {
	cases := []struct {
		name  string
		ops   string
		check func(t *testing.T, out string)
	}{
		{"改标量保留注释", `[{"op":"set","path":"/spec/schema/properties/amount/title","value":"合同金额"}]`, func(t *testing.T, out string) {
			mustHave(t, out, "title: 合同金额", "type: number   # 金额", "name: deal   # 商机", "# 字段")
		}},
		{"改流式映射中的值", `[{"op":"set","path":"/spec/schema/properties/name/title","value":"客户名称"}]`, func(t *testing.T, out string) {
			mustHave(t, out, "客户名称", "# 金额")
		}},
		{"新增字段（块格式）", `[{"op":"set","path":"/spec/schema/properties/closed_at","value":{"type":"string","format":"date-time","title":"关闭时间"}}]`, func(t *testing.T, out string) {
			mustHave(t, out, "# 金额", "closed_at")
			if strings.Index(out, "closed_at") > strings.Index(out, "indexes") {
				t.Fatalf("新键应在 properties 内：\n%s", out)
			}
		}},
		{"删除映射键", `[{"op":"remove","path":"/spec/schema/properties/amount"}]`, func(t *testing.T, out string) {
			if strings.Contains(out, "amount") || strings.Contains(out, "金额") {
				t.Fatalf("未删除：\n%s", out)
			}
			mustHave(t, out, "# 字段", "stage:")
		}},
		{"数组追加", `[{"op":"add","path":"/spec/indexes/-","value":{"fields":["amount"]}}]`, func(t *testing.T, out string) {
			mustHave(t, out, "# 金额", "amount")
		}},
		{"数组插入", `[{"op":"add","path":"/spec/indexes/0","value":{"fields":["amount"]}}]`, nil},
		{"删除数组项", `[{"op":"remove","path":"/spec/indexes/0"}]`, func(t *testing.T, out string) {
			mustHave(t, out, "# 金额")
		}},
		{"流式数组追加", `[{"op":"add","path":"/spec/schema/properties/stage/enum/-","value":"lost"}]`, func(t *testing.T, out string) {
			mustHave(t, out, "lost", "# 金额")
		}},
		{"多个操作依次执行", `[{"op":"set","path":"/metadata/title","value":"机会"},{"op":"remove","path":"/spec/schema/properties/stage/enum/0"},{"op":"set","path":"/spec/schema/required/-","value":"amount"}]`, nil},
		{"键改名保留位置与注释", `[{"op":"rename","path":"/spec/schema/properties/amount","value":"total"}]`, func(t *testing.T, out string) {
			mustHave(t, out, "      total:\n        type: number   # 金额")
			if strings.Index(out, "total") > strings.Index(out, "stage:") {
				t.Fatalf("位置应不变：\n%s", out)
			}
		}},
		{"特殊字符串", `[{"op":"set","path":"/metadata/title","value":"yes: # no"}]`, nil},
		{"整块换成标量与空集合", `[{"op":"set","path":"/spec/indexes","value":[]},{"op":"set","path":"/spec/schema/properties/amount","value":{}}]`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var ops []PatchOp
			if err := json.Unmarshal([]byte(c.ops), &ops); err != nil {
				t.Fatal(err)
			}
			out, err := PatchResource(patchSrc, ops)
			if err != nil {
				t.Fatalf("PatchResource: %v", err)
			}
			want := expectPatched(t, patchSrc, ops)
			got := docJSON(t, out)
			if got != want {
				t.Fatalf("结果不等价：\n得到 %s\n期望 %s\n文本：\n%s", got, want, out)
			}
			if c.check != nil {
				c.check(t, out)
			}
		})
	}
}

func TestPatchResourceErrors(t *testing.T) {
	for _, ops := range []string{
		`[{"op":"remove","path":"/spec/nope"}]`,
		`[{"op":"set","path":"/spec/nope/x","value":1}]`,
		`[{"op":"add","path":"/spec/indexes/9","value":1}]`,
		`[{"op":"bogus","path":"/spec"}]`,
		`[{"op":"set","path":"","value":1}]`,
		`[{"op":"set","path":"/kind","value":"Role"}]`,
		`[{"op":"set","path":"/metadata/name","value":"x"}]`,
		`[{"op":"rename","path":"/spec/schema/properties/amount","value":"stage"}]`,
		`[{"op":"rename","path":"/spec/indexes/0","value":"x"}]`,
		`[{"op":"rename","path":"/spec/schema/properties/amount","value":1}]`,
	} {
		var o []PatchOp
		_ = json.Unmarshal([]byte(ops), &o)
		if _, err := PatchResource(patchSrc, o); err == nil {
			t.Errorf("%s 应报错", ops)
		}
	}
}

func mustHave(t *testing.T, out string, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if !strings.Contains(out, s) {
			t.Fatalf("缺少 %q：\n%s", s, out)
		}
	}
}

func docJSON(t *testing.T, src string) string {
	t.Helper()
	docs, ds := Parse([]byte(src))
	if ds.HasErrors() || len(docs) != 1 {
		t.Fatalf("解析失败：%v\n%s", ds, src)
	}
	var v any
	_ = json.Unmarshal(docs[0].JSON, &v)
	b, _ := json.Marshal(v)
	return string(b)
}

// expectPatched 用通用值实现同样的语义（测试中的参照实现）。
func expectPatched(t *testing.T, src string, ops []PatchOp) string {
	t.Helper()
	var v any
	_ = json.Unmarshal([]byte(docJSON(t, src)), &v)
	for _, op := range ops {
		var val any
		if len(op.Value) > 0 {
			_ = json.Unmarshal(op.Value, &val)
		}
		segs := strings.Split(op.Path[1:], "/")
		v = refApply(v, segs, op.Op, val)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func refApply(cur any, segs []string, op string, val any) any {
	seg := segs[0]
	last := len(segs) == 1
	switch c := cur.(type) {
	case map[string]any:
		if last {
			if op == "rename" {
				c[val.(string)] = c[seg]
				delete(c, seg)
				return c
			}
			if op == "remove" {
				delete(c, seg)
			} else {
				c[seg] = val
			}
			return c
		}
		c[seg] = refApply(c[seg], segs[1:], op, val)
		return c
	case []any:
		i := len(c)
		if seg != "-" {
			json.Unmarshal([]byte(seg), &i)
		}
		if last {
			switch op {
			case "remove":
				return append(c[:i:i], c[i+1:]...)
			case "add":
				out := append([]any{}, c[:i]...)
				out = append(out, val)
				return append(out, c[i:]...)
			default:
				if i == len(c) {
					return append(c, val)
				}
				c[i] = val
				return c
			}
		}
		c[i] = refApply(c[i], segs[1:], op, val)
		return c
	}
	return cur
}

// 随机操作：对正向用例库中每个资源的每个路径做 set / add / remove，结果必须与 JSON 语义一致，
// 且未触及的注释保留（ADR-511）。
func TestPatchResourceRandom(t *testing.T) {
	b, err := os.ReadFile("../../../cmd/zeokeel/testdata/dslcorpus/valid/kitchen.yaml")
	if err != nil {
		t.Fatal(err)
	}
	docs, ds := Parse(b)
	if ds.HasErrors() {
		t.Fatal(ds)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	values := []string{`"x"`, `1`, `true`, `null`, `[]`, `{}`, `{"a":[1,{"b":"c # d"}]}`, `["p","q"]`, `"yes"`, `"多行\n文本"`}
	n, fb0 := 0, patchFallbacks.Load()
	for _, d := range docs {
		var paths []string
		var walk func(v any, p string)
		walk = func(v any, p string) {
			if p != "" && !identityPaths[p] && !strings.HasPrefix(p, "/metadata/name") {
				paths = append(paths, p)
			}
			switch x := v.(type) {
			case map[string]any:
				for k, c := range x {
					walk(c, p+"/"+escapePtr(k))
				}
			case []any:
				for i, c := range x {
					walk(c, fmt.Sprintf("%s/%d", p, i))
				}
				walk(nil, p+"/-")
			}
		}
		walk(d.Value, "")
		for _, p := range paths {
			for _, op := range []string{"set", "add", "remove"} {
				if strings.HasSuffix(p, "/-") && op == "remove" {
					continue
				}
				o := PatchOp{Op: op, Path: p}
				if op != "remove" {
					o.Value = json.RawMessage(values[rng.IntN(len(values))])
				}
				if op == "add" && !isArrayIndex(d.Value, p) {
					continue
				}
				out, err := PatchResource(d.Source, []PatchOp{o})
				if err != nil {
					t.Fatalf("%s/%s %+v: %v", d.Kind(), d.Name(), o, err)
				}
				if got, want := docJSON(t, out), expectPatched(t, d.Source, []PatchOp{o}); got != want {
					t.Fatalf("%s/%s %s %s：\n得到 %s\n期望 %s\n%s", d.Kind(), d.Name(), op, p, got, want, out)
				}
				n++
			}
		}
	}
	fb := patchFallbacks.Load() - fb0
	t.Logf("%d 个操作，%d 个退回重写祖先", n, fb)
	if fb*20 > int64(n) {
		t.Fatalf("退回重写过多：%d / %d", fb, n)
	}
}

func isArrayIndex(v any, p string) bool {
	segs := splitPointer(p)
	_, ok := lookup(v, joinPointer(segs[:len(segs)-1])).([]any)
	return ok
}

// FuzzPatchResource：任意资源文本与操作不 panic；成功时结果与 JSON 语义一致。
func FuzzPatchResource(f *testing.F) {
	f.Add(patchSrc, "set", "/spec/schema/properties/amount/title", `"x"`)
	f.Add(patchSrc, "remove", "/spec/indexes/0", ``)
	f.Add(patchSrc, "add", "/spec/schema/required/0", `{"a":[1,2]}`)
	f.Add("a: {b: [1, 2], c: |\n  text\n}\n", "set", "/a/b/1", `[]`)
	f.Add("a:\n  - x: |\n      lit\n    y: 2 # c\n", "remove", "/a/0/x", ``)
	f.Fuzz(func(t *testing.T, src, op, path, val string) {
		if len(src) > 4096 || len(val) > 512 {
			return
		}
		o := PatchOp{Op: op, Path: path, Value: json.RawMessage(val)}
		out, err := PatchResource(src, []PatchOp{o})
		if err != nil {
			return
		}
		d, err := parseSingle(src)
		if err != nil {
			t.Fatalf("原文无法解析却成功：%v", err)
		}
		root, _ := decodeOrdered(d.JSON)
		var v any
		if op != "remove" {
			v, _ = decodeOrdered(o.Value)
		}
		want, err := applyOrdered(root, splitPointer(path), op, v)
		if err != nil {
			t.Fatalf("期望值计算失败却成功：%v", err)
		}
		d2, err := parseSingle(out)
		if err != nil || canonicalJSON(d2.JSON) != canonicalJSON(encodeOrdered(want)) {
			t.Fatalf("结果不一致：%v\n%s", err, out)
		}
	})
}
