package dsl

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/adhocore/gronx"
	"github.com/open-workflow-specification/sdk-go/v4/model"
	"github.com/open-workflow-specification/sdk-go/v4/parser"
)

// strictExprRe 匹配 strict 模式的运行时表达式 "${ … }"（第 5.7 节第 1 条），与执行器的识别方式相同。
var strictExprRe = regexp.MustCompile(`(?s)^\$\{(.*)\}$`)

// workflowExpr 返回字符串中的 CEL 源码；不是 "${ … }" 时 ok 为 false。
func workflowExpr(s string) (src string, ok bool) {
	m := strictExprRe.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	return strings.TrimSpace(m[1]), true
}

// withJQPlaceholders 返回把每个 "${ … }" 换成 jq 合法占位符的副本：SDK 按 jq 校验运行时表达式，
// 而平台的表达式是 CEL（由第 6 步检查），做法与执行器编译流程时相同。
func withJQPlaceholders(v any) any {
	switch x := v.(type) {
	case string:
		if _, ok := workflowExpr(x); ok {
			return "${ .__cel }"
		}
		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, c := range x {
			out[k] = withJQPlaceholders(c)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, c := range x {
			out[i] = withJQPlaceholders(c)
		}
		return out
	}
	return v
}

// taskLists 是 SDK 模型中元素为任务（{名称: 定义}）的列表字段。
var taskLists = boolSet("Do", "Try", "Branches")

// sdkFieldErrRe 匹配 go-playground/validator 的单条错误。
var sdkFieldErrRe = regexp.MustCompile(`Key: '([^']*)' Error:Field validation for '([^']*)' failed on the '([^']*)' tag`)

var sdkTokenRe = regexp.MustCompile(`^([A-Za-z0-9_]+)(?:\[(\d+)\])?$`)

// sdkPointer 把 SDK 校验错误的命名空间（如 Workflow.Do[0].Task.Raise.Error.Definition.Status）
// 沿原始文档解析为 JSON Pointer，解析不下去时停在最深的已知位置。
func sdkPointer(spec map[string]any, ns string) string {
	ptr, cur := "/spec", any(spec)
	tokens := strings.Split(ns, ".")
	for _, tok := range tokens[1:] {
		m := sdkTokenRe.FindStringSubmatch(tok)
		obj, ok := cur.(map[string]any)
		if m == nil || !ok {
			break
		}
		key := strings.ToLower(m[1][:1]) + m[1][1:]
		next, found := obj[key]
		if !found {
			// 包装层（TaskItem.Task、具体任务类型名 RaiseTask、CallMCP 等）在文档中没有对应的键
			if strings.HasSuffix(m[1], "Task") || strings.HasPrefix(m[1], "Call") {
				continue
			}
			break
		}
		ptr, cur = ptr+"/"+escapePtr(key), next
		if m[2] == "" {
			continue
		}
		list, ok := cur.([]any)
		i, _ := strconv.Atoi(m[2])
		if !ok || i >= len(list) {
			break
		}
		ptr, cur = ptr+"/"+m[2], list[i]
		if item, ok := cur.(map[string]any); ok && taskLists[m[1]] && len(item) == 1 {
			for name, def := range item {
				ptr, cur = ptr+"/"+escapePtr(name), def
			}
		}
	}
	return ptr
}

// checkWorkflowSDK 用官方 Go SDK v4.1.0 解析并校验整份文档（第 5.16 节第 3 步）。
// 结构校验错误按命名空间定位；解析错误定位到最内层解析失败的任务，其次是出错的顶层键。
// skip 为 true 的位置已由平台规则报告，不再重复。
func (v *validator) checkWorkflowSDK(d *Document, spec map[string]any, skip func(ptr string) bool) {
	err := sdkMemo.get(v.cache, srcKey(d), func() error {
		b, err := json.Marshal(withJQPlaceholders(spec).(map[string]any))
		if err != nil {
			return nil
		}
		_, err = parser.FromJSONSource(b)
		return err
	})
	if err == nil {
		return
	}
	seen := map[string]bool{}
	report := func(ptr, msg string) {
		if skip(ptr) || seen[ptr+"\x00"+msg] {
			return
		}
		seen[ptr+"\x00"+msg] = true
		v.errorf(CodeEmbedded, d, ptr, "Open Workflow 校验失败：%s", sortBracketLists(msg))
	}
	if fes := sdkFieldErrRe.FindAllStringSubmatch(err.Error(), -1); fes != nil {
		for _, fe := range fes {
			field := fe[2]
			if i := strings.LastIndex(field, "."); i >= 0 {
				field = field[i+1:]
			}
			field = strings.ToLower(field[:1]) + field[1:]
			msg := fmt.Sprintf("%s 不满足约束 %s", field, fe[3])
			if fe[3] == "required" {
				msg = "缺少 " + field
			}
			report(sdkPointer(spec, fe[1]), msg)
		}
		return
	}
	// 解析错误：逐个任务解析，取最内层失败的任务
	doc := withJQPlaceholders(spec).(map[string]any)
	var failed []string
	msgs := map[string]string{}
	walkTaskDefs(doc["do"], "/spec/do", func(ptr, name string, def any) {
		b, err := json.Marshal([]any{map[string]any{name: def}})
		if err != nil {
			return
		}
		var tl model.TaskList
		if err := json.Unmarshal(b, &tl); err != nil {
			failed = append(failed, ptr)
			msgs[ptr] = err.Error()
		}
	})
	n := 0
	for _, p := range failed {
		inner := false
		for _, q := range failed {
			if strings.HasPrefix(q, p+"/") {
				inner = true
				break
			}
		}
		if !inner {
			report(p, msgs[p])
			n++
		}
	}
	if n > 0 {
		return
	}
	keys := make([]string, 0, len(doc))
	for k := range doc {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k == "do" {
			continue
		}
		b, err := json.Marshal(map[string]any{k: doc[k]})
		if err != nil {
			continue
		}
		var w model.Workflow
		if err := json.Unmarshal(b, &w); err != nil {
			report("/spec/"+escapePtr(k), err.Error())
			n++
		}
	}
	if n == 0 {
		report("/spec", err.Error())
	}
}

// eventFilterRegexRe 是 CloudEvents 上下文属性值中表示正则匹配的元字符（第 11.3 节只支持相等匹配；
// 平台事件的 type、source、subject 等都不含这些字符）。
var eventFilterRegexRe = regexp.MustCompile(`[\^$*+?()\[\]{}|\\]`)

// checkEventFilters 检查 schedule.on 与 listen.to 的事件过滤（第 5.7 节第 5 条、第 11.3 节）：
// 不支持运行时表达式匹配与正则匹配。correlate 由 checkWorkflow 统一检查。
func (v *validator) checkEventFilters(d *Document, spec map[string]any) {
	var strategies []struct {
		ptr string
		s   any
	}
	if s, ok := spec["schedule"].(map[string]any); ok {
		if on, ok := s["on"]; ok {
			strategies = append(strategies, struct {
				ptr string
				s   any
			}{"/spec/schedule/on", on})
		}
	}
	walkTasks(spec["do"], "/spec/do", func(ptr string, task map[string]any) {
		if l, ok := task["listen"].(map[string]any); ok {
			if to, ok := l["to"]; ok {
				strategies = append(strategies, struct {
					ptr string
					s   any
				}{ptr + "/listen/to", to})
			}
		}
	})
	filter := func(ptr string, f any) {
		fm, _ := f.(map[string]any)
		with, ok := fm["with"].(map[string]any)
		if !ok {
			return
		}
		wp := ptr + "/with"
		walkStrings(with, wp, func(p, s string) {
			if _, ok := workflowExpr(s); ok {
				v.errorf(CodeEmbedded, d, p, "事件过滤只支持相等 / 子集匹配，不支持运行时表达式匹配（第 11.3 节）")
			}
		})
		for k, val := range with {
			s, ok := val.(string)
			if k == "data" || !ok {
				continue
			}
			if _, isExpr := workflowExpr(s); !isExpr && eventFilterRegexRe.MatchString(s) {
				v.errorf(CodeEmbedded, d, wp+"/"+escapePtr(k), "事件过滤只支持相等匹配，不支持正则匹配（%q 含正则元字符，第 11.3 节）", s)
			}
		}
	}
	for _, st := range strategies {
		m, _ := st.s.(map[string]any)
		for _, k := range []string{"all", "until"} {
			if _, ok := m[k]; ok {
				v.errorf(CodeUnsupported, d, st.ptr+"/"+k, "事件消费策略 %s 尚未支持（只支持 one 与 any，第 5.7.1 节）", k)
			}
		}
		one, hasOne := m["one"]
		if hasOne {
			filter(st.ptr+"/one", one)
		}
		if anyList, _ := m["any"].([]any); !hasOne && len(anyList) == 0 {
			if _, hasAll := m["all"]; !hasAll {
				v.errorf(CodeEmbedded, d, st.ptr, "缺少事件过滤器：给出 one（一个过滤器）或 any（过滤器列表，任一匹配即触发），例如 one: {with: {type: <事件类型>}}（第 11.3 节）")
			}
		}
		for _, k := range []string{"any", "all"} {
			list, _ := m[k].([]any)
			for i, f := range list {
				filter(fmt.Sprintf("%s/%s/%d", st.ptr, k, i), f)
			}
		}
	}
}

// MaxWorkflowTasks 是单个流程文档的任务数上限（含嵌套任务，第 11.4.3 节）。
const MaxWorkflowTasks = 200

// eventTriggered 报告流程是否由事件触发（schedule.on）；否则表达式中不存在 event（第 5.7 节第 2 条）。
func eventTriggered(spec map[string]any) bool {
	s, _ := spec["schedule"].(map[string]any)
	_, ok := s["on"]
	return ok
}

// reservedTaskVars 是 task 的保留成员，for.each / for.at / catch.as 不能使用（第 11.4.2 节）。
var reservedTaskVars = boolSet("name", "reference", "input", "output")

// checkWorkflowConventions 检查触发方式、cron、task 变量保留名与 strict 模式下必须是表达式的位置
// （第 5.7 节、第 5.7.1 节、第 11.4.2 节、第 11.6 节）。
func (v *validator) checkWorkflowConventions(d *Document, spec map[string]any) {
	if s, ok := spec["schedule"].(map[string]any); ok {
		for _, k := range []string{"every", "after"} {
			if _, ok := s[k]; ok {
				v.errorf(CodeEmbedded, d, "/spec/schedule/"+k, "schedule 只支持 on 与 cron（第 5.7.1 节）")
			}
		}
		if c, ok := s["cron"].(string); ok && (len(strings.Fields(c)) != 5 || !gronx.New().IsValid(c)) {
			v.errorf(CodeEmbedded, d, "/spec/schedule/cron", "cron %q 必须是恰好 5 个字段的合法表达式（第 11.6 节）", c)
		}
	}
	mustExpr := func(ptr string, val any) {
		if s, ok := val.(string); ok {
			if _, isExpr := workflowExpr(s); !isExpr {
				v.errorf(CodeEmbedded, d, ptr, "运行时表达式必须写成 ${ … }（evaluate.mode 只支持 strict，第 5.7 节）")
			}
		}
	}
	reserved := func(ptr string, val any) {
		if s, ok := val.(string); ok && reservedTaskVars[s] {
			v.errorf(CodeEmbedded, d, ptr, "%q 是 task 的保留名，不能用作循环或捕获变量名（第 11.4.2 节）", s)
		}
	}
	n := 0
	walkTaskDefs(spec["do"], "/spec/do", func(string, string, any) { n++ })
	if n > MaxWorkflowTasks {
		v.errorf(CodeEmbedded, d, "/spec/do", "任务数 %d 超过上限 %d（第 11.4.3 节）", n, MaxWorkflowTasks)
	}
	walkTasks(spec["do"], "/spec/do", func(ptr string, task map[string]any) {
		if _, ok := task["for"]; ok {
			if _, ok := task["while"]; ok {
				v.errorf(CodeUnsupported, d, ptr+"/while", "for.while 尚未支持（第 5.7.1 节）")
			}
		}
		mustExpr(ptr+"/if", task["if"])
		for _, k := range []string{"input", "output", "export"} {
			if m, ok := task[k].(map[string]any); ok {
				key := "as"
				if k == "input" {
					key = "from"
				}
				mustExpr(ptr+"/"+k+"/"+key, m[key])
			}
		}
		if f, ok := task["for"].(map[string]any); ok {
			mustExpr(ptr+"/for/in", f["in"])
			reserved(ptr+"/for/each", f["each"])
			reserved(ptr+"/for/at", f["at"])
		}
		if c, ok := task["catch"].(map[string]any); ok {
			reserved(ptr+"/catch/as", c["as"])
			mustExpr(ptr+"/catch/when", c["when"])
			mustExpr(ptr+"/catch/exceptWhen", c["exceptWhen"])
		}
		walkTaskDefs(task["switch"], ptr+"/switch", func(cp, _ string, def any) {
			if c, ok := def.(map[string]any); ok {
				mustExpr(cp+"/when", c["when"])
			}
		})
	})
}

// workflowBoolExprs 返回结果必须为 bool 的表达式位置：任务的 if、switch 分支与 catch 的 when / exceptWhen。
func workflowBoolExprs(spec map[string]any) map[string]bool {
	out := map[string]bool{}
	walkTasks(spec["do"], "/spec/do", func(ptr string, task map[string]any) {
		out[ptr+"/if"] = true
		out[ptr+"/catch/when"] = true
		out[ptr+"/catch/exceptWhen"] = true
		walkTaskDefs(task["switch"], ptr+"/switch", func(cp, _ string, _ any) {
			out[cp+"/when"] = true
		})
	})
	return out
}

// workflowVars 是流程表达式的变量（第 5.7 节第 2 条、第 5.15.1 节、第 11.4.2 节）。
var workflowVars = []string{"input", "context", "output", "workflow", "task", "runtime", "event", "user", "now"}

// walkTaskDefs 遍历 Open Workflow 任务列表（do、for.do、try、catch.do、fork.branches，以及 switch 的分支），
// 回调得到每一项的位置、名称与定义。
func walkTaskDefs(list any, ptr string, fn func(ptr, name string, def any)) {
	items, _ := list.([]any)
	for i, it := range items {
		m, _ := it.(map[string]any)
		for name, def := range m {
			tp := fmt.Sprintf("%s/%d/%s", ptr, i, escapePtr(name))
			fn(tp, name, def)
			task, ok := def.(map[string]any)
			if !ok {
				continue
			}
			walkTaskDefs(task["do"], tp+"/do", fn)
			if t, ok := task["try"]; ok {
				walkTaskDefs(t, tp+"/try", fn)
			}
			if c, ok := task["catch"].(map[string]any); ok {
				walkTaskDefs(c["do"], tp+"/catch/do", fn)
			}
			if f, ok := task["fork"].(map[string]any); ok {
				walkTaskDefs(f["branches"], tp+"/fork/branches", fn)
			}
		}
	}
}

// walkStrings 遍历通用值中的全部字符串。
func walkStrings(v any, ptr string, fn func(ptr, s string)) {
	switch x := v.(type) {
	case string:
		fn(ptr, x)
	case map[string]any:
		for k, c := range x {
			walkStrings(c, ptr+"/"+escapePtr(k), fn)
		}
	case []any:
		for i, c := range x {
			walkStrings(c, ptr+"/"+strconv.Itoa(i), fn)
		}
	}
}

// checkFlowDirectives 检查 then（任务上的与 switch 分支上的）：只能是 continue / exit / end 或同一任务列表中的任务名
// （运行时只在所在列表中查找，第 11.4.2 节，ADR-508）。
func (v *validator) checkFlowDirectives(d *Document, list any, ptr string) {
	items, _ := list.([]any)
	names := map[string]any{}
	for _, it := range items {
		m, _ := it.(map[string]any)
		for name := range m {
			names[name] = nil
		}
	}
	check := func(p string, then any) {
		s, ok := then.(string)
		if !ok {
			return // 类型错误由 SDK 报告
		}
		switch s {
		case "continue", "exit", "end":
			return
		}
		if _, ok := names[s]; !ok {
			v.errorf(CodeEmbedded, d, p, "then: %q 不是同一任务列表中的任务名（可用：%s），也不是 continue / exit / end；then 只能跳到同一层的任务（第 11.4.2 节）",
				s, strings.Join(sortedKeys(names), "、"))
		}
	}
	for i, it := range items {
		m, _ := it.(map[string]any)
		for name, def := range m {
			tp := fmt.Sprintf("%s/%d/%s", ptr, i, escapePtr(name))
			task, ok := def.(map[string]any)
			if !ok {
				continue
			}
			if then, ok := task["then"]; ok {
				check(tp+"/then", then)
			}
			cases, _ := task["switch"].([]any)
			for ci, c := range cases {
				cm, _ := c.(map[string]any)
				for cn, cd := range cm {
					if cdm, ok := cd.(map[string]any); ok {
						if then, ok := cdm["then"]; ok {
							check(fmt.Sprintf("%s/switch/%d/%s/then", tp, ci, escapePtr(cn)), then)
						}
					}
				}
			}
			v.checkFlowDirectives(d, task["do"], tp+"/do")
			if t, ok := task["try"]; ok {
				v.checkFlowDirectives(d, t, tp+"/try")
			}
			if c, ok := task["catch"].(map[string]any); ok {
				v.checkFlowDirectives(d, c["do"], tp+"/catch/do")
			}
			if f, ok := task["fork"].(map[string]any); ok {
				v.checkFlowDirectives(d, f["branches"], tp+"/fork/branches")
			}
		}
	}
}

var bracketList = regexp.MustCompile(`\[([A-Za-z0-9_]+(?: [A-Za-z0-9_]+)+)\]`)

// sortBracketLists 把 SDK 消息中 "[a b c]" 形式的列表排序：SDK 按 map 遍历生成，顺序不定，诊断必须确定（ADR-510）。
func sortBracketLists(msg string) string {
	return bracketList.ReplaceAllStringFunc(msg, func(m string) string {
		parts := strings.Fields(m[1 : len(m)-1])
		sort.Strings(parts)
		return "[" + strings.Join(parts, " ") + "]"
	})
}
