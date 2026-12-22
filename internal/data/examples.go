package data

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/jsonfmt"
)

// 按属性 Schema 生成能力示例（第 10.1.1 节，ADR-468）：示例必须通过 inputSchema，否则该能力无法注册。
// 生成器只覆盖平台生成的 inputSchema 中出现的关键字（type、enum / const / oneOf、format、pattern、
// minLength / maxLength、minimum / maximum / exclusive*、multipleOf、minItems / maxItems / uniqueItems、
// properties / required）；生成后一律用 Schema 自检（propValid），不合格时由调用方换下一个候选。

// maxExampleDepth 是嵌套对象 / 数组示例的最大深度。
const maxExampleDepth = 4

// maxExampleLen、maxExampleItems 是生成示例的字符串长度与数组元素数上限：下限超过它们的 Schema 不生成示例，
// 不按声明分配内存（检查器拒绝这样的字段，已发布的旧版本里可能还有，ADR-508）。
const (
	maxExampleLen   = 4096
	maxExampleItems = 100
)

// schemaValue 按属性 Schema p 确定地生成一个示例值；无法生成时 ok = false。
func schemaValue(p obj) (any, bool) { return schemaValueN(p, 0, 0) }

// schemaValueN 生成第 i 个候选值（数组的 uniqueItems 需要互不相同的元素）。
func schemaValueN(p obj, i, depth int) (any, bool) {
	if depth > maxExampleDepth {
		return nil, false
	}
	if n, ok := intKey(p, "minLength"); ok && n > maxExampleLen {
		return nil, false
	}
	if n, ok := intKey(p, "minItems"); ok && n > maxExampleItems {
		return nil, false
	}
	if ex, _ := p["examples"].([]any); len(ex) > 0 && i < len(ex) {
		return ex[i], true
	}
	if c, has := p["const"]; has {
		return c, i == 0
	}
	if en, _ := p["enum"].([]any); len(en) > 0 {
		if i < len(en) {
			return en[i], true
		}
		return nil, false
	}
	if one, _ := p["oneOf"].([]any); len(one) > 0 {
		var consts []any
		for _, o := range one {
			if m, _ := o.(map[string]any); m != nil {
				if c, has := m["const"]; has {
					consts = append(consts, c)
				}
			}
		}
		if len(consts) > 0 {
			if i < len(consts) {
				return consts[i], true
			}
			return nil, false
		}
	}
	switch schemaType(p) {
	case "string":
		return stringValue(p, i)
	case "integer":
		return numberValue(p, i, true)
	case "number":
		return numberValue(p, i, false)
	case "boolean":
		return i == 0, i < 2
	case "array":
		return arrayValue(p, i, depth)
	case "object":
		return objectValue(p, i, depth)
	case "null":
		return nil, i == 0
	}
	if _, has := p["properties"]; has {
		return objectValue(p, i, depth)
	}
	return stringValue(p, i)
}

// schemaType 返回 p 的 type（数组形式时取第一个非 null 的类型）。
func schemaType(p obj) string {
	switch t := p["type"].(type) {
	case string:
		return t
	case []any:
		for _, x := range t {
			if s, _ := x.(string); s != "" && s != "null" {
				return s
			}
		}
		if len(t) > 0 {
			return "null"
		}
	}
	return ""
}

func intKey(p obj, k string) (int, bool) {
	switch v := p[k].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	case json.Number:
		n, err := v.Int64()
		return int(n), err == nil
	}
	return 0, false
}

func floatKey(p obj, k string) (float64, bool) {
	switch v := p[k].(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	}
	return 0, false
}

// stringValue 生成字符串：format 给固定值，pattern 按 pattern 生成，否则 "示例" 补齐到 minLength、截断到 maxLength。
func stringValue(p obj, i int) (any, bool) {
	minLen, _ := intKey(p, "minLength")
	maxLen, hasMax := intKey(p, "maxLength")
	if pat, _ := p["pattern"].(string); pat != "" {
		if i > 0 {
			return nil, false
		}
		return jsonfmt.PatternExample(pat, minLen, maxLen)
	}
	var s string
	switch p["format"] {
	case "date":
		s = fmt.Sprintf("2026-12-%02d", 10+i%18)
	case "date-time":
		s = fmt.Sprintf("2026-12-%02dT08:00:00Z", 10+i%18)
	case "time":
		s = fmt.Sprintf("08:%02d:00", i%60)
	case "email":
		s = "a@example.com"
		if i > 0 {
			s = fmt.Sprintf("a%d@example.com", i)
		}
		if hasMax && utf8.RuneCountInString(s) > maxLen {
			s = fmt.Sprintf("a%d@b.cn", i)
		}
		return s, true
	case "uri":
		s = "https://example.com"
		if i > 0 {
			s = fmt.Sprintf("https://example.com/%d", i)
		}
		return s, true
	case "uuid":
		return indexedUUID(i), true
	default:
		s = "示例"
		if i > 0 {
			s = fmt.Sprintf("示例%d", i)
		}
		if n := utf8.RuneCountInString(s); n < minLen {
			s += strings.Repeat("示", minLen-n)
		}
		if hasMax && utf8.RuneCountInString(s) > maxLen {
			r := []rune(s)
			if i > 0 {
				// 截断后仍保持各候选互不相同：取序号末位
				r = []rune(fmt.Sprint(i % 10))
			}
			if len(r) > maxLen {
				r = r[:maxLen]
			}
			s = string(r)
		}
	}
	return s, true
}

