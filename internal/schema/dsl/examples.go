package dsl

import (
	"fmt"
	"regexp"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/internal/jsonfmt"
)

// checkPatternExamples 检查对象中带 pattern 的字段能否得到通过 inputSchema 的能力示例（第 10.1.1 节，第 5.16 节第 5 步）：
//   - 字段给出 examples 时，第一个示例必须满足 pattern 与 minLength / maxLength（平台直接用它作能力示例）；
//   - 没有 examples 时，create 必填字段、流转 requiredFields 中的字段、流转参数的必填项由平台按 pattern 生成示例，
//     生成失败即报错，提示作者提供 examples；可选字段在示例中省略，不检查；
//   - 数组没有 examples 时，对 items 执行同一检查（示例元素按 items 生成）。
func (v *validator) checkPatternExamples(o *Object) {
	d := v.doc(o)
	need := map[string]bool{}
	for _, n := range o.Spec.Schema.Required {
		if f := o.Field(n); f != nil && inCreate(o, n, f) {
			need[n] = true
		}
	}
	if sm := o.Spec.StateMachine; sm != nil {
		for _, t := range sm.Transitions {
			for _, n := range t.RequiredFields {
				need[n] = true
			}
		}
	}
	for _, p := range o.Spec.Schema.Properties {
		v.checkSchemaExample(d, "/spec/schema/properties/"+escapePtr(p.Name), p.Schema, need[p.Name])
	}
	if sm := o.Spec.StateMachine; sm != nil {
		for i, t := range sm.Transitions {
			if t.Input == nil {
				continue
			}
			req := boolSet(t.Input.Required...)
			for _, p := range t.Input.Properties {
				v.checkSchemaExample(d, fmt.Sprintf("/spec/stateMachine/transitions/%d/input/properties/%s", i, escapePtr(p.Name)), p.Schema, req[p.Name])
			}
		}
	}
}

func (v *validator) checkSchemaExample(d *Document, ptr string, s *Schema, needed bool) {
	if s != nil && s.Type == "array" && s.Items != nil && len(s.Examples) == 0 {
		// 数组没有 examples 时，示例的元素按 items 生成（items 的 examples 优先，否则按其 pattern）
		v.checkSchemaExample(d, ptr+"/items", s.Items, needed)
		return
	}
	if s == nil || s.Pattern == "" {
		return
	}
	re, err := regexp.Compile(s.Pattern)
	if err != nil {
		return // 第 3 步已报错
	}
	minLen, maxLen := 0, 0
	if s.MinLength != nil {
		minLen = *s.MinLength
	}
	if s.MaxLength != nil {
		maxLen = *s.MaxLength
	}
	if len(s.Examples) > 0 {
		str, ok := s.Examples[0].(string)
		n := utf8.RuneCountInString(str)
		if !ok || !re.MatchString(str) || n < minLen || (maxLen > 0 && n > maxLen) {
			v.errorf(CodeSemantic, d, ptr+"/examples/0", "示例 %v 不满足字段的 pattern %q 或长度约束（第一个示例用作能力示例）", s.Examples[0], s.Pattern)
		}
		return
	}
	if !needed {
		return
	}
	if _, ok := jsonfmt.PatternExample(s.Pattern, minLen, maxLen); !ok {
		v.errorf(CodeSemantic, d, ptr+"/pattern", "无法按 pattern %q 自动生成能力示例，请在该字段中提供符合 pattern 的 examples", s.Pattern)
	}
}

// checkActionPatternExamples 对 Action 输入执行同一检查（能力示例只含必填参数，第 5.9.1 节）。
func (v *validator) checkActionPatternExamples(ac *Action) {
	in := ac.Spec.Input
	if in == nil {
		return
	}
	d := v.doc(ac)
	req := boolSet(in.Required...)
	for _, p := range in.Properties {
		v.checkSchemaExample(d, "/spec/input/properties/"+escapePtr(p.Name), p.Schema, req[p.Name])
	}
}
