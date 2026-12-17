// Package dsl 实现 DSL 的解析与校验（规格第 5 章、第 6.5 节、第 10.2 与 10.4.3–10.4.4 节）：
//
//   - KRM 信封解析（YAML / JSON，多文档，保留原始文本、键顺序与行号）；
//   - 各 kind 的 Go 类型，以及由 Go 类型生成的 JSON Schema（提交到 dsl/schemas/）；
//   - 第 5.16 节校验管道（第 1–6 步；CEL 检查通过 ExprChecker 接口注入）；
//   - 基于原始 YAML 文本的改写：API 组名改写、自动生成稳定 ID；
//   - 由 Object 生成能力的输入 / 输出 JSON Schema。
package dsl
