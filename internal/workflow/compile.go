package workflow

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/adhocore/gronx"
	"github.com/open-workflow-specification/sdk-go/v4/model"
	"github.com/open-workflow-specification/sdk-go/v4/parser"

	"github.com/zeokeel/zeokeel/internal/expr"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 运行身份（metadata.annotations["<api-group>/run-as"]，第 5.7.1 节）。
const (
	RunAsSystem    = "system"
	RunAsInitiator = "initiator"
)

// 第 11.4.3 节的限制。
const (
	MaxTasks        = 200
	MaxForItems     = 1000
	MaxContextBytes = 256 << 10
	MaxInstanceAge  = 365 * 24 * time.Hour
	SyncTimeout     = 10 * time.Second
)

// 平台能力调用的默认目录函数（第 5.7 节）。
var (
	CallZeoKeel     = brand.ID
	CallZeoKeelFull = brand.CallDefault
)

const celPlaceholderF = "${ .__cel_%d }"

var (
	strictExprRe  = regexp.MustCompile(`(?s)^\$\{(.*)\}$`)
	placeholderRe = regexp.MustCompile(`^\$\{ \.__cel_(\d+) \}$`)
)

// WorkflowResource 是 DSL 中的一个 Workflow 资源。
type WorkflowResource struct {
	ID          string // 稳定 ID
	Name        string // metadata.name
	Annotations map[string]string
	Spec        json.RawMessage // Open Workflow 文档
}

// Workflow 是编译后的流程（第 3.8 节快照中的 "Open Workflow 文档（已解析）"）。
type Workflow struct {
	ID       string
	Name     string
	RunAs    string
	Model    *model.Workflow
	On       []EventFilter // schedule.on（one 或 any 中的过滤器，任一匹配即触发）
	Cron     string
	Loc      *time.Location
	progs    []*expr.Program
	lists    map[string]*model.TaskList
	tasks    map[string]*model.TaskItem // 任务 JSON Pointer → 任务
	hasAsync bool                       // 含 wait / listen
}

// SyncCompatible 报告流程能否被 Action 同步调用（不含 wait、listen、call: http，第 5.7.1 节）。
func (w *Workflow) SyncCompatible() bool { return !w.hasAsync }

// CompileWorkflow 用 Open Workflow Go SDK 解析文档并编译其中的 CEL 表达式（第 5.7 节、第 11.4.2 节）。
// SDK 按 jq 校验运行时表达式，因此先把每个 "${ … }" 替换为 jq 合法的占位符，CEL 源码另存。
func CompileWorkflow(r WorkflowResource, eng *expr.Engine, loc *time.Location, apiGroup string) (*Workflow, error) {
	fail := func(format string, a ...any) error {
		return fmt.Errorf("流程 %s: %s", r.Name, fmt.Sprintf(format, a...))
	}
	var doc any
	if err := json.Unmarshal(r.Spec, &doc); err != nil {
		return nil, fail("文档不是合法的 JSON: %v", err)
	}
	var sources []string
	doc = replaceExprs(doc, &sources)
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	m, err := parser.FromJSONSource(b)
	if err != nil {
		return nil, fail("Open Workflow 文档无效: %v", err)
	}
	if m.Evaluate == nil || m.Evaluate.Language != "cel" {
		return nil, fail("evaluate.language 必须为 cel")
	}
	if m.Evaluate.Mode != "" && m.Evaluate.Mode != "strict" {
		return nil, fail("evaluate.mode 只支持 strict")
	}
	if loc == nil {
		loc = time.UTC
	}
	env, err := eng.Env(expr.WorkflowDecls(), loc)
	if err != nil {
		return nil, err
	}
	w := &Workflow{ID: r.ID, Name: r.Name, RunAs: RunAsSystem, Model: m, Loc: loc,
		lists: map[string]*model.TaskList{}, tasks: map[string]*model.TaskItem{}}
	if v := r.Annotations[apiGroup+"/run-as"]; v != "" {
		if v != RunAsSystem && v != RunAsInitiator {
			return nil, fail("run-as 只能是 system 或 initiator")
		}
		w.RunAs = v
	}
	for i, src := range sources {
		p, err := env.Compile(src, expr.AnyResult)
		if err != nil {
			return nil, fail("第 %d 个表达式 %q: %v", i+1, src, err)
		}
		w.progs = append(w.progs, p)
	}
	if s := m.Schedule; s != nil {
		if s.Every != nil || s.After != nil {
			return nil, fail("schedule 只支持 on 与 cron")
		}
		if s.Cron != "" {
			if len(strings.Fields(s.Cron)) != 5 || !gronx.New().IsValid(s.Cron) {
				return nil, fail("cron 必须是恰好 5 个字段的合法表达式")
			}
			w.Cron = s.Cron
		}
		if s.On != nil {
			if w.On, err = filtersOf(s.On); err != nil {
				return nil, fail("schedule.on: %v", err)
			}
		}
	}
	count := 0
	if err := w.walk(m.Do, "/do", &count); err != nil {
		return nil, fail("%v", err)
	}
	if count > MaxTasks {
		return nil, fail("任务数 %d 超过上限 %d", count, MaxTasks)
	}
	return w, nil
}

// replaceExprs 把严格模式的 "${ … }" 字符串替换为占位符，源码追加到 sources。
func replaceExprs(v any, sources *[]string) any {
	switch t := v.(type) {
	case string:
		if m := strictExprRe.FindStringSubmatch(t); m != nil {
			*sources = append(*sources, strings.TrimSpace(m[1]))
			return fmt.Sprintf(celPlaceholderF, len(*sources)-1)
		}
		return t
	case []any:
		for i := range t {
			t[i] = replaceExprs(t[i], sources)
		}
		return t
	case map[string]any:
		for k := range t {
			t[k] = replaceExprs(t[k], sources)
		}
		return t
	}
	return v
}

