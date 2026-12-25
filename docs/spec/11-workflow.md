# 11 流程引擎

流程引擎包含六个部分：任务队列、outbox、事件分发、Open Workflow 执行器、审批引擎、脚本运行时。全部基于 PostgreSQL，不依赖外部中间件。

## 11.1 任务队列

### 11.1.1 表结构

`platform.job`（`platform` schema，所有应用共用）的 DDL 与索引定义在第 4.5.7 节，本章只规定其使用方式。主要列：

| 列 | 说明 |
|---|---|
| `queue` | `default` \| `outbox` \| `webhook` \| `workflow` \| `backfill` \| `import` \| `maintenance` |
| `kind` | 处理器名，如 `workflow.step`、`search.index`、`webhook.deliver` |
| `app_key` | 应用任务为应用 key；平台任务为空 |
| `payload` | 处理器输入 |
| `priority`、`run_at` | 越大越先；最早执行时间 |
| `attempts`、`max_attempts` | 已尝试次数；上限（默认 10） |
| `releases` | 优雅退出时归还的累计次数（11.1.2，ADR-474）；续推进时清零 |
| `status` | `queued` \| `running` \| `succeeded` \| `failed` \| `cancelled` |
| `locked_by`、`locked_until` | 持有租约的实例 ID、租约到期时间 |
| `unique_key` | 去重键；唯一索引 `ux_job_unique` 只约束 `status IN ('queued','running')` 的行 |
| `created_by` | 发起任务的用户 ID（导出、导入、批量等用户任务）；系统任务为 `system` 用户 ID |
| `result` | 处理器的结果（例如导出文件的 `fileId`、批量操作的成功数和失败明细），≤ 1 MB |
| `progress` | 进度，`{"done": n, "total": m, "message": "…"}`，处理器在每批次后更新 |
| `last_error`、`created_at`、`finished_at` | |

**所有权：** `<app>.job.get` / `cancel` 只允许 `created_by` = 当前用户或应用 `admin`（且 `app_key` = 该应用）；`platform.job.list` / `get` / `cancel` / `retry` 只允许 `created_by` = 当前用户或 `platform_admin`（第 8.11 节）。`result` 中的下载链接同样只对这些用户返回。

### 11.1.2 取任务

```sql
UPDATE platform.job SET status = 'running', locked_by = $instance,
       locked_until = now() + interval '60 seconds', attempts = attempts + 1
 WHERE id IN (SELECT id FROM platform.job
               WHERE queue = $q AND status = 'queued' AND run_at <= now()
               ORDER BY priority DESC, run_at
               LIMIT $n FOR UPDATE SKIP LOCKED)
RETURNING *;
```

- 唤醒：新任务入队时 `NOTIFY zeokeel_jobs, '<queue>'`；另每 1 秒轮询一次。
- 租约：所有处理中的任务自取得租约起每 20 秒续约（`UPDATE … SET locked_until = now() + interval '60 seconds' WHERE id = $id AND locked_by = $instance AND status = 'running'`）；续约影响 0 行时，处理器必须立即停止（租约已丢失或任务已取消）。续约持续出错（数据库不可用）、到下一次续约前租约就会过期时，同样按失去租约停止处理器（ADR-507）。续推进（11.4.2）的新去重键已被另一条排队中或运行中的任务占用时，本任务直接标记成功，不停在 `running` 等租约过期重跑（ADR-507）。实例崩溃时，租约过期的任务由清理器改回 `queued`（`attempts` 已达上限时改为 `failed`）。
- 重试：指数退避 `min(2^attempts 秒, 1 小时)` + 0–20% 随机抖动；`webhook` 队列的上限为 6 小时。达到 `max_attempts` 后为 `failed`，用户任务通知 `created_by`，系统任务通知平台管理员。通知用业务语言（ADR-102）：标题 "后台任务执行失败：<任务业务名>"，正文写所属应用的名称（不写标识，测试版注明 "（测试版）"，ADR-141）与任务编号前 8 位；错误原文只进日志与任务记录（"审计与任务" 中查看），提交人只看到业务错误（`contract.Error` 且非 `internal`）的原因。测试版任务的失败通知按正式版应用发送，不按测试环境通知拦截。
- 归还（ADR-474）：worker 优雅退出时把未完成的任务改回 `queued`，前 3 次（`queue.MaxFreeReleases`）本次尝试不计数；之后的归还计入 `attempts`，已达 `max_attempts` 时改为 `failed`（`last_error` = "多次在实例退出时仍未完成，已停止重试"）并按失败通知，防止每次都跑到实例退出的任务无限循环。续推进（11.4.2）是真实进展，`releases` 清零。
- 错误分类：处理器只对确定不会因重试而成功的错误（参数无法解析、业务本身已判定失败并写回业务状态）返回 `queue.Permanent`；数据库连接、事务冲突等暂时错误必须交给队列重试，不得一律包成永久失败（ADR-474）。
- 并发：每个队列每实例的并发数由配置文件 `worker.concurrency.<queue>` 设置（默认：default 8、outbox 8、webhook 4、workflow 8、backfill 1、import 2、maintenance 1）。
- 清理：`succeeded`、`cancelled` 保留 7 天，`failed` 保留 30 天。
- 每个处理器必须**幂等**（任务可能重复执行）。

### 11.1.3 入队、完成与取消

入队（去重必须写出部分索引的谓词，否则 PG 无法推断冲突目标）：

```sql
INSERT INTO platform.job (id, queue, kind, app_key, payload, priority, run_at, max_attempts,
                          status, unique_key, created_by, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'queued', $9, $10, now())
ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued','running')
DO NOTHING;
```

批量入队（ADR-537）：分发器把一批事件的全部任务以一条语句入队：`WITH ins AS (INSERT INTO platform.job … SELECT … FROM unnest(<各列数组>) … ON CONFLICT … DO NOTHING) SELECT pg_notify('zeokeel_jobs', q) FROM (SELECT DISTINCT unnest(<队列数组>)) d`。去重规则与单条入队相同，批内重复的 `unique_key` 只入队第一条。应用 rw 角色不能 `RETURNING`，因此对本批出现的每个队列都发通知（全部被去重时只是一次空唤醒）。

完成与失败（必须校验租约，防止租约过期后被其他实例重新取走的任务被旧处理器覆盖）：

```sql
-- 成功
UPDATE platform.job SET status = 'succeeded', result = $result, finished_at = now(),
       locked_by = NULL, locked_until = NULL
 WHERE id = $id AND locked_by = $instance AND status = 'running';

-- 失败（可重试）
UPDATE platform.job SET status = CASE WHEN attempts >= max_attempts THEN 'failed' ELSE 'queued' END,
       run_at = now() + $backoff, last_error = $err,
       finished_at = CASE WHEN attempts >= max_attempts THEN now() END,
       locked_by = NULL, locked_until = NULL
 WHERE id = $id AND locked_by = $instance AND status = 'running';
```

- 影响 0 行表示租约已丢失或任务已被取消：丢弃本次结果（处理器幂等，由持有租约的实例负责）。
- 处理器的业务写入与完成 UPDATE 可以在同一事务中提交时，必须在同一事务中提交。这只适用于只写平台表的处理器（`zeokeel_platform_rw`）；应用处理器的业务写入以 `zeokeel_app_<key>_rw` 执行，而它对 `platform.job` 没有 `UPDATE`，因此分两个事务（先业务、后完成 UPDATE），依靠幂等（幂等键、`unique_key`、`trigger_key`、`executed_at` 等）保证重放安全。
- **取消**：`queued` 的任务直接置为 `cancelled`；`running` 的任务同样置为 `cancelled`，处理器在下一次续约或每批次检查点发现影响 0 行后停止。已按批次提交的效果不回滚（导入、批量操作的 `result` 中记录已处理的条数）。

## 11.2 Outbox

- 业务事务中需要的副作用（事件、通知、Webhook、流程触发、检索索引）写入 `app_<key>_sys.outbox`，与业务数据同一事务提交。

```sql
CREATE TABLE app_<key>_sys.outbox (
  id          uuid PRIMARY KEY,        -- UUIDv7
  event       jsonb NOT NULL,          -- CloudEvent
  created_at  timestamptz NOT NULL,
  dispatched_at timestamptz
);
CREATE INDEX ix_outbox_pending ON app_<key>_sys.outbox (id) WHERE dispatched_at IS NULL;
```

