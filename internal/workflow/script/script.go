// Package script 实现 Script 资源的 goja 运行时（规格第 11.8 节、第 5.9.2 节）。
//
// 每次执行新建 goja.Runtime，在独立 goroutine 中运行；全局只有 ECMAScript 内置对象，
// ctx 作为 main 的第一个参数传入。幂等键、权限与能力类型判定由调用方在 Call 回调中完成。
package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dop251/goja"
	"github.com/dop251/goja/ast"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
)

// 执行限制（规格第 11.8 节）。
const (
	DefaultTimeout = 1000 * time.Millisecond
	MaxTimeout     = 10 * time.Second
	MaxSourceBytes = 64 << 10
	MaxIOBytes     = 1 << 20 // 输入、输出、ctx.call 单次返回值（JSON 序列化后）
	MaxCalls       = 100
	MaxLogs        = 100
	MaxLogBytes    = 1024
	MaxStackDepth  = 256
)

// User 是 ctx.user（同 CEL 的 user）。
type User struct {
	ID                string
	Roles             []string
	Departments       []string
	PrimaryDepartment string
	Company           string   // 主公司（ADR-095）；空串表示没有（ctx.user 中不出现）
	Companies         []string // 所属公司
}

// Request 是一次执行。
type Request struct {
	Source   string
	Timeout  time.Duration   // 0 表示 DefaultTimeout；大于 MaxTimeout 按 MaxTimeout
	Input    json.RawMessage // main 的第二个参数；空表示 {}
	RecordID string          // 非空时 ctx.record = {id}
	User     User
	Now      time.Time // ctx.now = RFC 3339 字符串
	// Call 执行 ctx.call；seq 为本次执行内从 1 开始的内部调用序号，返回能力的结构化输出（JSON）。
	// 返回 *contract.Error 时 JS 异常对象带其 code 与 message；其他错误 code = internal。
	Call func(ctx context.Context, seq int, capabilityID string, args json.RawMessage) (json.RawMessage, error)
}

// Result 是执行结果。
type Result struct {
	Output json.RawMessage // main 返回值（或 Promise 结果）的 JSON；undefined 视为 null
	Logs   []string        // ctx.log 的条目
}

// Runner 执行脚本并限制并发。
type Runner struct {
	sem chan struct{}
}

// NewRunner 创建 Runner；maxConcurrent ≤ 0 时取 max(4, 2×CPU)。超过并发数时排队，排队时间计入执行超时。
func NewRunner(maxConcurrent int) *Runner {
	if maxConcurrent <= 0 {
		maxConcurrent = max(4, 2*runtime.NumCPU())
	}
	return &Runner{sem: make(chan struct{}, maxConcurrent)}
}

// effectiveTimeout 返回实际超时：0 或负数取默认值，超过上限取上限。
func effectiveTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return DefaultTimeout
	}
	return min(d, MaxTimeout)
}

// ValidateSource 在保存时校验源码：≤ 64 KB、能编译（ES 模块语法 import/export 是语法错误）、
// 顶层定义了函数 main（函数声明，或以函数表达式 / 箭头函数初始化的 var/let/const）。
func ValidateSource(src string) error {
	if len(src) > MaxSourceBytes {
		return contract.Errorf(contract.CodeInvalidInput, "脚本源码超过 %d 字节", MaxSourceBytes)
	}
	prg, err := goja.Parse("script.js", src)
	if err != nil {
		return contract.Errorf(contract.CodeInvalidInput, "脚本语法错误：%v", err)
	}
	if _, err := goja.CompileAST(prg, false); err != nil {
		return contract.Errorf(contract.CodeInvalidInput, "脚本编译失败：%v", err)
	}
	if !definesMain(prg) {
		return contract.Errorf(contract.CodeInvalidInput, "脚本必须在顶层定义函数 main(ctx, input)")
	}
	return nil
}

