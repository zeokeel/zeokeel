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
apiVersion: paas.example.com/v1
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
          type: com.example.paas.record.transitioned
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

| type（以组名 `paas.example.com` 为例） | subject | data |
|---|---|---|
| `com.example.paas.record.created` | `<key>/<对象>` | `{record, actor}` |
| `com.example.paas.record.updated` | `<key>/<对象>` | `{record, changes, actor}` |
| `com.example.paas.record.deleted` | `<key>/<对象>` | `{record, actor}` |
| `com.example.paas.record.restored` | `<key>/<对象>` | `{record, actor}` |
| `com.example.paas.record.transitioned` | `<key>/<对象>` | `{record, transition, from, to, input, actor}` |
| `com.example.paas.approval.requested` | `<key>/<审批>` | `{instanceId, record, initiator}` |
| `com.example.paas.approval.completed` | `<key>/<审批>` | `{instanceId, record, initiator, result}`（`approved` / `rejected` / `withdrawn`） |
| `com.example.paas.schedule.fired` | `<key>/<流程>` | `{scheduledAt}` |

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

- 由 `metadata.annotations["<api-group>/run-as"]` 指定：`system`（默认，内置 `system` 用户，拥有本应用的管理员权限）或 `initiator`（触发者身份）。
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

## 2. 审批

### 2.1 示例

```yaml
apiVersion: paas.example.com/v1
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