- 写入后 `NOTIFY zeokeel_outbox, '<key>'`（随事务提交发出）；另每 1 秒轮询一次。写入与通知是同一条语句：`WITH o AS (INSERT INTO … outbox … RETURNING 1) SELECT pg_notify(…) FROM o`（ADR-537）。
- **分发器**（worker）对每个应用在**一个事务**中执行：
  1. `SELECT pg_try_advisory_xact_lock(hashtextextended('zeokeel:outbox:' || <应用 key>, 0))`；返回 false 时说明其他实例正在分发该应用，结束本事务。
  2. 读取一批未分发事件（`WHERE dispatched_at IS NULL ORDER BY id LIMIT 500`）。
  3. 按当前快照对每个事件计算匹配的订阅者（11.3），为每个（事件，订阅者）生成一条 `platform.job`，`unique_key = <outbox id>:<订阅者名>`，整批以 11.1.3 的批量入队语句一次写入。
  4. `UPDATE … SET dispatched_at = now()`。
  5. 提交。
- 整个分发事务以 `zeokeel_app_<key>_rw` 执行，不切换角色（它持有 `platform.job` 的 `INSERT` 与列 `unique_key`、`status` 的 `SELECT`，足以执行 11.1.3 的入队语句，第 4.2.2 节）。
- 订阅者的处理一律在任务中执行，必须幂等。分发器崩溃时事务回滚，事件保持未分发，下次重新分发；不会丢失，也不会生成重复任务。
- 禁止在池化连接上持有会话级 advisory lock；本章所有 advisory lock 都使用事务级的 `pg_try_advisory_xact_lock`。
- 已分发的记录保留 3 天后删除。

## 11.3 事件分发

- 订阅者（订阅者名用于任务的 `unique_key`）：

| 订阅者名 | 条件 | 任务 |
|---|---|---|
| `workflow.trigger:<Workflow 稳定 ID>` | 事件匹配该 Workflow 的 `schedule.on` | 创建流程实例并推进（`workflow` 队列）。以 `INSERT … ON CONFLICT (trigger_key) DO NOTHING` 创建实例（`trigger_key = <outbox id>:<Workflow 稳定 ID>`）；已存在时不再创建，只确保其推进任务存在（11.4.2） |
| `workflow.listen` | 应用中存在 `waiting` 的实例 | 查找 `waiting_for` 与事件匹配的实例，为每个实例创建推进任务（`unique_key = <实例 ID>:<outbox id>`） |
| `notify` | 审批、提及等需要站内通知的事件 | 生成站内通知 |
| `webhook:<名称>`（P1） | 事件类型在该 Webhook 的 `events` 中 | 投递到外部地址（`webhook` 队列，11.7） |
| `search.index` | 记录事件，且对象声明了 `search.fields`（P1） | 更新 `search_doc`（第 13.2 节） |
| `agent.routine.event`（cmd 登记，ADR-284） | 记录 created / updated / transitioned 事件，且该 应用/对象 上有启用的事件触发定时任务（每实例 30 秒刷新）；测试环境与 `zeokeelnoautomation` 事件不匹配 | 以员工身份判定条件后为匹配的定时任务建助理任务（第 21.13.2 节） |
| `approval.execute` | `com.zeokeel.approval.completed` 且实例 `approved` | 执行审批的 `purpose`（11.5.2 第 4 条） |

- **IM 工作通知（`notify.im`，ADR-084）：** `notify` 订阅者（任务 `notify.deliver`）写入站内通知、入队通知渠道推送（`notify.channel`）之后，在同一平台事务中为接收人所在的每个 "开启工作通知" 的 IM 身份源（第 9.1.2 节 `messaging = true`，通知类别在 `messageKinds` 中）入队一个 `notify.im` 任务（`unique_key = <notify.deliver 任务 ID>:im:<IdP ID>`）。目标经注入的 `workflow.IMDirectory`（第 3.3 节）读取：启用的、`kind ∈ {wecom, dingtalk, feishu}` 且 `messaging = true` 的 IdP，以及接收人中在职且有 `im_user_id` 的用户。任务载荷只含 IdP ID、接收人平台用户 ID、类别、标题、正文、链接与轮次，不含密钥与 `im_user_id`；处理时重新读取目标（关闭工作通知或接收人不再可推送时直接完成）。测试环境（`env = test`）不入队。
  - 卡片：标题、正文（截断）与 "查看" 按钮，链接为 `<public_url>` + 站内路径（规则与前端 `notificationPath` 相同，两端共用 `test/fixtures/notification_links.json`；无法打开的链接指向 `/me/notifications`）。企业微信 `message/send`（`textcard`，每次 ≤ 1000 人）；钉钉 `corpconversation/asyncsend_v2`（`action_card`，每次 ≤ 100 人）；飞书 `im/v1/messages?receive_id_type=user_id`（`interactive` 卡片，逐人，并发 ≤ 5）。
  - 失败处理：单人错误（用户不存在、不在应用可见范围、企业微信返回的 `invaliduser`）记入结果 `invalid`，不重试；网络错误、HTTP 非 2xx、令牌失效等可重试错误：一个都没发出时任务失败、按第 11.1 节重试；部分已发出时为其余接收人入队补发任务（`unique_key = <任务 ID>:retry`，1 分钟后，最多 5 轮），不重复发送已成功的人。站内通知始终保留，是推送失败时的兜底。任务结果 `{sent, invalid?, failed?, retryJob?, error?}`。
  - 个人偏好（ADR-093）：`notify.deliver` 在写入站内通知的同一事务中读取接收人对该类别的偏好（`platform.notify_pref`，第 4.5.5 节）。站内通知总是写入；IM 只推给偏好包含 `im` 的接收人（没有偏好记录时按默认值：`approval`、`mention`、`sla`、`agent_waiting` 推送，`automation`、`system`、`agent_task` 不推送；IdP 的 `messageKinds` 含 `approval` 时视为也含 `agent_waiting`，ADR-244）；邮件发给偏好包含 `email` 的接收人，没有偏好记录时按发送方要求（`Notification.Email`）。群机器人渠道（`notify.channel`）不受个人偏好影响。
  - 平台写入的个人通知（助理在等你，ADR-244）：平台在自己的事务中写入站内通知后，以 `Notification.InAppWritten = true` 入队 `notify.deliver`，处理器不再写站内通知，只按偏好推送 IM 与邮件（不推群机器人渠道）。
- 不推送：离职交接给管理员的提醒（直接写入站内通知，第 9.4.2 节）与 `platform.notification.send`（流程的 notify 动作）目前只写站内通知并按通知渠道推送，不发 IM 工作通知。
- **不保证顺序。** 不同任务并发处理，同一记录的多个事件可能乱序处理。记录事件的 `data.record` 中带 `row_version`；需要最新状态的订阅者必须丢弃过期事件或直接读取记录的当前状态：
  - `search.index`：不使用事件中的记录内容，重新读取记录当前值建索引（记录已删除则删除索引），天然与顺序无关；
  - `notify`、`webhook`：按事件发送，不保证到达顺序，接收方用 `row_version` 和事件 `time` 判断；
  - `workflow.trigger`：每个事件独立触发一个实例。
- **事件匹配**：Open Workflow `listen.to` / `schedule.on` 中的 `with` 对 CloudEvent 上下文属性（`type`、`source`、`subject` 等）做**相等匹配**，对 `data` 做**子集匹配**（`with.data` 中的每个键在事件 `data` 中存在且相等，递归应用于对象；数组按整体相等比较）。平台**不支持**规范允许的正则匹配、运行时表达式匹配和 `correlate`；DSL 中使用时校验失败。
- 流程链深度：事件中携带 `zeokeeldepth` 扩展属性计数，见 11.4.3。

## 11.4 Open Workflow 执行器

### 11.4.1 实例表

