// Package expr（第 4 层）：CEL 环境、函数库、编译缓存、成本控制（规格第 5.15 节）；
// CEL → SQL 翻译在子包 sqlgen（第 8.6 节）。
//
// 用法：Engine.Env(Decls, 应用时区) 得到某个表达式位置的环境（预置的 Decls 构造函数对应第 5.15.1 节
// 的各位置），Env.Compile 编译、类型检查并估算成本（错误为中文的 *CompileError，带行列），
// Program.Eval / EvalBool / EvalString 求值（错误为 *EvalError，调用方按第 5.15.1 节的出错规则处理）。
// 记录值用 Record.Value 从 JSON 表示转换，值为 NULL 的字段不出现在 self 中。
package expr
