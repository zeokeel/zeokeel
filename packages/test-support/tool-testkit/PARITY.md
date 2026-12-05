status: done

# PARITY — packages/test-support/tool-testkit

DSH `@deepseek-ai/dsh-tool-testkit` (v0.2.3-alpha.3). **测试支撑**：
DSH 里是 `kind: package-library`、无 `src/index.ts` Loader 行，所以 Go 侧不注册
行、不被 `apps/cli/plugins.go` 引用；由其它包的 `_test.go` import。

## 文件对照

| DSH | Go | 说明 |
| --- | --- | --- |
| `package.json` | `package.go` | `PackageName`；无注册 |
| `src/index.ts` | `index.go` | `DefineContentToolFixture` / `ExecuteToolFixture` / `ExecuteDefinitionFixture` / `ExecuteModelToolFixture` / `StepToolNames` |
| `tests/model-call.spec.ts` | `model_call_test.go` | 5 个用例 + 2 个 Go 补充用例（`ExecuteToolFixture` 的 step 过滤、内容 fixture） |

`defineContentToolFixture` 的输出契约 `{ type: 'array', items: { type: 'json' } }`
原样照搬（`contentValueSchema`）；Go 的 `DefineTool` 是泛型的，规范值类型取
`[]llm.ContentBlock`，`Render` 直接返回该值——与 DSH `render: (_args, value) => value`
等价。

`executeToolFixture` 的取值器等价于 DSH 的
`ctx.tools.get(name, scope)` + `toolStep?.declares(tool) ?? true`；
`executeDefinitionFixture` 只认名字匹配的那一个定义；
`executeModelToolFixture` 走真实的 `ctx.tools.execute()`（单调用批），参数不是
JSON 时在开批之前报错。

## 未移植

无。

## 未移植（非宿主行为）

- TypeScript 的 `const S extends ParameterSchemaSpec` / `InferArgs` 类型推断：
  Go 用泛型 `A` 承担，运行期无对应物。

## 偏离

1. **`executeModelToolFixture` 的"批缺少结果"分支没有对应用例。** DSH 用
   `vi.spyOn(ctx.tools, 'execute')` 造一个 `results: []` 的批；Go 的 `ToolsService`
   是具体类型，没有替换点。防御分支（`ctx.tools.execute() omitted the model tool
   fixture result`）保留，但只能用真实批覆盖正常路径。要真测它需要给服务加
   seam，属产品代码改动，不在测试支撑的范围内。
2. **`ExecuteModelToolFixture` 的入参是 `json.RawMessage` 而不是任意值。**
   DSH 用 `JSON.stringify(args)`（`undefined` 无法编码 → 报错）；Go 侧由调用方
   提供已编码的 JSON，`len(Arguments) == 0` 即对应 DSH 的"不可编码"错误路径，
   文案照抄。
3. **`StepToolNames` 返回 `([]string, error)`。** 多出的 error 只来自
   `ToolArgsMap` 中带引号的成员键（`"mcp-server.tool"`）无法按 JSON 解码；DSH
   的 `JSON.parse` 在这种情况会抛异常，语义一致。

## 别的包怎么用（最小示例）

```go
// 定义一个"内容即规范值"的测试工具，然后按定义直接跑流水线
fixture, err := tooltestkit.DefineContentToolFixture(tooltestkit.ContentToolFixtureOptions[map[string]any]{
    Name: "echo", Description: "Return a test message.", Parameters: tools.ParameterSchemaSpec{},
    Execute: func(map[string]any, *tools.ToolExecution) ([]llm.ContentBlock, error) {
        return []llm.ContentBlock{llm.TextBlock("hello")}, nil
    },
})
result, err := tooltestkit.ExecuteDefinitionFixture(ctx, fixture, input)
```

```go
// 一次模型调用，走真实 ctx.tools.execute()（不落 Session 日志）
result, err := tooltestkit.ExecuteModelToolFixture(ctx, tooltestkit.ModelToolFixtureInput{
    CallID: "call-1", Name: "echo", Arguments: json.RawMessage(`{"text":"hi"}`), Signal: ctxSignal,
})
```

## 测试

`go test -tags purego -count=1 -p 1 ./packages/test-support/tool-testkit/` → ok
（6 个顶层用例，另一个是 `StepToolNames` 的子用例集合）；`-race`（CGO_ENABLED=1）→ ok。