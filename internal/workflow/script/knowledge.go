package script

import (
	"fmt"
	"strings"
)

// CtxMember 是脚本 ctx 的一个成员（第 5.9.2 节），供 AI 构建助手的系统提示词使用。
type CtxMember struct {
	Name  string
	Usage string // 用法
	Desc  string
}

// CtxMembers 列出 newCtx 提供的全部成员；测试保证与运行时一致。
var CtxMembers = []CtxMember{
	{"call", "await ctx.call(capabilityId, args)", "调用能力，返回 Promise（结果为能力的结构化输出）；失败时 reject，错误对象带 code 与 message。以调用者（流程中为 run-as 用户）身份经权限检查"},
	{"record", "ctx.record.id", "对象级动作中的记录 ID；应用级动作与流程中不存在"},
	{"user", "ctx.user", "{id, roles, departments, primaryDepartment, company, companies}，同 CEL 的 user"},
	{"now", "ctx.now", "调用开始时间（RFC 3339 字符串）"},
	{"log", "ctx.log(message)", "写调用日志"},
}

// KnowledgeText 生成 Script 运行时说明（Markdown）。
func KnowledgeText() string {
	var b strings.Builder
	b.WriteString("Script（`spec.language: javascript`，goja：ES5.1 + 大部分 ES6+，支持 async/await，不支持 import/export）。" +
		"顶层必须定义 `function main(ctx, input)`（可为 async），返回值（可 JSON 序列化）即结果。\n")
	for _, m := range CtxMembers {
		fmt.Fprintf(&b, "- `%s`：%s\n", m.Usage, m.Desc)
	}
	fmt.Fprintf(&b, "- 限制：源码 ≤ %d KB；输入、输出各 ≤ %d MB；每次执行 ctx.call ≤ %d 次、ctx.log ≤ %d 条（每条 ≤ %d 字节）；"+
		"`timeoutMs` 默认 %d、上限 %d；调用栈深度 %d。\n", MaxSourceBytes>>10, MaxIOBytes>>20, MaxCalls, MaxLogs, MaxLogBytes,
		DefaultTimeout.Milliseconds(), MaxTimeout.Milliseconds(), MaxStackDepth)
	b.WriteString("- 全局只有 ECMAScript 内置对象与 ctx：没有 require、模块、定时器、网络、文件系统；数据只能经 ctx.call 访问。" +
		"query 动作中的脚本只能调用 query 能力；需要人工确认的能力返回 confirmation_unavailable；mutation 自动带幂等键。\n")
	return b.String()
}
