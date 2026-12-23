# 动作与脚本

规格依据：第 5.9 节、第 11.8 节。

**动作（`Action`）** 是自定义的业务操作，生成一个能力（界面按钮 + MCP 工具）。动作的执行体是一个 `Script`（JavaScript）或一个 `Workflow`。

## 1. `Action`

```yaml
apiVersion: zeokeel.com/v1
kind: Action
metadata:
  name: calc_best_price
  title: 计算最优报价
  description: 根据客户等级和历史成交计算建议折扣
spec:
  object: opportunity           # 省略表示应用级动作
  kind: query                   # query（只读）| mutation
  input:                        # 参数的 JSON Schema
    type: object
    properties:
      includeHistory: {type: boolean, title: 是否参考历史成交}
  output:                       # 结果的 JSON Schema
    type: object
    properties:
      suggestedDiscount: {type: number, title: 建议折扣}
  risk: low                     # low | medium | high | critical
  confirm: none                 # none | human | approval
  destructive: false
  run:
    script: pricing             # 或 workflow: <流程名>
```

| 键 | 必须 | 说明 |
|---|---|---|
| `object` | 否 | 给出时为对象级动作，能力 ID `<app>.<对象>.<动作名>`；省略时为应用级动作，能力 ID `<app>.<动作名>` |
| `kind` | 是 | `query` / `mutation` |
| `input` | 否 | 参数 Schema。对象级动作的输入为 `{id, ...input 的属性}`；`mutation` 另带可选的 `idempotency_key` |
| `output` | 否 | 结果 Schema。给出时执行结果必须符合它，否则返回 `internal` 错误 |
| `risk` | 否 | 默认 `low`；`critical` 时确认前强制重新认证 |
| `confirm` | 否 | 默认 `none`；`human` 需要在确认页确认；`approval` 需要审批（见 [审批型能力](workflows-approvals.md#25-审批型能力capability_-前缀)） |
| `destructive` | 否 | 默认 `true`；只是给 MCP 客户端的提示，不影响确认策略 |
| `mcp.tier` | 否 | 仅应用级动作：`core` / `extended`（默认）/ `hidden` |
| `run.workflow` / `run.script` | 二选一 | 执行体 |

**命名：** 对象级动作名不得使用生成动词，不得与同对象的流转名重复；应用级动作名不得使用 `file` `approval` `job` `catalog` 等领域保留名（第 00 章）。

**授权：** 对象级动作在 `Role.permissions[].actions` 中按动作名授予（数据范围与 `when` 同样适用）；应用级动作在 `Role.spec.appActions` 中授予。

**执行规则：**

- 动作本身不直接读写数据库，执行体只能通过能力访问数据，并以**调用者身份**经过完整的权限检查。动作不能借流程提升权限。
- `kind: query` 的动作只能调用查询类能力。
- 动作**不是原子的**：每个内部写操作是独立事务。带 `idempotency_key` 重放时，已完成的内部调用不会重复执行。
- 执行体内部调用需要人工确认的能力时返回 `confirmation_unavailable`（动作自身的确认在外层已经完成）。
- `run.workflow`：同步执行，流程输入为动作参数（对象级动作另含 `id`），流程输出为动作结果；超时 10 秒。

## 2. `Script`

```yaml
apiVersion: zeokeel.com/v1
kind: Script
metadata:
  name: pricing
  title: 报价算法
spec:
  language: javascript          # 唯一支持的语言
  timeoutMs: 1000               # 默认 1000，上限 10000
  source: |
    async function main(ctx, input) {
      const opp = await ctx.call("crm.opportunity.get", { id: ctx.record.id });
      var discount = opp.stage === "negotiating" ? 0.15 : 0.1;
      return { suggestedDiscount: discount };
    }
```

- 语言：goja 实现的 ECMAScript 5.1 + 大部分 ES6+，支持 `async` / `await`；**不支持** `import` / `export`。
- 必须在顶层定义 `main(ctx, input)`；返回值（或 Promise 的结果）即执行结果，必须能序列化为 JSON。
- 导出为目录时，源码保存为独立的 `scripts/<name>.js`，YAML 中写 `sourceFile: <name>.js`（第 5.3.3 节）。

### 2.1 `ctx`

| 成员 | 说明 |
|---|---|
| `ctx.call(capabilityId, args)` | 调用能力，返回 Promise；失败时 reject，错误带 `code` 与 `message`（见 [错误码](../dev/errors.md)） |
| `ctx.record` | 对象级动作中为 `{id}`；应用级动作中不存在 |
| `ctx.user` | `{id, roles, departments, primaryDepartment}` |
| `ctx.now` | 调用开始时间，RFC 3339 字符串 |
| `ctx.log(message)` | 写入调用日志 |

脚本中没有 `require`、模块、定时器、网络、文件系统、环境变量和 `console`；访问数据的唯一途径是 `ctx.call`。

### 2.2 限制

| 项目 | 限制 |
|---|---|
| 执行时间 | `timeoutMs`，默认 1000，上限 10000；超时返回 `unavailable` |
| 源码大小 | ≤ 64 KB |
| 输入、输出 | 各 ≤ 1 MB（JSON） |
| `ctx.call` | 每次执行 ≤ 100 次 |
| `ctx.log` | 每次执行 ≤ 100 条，每条 ≤ 1 KB |
| 调用栈深度 | 256 |
| 内存 | 不限制 |

（第 5.9.2、11.8 节）

保存时检查脚本里字面量写出的 `ctx.call("<能力 ID>", {...})`：写死的能力 ID 是否存在、写死的参数是否符合能力的输入定义，错误消息写明脚本中的第几行；用变量传入的参数只能在运行时检查。见 [DSL 基础：过了检查能保证什么](dsl-basics.md#412-过了检查能保证什么)。

- P0 中脚本只能由动作运行；流程中的 `run: script` 为 P1（第 5.7.1 节）。
