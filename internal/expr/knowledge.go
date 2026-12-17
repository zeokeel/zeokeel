package expr

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
)

// 本文件为 AI 构建助手的系统提示词生成 CEL 函数库说明（第 5.15 节、第 14.3.1 节）。
// 函数签名与标准库函数名由实际的 CEL 环境生成；一句话说明为手写，测试保证与注册表一致。

// FuncDoc 是平台函数库中一个函数的说明。
type FuncDoc struct {
	Name      string // CEL 函数名
	Signature string // 由声明生成，如 "daysBetween(timestamp, timestamp) -> int"；成员函数写作 "user.hasRole(string) -> bool"
	Desc      string
}

// VarDoc 是一个 CEL 变量的说明（第 5.15.1 节）。
type VarDoc struct {
	Name string
	Desc string
}

// functionDescs 是平台函数（library）的一句话说明，按第 5.15.2 节表格顺序。
var functionDescs = []struct{ name, desc string }{
	{"today", "应用时区的今天 00:00"},
	{"daysBetween", "日历日之差 b − a（按应用时区的日期计算，可为负；同一天为 0）"},
	{"addDays", "在应用时区加 n 个日历日，保持当地钟点；|n| > 1000000 时出错"},
	{"round", "银行家舍入（half-even）保留 n 位小数（n 可为负）；int 先用 double() 转换"},
	{"hasRole", "当前用户在本应用中是否有该角色（区分大小写；只有成员形式，没有全局 hasRole）"},
	{"isSubordinateOf", "userId 是 managerId 的直接或间接下属（不含本人）"},
	{"inDepartment", "userId 属于 deptId 或其下级部门（不含上级部门）"},
	{"deptUnder", "部门 deptId 是 ancestorId 本身或其下级部门；如 `deptUnder(self.cost_department, user.primaryDepartment)`"},
	{"isWorkday", "是否工作日。工作日函数末参可选日历名，仅服务端求值"},
	{"workdaysBetween", "[a, b) 的工作日数；请假天数 `workdaysBetween(self.start_date, addDays(self.end_date, 1))`"},
	{"addWorkdays", "n 个工作日后"},
	{"addWorkHours", "按营业时间累加"},
	{"workHoursBetween", "[a, b) 内的营业时长"},
	{"distinct", "列表去重，保持首次出现的顺序；如 `distinct(children.lines.map(l, l.product)).size() == children.lines.size()`"},
}

// variableDescs 是全部 CEL 变量的说明与可用位置。
var variableDescs = []VarDoc{
	{"self", "当前记录（字段名 → 值；NULL 字段不出现）。字段级规则中为该字段的值。可用：校验、公式、守卫、审批条件、行级条件、动作条件、表单条件"},
	{"oldSelf", "更新前的记录（状态转换规则）；`optionalOldSelf: true` 时为 optional：用 `oldSelf.hasValue()` / `oldSelf.value()`"},
	{"user", "`{id, roles, departments, primaryDepartment, level, company, companies}`（level 为职级 int，没有岗位时为 0；company 为主公司部门 ID，没有时不存在；companies 为所属公司列表）；所有位置可用（流程中为 run-as 用户）"},
	{"now", "当前时刻 timestamp；所有位置可用"},
	{"input", "流转 / 动作的输入（守卫、审批条件、动作条件）；流程中为实例输入"},
	{"child", "子记录：只在 `x-zeokeel-rollup.filter` 中"},
	{"ref", "关联记录：`ref.<本对象 ref 字段>.<目标字段>`，只读一层；目标为空或已删除时 `has(ref.<字段>)` 为假。只在服务端规则中（校验、constraints、守卫、审批条件、Role.when、过账 / 转换），不能用于公式、行级条件、汇总过滤、表单条件"},
	{"parent", "组成明细的父记录（单据表头）；可用位置同 ref"},
	{"children", "组成明细列表 `children.<关系名>`（元素为明细记录）；可用位置同 ref"},
	{"line", "过账 / 转换中当前处理的明细行（`self` 为单据表头）"},
	{"event", "触发流程的 CloudEvents 信封（`event.data.record` 等）；只在事件触发的流程中"},
	{"context", "流程变量 `$context`（export.as 写入）"},
	{"output", "流程中上一个任务的输出"},
	{"workflow", "流程变量 `$workflow`"},
	{"task", "流程变量 `$task`；循环与捕获变量在其中：`task.item`、`task.index`、`task.error`（或自定义名）"},
	{"runtime", "流程变量 `$runtime`"},
	{"request", "入站请求 `{method, headers（名称小写）, query, remoteIp, body | email}`：Inbound 的 when / dedupe / call.args / response.body；公开表单中为 `{remoteIp, values, email?}`：PublicForm 的 defaults"},
	{"result", "Inbound 调用能力的输出：只在 response.body 中"},
}

