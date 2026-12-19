package data

import (
	"encoding/json"
	"testing"
)

// schemaValue 按属性 Schema 生成的值必须通过该 Schema（ADR-468）：覆盖数值边界、倍数、字符串长度、数组与嵌套对象。
func TestSchemaValueSatisfiesSchema(t *testing.T) {
	cases := []string{
		`{"type":"integer","exclusiveMinimum":10,"multipleOf":3}`,
		`{"type":"integer","maximum":-5,"multipleOf":4}`,
		`{"type":"number","exclusiveMinimum":0,"exclusiveMaximum":0.5}`,
		`{"type":"number","minimum":2000,"maximum":2100}`,
		`{"type":"number","multipleOf":0.1,"minimum":0.25}`,
		`{"type":"string","minLength":3,"maxLength":3}`,
		`{"type":"string","maxLength":0}`,
		`{"type":"string","format":"email","maxLength":8}`,
		`{"type":"string","format":"date"}`,
		`{"type":"string","enum":["x","y"]}`,
		`{"type":["string","null"],"minLength":4}`,
		`{"type":"array","minItems":3,"uniqueItems":true,"items":{"type":"string","maxLength":1}}`,
		`{"type":"array","minItems":2,"uniqueItems":true,"items":{"type":"integer","minimum":1,"maximum":5}}`,
		`{"type":"array","maxItems":0}`,
		`{"type":"object","required":["a","b"],"properties":{"a":{"type":"boolean"},"b":{"type":"array","minItems":1,"items":{"type":"string","format":"uuid"}}}}`,
	}
	for _, c := range cases {
		var p obj
		if err := json.Unmarshal([]byte(c), &p); err != nil {
			t.Fatal(err)
		}
		v, ok := schemaValue(p)
		if !ok || !propValid(p, v) {
			t.Errorf("%s：生成 %v（ok=%v）不满足 Schema", c, v, ok)
		}
	}
}