```sql
CREATE TABLE app_<key>_sys.flow_instance (
  id            uuid PRIMARY KEY,
  workflow_id   text NOT NULL,          -- Workflow 资源稳定 ID
  dsl_version   bigint NOT NULL,        -- 启动时的 DSL 版本号，实例的流程定义始终按此版本解释
  status        text NOT NULL,          -- running | waiting | completed | faulted | cancelled
  input         jsonb NOT NULL,         -- 触发事件或调用输入
  context       jsonb NOT NULL,         -- Open Workflow 的 $context（只含流程 export.as 写入的内容）
  state         jsonb NOT NULL DEFAULT '{}',  -- 执行器内部状态（任务栈、for 下标、try 计数、上一个任务的输出、触发事件、链深度），不暴露给表达式
  position      text NOT NULL,          -- 当前任务的 JSON Pointer，如 "/do/1/notifyFinance"
  waiting_for   jsonb,                  -- listen 的匹配条件，或 wait 的唤醒时间
  run_as        uuid NOT NULL,          -- 执行身份：system 用户 ID，或 initiator 模式下的触发者
  trigger_key   text UNIQUE,            -- "<outbox id>:<Workflow 稳定 ID>" 或 "cron:<Workflow 稳定 ID>:<计划时间>"；同一触发只创建一个实例。
                                        -- 被 Action 同步调用的实例为 NULL（以实例 ID 去重，11.4.2）
  started_at    timestamptz NOT NULL,
  updated_at    timestamptz NOT NULL,
  error         jsonb
);
CREATE INDEX ix_flow_instance_waiting ON app_<key>_sys.flow_instance (workflow_id) WHERE status = 'waiting';

-- 按 instance_id 哈希分为 32 个分区 flow_step_p00…p31（ADR-533）
CREATE TABLE app_<key>_sys.flow_step (
  instance_id   uuid NOT NULL REFERENCES app_<key>_sys.flow_instance(id),
  seq           int NOT NULL,
  position      text NOT NULL,
  task_type     text NOT NULL,
  status        text NOT NULL,          -- succeeded | failed | skipped
  input         jsonb, output jsonb, error jsonb,
  started_at    timestamptz NOT NULL, finished_at timestamptz,
  PRIMARY KEY (instance_id, seq)
);
```

### 11.4.2 执行模型

- 每个可推进的实例对应一个 `workflow.step` 任务（`payload = {instance_id, seq}`，`unique_key = <实例 ID>:<flow_step.seq 下一序号>`）。处理器加载实例（`SELECT … FOR UPDATE`），连续执行任务直到遇到以下情况之一，然后保存状态并提交：
  - `wait` / `listen`：状态改为 `waiting`；
  - 调用外部系统的任务（`call: http`）：每次外部调用前保存状态，调用结果写入后再继续；
  - 连续执行超过 50 个任务或 5 秒：保存并让出（防止长时间占用）；
  - 结束或出错。
- **续推进不新插入任务：** 处理器需要继续推进（让出、`wait` 唤醒、`retry` 退避、`listen` 超时）时，**不得**为同一实例新插入任务（当前任务仍为 `running`，`ux_job_unique` 会使 `ON CONFLICT … DO NOTHING` 静默丢弃新任务）；而是用下面的语句代替完成 UPDATE，把**当前任务行**改回 `queued`：

  ```sql
  UPDATE platform.job
     SET status = 'queued', run_at = $next_run_at, attempts = 0,
         locked_by = NULL, locked_until = NULL,
         payload = jsonb_set(payload, '{seq}', to_jsonb($next_seq::int)),
         unique_key = $instance_id || ':' || $next_seq
   WHERE id = $id AND locked_by = $instance AND status = 'running';
  ```

  实例状态保存（`zeokeel_app_<key>_rw`）与该语句（`zeokeel_platform_rw`）是两个事务（11.1.3）：先保存实例，再改任务行。
- **推进任务的校验：** 推进任务加载实例后必须校验实例仍处于该任务预期的位置（`payload.seq` 等于实例的下一序号，且实例为 `running` 或 `waiting`）；`workflow.listen` 创建的推进任务另须校验 `status = 'waiting'` 且 `waiting_for` 仍与该事件匹配。不满足时直接成功结束，不做任何修改。
- **触发任务**（`workflow.trigger:*`、定时触发）以 `INSERT … ON CONFLICT (trigger_key) DO NOTHING` 创建实例；已存在时（任务重放）不再创建，只确保其推进任务存在（以 11.1.3 的入队语句插入 `unique_key = <实例 ID>:<下一序号>` 的任务，已存在时被去重）。
- **应用边界：** 以 `system` 身份运行的流程（及其中的 `run: script`）只能调用**本应用**（`<本应用 key>.*`）的能力以及 `platform.notification.send`；调用其他应用或其他平台能力时返回 `forbidden`，DSL 校验对写死的能力 ID 静态拒绝。`system` 的隐式 `rol_admin` 只在发起调用的流程所属应用内有效（registry 第 ⑤ 步按 `Principal.App` 判定，第 10.5 节）。`run-as: initiator` 的流程按触发者本人权限调用其他应用。
- **`call: zeokeel`**（规范形式为默认目录函数 `call: zeokeel:1.0.0@default`，简写 `call: zeokeel` 保存时规范化为完整形式，第 5.7 节）：
  - 通过 `contract.Invoker`（第 3.3 节） 调用能力，`Principal.Channel = ChannelWorkflow`，`Principal.App = <流程所属应用 key>`，`Principal.ClientID = workflow:<Workflow 稳定 ID>`，身份为 `run_as`（`system` 用户在每个应用中隐式拥有 `rol_admin`，第 8.3 节；`initiator` 为触发者本人，按其权限判定）。流程调用不受 OAuth scope 限制，视为拥有全部 scope。
  - 按调用时的**当前**注册表快照调用（不是实例启动时的版本）；参数按当前 Schema 校验，能力不存在或校验失败时该步骤失败（可被 `try` 捕获，否则实例 `faulted`）。
  - 调用需要人工确认的能力（`Confirm = human`，或按第 10.6.2 节需要确认）返回 `confirmation_unavailable`，步骤失败。`Confirm = approval` 的能力创建审批实例，返回 `pending_approval`，作为步骤的正常输出。
  - 能力调用与流程状态保存**不在同一事务**中，因此每次调用都带
    `idempotency_key = hex(sha256(<实例 ID> ":" <position> ":" <for 迭代下标路径> ":" <该任务第几次执行>))`
    其中 "for 迭代下标路径" 为从外到内各层 `for` 的当前下标，用 `/` 连接（不在 `for` 中时为空串）；某层任务列表被 `then` 跳回同一或更早的任务后（如分页查询跳回查询步骤），该层再加一段 `r<跳回次数>`（ADR-505：否则重跑的调用复用幂等键，被当作重复调用而不执行；从未跳回的流程键不变）；"第几次执行" 为 `try` / `retry` 造成的第 n 次执行（从 1 开始）。任务重放时得到相同的键，保证不重复执行。
  - 被 Action 同步调用的流程，其实例 ID 取 `UUIDv5(<外层调用 ID>)`（命名空间为固定的平台 UUID；外层调用 ID 的定义见第 10.7 节），上式中的实例 ID 即为它，因此外层重放得到相同的内部键；实例已存在且已结束时直接返回其保存的输出。
  - 被流程调用的能力必须是 `Kind = query`，或 `Idempotent = true`（`mutation` / `job`），否则 DSL 校验失败；`query` 能力调用时不带幂等键。