// indexedUUID 返回第 i 个示例 UUID（i = 0 时为 exampleUUID）。
func indexedUUID(i int) string {
	if i == 0 {
		return exampleUUID
	}
	return fmt.Sprintf("0193e6a0-0000-7000-8000-%012x", i+1)
}

// numberValue 生成数值：从 1（第 i 个候选加 i 个步长）开始，放进最小 / 最大值范围并取 multipleOf 的倍数。
func numberValue(p obj, i int, integer bool) (any, bool) {
	step, mult := floatKey(p, "multipleOf")
	if !mult || step <= 0 {
		step, mult = 1, false
	}
	lo, hasLo := floatKey(p, "minimum")
	exLo := false
	if el, ok := floatKey(p, "exclusiveMinimum"); ok && (!hasLo || el >= lo) {
		lo, hasLo, exLo = el, true, true
	}
	hi, hasHi := floatKey(p, "maximum")
	exHi := false
	if eh, ok := floatKey(p, "exclusiveMaximum"); ok && (!hasHi || eh <= hi) {
		hi, hasHi, exHi = eh, true, true
	}
	up := func(x float64) float64 { // 不小于 x 的最小合法值（倍数、整数）
		if mult {
			x = math.Ceil(x/step-1e-9) * step
		}
		if integer {
			x = math.Ceil(x - 1e-9)
		}
		return x
	}
	down := func(x float64) float64 {
		if mult {
			x = math.Floor(x/step+1e-9) * step
		}
		if integer {
			x = math.Floor(x + 1e-9)
		}
		return x
	}
	x := up(float64(1+i) * step)
	if hasLo && (x < lo || exLo && x <= lo) {
		x = up(lo + float64(i)*step)
		if exLo && x <= lo {
			if mult || integer {
				x = up(x + step)
			} else if hasHi {
				x = lo + (hi-lo)/2
			} else {
				x = lo + 1
			}
		}
	}
	if hasHi && (x > hi || exHi && x >= hi) {
		x = down(hi)
		if exHi && x >= hi {
			switch {
			case mult || integer:
				x = down(x - step)
			case hasLo:
				x = lo + (hi-lo)/2
			default:
				x = hi - 1
			}
		}
	}
	if integer {
		return int(x), true
	}
	return math.Round(x*1e9) / 1e9, true // 去掉浮点误差（例如 0.30000000000000004）
}

// arrayValue 生成数组：元素数取 max(minItems, 1)，不超过 maxItems；元素依次取 items 的第 0、1、… 个候选（互不相同）。
func arrayValue(p obj, i, depth int) (any, bool) {
	if i > 0 {
		return nil, false
	}
	n := 1
	if m, ok := intKey(p, "minItems"); ok && m > n {
		n = m
	}
	if m, ok := intKey(p, "maxItems"); ok && m < n {
		n = m
	}
	items, _ := p["items"].(map[string]any)
	out := make([]any, 0, n)
	for k := range n {
		v, ok := schemaValueN(items, k, depth+1)
		if !ok {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

// objectValue 生成对象：只含 required 中的属性。
func objectValue(p obj, i, depth int) (any, bool) {
	if i > 0 {
		return nil, false
	}
	out := map[string]any{}
	props, _ := p["properties"].(map[string]any)
	req, _ := p["required"].([]any)
	for _, r := range req {
		name, _ := r.(string)
		sub, _ := props[name].(map[string]any)
		v, ok := schemaValueN(sub, 0, depth+1)
		if !ok {
			return nil, false
		}
		out[name] = v
	}
	if m, ok := intKey(p, "minProperties"); ok && len(out) < m {
		return nil, false
	}
	return out, true
}

// propValid 报告 v 是否通过属性 Schema p；p 为空时视为通过，p 本身无法编译时也视为通过（交给能力注册报告）。
func propValid(p obj, v any) bool {
	if len(p) == 0 {
		return true
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return true
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return true
	}
	c := jsonfmt.NewCompiler()
	const url = "urn:zeokeel:example-prop"
	if c.AddResource(url, doc) != nil {
		return true
	}
	sch, err := c.Compile(url)
	if err != nil {
		return true
	}
	b, err := json.Marshal(v)
	if err != nil {
		return false
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return false
	}
	return sch.Validate(inst) == nil
}

// firstValid 返回候选中第一个通过 p 的值。
func firstValid(p obj, cands ...func() (any, bool)) (any, bool) {
	for _, c := range cands {
		if v, ok := c(); ok && propValid(p, v) {
			return v, true
		}
	}
	return nil, false
}
