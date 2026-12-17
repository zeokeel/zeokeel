package registry

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func fieldErrs(t *testing.T, err *contract.Error) map[string]string {
	t.Helper()
	if err == nil || err.Code != contract.CodeInvalidInput {
		t.Fatalf("应当为 invalid_input: %v", err)
	}
	m := map[string]string{}
	for _, f := range err.FieldErrors {
		if f.Message == "" {
			t.Errorf("字段 %s 缺少消息", f.Field)
		}
		m[f.Field] = f.Reason
	}
	return m
}

func TestPrepareArgsCanonicalAndHash(t *testing.T) {
	c := mustBuild(t, mutationSpec("crm", "crm.opp.create", contract.VerbCreate))
	a, err := prepareArgs(c, nil, json.RawMessage(`{ "name":"甲", "amount":"1.50", "idempotency_key":"k1" }`))
	if err != nil {
		t.Fatal(err)
	}
	if string(a.Args) != `{"amount":"1.50","name":"甲"}` {
		t.Fatalf("归一化参数（去掉 idempotency_key、键排序）: %s", a.Args)
	}
	if a.Key != "k1" || len(a.Hash) != 64 {
		t.Fatalf("key=%q hash=%q", a.Key, a.Hash)
	}
	b, err := prepareArgs(c, nil, json.RawMessage(`{"amount":"1.50","name":"甲"}`))
	if err != nil {
		t.Fatal(err)
	}
	if b.Hash != a.Hash || b.Key != "" {
		t.Fatal("哈希不随键顺序、空白、幂等键变化")
	}
	if string(a.Frozen) != `{"amount":"1.50","idempotency_key":"k1","name":"甲"}` {
		t.Fatalf("冻结参数保留幂等键: %s", a.Frozen)
	}
	if string(b.Frozen) != string(b.Args) {
		t.Fatal("无幂等键时冻结参数等于归一化参数")
	}
}