// definesMain 判断程序顶层是否定义了函数 main。
func definesMain(prg *ast.Program) bool {
	isFunc := func(e ast.Expression) bool {
		switch e.(type) {
		case *ast.FunctionLiteral, *ast.ArrowFunctionLiteral:
			return true
		}
		return false
	}
	isMain := func(list []*ast.Binding) bool {
		for _, b := range list {
			if id, ok := b.Target.(*ast.Identifier); ok && id.Name == "main" && isFunc(b.Initializer) {
				return true
			}
		}
		return false
	}
	for _, st := range prg.Body {
		switch st := st.(type) {
		case *ast.FunctionDeclaration:
			if st.Function.Name != nil && st.Function.Name.Name == "main" {
				return true
			}
		case *ast.VariableStatement:
			if isMain(st.List) {
				return true
			}
		case *ast.LexicalDeclaration:
			if isMain(st.List) {
				return true
			}
		}
	}
	return false
}

// outcome 是执行 goroutine 的结果。
type outcome struct {
	output json.RawMessage
	err    error
}

// Run 执行一次脚本。
func (r *Runner) Run(ctx context.Context, req Request) (*Result, error) {
	if len(req.Source) > MaxSourceBytes {
		return nil, contract.Errorf(contract.CodeInvalidInput, "脚本源码超过 %d 字节", MaxSourceBytes)
	}
	input := req.Input
	if len(input) == 0 {
		input = json.RawMessage(`{}`)
	}
	if len(input) > MaxIOBytes {
		return nil, contract.Errorf(contract.CodeInvalidInput, "脚本输入超过 %d 字节", MaxIOBytes)
	}
	timeout := effectiveTimeout(req.Timeout)
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	select {
	case r.sem <- struct{}{}:
	case <-execCtx.Done():
		return nil, interruptedError()
	}

	e := &execution{req: req, input: input, ctx: execCtx}
	done := make(chan outcome, 1)
	run.Go(execCtx, "workflow.script", func(context.Context) error {
		defer func() { <-r.sem }()
		out, err := e.execute()
		done <- outcome{output: out, err: err}
		return nil
	}, func(_ string, err error) {
		done <- outcome{err: contract.Wrap(contract.CodeInternal, err, "脚本执行异常")}
	})

	var o outcome
	select {
	case o = <-done:
	case <-execCtx.Done():
		select {
		case o = <-done:
		default:
			o = outcome{err: interruptedError()}
		}
	}
	if o.err == nil && execCtx.Err() != nil {
		// 已超时或被取消（例如 ctx.call 回调耗尽了时间后脚本吞掉了异常），按中断处理。
		o.err = interruptedError()
	}
	res := &Result{Logs: e.logsCopy()}
	if o.err != nil {
		return res, o.err
	}
	res.Output = o.output
	return res, nil
}

func interruptedError() *contract.Error {
	return contract.Errorf(contract.CodeUnavailable, "脚本执行超时或被中断")
}

// execution 是一次执行的状态；vm 只在执行 goroutine 中使用。
type execution struct {
	req   Request
	input json.RawMessage
	ctx   context.Context
	vm    *goja.Runtime

	calls int // 已发起的 ctx.call 次数（即最近一次的内部调用序号）

	mu   sync.Mutex
	logs []string
}

func (e *execution) logsCopy() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.logs...)
}

// execute 在执行 goroutine 中运行脚本，返回输出 JSON。
func (e *execution) execute() (json.RawMessage, error) {
	vm := goja.New()
	e.vm = vm
	vm.SetMaxCallStackSize(MaxStackDepth)
	stop := context.AfterFunc(e.ctx, func() { vm.Interrupt("脚本执行超时或被中断") })
	defer stop()

	prg, err := goja.Compile("script.js", e.req.Source, false)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "脚本编译失败：%v", err)
	}
	if _, err := vm.RunProgram(prg); err != nil {
		return nil, e.jsError(err)
	}
	mainVal, err := vm.RunString(`typeof main === "function" ? main : undefined`)
	if err != nil {
		return nil, e.jsError(err)
	}
	mainFn, ok := goja.AssertFunction(mainVal)
	if !ok {
		return nil, contract.Errorf(contract.CodeInternal, "脚本未定义函数 main")
	}
	inputVal, err := e.parseJSON(e.input)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "脚本输入不是合法的 JSON")
	}
	ret, err := mainFn(goja.Undefined(), e.newCtx(), inputVal)
	if err != nil {
		return nil, e.jsError(err)
	}
	if obj, ok := ret.(*goja.Object); ok {
		if p, ok := obj.Export().(*goja.Promise); ok {
			switch p.State() {
			case goja.PromiseStateFulfilled:
				ret = p.Result()
			case goja.PromiseStateRejected:
				return nil, e.thrown(p.Result())
			default:
				return nil, contract.Errorf(contract.CodeInternal, "main 返回的 Promise 未完成")
			}
		}
	}
	out, err := e.stringify(ret)
	if err != nil {
		return nil, err
	}
	if len(out) > MaxIOBytes {
		return nil, contract.Errorf(contract.CodeInvalidInput, "脚本输出超过 %d 字节", MaxIOBytes)
	}
	return out, nil
}

