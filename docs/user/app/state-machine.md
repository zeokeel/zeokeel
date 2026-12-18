# 状态机

规格依据：第 5.5.7 节。状态机定义记录的状态以及状态之间允许的流转。每个流转会生成一个能力（`<app>.<对象>.<流转名>`），在界面上显示为按钮，在 MCP 中是一个工具。

## 1. 示例

```yaml
spec:
  stateMachine:
    field: stage                    # 状态字段，必须是 enum 类型
    initial: lead                   # 新建记录的初始状态
    transitions:
      - name: qualify
        title: 确认需求              # 按钮文字
        from: [lead]
        to: requirement
      - name: quote
        title: 报价
        from: [requirement]
        to: quoting
        guard: "self.lines_total > 0.0"
        guardMessage: 报价前至少需要一条商机明细
      - name: win
        title: 赢单
        from: [quoting, negotiating]
        to: won
        requiredFields: [contract_file]
        approval:
          name: big_deal_approval
          when: "has(self.total) && self.total > 100000.0"
      - name: lose
        title: 输单
        from: ["*"]                 # 除 to 以外的所有状态
        to: lost
        roles: [sales, sales_manager]
        input:                      # 流转时额外输入的参数
          type: object
          required: [lost_reason]
          properties:
            lost_reason: {type: string, title: 输单原因, maxLength: 500}
```

## 2. 键说明

| 键 | 说明 |
|---|---|
| `field` | 状态字段名，必须是 `enum` |
| `initial` | 新建记录的初始状态 |
| `transitions[].name` | 流转名。不得使用生成动词（`query` `get` `create` `update` `assign` `delete` 等），不得与同对象的对象级动作同名 |
| `transitions[].title` | 显示名（按钮文字） |
| `transitions[].from` | 允许的起始状态列表；`"*"` 表示除 `to` 以外的所有状态 |
| `transitions[].to` | 目标状态 |
| `transitions[].guard` | CEL 守卫条件，`false` 或求值出错时拒绝 |
| `transitions[].guardMessage` | 守卫失败时的提示；有 `guard` 时必须提供 |
| `transitions[].requiredFields` | 流转时必须有值的字段（字符串非空、数组非空） |
| `transitions[].input` | 流转参数的 JSON Schema；在 `guard`、`approval.when`、事件 `data.input` 中可用；不存入本对象 |
| `transitions[].approval` | 需要审批：`name`（`Approval` 资源名）、`when`（省略表示总是需要；出错视为需要） |
| `transitions[].roles` | 可执行的角色名列表，与 `Role` 中授予该流转的条目**同时满足**；省略表示不额外限制；应用管理员不受限制 |

## 3. 规则

- 状态字段**不出现**在 `create` / `update` 的输入中：新建时取 `initial`，之后只能通过流转修改（第 5.5.7、8.8 节）。
- 流转能力的输入为 `{id, row_version, ...requiredFields, ...input 的属性, comment?}`（第 10.4.3 节）。
- 执行流转需要：`Role` 中有授予该流转名的条目、记录在该条目的数据范围内、条目的 `when` 为真、满足 `roles`（见 [权限与数据范围](roles-permissions.md)）。
- 流转成功会产生事件 `com.zeokeel.record.transitioned`，可以触发自动化流程（见 [流程与审批](workflows-approvals.md)）。
- 校验第 7 步检查可达性：从 `initial` 到达不了的状态会给出警告。

## 4. 带审批的流转

当 `approval` 生效时（第 11.5.2 节）：

1. 首次调用**不修改**业务数据，而是创建审批实例，返回 `{status: "pending_approval", approvalInstanceId}`，界面提示 "已提交审批"。
2. `Approval` 设置了 `lockRecord: true` 时，审批期间记录不能修改（返回 `record_locked`）。
3. 审批通过后，平台自动执行该流转：重新检查 `guard`、`requiredFields` 与输入；历史中的操作人记为发起人。
4. 若此时条件已不满足（例如守卫不再成立），实例状态变为 "审批通过但执行失败"，释放锁并通知发起人，发起人可以重新发起。

## 5. 在界面上的表现

- 详情页右上角和列表行操作中显示流转按钮，按角色与条件决定是否显示（最终判定在后端）（第 12.3.2 节）。
- 看板视图按状态字段分列，拖动卡片即执行对应流转；不存在对应流转的列不允许放置（第 5.11 节）。
- 视图的 `actions` 列出该视图上显示哪些流转和动作按钮。