- **表达式**：CEL（`evaluate.language: cel`）。CEL 标识符不能含 `$`，规范的运行时参数映射为同名无 `$` 的变量：`input`（实例输入）、`context`（`$context`）、`output`（上一个任务的输出）、`workflow`、`task`、`runtime`；平台扩展 `event`（触发事件的完整信封，等价于 `schedule.read: envelope` 时的 `workflow.input[0]`）、`user`（`run_as` 对应的用户）、`now`。Open Workflow 的 `${ … }` 内写 CEL。与第 5.15.1 节一致。
- **变量映射**：任务的 `input.from`、`output.as`、`export.as` 按 Open Workflow 语义求值（CEL）；`export.as` 的结果写入 `context`，`context` 序列化后超过 11.4.3 的上限时步骤失败。
- **`for` 与 `catch` 的变量**：规范中由 `for.each`（默认 `item`）、`for.at`（默认 `index`）、`catch.as`（默认 `error`）命名的变量，CEL 中不作为顶层变量声明（顶层变量集合固定，见上），而是放在 `task` 中：`task.item`、`task.index`、`task.error`（名称为 DSL 中指定的名字，例如 `for.each: line` 时为 `task.line`）。嵌套时内层同名变量覆盖外层；`task.name`、`task.reference`、`task.input`、`task.output` 为保留名，`for.each` / `for.at` / `catch.as` 使用这些名字时 DSL 校验失败。
- **执行器状态**：解释器的内部状态保存在 `flow_instance.state`，不混入 `context`（`context` 只含流程写入的数据，其大小上限只计 `context`）。
- `wait`：写入 `waiting_for = {"until": "<时间>"}`，并按上文 "续推进不新插入任务" 把当前任务行改回 `queued`、`run_at` 为该时间。
- `listen`：写入 `waiting_for = {"event": <匹配条件>}`；`workflow.listen` 订阅者发现匹配事件时创建推进任务（此时实例没有 `running` 的推进任务，`unique_key = <实例 ID>:<outbox id>`）。等待超时由任务的 `timeout` 设置：有超时时把当前任务行改回 `queued`、`run_at` 为超时时间；该任务届时按上文校验，实例已被事件推进则直接结束。
- `try` / `retry`：按 Open Workflow 语义；重试的退避通过把当前任务行改回 `queued`、设置 `run_at` 体现，不阻塞 worker。
- 版本：实例的流程定义始终按启动时的 DSL 版本解释（`dsl_version` 中的已发布版本不删除；已编译工作流在内存中缓存最近 20 个版本，被未结束实例引用的更早版本按需从 `dsl_version` 重新编译）；其中的 `call: zeokeel` 按上面的规则使用当前快照。
- **被 `Action.run.workflow` 同步调用的流程**（第 5.9 节）：以 **Action 的调用者**身份执行（`run_as` = 调用者，忽略 `zeokeel.com/run-as` 注解；通道仍为 `ChannelWorkflow`）；表达式变量同上（`input` 为动作参数，对象级动作另含 `id`；`user` 为调用者）。在调用请求内同步执行（不经过任务队列，仍写 `flow_instance` / `flow_step`），禁止 `wait` / `listen` / `call: http`（DSL 校验）；总时长上限 10 秒，超时时实例 `faulted`，调用返回 `unavailable`；最终输出按 `Action.spec.output` 校验后返回。
- 定时触发：见 11.6。
- **`run: script`**（P1）：在流程中运行 `Script` 资源（11.8），形式：

  ```yaml
  - price:
      run:
        script:
          language: javascript            # 只能是 javascript（或 js）
          source:
            endpoint: script:pricing      # script:<Script 资源名>；不能用 code 内联代码
          arguments:                      # 可选；值可含 ${ } 表达式；省略时为任务输入
            amount: ${ output.amount }
  ```

  - 参数：`arguments` 求值后作为 `main(ctx, input)` 的 `input`（省略时为任务输入）；`ctx.user` 为流程的 `run_as` 用户，没有 `ctx.record`；`environment`、`stdin` 被忽略。
  - 返回值：`main` 的返回值（JSON）为任务的原始输出，再按 `output.as` / `export.as` 处理。
  - 调用：`ctx.call` 以流程的 `run_as` 与 `ChannelWorkflow` 调用能力（`system` 流程受上面的应用边界限制），链深度 +1；mutation 的幂等键为 `hex(sha256(<该步骤按本节计算的 call: zeokeel 幂等键> ":" <内部调用序号>))`，实例重放时已完成的内部调用不重复执行。
  - 限制与错误：同 11.8（超时、内存、输出大小）；脚本抛出的异常或超时使该任务失败，错误可被 `try` 捕获（`code` 同第 10.5.1 节）。脚本在推进事务中同步执行，不让出；`Script` 名不存在时任务失败（DSL 校验应静态拒绝）。可以出现在被 `Action` 同步调用的流程中。

### 11.4.3 限制

| 项目 | 上限 |
|---|---|
| 单个流程文档的任务数 | 200 |
| `for` 迭代次数 | 1000 |
| 实例 context 大小 | 256 KB |
| 实例运行时长 | 365 天（之后标记为 faulted） |
| 被 Action 同步调用的流程时长 | 10 秒 |
| 同一事件触发的流程链深度（流程 A 的能力调用触发流程 B…） | 5 层；事件中携带 `zeokeeldepth` 扩展属性计数（第 5.7.2 节），超过后不再触发并告警。深度经 `contract.WithChainDepth` / `contract.ChainDepth` 随 `context.Context` 从 workflow 传到 data（第 3.3 节）：流程实例以触发事件的 `zeokeeldepth` 为自身深度，其能力调用的 ctx 深度为该值 + 1，data 写 outbox 时把 ctx 中的深度写入事件 |

## 11.5 审批引擎

### 11.5.1 表结构

```sql
CREATE TABLE app_<key>_sys.approval_instance (
  id             uuid PRIMARY KEY,
  approval_id    text NOT NULL,          -- Approval 资源稳定 ID
  dsl_version    bigint NOT NULL,
  object_id      text,                   -- 能力型审批（第 10.6.4 节）为空
  record_id      uuid,                   -- 同上
  purpose        jsonb NOT NULL,         -- {"type":"transition","name":"win","input":{...}} 或 {"type":"capability"}
  frozen_call    jsonb,                  -- 能力型审批：{capability, args, argsHash, principal:{user_id, client_id, scopes, channel}}
  initiator_id   uuid NOT NULL,
  status         text NOT NULL,          -- running | approved | approved_failed | rejected | withdrawn | suspended
  current_step   text,
  created_at     timestamptz NOT NULL,
  finished_at    timestamptz,
  executed_at    timestamptz,            -- 审批通过后的执行成功提交时间
  CHECK ((object_id IS NULL) = (record_id IS NULL)),
  CHECK (record_id IS NOT NULL OR frozen_call IS NOT NULL)
);
CREATE UNIQUE INDEX ux_approval_instance_record ON app_<key>_sys.approval_instance (object_id, record_id)
  WHERE record_id IS NOT NULL AND status IN ('running','suspended');
CREATE INDEX ix_approval_instance_initiator ON app_<key>_sys.approval_instance (initiator_id, status);

-- 按 instance_id 哈希分为 32 个分区 approval_task_p00…p31，主键 (id, instance_id)（ADR-533）
CREATE TABLE app_<key>_sys.approval_task (
  id             uuid PRIMARY KEY,
  instance_id    uuid NOT NULL REFERENCES app_<key>_sys.approval_instance(id),
  step           text NOT NULL,
  assignee_id    uuid NOT NULL,
  status         text NOT NULL,          -- pending | approved | rejected | transferred | cancelled | returned | cc
  comment        text,
  decided_at     timestamptz,
  created_at     timestamptz NOT NULL,
  due_at         timestamptz,
  substituted_for uuid,                  -- v2：只在测试环境中使用：原审批人不是测试环境成员时改派给发起人，此列记原审批人（第 6.20.4 节）
  branch         text,                   -- 并行分支名（ADR-073）
  kind           text NOT NULL DEFAULT 'approve',  -- approve | cc（抄送）
  delegated_from uuid,                   -- 委托：原审批人（ADR-075）
  field_values   jsonb,                  -- 审批人填写的字段（ADR-073）
  read_at        timestamptz,            -- 抄送已读
  superseded_at  timestamptz             -- 被退回而作废（ADR-074），status 保留原决定
);
CREATE INDEX ix_approval_task_assignee ON app_<key>_sys.approval_task (assignee_id, status);
CREATE INDEX ix_approval_task_instance ON app_<key>_sys.approval_task (instance_id);
CREATE INDEX ix_approval_task_delegated ON app_<key>_sys.approval_task (delegated_from) WHERE delegated_from IS NOT NULL;
```

**审批锁**（写入管道第 6 步）：记录存在 `status IN ('running','suspended')`，或 `status = 'approved' AND executed_at IS NULL` 的实例，且对应 Approval 的 `lockRecord = true` 时，对该记录的写入返回 `record_locked`（422）。

### 11.5.2 流程

1. **创建：**
   - 流转型：写入管道（第 7.5 节）第 8 步通过后，在第 16 步创建实例并加审批锁，发出 `com.zeokeel.approval.requested`，返回 `{status: "pending_approval", approvalInstanceId}`。首次调用**不执行**第 11–15 步（不修改业务数据）。
   - 能力型：确认闸门（第 10.6.4 节）创建实例，`frozen_call` 存冻结的调用。
2. **解析审批人：** 计算第一个满足 `when` 的步骤，按第 5.8 节解析审批人。
   - 发起人不能审批自己发起的实例：解析结果包含发起人时去掉发起人；去掉后为空则按第 9 条挂起。
   - `single`：解析结果必须恰好一人；运行时多于一人时按 `any` 处理，并在应用审计中记录（`approval.single_multiple`）。
   - 为每个审批人创建任务并发送通知。