// newCtx 构造 ctx 对象。
func (e *execution) newCtx() *goja.Object {
	vm := e.vm
	c := vm.NewObject()
	if e.req.RecordID != "" {
		rec := vm.NewObject()
		_ = rec.Set("id", e.req.RecordID)
		_ = c.Set("record", rec)
	}
	u := vm.NewObject()
	_ = u.Set("id", e.req.User.ID)
	_ = u.Set("roles", e.stringArray(e.req.User.Roles))
	_ = u.Set("departments", e.stringArray(e.req.User.Departments))
	if e.req.User.PrimaryDepartment != "" {
		_ = u.Set("primaryDepartment", e.req.User.PrimaryDepartment)
	}
	if e.req.User.Company != "" {
		_ = u.Set("company", e.req.User.Company)
	}
	_ = u.Set("companies", e.stringArray(e.req.User.Companies))
	_ = c.Set("user", u)
	_ = c.Set("now", e.req.Now.Format(time.RFC3339Nano))
	_ = c.Set("call", e.call)
	_ = c.Set("log", e.log)
	return c
}

func (e *execution) stringArray(ss []string) goja.Value {
	vals := make([]any, len(ss))
	for i, s := range ss {
		vals[i] = s
	}
	return e.vm.NewArray(vals...)
}

// parseJSON 在运行时中用 JSON.parse 解析。
func (e *execution) parseJSON(raw json.RawMessage) (goja.Value, error) {
	parse, _ := goja.AssertFunction(e.vm.Get("JSON").ToObject(e.vm).Get("parse"))
	return parse(goja.Undefined(), e.vm.ToValue(string(raw)))
}

// stringify 用 JSON.stringify 序列化输出；undefined 视为 null。
func (e *execution) stringify(v goja.Value) (json.RawMessage, error) {
	stringifyFn, _ := goja.AssertFunction(e.vm.Get("JSON").ToObject(e.vm).Get("stringify"))
	s, err := stringifyFn(goja.Undefined(), v)
	if err != nil {
		var ie *goja.InterruptedError
		if errors.As(err, &ie) {
			return nil, interruptedError()
		}
		return nil, contract.Errorf(contract.CodeInvalidInput, "脚本返回值无法序列化为 JSON：%v", err)
	}
	if goja.IsUndefined(s) {
		return json.RawMessage(`null`), nil
	}
	return json.RawMessage(s.String()), nil
}

// jsError 把 goja 返回的错误转换为 contract 错误。
func (e *execution) jsError(err error) error {
	var ie *goja.InterruptedError
	if errors.As(err, &ie) {
		return interruptedError()
	}
	var so *goja.StackOverflowError
	if errors.As(err, &so) {
		return contract.Errorf(contract.CodeInternal, "脚本调用栈超过 %d", MaxStackDepth)
	}
	var ex *goja.Exception
	if errors.As(err, &ex) {
		return e.thrown(ex.Value())
	}
	return contract.Wrap(contract.CodeInternal, err, fmt.Sprintf("脚本执行失败：%v", err))
}

