# 流程与审批

规格依据：第 5.7 节（`Workflow`）、第 5.8 节（`Approval`）、第 11 章（流程引擎）。

- **流程（`Workflow`）**：自动化。由事件、定时或动作触发，调用平台能力完成工作。
- **审批（`Approval`）**：人工任务。由带审批的流转或审批型能力发起。

两者通过事件对接。

## 1. 自动化流程

`spec` 是一份 Open Workflow 1.1.0 文档（也接受 1.0.x），平台约定如下（第 5.7 节）：

1. 表达式语言只用 CEL，必须写 `evaluate.language: cel`；`${ … }` 内写 CEL。平台不支持 jq，是规范的受限子集实现。
2. 变量去掉 `$`：`context`、`input`、`output`、`workflow`、`task`、`runtime`，另有 `event`、`user`、`now`。`for` 的循环变量与 `try.catch` 的错误变量通过 `task.item`、`task.index`、`task.error` 访问。
3. 调用平台能力：`call: zeokeel:1.0.0@default`（可简写 `call: zeokeel`），`with.capability` 为能力 ID，`with.args` 为参数。
4. `document.namespace` 必须等于应用 key；`document.name` 等于 `metadata.name` 中 `_` 换成 `-`；`document.version` 为语义化版本号。
5. 事件过滤只支持对事件属性与 `data` 的相等 / 子集匹配。

### 1.1 事件触发示例

```yaml
apiVersion: zeokeel.com/v1
kind: Workflow
metadata:
  name: on_opportunity_won
  title: 赢单后创建合同并通知财务
spec:
  document:
    dsl: '1.1.0'
    namespace: crm
    name: on-opportunity-won
    version: '1.0.0'
  evaluate:
    language: cel
  schedule:
    on:
      one:
        with:
          type: com.zeokeel.record.transitioned
          subject: crm/opportunity
          data:
            transition: win
  do:
    - createContract:
        call: zeokeel:1.0.0@default
        with:
          capability: crm.contract.create
          args:
            opportunity: ${ event.data.record.id }
            customer: ${ event.data.record.customer }
    - notifyFinance:
        call: zeokeel:1.0.0@default
        with:
          capability: platform.notification.send
          args:
            toRole: crm/finance
            title: ${ "赢单通知：" + event.data.record.name }
```

引用可能为空的字段前先用 `has()` 判断，例如 `if: ${ has(event.data.record.handover_to) }`。

### 1.2 定时触发示例

`schedule.cron` 为恰好 5 个字段的 cron 表达式，按应用时区（第 11.6 节）。摘自内置 CRM 模板：

```yaml
spec:
  schedule:
    cron: '0 9 * * 1-5'          # 每个工作日 9:00
  do:
    - findDue:
        call: zeokeel:1.0.0@default
        with:
          capability: crm.followup.query
          args:
            filter: {field: next_followup_date, op: relative_date, value: today}
            limit: 200
        export:
          as: '${ {"due": output.items} }'
    - remind:
        for:
          each: item
          in: ${ context.due }
        do:
          - send:
              if: ${ has(task.item.owner_id) }
              call: zeokeel:1.0.0@default
              with:
                capability: platform.notification.send
                args:
                  toUsers: ${ [task.item.owner_id] }
                  title: ${ "今日跟进：" + task.item.subject }
```

- 停机期间错过的触发只补最近一次。
- 修改 cron 或应用时区后从发布时间重新计算，不补发。

### 1.3 平台事件

| type（以组名 `zeokeel.com` 为例） | subject | data |
|---|---|---|
| `com.zeokeel.record.created` | `<key>/<对象>` | `{record, actor}` |
| `com.zeokeel.record.updated` | `<key>/<对象>` | `{record, changes, actor}` |
| `com.zeokeel.record.deleted` | `<key>/<对象>` | `{record, actor}` |
| `com.zeokeel.record.restored` | `<key>/<对象>` | `{record, actor}` |
| `com.zeokeel.record.transitioned` | `<key>/<对象>` | `{record, transition, from, to, input, actor}` |
| `com.zeokeel.approval.requested` | `<key>/<审批>` | `{instanceId, record, initiator}` |
| `com.zeokeel.approval.completed` | `<key>/<审批>` | `{instanceId, record, initiator, result}`（`approved` / `rejected` / `withdrawn`） |
| `com.zeokeel.schedule.fired` | `<key>/<流程>` | `{scheduledAt}` |

- `type` 前缀是组名的反转形式（第 5.2.4 节）。
- `data.record` 是写入后的完整记录，值为空的字段不出现；指派负责人产生 `record.updated`，`changes` 中含 `owner_id`。

（第 5.7.2 节）

### 1.4 支持的任务类型