3. `<app>.approval.decide`（`{taskId, decision: approve|reject, comment}`）：
   - 只有任务的审批人本人可以决定，且任务为 `pending`；
   - decide、withdraw、reassign、transfer、add_signer 的事务第一步执行 `SELECT … FROM approval_instance WHERE id = $1 FOR UPDATE`，在持有实例行锁时更新任务并判定本步是否完成；实例已不是 `running`（reassign 为 `suspended`）时返回 `conflict`。同一实例上的并发决定因此串行化：`all` 模式最后一人的事务一定能看到其他人已提交的决定，`any` 模式先提交的决定生效、后到的返回 `conflict`；任务本身仍以 `UPDATE … WHERE id = $1 AND status = 'pending'` 防重复；
   - `single`：一人决定即完成本步；`any`：任一人同意即完成，任一人拒绝即拒绝；`all`：全部同意才完成，任一人拒绝即拒绝；
   - 本步完成后取消本步其余未决任务，进入下一个满足 `when` 的步骤；没有下一步时实例 `approved`。
4. **实例结束**：发出 `com.zeokeel.approval.completed`（`data` 含 `instanceId`、`initiator`（发起人用户 ID）、`result`，流转型另含 `record`，第 5.7.2 节）。内置订阅者 `approval.execute`（11.3）在任务中执行 `purpose`：
   - `transition`：执行事务先 `SELECT … FOR UPDATE` 锁定实例，只有 `status = 'approved' AND executed_at IS NULL` 时才继续，成功时在同一事务中设置 `executed_at = now()`（保证任务重放不重复执行）。以**系统上下文**（第 8.10 节）执行写入管道：执行第 1、2 步；跳过第 3 步（功能权限与行范围）、第 4 步（row_version 检查）、第 5 步（字段权限）、第 6 步（审批锁）；执行第 7–19 步，其中第 8 步**重新求值** guard、`requiredFields` 与输入校验，第 16 步**不再**创建审批。`updated_by` 与历史中的操作人记为发起人，审计中同时记录 `system` 与审批实例 ID。
   - `capability`：先确认实例为 `approved` 且 `executed_at IS NULL`；以**发起人**身份（`frozen_call.principal`）、`idempotency_key = approval:<实例 ID>` 重新执行调用管道第 ②–⑥、⑧ 步，跳过第 ⑦ 步（第 10.6.4 节）；能力的 handler 自己开启事务（可能多个），因此不能与 `executed_at` 同事务：调用成功后在另一事务中设置 `executed_at = now()`，任务重放由幂等键去重。
   - **暂时性错误**（`unavailable`、`rate_limited`、`internal`）按任务重试（11.1.2），不改变实例状态；达到 `max_attempts` 后按下一条处理。
   - **失败**（guard 不再满足、校验失败、权限不足等永久性错误，或暂时性错误重试耗尽）：实例状态置为 `approved_failed`，释放审批锁，向发起人发送失败通知（含错误信息）；发起人可以重新发起流转或调用（产生新的实例）。过账（第 7.14 节）在执行事务中运行，失败（如 "预算余额不足"、"未找到对应的预算：…"）属于永久性错误：业务数据与单据状态整体回滚，`approval.decide` 本身已成功返回，实例置为 `approved_failed`，通知正文即 data 返回的业务文案。
5. 拒绝：按 `onReject` 处理（`back_to_initiator`：实例 `rejected`，发起人可修改后重新提交；`back_to_previous`：回到上一步；`terminate`：实例 `rejected`，不可重新提交）。实例结束（`rejected`、`withdrawn`）即释放审批锁。
6. 撤回（`withdraw`）：发起人在任何审批人决定之前可撤回（`allowWithdraw`）。
7. 转交（P1）：审批人把任务转给另一个用户（不能转给发起人或自己）。加签（P1）：在当前步骤后插入一个临时步骤。界面见第 12.3.7 节（ADR-110）。
8. 超时（P1）：`due_at` 到期时按 `timeout.action` 处理。
9. 审批人为空：实例 `suspended`，通知应用管理员；管理员通过 `<app>.approval.reassign` 指定审批人（不能指定发起人）后继续。挂起的实例由应用管理员用 `list_instances {role: "all", status: "suspended"}` 列出（审批中心"已挂起"页签，ADR-110）。
11. **组织审批（ADR-072～075，第 5.8.1 节）：**
    - 进入含链式审批人的步骤时经 `workflow.Directory` 一次性解析并展开为子步骤，记入实例 `purpose.inserted`（与加签相同的机制，子步骤带 `chainOf`），父步骤记入 `purpose.expanded` 不再执行。
    - 并行步骤为每个分支的审批人创建带 `branch` 的任务；本步完成判定按分支分组，取消、超时与转交只作用于本分支。
    - 抄送创建 `kind = 'cc'`、`status = 'cc'` 的任务并通知，不参与判定；抄送人可经 `approval.get` 以摘要视图读记录（同第 10 条的待办审批人），首次读取写 `read_at`。
    - 审批人填写字段：`approval.decide` 的 `fieldValues` 只能包含本步 `editableFields`，同意时 `approverRequired` 必须有值（缺失返回 `validation_failed`，`details.field` 为字段名）；workflow 经 `ApproverFieldsWriter`（cmd 注入，data 实现）在 data 的写事务中先执行任务决定（含实例行锁）再以系统上下文、发起人身份写记录（跳过审批锁与字段权限，执行校验与审计），两者同一事务提交。值同时存入任务的 `field_values`。
    - 退回（`<app>.approval.return_to {taskId, step, comment}`）：只在 `onReject.to: any_previous` 时可用；目标为已完成的步骤或 `initiator`。当前步骤的待办置为 `returned`（退回人）或 `cancelled`，目标步骤及之后已决定的任务置 `superseded_at`（保留原决定），实例回到目标步骤重新解析审批人；退回发起人等同拒绝到发起人，`resubmit: to_returner` 时重新提交直接回到退回时的步骤。`purpose.returns` 记录退回历史，写应用审计 `approval.return`。
    - 委托：创建待办时若审批人在 `platform.approval_delegate` 的有效期内且范围包含本应用（`Directory.ActiveDelegate`），任务改派给受托人并记 `delegated_from`；受托人是发起人或本人时不委托，不链式委托；`allowDelegate: false` 关闭。委托人在 `approval.list_tasks {delegated: true}` 中看到被代办的任务。
    - 审批通过后执行（第 4 条）失败的语义不变：`approved_failed`。
10. **审批人的读权限（P0）：** 审批人在其任务为 `pending` 期间，可以通过 `<app>.approval.get` 读取关联记录除敏感字段（`x-zeokeel-sensitive`）以外的全部字段，不经过行级与字段级权限；任务结束后 `approval.get` 只返回记录的 `titleField`。这一访问只通过 `approval.get` 的记录摘要提供，不改变 `<obj>.get` / `query` 的权限。发起人按其自身读权限看到记录；应用 `admin` 看到全部。每次读取写应用审计。
    - **组成明细（ADR-060）：** 关联记录的对象有组成关系时，摘要以关系名为键（如 `record.lines`）附带明细数组：按 `orderBy`（缺省 `created_at`、`id`）排序，最多 `maxItems` 行；与表头使用同一可见范围——待办审批人去掉明细的敏感字段，发起人按其自身读权限（明细读权限即父记录读权限，第 8 章），`admin` 全部，任务结束后（只返回 `titleField`）不含明细。读审计的 `field_reads` 包含实际返回的明细敏感字段。`approval.get` 的输出 schema 中 `record` 为对象，原样透传，不需改动。

### 11.5.3 审批能力

| 能力 | 说明 |
|---|---|
| `<app>.approval.list_tasks` | 我的待办（`status`、对象过滤；`kind: cc` 为抄送我的；`delegated: true` 为委托他人代办的） |
| `<app>.approval.list_instances` | 我发起的、我参与的 |
| `<app>.approval.get` | 实例详情：步骤（含子步骤 `chainOf`、并行分支 `parallel`、抄送 `cc`、可填字段）、任务、意见、关联记录摘要（11.5.2 第 10 条）；当前用户有待办时另给 `returnTargets`、`fieldSchema`；`returns` 为退回历史 |
| `<app>.approval.decide` | 同意 / 拒绝；可带 `fieldValues`（审批人填写字段，11.5.2 第 11 条） |
| `<app>.approval.return_to` | 退回到已完成的步骤或发起人（`onReject.to: any_previous`，ADR-074） |
| `<app>.approval.withdraw` | 撤回 |
| `<app>.approval.transfer` | 转交（P1） |
| `<app>.approval.add_signer` | 加签（P1） |
| `<app>.approval.reassign` | 应用管理员为挂起的实例指定审批人 |

授权要求见第 8.11 节。