// DisabledExtensionSamples 是未启用的扩展函数的用法示例（第 5.15.2 节）：在平台中必须编译失败。
var DisabledExtensionSamples = []string{
	"self.name.upperAscii()", "self.name.lowerAscii()", "self.name.split(',')", "self.name.substring(1)",
	"self.name.trim()", "self.name.indexOf('a')", "self.name.replace('a', 'b')", "['a'].join(',')",
	"'%s'.format(['a'])", "math.greatest(1, 2)",
}

var (
	libOnce sync.Once
	libDocs []FuncDoc
	stdFns  []string
	libErr  error
)

// LibraryFunctions 返回平台注册的函数（签名由 CEL 声明生成）。
func LibraryFunctions() []FuncDoc {
	loadLibraryDocs()
	return libDocs
}

// VariableDocs 返回全部 CEL 变量的说明。
func VariableDocs() []VarDoc { return variableDescs }

func loadLibraryDocs() {
	libOnce.Do(func() {
		full, err := newEnv(Decls{}, time.UTC)
		if err != nil {
			libErr = err
			return
		}
		base, err := cel.NewEnv(cel.OptionalTypes())
		if err != nil {
			libErr = err
			return
		}
		fns := full.env.Functions()
		for _, d := range functionDescs {
			fd, ok := fns[d.name]
			if !ok {
				continue // 说明中有而注册表中没有：由测试发现
			}
			var sigs []string
			for _, o := range fd.OverloadDecls() {
				args := o.ArgTypes()
				recv := ""
				if o.IsMemberFunction() && len(args) > 0 {
					recv, args = typeName(args[0])+".", args[1:]
				}
				ps := make([]string, len(args))
				for i, a := range args {
					ps[i] = typeName(a)
				}
				sigs = append(sigs, fmt.Sprintf("%s%s(%s) -> %s", recv, d.name, strings.Join(ps, ", "), typeName(o.ResultType())))
			}
			libDocs = append(libDocs, FuncDoc{Name: d.name, Signature: strings.Join(mergeOptionalCalendar(sigs), " | "), Desc: d.desc})
		}
		ident := regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.]*$`)
		for name := range base.Functions() {
			if ident.MatchString(name) {
				stdFns = append(stdFns, name)
			}
		}
		sort.Strings(stdFns)
	})
}

// typeName 返回提示词中使用的 CEL 类型名（与第 5.5.4 节 "CEL 中的类型" 一列一致）。
func typeName(t *types.Type) string {
	switch t.Kind() {
	case types.BoolKind:
		return "bool"
	case types.IntKind:
		return "int"
	case types.UintKind:
		return "uint"
	case types.DoubleKind:
		return "double"
	case types.StringKind:
		return "string"
	case types.BytesKind:
		return "bytes"
	case types.TimestampKind:
		return "timestamp"
	case types.DurationKind:
		return "duration"
	case types.ListKind:
		if ps := t.Parameters(); len(ps) == 1 {
			return "list(" + typeName(ps[0]) + ")"
		}
		return "list"
	case types.MapKind:
		return "map"
	case types.StructKind:
		if t.TypeName() == userTypeName {
			return "user"
		}
		return "record"
	}
	return "dyn"
}

// KnowledgeText 生成 CEL 函数库说明（Markdown，供系统提示词，第 14.3.1 节）。
func KnowledgeText() string {
	loadLibraryDocs()
	var b strings.Builder
	b.WriteString("表达式语言为 CEL（cel-go 标准库 + optional 类型 + 下列平台函数）。\n\n### 变量\n")
	for _, v := range variableDescs {
		fmt.Fprintf(&b, "- `%s`：%s\n", v.Name, v.Desc)
	}
	b.WriteString("\n### 平台函数\n")
	for _, f := range libDocs {
		fmt.Fprintf(&b, "- `%s`：%s\n", f.Signature, f.Desc)
	}
	b.WriteString("\n### 标准库\n可用函数：" + strings.Join(stdFns, "、") + "。\n")
	b.WriteString("运算符 `+ - * / % == != < <= > >= && || ! ?: in`；宏 `has(x.f)`、`l.all(x, p)`、`l.exists(x, p)`、`l.exists_one(x, p)`、" +
		"`l.map(x, e)`、`l.filter(x, p)`；optional：`x.?f`、`o.hasValue()`、`o.value()`、`o.orValue(d)`。`matches` 使用 RE2 语法。\n")
	samples := make([]string, 0, len(DisabledExtensionSamples))
	for _, s := range DisabledExtensionSamples {
		if i := strings.IndexByte(s, '('); i > 0 {
			name := s[:i]
			if j := strings.LastIndexByte(name, '.'); j >= 0 && !strings.HasPrefix(name, "math.") {
				name = name[j+1:]
			}
			samples = append(samples, name)
		}
	}
	b.WriteString("**未启用**（使用即编译失败）：cel-go 扩展库 " + strings.Join(samples, "、") + " 等。\n")
	fmt.Fprintf(&b, `
### 写法要点
- 值为 NULL 的字段在 self / oldSelf / child / event.data.record 中不出现：先 `+"`has(self.x)`"+` 再访问；不要写 `+"`self.x == null`"+`。
- decimal / money / percent 在 CEL 中是 double，与常量比较写 `+"`self.amount > 1000.0`"+`（int 与 double 不自动转换，`+"`> 1000`"+` 编译失败）；int 字段转 double 用 `+"`double(self.qty)`"+`。
- date / datetime 是 timestamp：`+"`self.due_date < today()`"+`、`+"`daysBetween(self.start, self.end) <= 30`"+`；time 字段是 "HH:MM:SS" 字符串。`+
		"timestamp 没有 .year / .month 字段：取分量用 `self.d.getFullYear('Asia/Shanghai')`、`getMonth(tz)`（从 0 开始，1 月为 0）、`getDate(tz)`、`getDayOfWeek(tz)`（时区写应用的 spec.timezone）。"+`
- enum / text / user / ref 在 CEL 中是 string，没有 .value / .label：`+"`self.stage == 'won'`"+`、`+"`self.stage in ['won', 'lost']`"+`。ref 的值是目标记录 id，不能跨对象取字段（`+"`self.customer.name`"+` 编译失败）。
- 字段级 x-zeokeel-validations 中 self 是该字段的值：引用其他字段的规则写到对象级 spec.schema.x-zeokeel-validations。
- multienum / multiuser / multiref 是 list(string)：`+"`'vip' in self.tags`"+`、`+"`size(self.tags) <= 3`"+`。
- 字符串比较按 Unicode 码点；int 溢出、除以零是求值错误。
- 限制：源码不超过 %d 字符；编译期估算成本不超过 %d（对字段用 matches / size / 宏时应在字段上声明 maxLength / maxItems）；运行时成本上限 %d。
- 求值出错时：校验规则视为失败（但因访问值为空的字段而出错时跳过该规则，空值只由 required 报"必填"）；公式写 NULL；守卫与 Role.when 视为 false；审批条件与审批步骤 when 视为 true（需要审批）；表单条件视为 false；流程任务 faulted。
- 翻译为 SQL 的位置（Role 的 rows[].filter、x-zeokeel-rollup.filter）只能用：字段访问、has()、字面量、比较与逻辑运算、数值四则、in、`+"`startsWith/endsWith/contains`"+`、size()、round()；`+
		"行级 filter 另可用 user.id、user.departments、today()/addDays/daysBetween、isSubordinateOf、inDepartment、deptUnder；不能用宏、matches、user.hasRole、user.level、user.company、user.companies、跨对象访问（按公司隔离请用 rows.scope: company）。汇总 filter 不能依赖 user 与当前时间。"+`
`, MaxSourceLen, MaxEstimated, RuntimeCost)
	return b.String()
}

// mergeOptionalCalendar 把 "f(a) -> r" 与 "f(a, string) -> r" 两个重载合并为 "f(a[, string]) -> r"（工作日函数的可选日历名）。
func mergeOptionalCalendar(sigs []string) []string {
	if len(sigs) != 2 {
		return sigs
	}
	a, b := sigs[0], sigs[1]
	i := strings.Index(a, ") -> ")
	if i < 0 || b != a[:i]+", string"+a[i:] {
		return sigs
	}
	return []string{a[:i] + "[, string]" + a[i:]}
}