// program 返回占位符对应的 CEL 程序；s 不是占位符时返回 nil。
func (w *Workflow) program(s string) *expr.Program {
	m := placeholderRe.FindStringSubmatch(s)
	if m == nil {
		return nil
	}
	i, _ := strconv.Atoi(m[1])
	if i < 0 || i >= len(w.progs) {
		return nil
	}
	return w.progs[i]
}

func containsExpr(v any) bool {
	switch t := v.(type) {
	case string:
		return placeholderRe.MatchString(t)
	case []any:
		for _, x := range t {
			if containsExpr(x) {
				return true
			}
		}
	case map[string]any:
		for _, x := range t {
			if containsExpr(x) {
				return true
			}
		}
	}
	return false
}

// filtersOf 把事件消费策略转换为过滤器列表（只支持 one / any 与相等、子集匹配，第 11.3 节）。
func filtersOf(s *model.EventConsumptionStrategy) ([]EventFilter, error) {
	if len(s.All) > 0 {
		return nil, fmt.Errorf("不支持 all")
	}
	if s.Until != nil {
		return nil, fmt.Errorf("不支持 until")
	}
	var src []*model.EventFilter
	if s.One != nil {
		src = append(src, s.One)
	}
	src = append(src, s.Any...)
	if len(src) == 0 {
		return nil, fmt.Errorf("缺少事件过滤器")
	}
	out := make([]EventFilter, 0, len(src))
	for _, f := range src {
		if len(f.Correlate) > 0 {
			return nil, fmt.Errorf("不支持 correlate")
		}
		var ef EventFilter
		if f.With != nil {
			b, err := json.Marshal(f.With)
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(b, &ef); err != nil {
				return nil, err
			}
		}
		if containsExpr(map[string]any(ef)) {
			return nil, fmt.Errorf("事件过滤只支持相等 / 子集匹配，不支持运行时表达式")
		}
		out = append(out, ef)
	}
	return out, nil
}

// reservedTaskVars 是 task 变量的保留名：for / catch 变量不得使用（第 11.4.2 节）。
// bounded: 只读常量表，初始化后不再写入。
var reservedTaskVars = map[string]bool{"name": true, "reference": true, "input": true, "output": true}

func checkTaskVar(ptr, key, name string) error {
	if reservedTaskVars[name] {
		return fmt.Errorf("%s: %s 不能使用 task 的保留名 %q", ptr, key, name)
	}
	return nil
}

func (w *Workflow) walk(list *model.TaskList, ptr string, count *int) error {
	if list == nil {
		return nil
	}
	w.lists[ptr] = list
	for i, item := range *list {
		tp := fmt.Sprintf("%s/%d/%s", ptr, i, item.Key)
		w.tasks[tp] = item
		*count++
		switch t := item.Task.(type) {
		case *model.DoTask:
			if err := w.walk(t.Do, tp+"/do", count); err != nil {
				return err
			}
		case *model.ForTask:
			if t.While != "" {
				return fmt.Errorf("%s: 不支持 for.while", tp)
			}
			if err := checkTaskVar(tp, "for.each", t.For.Each); err != nil {
				return err
			}
			if err := checkTaskVar(tp, "for.at", t.For.At); err != nil {
				return err
			}
			if err := w.walk(t.Do, tp+"/do", count); err != nil {
				return err
			}
		case *model.TryTask:
			if err := w.walk(t.Try, tp+"/try", count); err != nil {
				return err
			}
			if t.Catch != nil {
				if err := checkTaskVar(tp, "catch.as", t.Catch.As); err != nil {
					return err
				}
			}
			if t.Catch != nil && t.Catch.Do != nil {
				if err := w.walk(t.Catch.Do, tp+"/catch/do", count); err != nil {
					return err
				}
			}
		case *model.CallFunction:
			if t.Call != CallZeoKeel && t.Call != CallZeoKeelFull {
				return fmt.Errorf("%s: 不支持的调用 %s（只支持 %s）", tp, t.Call, CallZeoKeelFull)
			}
			if _, ok := t.With["capability"]; !ok {
				return fmt.Errorf("%s: 缺少 with.capability", tp)
			}
		case *model.CallMCP:
			if err := checkMCPCall(t, w.RunAs); err != nil {
				return fmt.Errorf("%s: %v", tp, err)
			}
		case *model.CallHTTP:
			if err := checkHTTPCall(t); err != nil {
				return fmt.Errorf("%s: %v", tp, err)
			}
			w.hasAsync = true
		case *model.ListenTask:
			if t.Listen.To == nil {
				return fmt.Errorf("%s: 缺少 listen.to", tp)
			}
			if _, err := filtersOf(t.Listen.To); err != nil {
				return fmt.Errorf("%s: %v", tp, err)
			}
			w.hasAsync = true
		case *model.WaitTask:
			w.hasAsync = true
		case *model.SetTask, *model.SwitchTask, *model.RaiseTask, *model.EmitTask:
		case *model.ForkTask:
			if err := w.walk(t.Fork.Branches, tp+"/fork/branches", count); err != nil {
				return err
			}
		case *model.RunTask:
			if err := checkRunTask(t); err != nil {
				return fmt.Errorf("%s: %v", tp, err)
			}
			if t.Run.Workflow != nil {
				w.hasAsync = true
			}
		default:
			return fmt.Errorf("%s: 不支持的任务类型 %T", tp, item.Task)
		}
	}
	return nil
}