**Agent 代为审批：** `approval.decide` 通过 MCP 调用时默认需要人工确认（第 10.6.2 节第 4 条；能力本身的 `Confirm` 为 `none`，界面上的审批不需要确认）；应用可在 `Application.spec.mcp.approvalDecideConfirm`（`human` \| `none`，第 5.4 节）中改为 `none`。

## 11.6 定时任务

- `Workflow.spec.schedule.cron`：cron 表达式（`adhocore/gronx` 解析），按应用时区（`Application.spec.timezone`）。保存时必须校验恰好 5 个字段（gronx 本身接受 6 / 7 段，含秒和年），否则 DSL 校验失败。
- 计算下次触发时间：以 `time.Now().In(<应用时区>)` 为参考时间调用 `gronx.NextTickAfter`（gronx 的计算使用参考时间所带的时区；不得使用服务器本地时区）。
- 平台内置定时任务（下表）的时间按部署配置 `server.timezone`（默认 `Asia/Shanghai`）解释，不使用服务器本地时区。
- 调度器（worker）每分钟执行一次，在一个事务中：`pg_try_advisory_xact_lock(hashtextextended('zeokeel:scheduler', 0))` 取得锁（取不到说明其他实例正在调度，跳过本次）→ 对每个定时流程和平台内置任务读取上次触发时间 → 计算到期的触发 → 入队（`unique_key = <调度键>:<计划时间>`；定时流程的触发任务以 `trigger_key = cron:<Workflow 稳定 ID>:<计划时间>` 创建实例，11.4.2）→ 更新上次触发时间 → 提交。每个定时项在自己的保存点（SAVEPOINT）中执行：单项出错时回滚到保存点、记 error 日志（带调度键）并跳过，其他项照常触发（ADR-474）。
- 上次触发时间存在 `platform.schedule_state`：

```sql
CREATE TABLE platform.schedule_state (
  key           text PRIMARY KEY,        -- "wf:<应用 key>:<Workflow 稳定 ID>:<cron 摘要>" 或 "sys:<内置任务名>"（见下文）
  last_fire_at  timestamptz NOT NULL     -- 最近一次已入队的计划时间
);
```

- **停机期间错过的触发只补最近一次**：从 `last_fire_at` 起计算，若有多个计划时间 ≤ 当前时间，只为其中最晚的一个入队。新建或修改 cron 的流程从发布时间开始计算。
- **cron 修改后重置起点**：定时流程的调度键带 cron 表达式与时区的摘要：`wf:<应用 key>:<Workflow 稳定 ID>:<hex(sha256(<cron> " " <时区>)) 前 8 个字符>`。修改 cron 或应用时区后调度键随之改变，调度器找不到该键的行时按新建处理：写入 `last_fire_at = 当前时间`、本次不触发，因此不会按旧的上次触发时间补发。调度器在同一事务中删除不再对应任何定时项（流程已删除、cron 已修改、应用已删除）的 `wf:` 行；`sys:` 键不变。
- 平台内置定时任务：

| 任务 | 时间 |
|---|---|
| 回收站清理（字段与对象回收站；记录软删除超过 `retention.trashDays` 后物理删除） | 每天 03:00 |
| 别名期满清理（改名旧名超过 `retention.aliasDays`；只改快照元数据，写 `reason = alias_expiry` 的快照并发 `snapshot_changed`，第 6.5 节第 5 条） | 每天 03:00 |
| 审计、调用日志、出网记录、助理行为记录、历史的分区维护（使用 migrator 池，以各表 owner 角色执行，见第 15.10 节；`zeokeel serve` 启动时另补建一次，只建不删，ADR-525） | 每天 03:30 |
| 运行记录保留（`run_records_retention`：删除超过 `retention.records_days` 的运行记录，见第 15.10.1 节，ADR-527） | 每天 04:50 |
| 幂等记录清理 | 每小时 |
| 过期确认、过期会话、过期授权码与授权请求（`oauth_auth_request`）、过期的登录失败计数清理；超过 10 分钟未上报心跳的 `platform.instance` 行（进程被强制终止，未能在退出时删除，ADR-044） | 每 10 分钟 |
| 附件孤儿标记与删除（第 13.1.3 节第 6 步） | 每天 04:30 |
| `quota_usage` 30 天前的行清理（第 4.5.6 节） | 每天 05:00 |
| 过期的记录共享（`record_share.expires_at`）清理 | 每天 04:00 |
| outbox 已分发记录、已结束任务清理 | 每小时 |
| 组织同步（`org_sync`：检查各 IdP 的 `sync.schedule` 并入队 `idp.sync`，第 9.4.3 节） | 每分钟（各 IdP 默认每天 02:00，可配置） |
| 签名密钥轮换检查 | 每天 |
| 外部服务定时同步（`federation_sync`，P2，第 10.14.9 节） | 每小时第 17 分钟 |
| 服务时限扫描（`sla_tick`：到期置为超时、到预警时刻发预警，第 11.12 节） | 每分钟 |
| 业务行与任务对账（`job_row_reconcile`：知识库整理 `platform.kb_compile`、离职交接 `platform.handover` 仍为 `queued` / `running` 但关联任务已 `failed` / `cancelled` / 结束或不存在的行改为 `failed` 并写原因，之后可以重新排队，ADR-474） | 每 10 分钟 |
| 计费维护（`billing_maintenance`：回收超时预扣、开启当前 UTC 账期并结转 `carry_over`，第 20.5 节） | 每 10 分钟 |
| 个人助理定时任务（`agent_routine_tick`：取到期定时任务，按员工身份直接创建来源为 `routine` 的助理任务并推进下次运行时间；停机错过的只补最近一次；定时任务行 `FOR UPDATE SKIP LOCKED` + 运行记录 `(routine_id, scheduled_at)` 唯一，多实例只触发一次，第 21.13 节，ADR-252；另处理 "收到新待办" 触发与 "日期快到时" 检查，ADR-284） | 每分钟（各定时任务按自己的时间规则与时区） |

- **分区维护**（创建未来分区、`DROP` 过期分区）需要 DDL（使用 migrator 池，以各表 owner 角色执行，见第 15.10 节）：平台表 `SET LOCAL ROLE zeokeel_platform_owner`，应用表 `SET LOCAL ROLE zeokeel_app_<key>_owner`。

## 11.7 Webhook（P1）

- 在 `Application.spec.webhooks`（第 5.4 节）中登记：`name`、`url`、订阅的事件类型 `events`、签名密钥引用 `secretRef`。密钥用 DEK 加密存在 `app_<key>_sys.secret` 中，`secretRef` 指向该记录。
- 每个（事件，Webhook）由分发器生成一条 `webhook.deliver` 任务（`webhook` 队列，订阅者名 `webhook:<name>`，11.3）。
- 投递：HTTP POST，CloudEvents 结构化模式（`application/cloudevents+json`）；签名头 `X-ZeoKeel-Signature: t=<时间戳>,v1=<HMAC-SHA256(密钥, "<时间戳>." + 请求体)>`。
- 出站请求遵守第 16.6 节（只允许 `http://` / `https://`，内网地址允许；重定向次数、超时 10 秒、响应上限 1 MB 均按该节）。响应体只用于记录 `last_error`（截断到 1 KB）。
- CloudEvent 的 `id` = outbox 记录 ID，同一事件的重试使用相同 `id`，接收方据此去重。
- 重试：2xx 为成功；其他状态码、超时、连接错误按任务重试，`max_attempts = 12`，退避 `min(30 秒 × 2^attempts, 6 小时)` + 0–20% 随机抖动（覆盖 11.1.2 的通用退避），累计重试窗口约 24 小时。
- 同一 Webhook 连续失败 100 次（以投递任务的最终失败计）后自动停用并通知应用管理员。状态存在 `app_<key>_sys.webhook_state`（Webhook 定义在 DSL 中，不能保存运行状态）：

```sql
CREATE TABLE app_<key>_sys.webhook_state (
  name                  text PRIMARY KEY,      -- Application.spec.webhooks[].name
  consecutive_failures  int NOT NULL DEFAULT 0, -- 投递成功时清零
  disabled_at           timestamptz,           -- 非空时分发器不再为该 Webhook 生成任务
  updated_at            timestamptz NOT NULL
);
```

  应用管理员重新发布包含该 Webhook 的 DSL（或修改其 `url`、`secretRef`）时清空 `disabled_at` 与计数。

## 11.8 脚本运行时

`Script` 资源（第 5.9 节）由 `dop251/goja` 执行。