// thrown 把 JS 抛出（或 Promise 拒绝）的值转换为 contract 错误：
// 异常对象带合法错误码 code 时沿用该错误码，否则为 internal。
func (e *execution) thrown(v goja.Value) error {
	if obj, ok := v.(*goja.Object); ok {
		if c := obj.Get("code"); c != nil && goja.IsString(c) && validCodes[contract.Code(c.String())] {
			msg := ""
			if m := obj.Get("message"); m != nil && !goja.IsUndefined(m) && !goja.IsNull(m) {
				msg = m.String()
			}
			return contract.Errorf(contract.Code(c.String()), "%s", msg)
		}
	}
	return contract.Errorf(contract.CodeInternal, "脚本抛出异常：%s", v.String())
}

// validCodes 是规格第 10.5.1 节的错误码集合。
// bounded: 只读常量表，初始化后不再写入。
var validCodes = map[contract.Code]bool{
	contract.CodeInvalidInput:            true,
	contract.CodeUnauthenticated:         true,
	contract.CodeInsufficientScope:       true,
	contract.CodeForbidden:               true,
	contract.CodeConfirmationUnavailable: true,
	contract.CodeNotFound:                true,
	contract.CodeConflict:                true,
	contract.CodeConfirmationRequired:    true,
	contract.CodeConfirmationPending:     true,
	contract.CodeValidationFailed:        true,
	contract.CodeRuleViolated:            true,
	contract.CodeRecordLocked:            true,
	contract.CodeRateLimited:             true,
	contract.CodeUnavailable:             true,
	contract.CodeInternal:                true,
}

// newError 构造带 code 的 JS Error 对象。
func (e *execution) newError(code contract.Code, msg string) *goja.Object {
	obj, err := e.vm.New(e.vm.Get("Error"), e.vm.ToValue(msg))
	if err != nil {
		obj = e.vm.NewObject()
		_ = obj.Set("message", msg)
	}
	_ = obj.Set("code", string(code))
	return obj
}

// call 实现 ctx.call(capabilityId, args)：同步执行回调，返回已决议或已拒绝的 Promise。
func (e *execution) call(fc goja.FunctionCall) goja.Value {
	vm := e.vm
	if e.calls >= MaxCalls {
		panic(e.newError(contract.CodeInvalidInput, fmt.Sprintf("ctx.call 次数超过上限 %d", MaxCalls)))
	}
	e.calls++
	seq := e.calls
	p, resolve, reject := vm.NewPromise()
	fail := func(code contract.Code, msg string) goja.Value {
		_ = reject(e.newError(code, msg))
		return vm.ToValue(p)
	}

	idVal := fc.Argument(0)
	if !goja.IsString(idVal) {
		return fail(contract.CodeInvalidInput, "ctx.call 的 capabilityId 必须是字符串")
	}
	args := json.RawMessage(`{}`)
	if a := fc.Argument(1); !goja.IsUndefined(a) {
		raw, err := e.stringify(a)
		if err != nil {
			return fail(contract.CodeInvalidInput, "ctx.call 的参数无法序列化为 JSON")
		}
		args = raw
	}
	if e.req.Call == nil {
		return fail(contract.CodeInternal, "未配置能力调用")
	}

	out, err := e.req.Call(e.ctx, seq, idVal.String(), args)
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) {
			return fail(ce.Code, ce.Message)
		}
		return fail(contract.CodeInternal, "能力调用失败")
	}
	if len(out) > MaxIOBytes {
		return fail(contract.CodeInvalidInput, fmt.Sprintf("ctx.call 返回值超过 %d 字节", MaxIOBytes))
	}
	if len(out) == 0 {
		out = json.RawMessage(`null`)
	}
	v, err := e.parseJSON(out)
	if err != nil {
		return fail(contract.CodeInternal, "ctx.call 返回值不是合法的 JSON")
	}
	_ = resolve(v)
	return vm.ToValue(p)
}

// log 实现 ctx.log(message)：超过条数的丢弃，超长的按 UTF-8 字符边界截断。
func (e *execution) log(fc goja.FunctionCall) goja.Value {
	msg := fc.Argument(0).String()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.logs) >= MaxLogs {
		return goja.Undefined()
	}
	e.logs = append(e.logs, truncateUTF8(msg, MaxLogBytes))
	return goja.Undefined()
}

// truncateUTF8 把 s 截断到不超过 n 字节，不切断 UTF-8 字符。
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