func TestPrepareArgsPreservesNumbers(t *testing.T) {
	s := querySpec("crm", "crm.opp.query")
	s.Input = json.RawMessage(`{"type":"object"}`)
	c := mustBuild(t, s)
	a, err := prepareArgs(c, nil, json.RawMessage(`{"n":12345678901234567,"f":1.10}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(a.Args) != `{"f":1.10,"n":12345678901234567}` {
		t.Fatalf("数字精度丢失: %s", a.Args)
	}
}

func TestPrepareArgsEmptyMeansObject(t *testing.T) {
	c := mustBuild(t, querySpec("crm", "crm.opp.query"))
	for _, raw := range []string{"", "null", "  "} {
		a, err := prepareArgs(c, nil, json.RawMessage(raw))
		if err != nil || string(a.Args) != `{}` {
			t.Fatalf("%q: %s %v", raw, a.Args, err)
		}
	}
}

func TestPrepareArgsRejectsNonObject(t *testing.T) {
	c := mustBuild(t, querySpec("crm", "crm.opp.query"))
	for _, raw := range []string{`[]`, `"x"`, `{`, `1`, `{"a":1} x`} {
		if _, err := prepareArgs(c, nil, json.RawMessage(raw)); err == nil || err.Code != contract.CodeInvalidInput {
			t.Errorf("%q: %v", raw, err)
		}
	}
}

func TestPrepareArgsListsAllErrors(t *testing.T) {
	c := mustBuild(t, mutationSpec("crm", "crm.opp.create", contract.VerbCreate))
	_, err := prepareArgs(c, nil, json.RawMessage(`{"amount":"abc","extra":1,"idempotency_key":5}`))
	m := fieldErrs(t, err)
	want := map[string]string{
		"name":            "FieldValueRequired",
		"amount":          "FieldValueInvalid",
		"extra":           "FieldValueForbidden",
		"idempotency_key": "FieldValueInvalid",
	}
	for f, r := range want {
		if m[f] != r {
			t.Errorf("字段 %s: got %q want %q（全部：%v）", f, m[f], r, m)
		}
	}
}

func TestPrepareArgsNestedFieldPathAndKinds(t *testing.T) {
	s := querySpec("crm", "crm.opp.query")
	s.Input = json.RawMessage(`{"type":"object","properties":{
		"items":{"type":"array","uniqueItems":true,"items":{"type":"object","properties":{"n":{"type":"string","maxLength":2}}}},
		"mode":{"enum":["a","b"]},"c":{"const":1},"d":{"type":"string","format":"date"},
		"m":{"type":"integer","minimum":3},"s":{"type":"string","minLength":2},"never":false}}`)
	s.Examples = []contract.Example{{Title: "空", Input: json.RawMessage(`{}`)}}
	c := mustBuild(t, s)
	_, err := prepareArgs(c, nil, json.RawMessage(`{"items":[{"n":"abc"},{"n":"abc"}],"mode":"z","c":2,"d":"2026-13-01","m":1,"s":"x","never":1}`))
	m := fieldErrs(t, err)
	for f, r := range map[string]string{
		"items.0.n": "FieldValueInvalid", "items": "FieldValueDuplicate", "mode": "FieldValueInvalid", "c": "FieldValueInvalid",
		"d": "FieldValueInvalid", "m": "FieldValueInvalid", "s": "FieldValueInvalid", "never": "FieldValueForbidden",
	} {
		if m[f] != r {
			t.Errorf("字段 %s: got %q want %q（全部：%v）", f, m[f], r, m)
		}
	}
}

func TestPrepareArgsTypeError(t *testing.T) {
	c := mustBuild(t, querySpec("crm", "crm.opp.query"))
	_, err := prepareArgs(c, nil, json.RawMessage(`{"limit":"x"}`))
	if fieldErrs(t, err)["limit"] != "FieldValueInvalid" {
		t.Fatal(err.FieldErrors)
	}
}

func TestPrepareArgsAliases(t *testing.T) {
	c := mustBuild(t, mutationSpec("crm", "crm.opp.create", contract.VerbCreate))
	aliases := map[string]string{"title": "name"}
	a, err := prepareArgs(c, aliases, json.RawMessage(`{"title":"甲"}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(a.Args) != `{"name":"甲"}` {
		t.Fatalf("别名归一化: %s", a.Args)
	}
	_, err = prepareArgs(c, aliases, json.RawMessage(`{"title":"甲","name":"乙"}`))
	if m := fieldErrs(t, err); m["title"] == "" {
		t.Fatalf("新旧名同时出现: %v", m)
	}
}

func TestPrepareArgsStripsKeyFromNonIdempotent(t *testing.T) {
	s := querySpec("crm", "crm.opp.query")
	s.Input = json.RawMessage(`{"type":"object"}`)
	c := mustBuild(t, s)
	a, err := prepareArgs(c, nil, json.RawMessage(`{"idempotency_key":"k","x":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if a.Key != "" || string(a.Args) != `{"x":1}` {
		t.Fatalf("query 不接受幂等键: key=%q args=%s", a.Key, a.Args)
	}
}

func TestFieldErrorsSorted(t *testing.T) {
	c := mustBuild(t, mutationSpec("crm", "crm.opp.create", contract.VerbCreate))
	_, err := prepareArgs(c, nil, json.RawMessage(`{"z":1,"a":1}`))
	var fields []string
	for _, f := range err.FieldErrors {
		fields = append(fields, f.Field)
	}
	if !slices.IsSorted(fields) {
		t.Fatalf("字段错误按字段排序，结果稳定: %v", fields)
	}
}

func TestCapabilityNormalizeArgs(t *testing.T) {
	c := mustBuild(t, mutationSpec("crm", "crm.opp.create", contract.VerbCreate))
	a, err := c.NormalizeArgs(json.RawMessage(`{"name":"x","idempotency_key":"k"}`))
	if err != nil || string(a.Args) != `{"name":"x"}` || a.Key != "k" {
		t.Fatalf("%+v %v", a, err)
	}
	if _, err := c.NormalizeArgs(json.RawMessage(`{}`)); err == nil {
		t.Fatal("缺少必填")
	} else if _, ok := err.(*contract.Error); !ok {
		t.Fatal("返回 *contract.Error")
	}
}