**语言：** goja 支持 ECMAScript 5.1 和大部分 ES6+，支持 `async` / `await`，**不支持 ES 模块**（`import` / `export` 是语法错误）。脚本必须定义顶层函数 `async function main(ctx, input) { … }`，平台调用 `main` 并等待其返回的 Promise。

**隔离：**

- 每次执行使用新建的 `goja.Runtime`，在独立的 goroutine 中运行；执行之间不共享任何 JS 状态。
- 全局对象只有 ECMAScript 内置对象和 `ctx`（第 5.9.2 节）；日志只能通过 `ctx.log` 写入（写入流程步骤或调用日志）。不提供 `console`、`require`、定时器、文件、网络或任何 Go 对象。
- `ctx.call(capabilityId, args)` 是脚本访问数据的唯一途径：经 `contract.Invoker` 调用能力，身份与通道同脚本的调用者（Action 的调用者，或流程的 `run_as` 与 `ChannelWorkflow`），同样经过权限检查与确认规则；每次调用是独立事务。mutation 调用自动带幂等键 `hex(sha256(<外层调用 ID> ":" <内部调用序号>))`（第 5.9.1 节），外层重放时已完成的内部调用不重复执行。外层调用 ID：脚本由 Action 执行时按第 10.7 节定义（请求带 `idempotency_key` 时由它派生，否则为请求 ID，不保证重放安全）；在流程中以 `run: script` 执行时为该步骤按 11.4.2 计算的 `call: zeokeel` 幂等键。宿主侧同步完成调用后返回已决议的 Promise；失败时以 JS 异常抛出，异常对象带 `code`（第 10.5.1 节）。

**限制：**

| 项目 | 限制 | 实现 |
|---|---|---|
| 执行时间 | `timeoutMs` 默认 1000，上限 10000 | `time.AfterFunc` 到期调用 `vm.Interrupt`；调用方 `ctx` 取消时同样中断。`ctx.call` 中的时间计入总时长 |
| 调用栈深度 | 256 | `vm.SetMaxCallStackSize(256)` |
| 源码大小 | ≤ 64 KB | 保存时校验 |
| 输入、输出 | 各自序列化为 JSON 后 ≤ 1 MB | 进入和返回时校验；`ctx.call` 的单次返回值同样 ≤ 1 MB |
| `ctx.call` 次数 | 每次执行 ≤ 100 次 | 超过时抛出异常 |
| `ctx.log` | 每次执行 ≤ 100 条，每条 ≤ 1 KB | 超过条数的调用被丢弃，超长的条目截断 |
| 并发 | 每实例同时执行的脚本数 ≤ `max(4, 2 × CPU)` | 超过时排队，排队时间计入执行时间 |

- 中断、超时或超过限制时，脚本调用返回 `unavailable`（超时）或 `invalid_input`（输入输出超限）；流程中的 `run: script` 步骤按失败处理。
- goja 没有内存上限 API，平台**不限制脚本内存**，依靠上表的超时与大小限制；安全文档（第 16 章）中的表述为 "超时、调用栈深度、源码与输入输出大小限制，不限制内存"。

## 11.9 测试环境中的流程（v2）

测试环境（第 6.20 节）中的事件、自动化、审批、定时任务与正式版使用同一引擎，区别如下（完整对照见第 6.20.4 节）：

- 任务与实例带环境：`platform.job.env = 'test'`，`unique_key` 带 `test:` 前缀；实例、outbox、审批存于 `app_<key>_test_sys`。worker 按任务的 `env` 取快照（键 `<key>@test`）与连接角色 `zeokeel_app_<key>_test_rw`。
- 外部副作用由 workflow 拦截：Webhook 投递任务、`call: http`（含 `Connector`）、`call: mcp`、邮件与渠道推送在 `env = test` 时不发出请求，写 `intercepted_effect` 并返回模拟结果；`call: zeokeel` 调用其他应用或平台的非 query 能力（`platform.notification.send` 除外）同样拦截。拦截在执行器调用出站客户端 / `contract.Invoker` 之前判断，判断依据只有任务的 `env` 与 `workflow.CapabilityInfo` 给出的目标能力 `Kind`，不新增注入边。
- 审批人解析结果中不是测试环境成员的用户由发起人代替（`approval_task.substituted_for`），不通知被代替的人。
- 定时触发（`schedule.cron`）在测试环境中照常运行；内置维护任务（第 11.6 节）对测试环境另做：每日删除 30 天前的 `intercepted_effect` 与审计分区。


## 11.10 入站接口（M4，ADR-081、082）

DSL 见第 5.20 节。实现位于流程引擎（`internal/workflow/inbound*.go`），HTTP 端点由 `internal/httpapi` 的 External 处理器提供，经 `ExternalBackend` 接口注入（第 3.3 节）。

- 端点：`POST /hooks/<app>/<name>`（正式版）、`POST /hooks/<app>/<name>/test`（测试版，事件与调用都在测试环境中进行）。名称不合法、应用或接口不存在、接口停用一律 404。
- HTTP 层：请求体在读取时即限制为 1 MiB（超出 413）；客户端地址按 `server.trusted_proxies` 解析 `X-Forwarded-For`（同第 9.2 节）；请求头名称转为小写。响应为 JSON，错误为统一错误结构（第 10.8 节），`Cache-Control: no-store`，429 带 `Retry-After`。
- 引擎处理顺序与返回见第 5.20 节。频率限制是每个接口的进程内令牌桶（每分钟 `rateLimit` 次，突发同值）；多实例部署时总频率为实例数倍，可接受（ADR-081）。
- 身份：`runAs: system` 为系统用户；其他值必须是启用的服务账号（`platform.users.is_service`）的用户名，否则 503（配置错误）。调用的 `Principal` 为 `{UserID, App: <app 引用>, Channel: workflow, ClientID: inbound:<稳定 ID>}`，经 `contract.Invoker` 走完整的写入管道、授权与审计。
- `emit` 事件在应用事务中写 outbox（第 11.2 节），由分发器照常触发订阅流程；事件 ID 为 `dedupe` 的 UUIDv5（无 `dedupe` 时为 UUIDv7）。
- 日志与清理：每次投递写 `inbound_log`（第 4.6.3 节）；系统任务 `inbound_log_cleanup`（`15 4 * * *`）删除正式版与测试版 30 天前的行。
- 邮件（`accept: email`）：网关以 `Content-Type: message/rfc822` 推送原始邮件；平台不内置 IMAP / POP3（ADR-082）。部署示例（Postfix 管道）：`curl --data-binary @- -H 'Content-Type: message/rfc822' -H 'X-Token: <密钥>' https://<host>/hooks/itsm/mail_in`。

## 11.11 公开表单（M4，ADR-086）

DSL 见第 5.21 节，页面见第 12.13 节。外部人员没有账号，所有接口匿名；平台以 `runAs` 身份调用能力。公开表单只在正式版提供。

| 接口 | 说明 |
|---|---|
| `GET /api/public/forms/<app>/<name>` | 表单信息：`{app, form, title, intro, brand: {title, logo, primaryColor, footer}, submitLabel, schema（裁剪后的 JSON Schema，只含白名单字段与展示所需关键字）, uischema?, identity: {mode, emailField}, antiSpam: {honeypot, minSeconds, proofOfWork}, status: bool, open: bool, formToken?, challenge?, expiresAt?}`；`open = false`（已停用或已截止）时不发放 `formToken` |
| `POST …/code` | 输入 `{formToken, email}`：向邮箱发送 6 位验证码（10 分钟有效），返回 `{codeToken, expiresAt}`；同一邮箱每小时 ≤ 5 次，同一 IP 每小时 ≤ 20 次 |
| `POST …/upload` | 输入 `{formToken, field, name, size, mime}`：以 `runAs` 身份调用 `<app>.file.upload`（字段必须是白名单中的 file / multifile 字段），返回其输出与 `ref`；浏览器按第 13.1.3 节直接 PUT 到 `uploadUrl`，提交时字段值填 `ref`。同一 IP 每小时 ≤ 30 次 |
| `POST /api/public/forms/<app>/<name>` | 提交：输入 `{formToken, nonce, values, website（蜜罐）, code?, codeToken?}`，输出 `{recordId, message, statusToken?, statusUrl?}` |
| `GET /api/public/status/<token>` | 进度：`{title, brand, submittedAt, updatedAt, fields: [{name, title, type, value, display}]}` |