| 任务 | 状态 |
|---|---|
| `do`、`set`、`switch`、`for`（单次最多 1000 次迭代）、`try` / `retry`、`raise`、`wait`（持久化定时器）、`emit`、`listen` | 可用 |
| `call: zeokeel:1.0.0@default` | 可用：调用平台能力 |
| `call: http`（只能调用 `Connector` 中声明的地址）、`run: script`、`run: workflow`、`fork` | P1 |
| `call: mcp` | P2 |
| `call: grpc` / `openapi` / `asyncapi` / `a2a`、`run: container` / `shell` | 不支持，校验报错 |

（第 5.7.1 节）

### 1.5 运行身份与调用规则

- 由 `metadata.annotations["zeokeel.com/run-as"]` 指定：`system`（默认，内置 `system` 用户，拥有本应用的管理员权限）或 `initiator`（触发者身份）。
- 以 `system` 身份运行的流程只能调用**本应用**的能力和 `platform.notification.send`。
- 被调用的能力必须是查询类，或支持幂等；平台自动为写操作带幂等键。
- 只能调用 MCP 可见的能力（`mcp.tier: hidden` 的对象不可调用）。
- 流程无法完成人工确认：调用需要确认的能力时返回 `confirmation_unavailable`，该任务失败（可被 `try` 捕获）。
- 被 `Action` 调用的流程以调用者身份同步执行，不能含 `wait`、`listen`、`call: http`，超时 10 秒。

### 1.6 限制

| 项目 | 上限 |
|---|---|
| 单个流程的任务数 | 200 |
| `for` 迭代次数 | 1000 |
| 实例 context 大小 | 256 KB |
| 实例运行时长 | 365 天 |
| 流程链深度（流程 A 的操作触发流程 B…） | 5 层，超过后不再触发 |

（第 11.4.3 节）

### 1.7 查看与取消流程实例（P1）

"应用管理" 中可以查看流程实例、取消运行中的实例（`<app>.flow.list` / `get` / `cancel`，应用管理员可用）。

### 1.8 保存时的检查

以下问题在保存草稿时就报错，不用等流程运行才发现（第 5.16 节）。

**调用能力的参数**（错误码 `call_args`）：`call: zeokeel` 的 `with.args` 按目标能力的输入定义检查类型、范围、枚举、格式、未知参数与必填。错误定位到具体参数，消息带能力 ID 与期望值，例如：

```
Workflow/daily_stock_check /spec/do/0/find/with/args/limit: 调用 crm.product.query 的参数不符合能力定义：500 大于最大值 200
```

- 本应用的能力按草稿生成定义（与发布后注册的一致），其他应用与平台能力按当前平台上的定义。
- 值为 `${ … }` 表达式的参数（及其下层）、整个 `args` 为表达式、能力 ID 为表达式时，留到运行时检查。
- `call: zeokeel` 必须给出字符串 `with.capability`；`call` 只能是 `zeokeel`（或 `zeokeel:1.0.0@default`）、`http`、`mcp`。

**事件过滤**（`schedule.on`、`listen.to`）：必须写 `one` 或非空的 `any`。

| 过滤项 | 检查 |
|---|---|
| `type` | 平台事件（见 1.3），或本应用某个流程 `emit` 写死的类型 |
| `subject` | `<应用 key>/<名字>`，名字按事件类别是本应用存在的对象、审批、流程或入站接口 |
| `data` 的键 | 只能是这类事件有的键 |
| `transition` / `from` / `to` | `record.transitioned` 事件中必须是该对象状态机的流转名与状态；对象没有状态机时报错 |
| `data.record.<字段>` | 字段存在，取值的类型与枚举可能成立 |
| 审批结果 `result` | 只能是 `approved` / `rejected` / `withdrawn` |

写错这些不会报运行时错误，只会让流程永远不触发，所以保存时就拦下。

**表达式中的 `event`**：事件触发的流程里，`event.<属性>`、`event.data.<键>`、`event.data.record.<字段>` 按订阅的事件类型与对象核对，`event.data.record.amout` 这样的拼写错误会报出来。订阅了多种事件时按它们的并集核对；有自定义事件或没写 `type` 时不核对 `data`。没有 `schedule.on` 的流程引用 `event` 也会报错。

**任务跳转**：`then` 只能是 `continue` / `exit` / `end`，或同一任务列表中的任务名；写错时列出可用的任务名。

### 1.9 分页处理大量记录

查询能力每次最多返回 200 条（`limit` 写 500 会在保存时报 `call_args`）。处理更多记录时用游标分页，并用 `switch` 的 `then` 跳回查询任务（执行器不支持 `while`）。摘自内置资产模板：