- 令牌都是平台签名密钥的 HMAC 签名（各自的签名用途，不能互换），不存库：
  - `formToken = {app, form, 发放时间, challenge, bits}`，2 小时有效；过期或不属于该表单时 400 "页面已过期，请刷新后重新填写"；
  - `codeToken` 绑定 app、form、邮箱与验证码的 HMAC，同一 `codeToken` 错误 5 次后作废（进程内计数）；
  - 上传 `ref` 绑定 app、form、字段、文件 ID 与 `formToken` 的摘要：只能用于同一份表单的同一字段；
  - `statusToken = {app, form, recordId, 到期}`，`statusUrl = <server.public_url>/p/s/<statusToken>`。
- 提交按顺序检查（ADR-086 第 4 条）：表单启用且未截止（403）→ `formToken`（400）→ 蜜罐为空 → 填写耗时 ≥ `minSeconds` → 工作量证明 `sha256(challenge ‖ nonce)` 前 `bits` 位为 0（以上 422）→ 每 IP 每小时（进程内，429）→ 当天总数（`inbound_log`，429）→ 邮箱验证码（422）。被拒绝的提交按表单每秒最多记 1 条日志。
- 写入：只取白名单字段，`ref` 换回文件 ID，再以 `defaults` 的求值结果覆盖；以 `runAs` 身份、`ClientID = publicform:<稳定 ID>` 调用 `<app>.<object>.create`，幂等键为 `sha256("publicform:" ‖ formToken)`，同一份表单重复提交只创建一次。字段校验错误以 `fieldErrors` 返回。成功提示把 `success` 中的 `{字段}` 替换为新记录的显示值（写入能力只返回 `id` 与 `row_version`，含 `{字段}` 时以 `runAs` 身份调用 `<object>.get` 读回新记录，读取失败时该处留空，ADR-089）。身份为 email 时把进度链接发到该邮箱。
- 进度页以 `runAs` 身份 `get` 记录，只返回 `status.fields`（枚举、多选显示为标题）；记录已删除时 404。
- 公开接口另有按 IP 的总体频率限制（每分钟 30 次，突发 20），与表单自身的限制叠加。

## 11.12 服务时限计时（M5，ADR-091）

对象声明 `spec.sla`（第 5.5.13 节）后，平台为每条记录的每个 SLA 维护一行 `sla_clock`（第 4.6.4 节）。

1. **事件驱动：** outbox 分发器为声明了 SLA 的对象的 `record.created` / `updated` / `transitioned` / `deleted` / `restored` 事件入队 `sla.eval`（默认队列，`unique_key = <outbox ID>:sla.eval`）。**只改了 SLA 写回字段的 `updated` 事件不入队**，避免写回引起循环。
2. **处理：** `sla.eval` 在应用 rw 事务中先取记录级 advisory lock（`hashtextextended('sla:<对象 ID>:<记录 ID>', 0)`），读出该记录的各行；事件 `record.row_version` 小于已处理版本时丢弃（乱序的旧事件）。然后对每个 SLA 用事件中的 `record` 依次求值（`now` 为处理时刻，日历为 SLA 的 `calendar`，再为 `Application.spec.calendar`，再为 `default`）：
   - 尚未开始且 `start` 为真 → 开始计时（`started_at = segment_from = now`）；
   - `stop` 为真 → 停止：累计当前运行段，已累计工作时长 ≤ 目标为 `met`（发 `sla.met`），否则 `breached`（发 `sla.breached`；已超时的保持 `breached`，不重复发）；
   - 已停止而 `stop` 不再为真（例如重开）→ 继续计时，已超时的仍为 `breached`；
   - `pause` 为真 → 暂停：累计当前运行段的工作时长，清空截止与预警时刻；为假 → 恢复，开始新的运行段；
   - 运行中：重新求值 `target`，`due_at = AddWorkDuration(segment_from, target − 已累计)`，`warn_at` 为提前 `warnBefore` 的工作时刻；截止时刻已过则立即超时；预警时刻推后时重新允许预警；
   - 记录删除 → `canceled`（已超时的保持 `breached`），恢复后继续计时。
   条件求值出错时跳过该 SLA 并记日志（不改变计时）。处理事务提交后经 `workflow.SLAFieldWriter` 写回 `fields.due` 与 `fields.state`（只写有变化的值；同汇总字段，不递增 `row_version`、不更新 `updated_at`，ADR-101）；写回失败时任务重试（计时已提交，重放为幂等）。
3. **扫描：** 系统任务 `sla_tick` 每分钟对每个有 SLA 的应用（正式版与测试版）执行：`status = running AND (due_at <= now OR (warn_at <= now AND NOT warned))` 的行（`FOR UPDATE SKIP LOCKED`，每次最多 500 行）到期的置为 `breached` 并发 `sla.breached`、写回状态，到预警时刻的标记 `warned` 并发 `sla.warning`。
4. **事件与通知：** 事件 data 见第 5.7.2 节。`onWarn` / `onBreach.notify` 的接收人为通知字段在最近一次求值时的取值（`sla_clock.notify_to`）与角色成员的并集；通知类别 `sla`，站内通知标题为 "即将超时：<记录显示名>（<SLA 标题>）" / "已超时：…"，正文为截止时间，链接到记录；按接收人偏好推送 IM（ADR-093）。
5. **时效：** 计时最多滞后记录变化一个任务调度周期（通常 < 1 秒），超时与预警最多滞后 1 分钟。修改工作日历（时段、时区、特殊日期、导入；ADR-100）时，平台在同一事务中入队平台任务 `sla.recalc`（载荷 `{calendar}`，`unique_key = sla.recalc:<日历名>`）：处理器先重新加载本实例的日历缓存，再对每个有 SLA 的应用（正式版与测试版）中使用该日历的运行中计时（`FOR UPDATE`）按新日历从当前运行段起点重算 `due_at` / `warn_at`（已累计的工作时长不回算），新截止时刻已过的立即置为 `breached` 并发 `sla.breached` 与通知，提交后写回 `fields.due` / `fields.state`。暂停中的计时恢复时按当时的日历计算，已停止的不回算；新建与删除日历不触发重算。

## 11.13 待办索引同步与对账（ADR-092）

工作台、移动端待办页与待办徽标只读平台表 `platform.todo`（第 4.5.5 节），不再逐个应用调用 `approval.list_tasks`。

- **同步：** 审批引擎在改变任务的同一应用事务中（任务创建、决定、转交、改派、撤回、退回作废、超时自动处理与升级、委托、抄送已读、实例结束）入队 `todo.sync`（`queue = default`，载荷 `{instanceId}`，`unique_key = todo:<应用 key>:<实例 ID>:<事务 ID>`，测试环境另加 `test:` 前缀）：同一事务中的多次变更只入队一次，之后事务的变更总会另起任务。`platform.job` 本来就允许应用 rw 角色入队（第 4.5.7 节），应用事务不写平台表。单元测试 `TestEveryTaskMutationEnqueuesTodo` 检查每个执行任务变更语句的函数都调用了同步入队。
- **处理器：** 以应用 rw 角色只读事务读取实例与它的全部任务，换算为待办，再经 `workflow.TodoWriter`（第 3.3 节）以平台 rw 角色 upsert：
  - 审批任务：实例 `running`、任务 `pending` 且未作废 → `open`（`due_at` 为任务到期时间）；`approved` / `rejected` / `returned` → `done`；其余（转交、取消、作废、实例已结束或挂起）→ `canceled`；
  - 抄送：未读 → `open`（`source = cc`），已读 → `done`；
  - `title` 为发起时的标题（没有时为审批名称），`summary` 为 "审批名称 · 步骤名"（抄送为 "抄送 · 审批名称"），`link` 同审批通知（测试环境带 `env: test`），`delegated_from` 为委托的原审批人。内容没有变化时不更新。
- **对账：** 系统任务 `todo_reconcile`（`20 * * * *`）对每个 active 应用（含测试环境）比对 "应为 open 的任务"（进行中实例的待处理审批任务、未读抄送）与 `platform.todo` 中 `open` 的审批与抄送待办：缺少或多出的条目所在实例重新同步，已不存在的任务的待办置为 `canceled`；修正条数写入日志。待办与审批任务之间是秒级最终一致，对账兜底。
- **外部待办：** `platform.todo.push`（第 10.13 节）由平台管理员或服务账号调用，`(system, externalId, user)` 为 upsert；`platform.todo.dismiss` 只对外部待办生效，不回调外部系统。
- **展示：** 停用或删除的应用的待办不列出、不计数。审批与抄送待办点击打开站点审批页（`link`），外部待办在新窗口打开 `url`；测试环境的待办带 "测试版" 标记。