```yaml
  do:
    - findAssets:
        call: zeokeel:1.0.0@default
        with:
          capability: asset.asset.query
          args:
            filter: {field: status, op: ne, value: scrapped}
            fields: [id, row_version]
            limit: 200
            cursor: '${ has(context.cursor) ? context.cursor : null }'
        export:
          as: '${ {"assets": output.items, "cursor": output.hasMore ? output.nextCursor : null, "more": output.hasMore} }'
    - refresh:
        for:
          each: a
          in: ${ context.assets }
        do:
          - update:
              call: zeokeel:1.0.0@default
              with:
                capability: asset.asset.update
                args:
                  id: ${ task.a.id }
                  row_version: ${ task.a.row_version }
                  valued_at: ${ string(now) }
    - nextPage:
        switch:
          - more:
              when: ${ context.more }
              then: findAssets
          - done:
              then: end
```

不要只把 `limit` 改成 200：超过 200 条的记录会被漏掉。跳回重跑的任务每一轮使用不同的幂等键，第二页起的写入照常执行（第 11.4.2 节）。

## 2. 审批

### 2.1 示例

```yaml
apiVersion: zeokeel.com/v1
kind: Approval
metadata:
  name: leave_approval
  title: 请假审批
spec:
  object: leave_request
  steps:
    - name: manager
      title: 直属上级
      assignees:
        - managerOf: self.owner_id
      mode: single
    - name: department_leader
      title: 部门负责人
      when: "self.days > 3.0"
      assignees:
        - departmentLeaderOf: self.owner_id
      mode: single
    - name: hr
      title: 人事
      when: "self.days > 5.0 || self.leave_type in ['marriage', 'maternity', 'paternity']"
      assignees:
        - role: hr
      mode: any
  onReject: back_to_initiator              # back_to_initiator | back_to_previous | terminate
  allowWithdraw: true
  lockRecord: true                         # 审批期间记录不可修改
  # timeout:                               # P1
  #   after: 48h
  #   action: remind                       # remind | auto_approve | auto_reject | escalate
```

在对象的状态机中引用它：

```yaml
transitions:
  - name: submit
    title: 提交审批
    from: [draft]
    to: approved
    approval:
      name: leave_approval
```

### 2.2 审批人

| `assignees` 项 | 说明 |
|---|---|
| `user: <用户 ID>` | 指定人 |
| `role: <角色名>` | 应用角色的全部成员 |
| `managerOf: <CEL，结果为用户 ID>` | 该用户的直属上级 |
| `departmentLeaderOf: <CEL，结果为用户 ID>` | 该用户主部门的负责人 |
| `field: <字段名>` | 记录中 user / multiuser 字段的值 |
| `expr: <CEL，结果为用户 ID 列表>` | 表达式 |

| `mode` | 规则 |
|---|---|
| `single` | 一人决定即完成；解析出多于一人时按 `any` 处理并记入审计 |
| `any`（或签） | 任一人同意即完成，任一人拒绝即拒绝 |
| `all`（会签） | 全部同意才完成，任一人拒绝即拒绝 |

- 发起人不能审批自己发起的实例：审批人中包含发起人时去掉发起人。
- 解析结果为空时，实例**挂起**并通知应用管理员，**不会**自动通过；应用管理员通过 "重新指派"（`<app>.approval.reassign`）指定审批人后继续。
- 步骤 `when` 求值出错时视为执行该步骤；审批人表达式出错时该项为空。

（第 5.8、11.5.2 节）

### 2.3 拒绝、撤回、转交、加签

| 操作 | 说明 |
|---|---|
| 拒绝 | 按 `onReject`：`back_to_initiator` 发起人可修改后重新提交；`back_to_previous` 回到上一步；`terminate` 结束且不可重新提交 |
| 撤回 | `allowWithdraw: true` 时，发起人在任何审批人决定之前可撤回 |
| 转交（P1） | 审批人把任务转给另一个用户（不能转给发起人） |
| 加签（P1） | 在当前步骤后插入一个临时步骤 |
| 超时（P1） | 到期按 `timeout.action` 处理 |

### 2.4 审批人能看到什么

审批人在任务待处理期间，可以在审批详情中查看关联记录除敏感字段以外的全部字段（不受其本身的行级、字段级权限限制）；任务结束后只能看到记录的显示名。每次读取都记审计（第 11.5.2 节第 10 条）。

### 2.5 审批型能力（`capability_` 前缀）

`Action.spec.confirm: approval` 的动作执行前需要审批。使用名为 `capability_<能力 ID 去掉 "<app>." 后，点换成下划线>` 的 `Approval`（例如动作 `crm.calc_forecast` 对应 `capability_calc_forecast`），此时 `spec.object` 可以省略，步骤中不能引用 `self`。未定义时由任一应用管理员审批。`capability_` 前缀只能用于这一用途（第 5.8、10.6.4 节）。

### 2.6 通过 MCP 审批

Agent 经 MCP 调用 `approval_decide` 时默认需要用户在确认页上确认；可在 `Application.spec.mcp.approvalDecideConfirm: none` 中关闭（第 11.5.3 节）。
