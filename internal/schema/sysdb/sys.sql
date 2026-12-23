-- 应用系统表（规格第 4.6 节索引、第 6.17 节等）。由迁移引擎在应用创建时以 zeokeel_app_<key>_owner 执行（第 6.19.1 节第 4 步）。
-- 占位符 {{sys}} 为应用系统 schema，{{rw}} 为应用 rw 角色。rw 的权限按第 4.6 节逐表授予（禁止用默认权限）。

-- dsl_version
-- DSL 版本与草稿（第 5.3.3 节）
CREATE TABLE {{sys}}.dsl_version (
  id            uuid PRIMARY KEY,
  version_no    int UNIQUE,                -- DSL 版本号；草稿为 NULL，发布时 = 上一个版本号 + 1
  parent_no     int,                       -- 草稿基于的已发布版本号；首次发布前为 NULL
  status        text NOT NULL,             -- draft | published | superseded | discarded
  content       jsonb NOT NULL,            -- 规范化 JSON：{"resources": [...]}，按 (kind, metadata.name) 排序
  sources       jsonb NOT NULL,            -- {"<资源稳定 ID>": "<原始 YAML 文本>"}：保留注释与键顺序，编辑器回写与导出使用
  content_hash  text NOT NULL,             -- content 的 SHA-256
  migration_id  text,                      -- 发布它的迁移
  created_by    uuid NOT NULL,
  created_at    timestamptz NOT NULL,
  updated_by    uuid NOT NULL,
  updated_at    timestamptz NOT NULL,
  published_by  uuid,
  published_at  timestamptz,
  resources_hash text,                     -- 写 dsl_resource 时 sources 的 md5（ADR-511）；与当前 sources 不符时逐资源行已过期
  CHECK (status IN ('draft', 'published', 'superseded', 'discarded')),
  CHECK ((status = 'draft') = (version_no IS NULL) OR status = 'discarded')
);
-- 每个应用同时最多一个草稿
CREATE UNIQUE INDEX ux_dsl_version_draft ON {{sys}}.dsl_version (status) WHERE status = 'draft';
GRANT SELECT, INSERT, UPDATE ON {{sys}}.dsl_version TO {{rw}};

-- dsl_resource
-- 版本的逐资源原始文本（ADR-511）：与 dsl_version.sources 双写；dsl_version.resources_hash = md5(sources::text) 时两者一致，
-- 读取优先用这里的行，否则（旧程序只改了 sources）回到整份 sources
CREATE TABLE {{sys}}.dsl_resource (
  version_id    uuid NOT NULL REFERENCES {{sys}}.dsl_version (id) ON DELETE CASCADE,
  resource_id   text NOT NULL,             -- 资源稳定 ID（sources 的键）
  source        text NOT NULL,             -- 原始 YAML 文本
  source_hash   text NOT NULL,             -- source 的 SHA-256（只重写变了的资源）
  PRIMARY KEY (version_id, resource_id)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.dsl_resource TO {{rw}};

-- schema_snapshot
-- 物理结构快照
CREATE TABLE {{sys}}.schema_snapshot (
  snapshot_no     bigint PRIMARY KEY,      -- 快照号
  dsl_version_no  int,                     -- 生成该快照时的 DSL 版本号（回填完成、漂移接受沿用当时的版本号）
  migration_id    text,                    -- 产生该快照的迁移；无则为 NULL
  reason          text NOT NULL,           -- provision | publish | backfill_done | drift_accept | alias_expiry
  model           jsonb NOT NULL,          -- 物理模型（6.3）
  created_at      timestamptz NOT NULL
);
GRANT SELECT ON {{sys}}.schema_snapshot TO {{rw}};

-- current_state
-- 当前状态与迁移权（单行）
CREATE TABLE {{sys}}.current_state (
  singleton             boolean PRIMARY KEY DEFAULT true CHECK (singleton),
  snapshot_no           bigint NOT NULL REFERENCES {{sys}}.schema_snapshot (snapshot_no),
  published_version_no  int,               -- 当前发布的 DSL 版本号；首次发布前为 NULL
  open_migration_id     text,              -- 持有迁移权的迁移（6.7）
  fencing_token         bigint NOT NULL DEFAULT 0,
  updated_at            timestamptz NOT NULL
);
GRANT SELECT ON {{sys}}.current_state TO {{rw}};

-- migration
-- 迁移
CREATE TABLE {{sys}}.migration (
  id                text PRIMARY KEY,      -- mig_ + ULID（6.4）
  kind              text NOT NULL,         -- publish | trash_restore | trash_purge | drift_repair
  status            text NOT NULL,         -- planned | approved | running | paused | failed | completed | aborted
  draft_id          uuid REFERENCES {{sys}}.dsl_version (id),
  from_version_no   int,
  to_version_no     int,
  from_snapshot_no  bigint NOT NULL,
  to_snapshot_no    bigint,
  plan              jsonb NOT NULL,        -- 6.6.1 第 7 步
  plan_text         text NOT NULL,         -- 计划的中文说明
  risk              text NOT NULL,         -- low | medium | high | critical
  options           jsonb NOT NULL DEFAULT '{}',
                                           -- {"maintenance": bool, "externalBackupConfirmed": bool,
                                           --  "enumMappings": {...}, "lossyChoices": {...}}
  fencing_token     bigint,                -- 抢占迁移权时取得（6.7）
  phase             text,                  -- 当前阶段（6.8）
  blocked_by        jsonb,                 -- 暂停原因：阻塞会话的 pid、query、xact_start
  error             text,
  created_by        uuid NOT NULL,
  created_at        timestamptz NOT NULL,
  approved_by       uuid,
  approved_at       timestamptz,
  started_at        timestamptz,
  finished_at       timestamptz,
  CHECK (status IN ('planned', 'approved', 'running', 'paused', 'failed', 'completed', 'aborted')),
  CHECK (risk IN ('low', 'medium', 'high', 'critical'))
);
CREATE INDEX ix_migration_created ON {{sys}}.migration (created_at DESC);
GRANT SELECT, INSERT, UPDATE ON {{sys}}.migration TO {{rw}};

-- migration_step
-- 迁移步骤
CREATE TABLE {{sys}}.migration_step (
  migration_id  text NOT NULL REFERENCES {{sys}}.migration (id),
  seq           int NOT NULL,              -- 拓扑排序后的序号
  phase         text NOT NULL,             -- expand | online | switch | backfill | contract | purge
  txn_group     int,                       -- 同组步骤在一个事务中执行；online、回填为 NULL
  kind          text NOT NULL,             -- create_table | add_column | cic | validate | backup | backfill | rename | ...
  statements    text[] NOT NULL DEFAULT '{}',  -- 生成的 SQL（回填步骤为空，参数见 progress）
  done_check    jsonb NOT NULL,            -- 6.8.2
  status        text NOT NULL,             -- pending | running | done | failed | skipped
  progress      jsonb,                     -- 备份、回填：{"cursor": "<uuid>", "rows": 12000, "done": false}
  attempts      int NOT NULL DEFAULT 0,
  last_error    text,
  started_at    timestamptz,
  finished_at   timestamptz,
  PRIMARY KEY (migration_id, seq)
);
GRANT SELECT ON {{sys}}.migration_step TO {{rw}};

-- trash
-- 回收站（字段、对象、备份表）
CREATE TABLE {{sys}}.trash (
  id                   uuid PRIMARY KEY,
  kind                 text NOT NULL,      -- column | table | backup
  object_id            text NOT NULL,      -- 对象稳定 ID
  field_id             text,               -- kind = column 时为字段稳定 ID
  original_name        text NOT NULL,      -- 原表名或列名
  trash_name           text NOT NULL,      -- _trash_<字段短码> / app_<key>_trash 中的表名 / bak_<迁移短码>_<对象短码>
  removed_constraints  jsonb NOT NULL DEFAULT '[]',  -- 删除前的约束、默认值、索引、FK 定义（DDL 与结构化描述）
  definition           jsonb,              -- 删除时字段或对象的 DSL 片段，用于恢复
  migration_id         text NOT NULL,
  deleted_by           uuid NOT NULL,
  deleted_at           timestamptz NOT NULL,
  purge_after          timestamptz NOT NULL,   -- deleted_at + retention.trashDays
  status               text NOT NULL,      -- trashed | restored | purged
  restored_at          timestamptz,
  purged_at            timestamptz,
  CHECK (kind IN ('column', 'table', 'backup')),
  CHECK (status IN ('trashed', 'restored', 'purged'))
);
CREATE INDEX ix_trash_purge ON {{sys}}.trash (purge_after) WHERE status = 'trashed';
GRANT SELECT ON {{sys}}.trash TO {{rw}};

-- role_binding
CREATE TABLE {{sys}}.role_binding (
  role_id       text NOT NULL,          -- Role 的稳定 ID，内置 admin 为 "rol_admin"
  subject_type  text NOT NULL,          -- user | group | department
  subject_id    uuid NOT NULL,
  include_sub_departments boolean NOT NULL DEFAULT false,   -- 仅 subject_type = department 时有意义
  created_by    uuid NOT NULL, created_at timestamptz NOT NULL,
  scope_dept_id uuid,                   -- 按部门授予（ADR-071）：该绑定适用的部门；NULL 为普通授予
  scope_include_children boolean NOT NULL DEFAULT false     -- 按部门授予时是否含下级部门
);
CREATE UNIQUE INDEX ux_role_binding ON {{sys}}.role_binding
  (role_id, subject_type, subject_id, (coalesce(scope_dept_id, '00000000-0000-0000-0000-000000000000'::uuid)));
CREATE INDEX ix_role_binding_subject ON {{sys}}.role_binding (subject_type, subject_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.role_binding TO {{rw}};

-- record_share
CREATE TABLE {{sys}}.record_share (
  object_id     text NOT NULL,
  record_id     uuid NOT NULL,
  subject_type  text NOT NULL,      -- user | group | department
  subject_id    uuid NOT NULL,
  level         text NOT NULL,      -- read | edit
  shared_by     uuid NOT NULL,
  expires_at    timestamptz,
  created_at    timestamptz NOT NULL,
  PRIMARY KEY (object_id, record_id, subject_type, subject_id)
);
CREATE INDEX ix_record_share_subject ON {{sys}}.record_share (subject_type, subject_id, object_id);
CREATE INDEX ix_record_share_expires ON {{sys}}.record_share (expires_at) WHERE expires_at IS NOT NULL;  -- 过期清理（ADR-526）
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.record_share TO {{rw}};

-- files
CREATE TABLE {{sys}}.files (
  id            uuid PRIMARY KEY,
  sha256        text NOT NULL,
  size          bigint NOT NULL,
  mime          text NOT NULL,          -- 服务端检测的类型（mimetype 库），不信任客户端声明
  name          text NOT NULL,          -- 原始文件名（清洗后）
  object_id     text NOT NULL,          -- 上传时声明的目标对象稳定 ID
  field_id      text NOT NULL,          -- 上传时声明的目标字段稳定 ID（file / multifile）
  backend       text NOT NULL,          -- local | s3
  status        text NOT NULL,          -- uploading | ready | orphan | deleted
  text_status   text,                   -- none | pending | done | failed | unsupported
  extracted_text text,                  -- 提取的文本（P1，≤ 1 MB）
  uploaded_by   uuid NOT NULL,
  created_at    timestamptz NOT NULL,
  orphan_since  timestamptz
);
CREATE INDEX ix_files_sha256 ON {{sys}}.files (sha256);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.files TO {{rw}};

-- file_link
CREATE TABLE {{sys}}.file_link (
  file_id    uuid NOT NULL REFERENCES {{sys}}.files(id),
  object_id  text NOT NULL,
  record_id  uuid NOT NULL,
  field_id   text NOT NULL,
  PRIMARY KEY (file_id, object_id, record_id, field_id)
);
CREATE INDEX ix_file_link_record ON {{sys}}.file_link (object_id, record_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.file_link TO {{rw}};

-- search_doc
CREATE TABLE {{sys}}.search_doc (
  object_id   text NOT NULL,
  record_id   uuid NOT NULL,
  source      text NOT NULL,           -- "field:<字段稳定 ID>" 或 "file:<file_id>"
  field_id    text NOT NULL,           -- field: 来源为该字段；file: 来源为附件所在的 file / multifile 字段
  title       text NOT NULL,           -- 记录的 titleField 值
  content     text NOT NULL,           -- 原文（字段值或提取的文本），≤ 1 MB
  tokens      tsvector NOT NULL,       -- to_tsvector('simple', <content 分词后空格拼接>)
  owner_id    uuid,                    -- 冗余，用于快速预过滤
  row_version bigint NOT NULL,         -- 建索引时记录的 row_version
  updated_at  timestamptz NOT NULL,
  PRIMARY KEY (object_id, record_id, source)
);
CREATE INDEX ix_search_doc_tokens ON {{sys}}.search_doc USING gin (tokens);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.search_doc TO {{rw}};

-- record_history
CREATE TABLE {{sys}}.record_history (
  id          uuid NOT NULL,
  object_id   text NOT NULL,           -- 对象稳定 ID
  record_id   uuid NOT NULL,
  at          timestamptz NOT NULL,
  actor_id    uuid NOT NULL,           -- 操作人；审批通过后执行的流转为发起人；onDelete setNull 等其他系统上下文操作为 system 用户 ID
  client_id   text,
  action      text NOT NULL,           -- create | update | delete | restore | assign | transition | action | recalc
  transition  text,                    -- 流转名或动作名
  changes     jsonb NOT NULL,          -- {"<字段稳定 ID>": [旧值, 新值]}
  trace_id    text,
  PRIMARY KEY (id, at)
) PARTITION BY RANGE (at);
CREATE TABLE {{sys}}.record_history_default PARTITION OF {{sys}}.record_history DEFAULT;  -- 兜底分区（ADR-525）
CREATE INDEX ix_record_history_record ON {{sys}}.record_history (object_id, record_id, at DESC);
GRANT SELECT, INSERT ON {{sys}}.record_history TO {{rw}};

-- counter
CREATE TABLE {{sys}}.counter (
  field_id   text NOT NULL,
  scope_key  text NOT NULL,           -- reset=never 时为 ""；yearly 时为 "2026"；monthly 时为 "2026-12"（按应用时区）
  next_value bigint NOT NULL,         -- 最后一个已发出的号（名称沿用，语义为 "已发出的最大值"）
  PRIMARY KEY (field_id, scope_key)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.counter TO {{rw}};

-- comment
CREATE TABLE {{sys}}.comment (
  id          uuid PRIMARY KEY,
  object_id   text NOT NULL,           -- 对象稳定 ID
  record_id   uuid NOT NULL,
  parent_id   uuid REFERENCES {{sys}}.comment (id),   -- 回复的评论；只允许一层回复
  author_id   uuid NOT NULL,
  body        text NOT NULL,           -- 纯文本 + @ 提及标记，≤ 10000 字符
  mentions    uuid[] NOT NULL DEFAULT '{}',                 -- 被 @ 的用户 ID
  created_at  timestamptz NOT NULL,
  edited_at   timestamptz,
  deleted_at  timestamptz,
  deleted_by  uuid,
  CHECK (char_length(body) <= 10000)
);
CREATE INDEX ix_comment_record ON {{sys}}.comment (object_id, record_id, created_at);
CREATE INDEX ix_comment_parent ON {{sys}}.comment (parent_id) WHERE parent_id IS NOT NULL;  -- 外键（ADR-526）
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.comment TO {{rw}};

-- idempotency
CREATE TABLE {{sys}}.idempotency (
  principal_id    uuid NOT NULL,
  client_id       text NOT NULL,
  capability_id   text NOT NULL,
  key             text NOT NULL,
  args_hash       text NOT NULL,       -- 归一化参数（别名已映射、去掉 idempotency_key、键排序）的 SHA-256
  status          text NOT NULL,       -- confirming | pending | done
  confirmation_id uuid,
  result          jsonb,               -- 只保存标识性字段，见下
  created_at      timestamptz NOT NULL,
  PRIMARY KEY (principal_id, client_id, capability_id, key)
);
CREATE INDEX ix_idempotency_created ON {{sys}}.idempotency (created_at);  -- 24 小时清理（ADR-526）
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.idempotency TO {{rw}};

-- outbox
CREATE TABLE {{sys}}.outbox (
  id          uuid PRIMARY KEY,        -- UUIDv7
  event       jsonb NOT NULL,          -- CloudEvent
  created_at  timestamptz NOT NULL,
  dispatched_at timestamptz
);
CREATE INDEX ix_outbox_pending ON {{sys}}.outbox (id) WHERE dispatched_at IS NULL;
CREATE INDEX ix_outbox_dispatched ON {{sys}}.outbox (dispatched_at) WHERE dispatched_at IS NOT NULL;  -- 已投递事件清理（ADR-526）
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.outbox TO {{rw}};

-- flow_instance
CREATE TABLE {{sys}}.flow_instance (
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
CREATE INDEX ix_flow_instance_waiting ON {{sys}}.flow_instance (workflow_id) WHERE status = 'waiting';
CREATE INDEX ix_flow_instance_started ON {{sys}}.flow_instance (started_at DESC);  -- 实例列表（ADR-526）
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.flow_instance TO {{rw}};

-- flow_step
CREATE TABLE {{sys}}.flow_step (
  instance_id   uuid NOT NULL REFERENCES {{sys}}.flow_instance(id),
  seq           int NOT NULL,
  position      text NOT NULL,
  task_type     text NOT NULL,
  status        text NOT NULL,          -- succeeded | failed | skipped
  input         jsonb, output jsonb, error jsonb,
  started_at    timestamptz NOT NULL, finished_at timestamptz,
  PRIMARY KEY (instance_id, seq)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.flow_step TO {{rw}};

-- approval_instance
CREATE TABLE {{sys}}.approval_instance (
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
CREATE UNIQUE INDEX ux_approval_instance_record ON {{sys}}.approval_instance (object_id, record_id)
  WHERE record_id IS NOT NULL AND status IN ('running','suspended');
CREATE INDEX ix_approval_instance_initiator ON {{sys}}.approval_instance (initiator_id, status);
CREATE INDEX ix_approval_instance_record_all ON {{sys}}.approval_instance (object_id, record_id, created_at DESC) WHERE record_id IS NOT NULL;  -- 记录的历史审批（ADR-526）
CREATE INDEX ix_approval_instance_created ON {{sys}}.approval_instance (created_at DESC, id DESC);  -- 审批列表（ADR-526）
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.approval_instance TO {{rw}};

-- approval_task
CREATE TABLE {{sys}}.approval_task (
  id             uuid PRIMARY KEY,
  instance_id    uuid NOT NULL REFERENCES {{sys}}.approval_instance(id),
  step           text NOT NULL,
  assignee_id    uuid NOT NULL,
  status         text NOT NULL,          -- pending | approved | rejected | transferred | cancelled | returned | cc
  comment        text,
  decided_at     timestamptz,
  created_at     timestamptz NOT NULL,
  due_at         timestamptz,
  substituted_for uuid,                  -- v2：只在测试环境中使用：原审批人不是测试环境成员时改派给发起人，此列记原审批人（第 6.20.4 节）
  branch         text,                   -- M3：并行分支名（ADR-073）
  kind           text NOT NULL DEFAULT 'approve',  -- approve | cc（抄送，ADR-073）
  delegated_from uuid,                   -- 委托：原审批人（ADR-075）
  field_values   jsonb,                  -- 审批人填写的字段（ADR-073）
  read_at        timestamptz,            -- 抄送已读
  superseded_at  timestamptz             -- 被退回或步骤重新进入而作废（ADR-074）
);
CREATE INDEX ix_approval_task_assignee ON {{sys}}.approval_task (assignee_id, status);
CREATE INDEX ix_approval_task_instance ON {{sys}}.approval_task (instance_id);
CREATE INDEX IF NOT EXISTS ix_approval_task_open ON {{sys}}.approval_task (instance_id) WHERE kind = 'approve' AND status = 'pending' AND superseded_at IS NULL;  -- 待办对账（ADR-526）
CREATE INDEX IF NOT EXISTS ix_approval_task_cc_unread ON {{sys}}.approval_task (instance_id) WHERE kind = 'cc' AND read_at IS NULL;
CREATE INDEX ix_approval_task_delegated ON {{sys}}.approval_task (delegated_from) WHERE delegated_from IS NOT NULL;
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.approval_task TO {{rw}};

-- saved_view
CREATE TABLE {{sys}}.saved_view (
  id            uuid PRIMARY KEY,                 -- UUIDv7
  user_id       uuid NOT NULL,                    -- 不建外键（应用 owner 对平台表没有任何表权限，第 4.2.2 节）
  object_id     text NOT NULL,                    -- 对象稳定 ID（obj_…）
  base_view_id  text,                             -- 所基于的 View 稳定 ID（viw_…）；为空表示对象默认列表
  name          text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 64),
  spec          jsonb NOT NULL,                   -- {filter, sort, columns, pageSize}，见下
  is_default    boolean NOT NULL DEFAULT false,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (user_id, object_id, name)
);
CREATE UNIQUE INDEX ux_saved_view_default ON {{sys}}.saved_view (user_id, object_id) WHERE is_default;
ALTER TABLE {{sys}}.saved_view ENABLE ROW LEVEL SECURITY;
ALTER TABLE {{sys}}.saved_view FORCE ROW LEVEL SECURITY;
CREATE POLICY p_saved_view_own ON {{sys}}.saved_view FOR ALL TO {{rw}}
  USING (user_id = nullif(current_setting('zeokeel.user_id', true), '')::uuid)
  WITH CHECK (user_id = nullif(current_setting('zeokeel.user_id', true), '')::uuid);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.saved_view TO {{rw}};

-- webhook_state
CREATE TABLE {{sys}}.webhook_state (
  name                  text PRIMARY KEY,      -- Application.spec.webhooks[].name
  consecutive_failures  int NOT NULL DEFAULT 0, -- 投递成功时清零
  disabled_at           timestamptz,           -- 非空时分发器不再为该 Webhook 生成任务
  updated_at            timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.webhook_state TO {{rw}};

-- audit
CREATE TABLE {{sys}}.audit (
  id             uuid NOT NULL,
  at             timestamptz NOT NULL,
  user_id        uuid,
  client_id      text,
  channel        text,
  capability_id  text NOT NULL,
  outcome        text NOT NULL,            -- ok | denied | invalid | error | confirm_required
  args           jsonb,                    -- 已脱敏
  result_summary jsonb,
  trace_id       text,
  duration_ms    int,
  object_id      text,                     -- 对象稳定 ID；应用级能力为空
  record_ids     uuid[],                   -- 涉及的记录
  field_reads    text[],                   -- 读取过的敏感字段（字段稳定 ID）
  PRIMARY KEY (id, at)
) PARTITION BY RANGE (at);                 -- 按月分区（第 4.5.5 节）
CREATE TABLE {{sys}}.audit_default PARTITION OF {{sys}}.audit DEFAULT;  -- 兜底分区（ADR-525）
CREATE INDEX ix_audit_user ON {{sys}}.audit (user_id, at);
CREATE INDEX ix_audit_client ON {{sys}}.audit (client_id, at);
CREATE INDEX ix_audit_object ON {{sys}}.audit (object_id, at);
CREATE INDEX ix_audit_records ON {{sys}}.audit USING gin (record_ids);
GRANT SELECT, INSERT ON {{sys}}.audit TO {{rw}};

-- intercepted_effect（v2，第 4.6.1 节、第 6.20.4 节）：测试环境中被拦截、未真正执行的外部副作用。
-- 正式版中也创建（保持两环境系统表一致），但只有测试环境写入。
CREATE TABLE {{sys}}.intercepted_effect (
  id               uuid PRIMARY KEY,              -- UUIDv7
  at               timestamptz NOT NULL,
  kind             text NOT NULL,                 -- webhook | http | mcp | email | channel | cross_app_call | platform_call
  source           text NOT NULL,                 -- 产生者：流程稳定 ID、Webhook 名、连接器名或 "notification"
  target           text NOT NULL,                 -- URL（去掉查询串）、外部工具名、能力 ID 或收件人数
  summary          jsonb NOT NULL,                -- 已脱敏的请求摘要，≤ 8 KB
  record_ids       uuid[],
  flow_instance_id uuid
);
CREATE INDEX ix_intercepted_effect_at ON {{sys}}.intercepted_effect (at DESC);
GRANT SELECT, INSERT ON {{sys}}.intercepted_effect TO {{rw}};

-- secret
CREATE TABLE {{sys}}.secret (
  name        text PRIMARY KEY,            -- secretRef 的值，api_name 规则
  purpose     text NOT NULL,               -- webhook | connector | inbound
  ciphertext  text NOT NULL,               -- 第 4.4 节格式
  created_by  uuid NOT NULL,
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.secret TO {{rw}};

-- posting_entry（第 7.14 节，ADR-065/066）：过账与转换回写的台账。每次对目标记录的加减写一条，冲销时标记 reversed_at；
-- 部分唯一索引保证同一源行未冲销时不会重复过账。deltas 为按目标列小数位舍入后的十进制字符串，冲销按同一值反向。
CREATE TABLE IF NOT EXISTS {{sys}}.posting_entry (
  id             uuid PRIMARY KEY,
  posting_id     text NOT NULL,          -- Posting 或 Conversion 的稳定 ID（pst_… / cnv_…）
  kind           text NOT NULL,          -- posting | conversion
  source_object  text NOT NULL,          -- 源对象稳定 ID
  source_id      uuid NOT NULL,          -- 源表头记录
  source_line_id uuid,                   -- 源明细（for / 转换明细）；表头级过账为空
  target_object  text NOT NULL,          -- 目标对象稳定 ID
  target_id      uuid NOT NULL,
  deltas         jsonb NOT NULL,         -- {"qty":"12.5","amount":"100.00"}
  generation     int  NOT NULL DEFAULT 1,
  at             timestamptz NOT NULL,
  actor          uuid NOT NULL,
  reversed_at    timestamptz,
  reversed_by    uuid
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_posting_entry_active
  ON {{sys}}.posting_entry (posting_id, source_id, coalesce(source_line_id, source_id), target_id)
  WHERE reversed_at IS NULL;
CREATE INDEX IF NOT EXISTS ix_posting_entry_source ON {{sys}}.posting_entry (source_object, source_id);
CREATE INDEX IF NOT EXISTS ix_posting_entry_target ON {{sys}}.posting_entry (target_object, target_id);
CREATE INDEX IF NOT EXISTS ix_posting_entry_posting ON {{sys}}.posting_entry (posting_id, target_id, source_id);  -- 过账代次、按目标冲销、转换回读（ADR-526）
CREATE INDEX IF NOT EXISTS ix_posting_entry_line ON {{sys}}.posting_entry (source_line_id) WHERE source_line_id IS NOT NULL;
GRANT SELECT, INSERT, UPDATE ON {{sys}}.posting_entry TO {{rw}};

-- 入站与公开表单的投递日志（第 11.10 节，ADR-081 第 5 条）：保留 30 天。
CREATE TABLE IF NOT EXISTS {{sys}}.inbound_log (
  id          uuid NOT NULL,
  kind        text NOT NULL,            -- inbound | public_form
  inbound_id  text NOT NULL,            -- 资源稳定 ID（inb_… / pbf_…）
  name        text NOT NULL,            -- 资源名
  at          timestamptz NOT NULL,
  status      int NOT NULL,             -- 返回的 HTTP 状态
  outcome     text NOT NULL,            -- accepted | ignored | duplicate | rejected | failed
  remote_ip   text,
  dedupe_key  text,
  event_id    uuid,
  record_id   uuid,
  error       text,
  duration_ms int NOT NULL DEFAULT 0,
  PRIMARY KEY (id, at)
) PARTITION BY RANGE (at);                 -- 按月分区（ADR-532），兜底分区与预建分区由 store.AppPartitions 补建
CREATE INDEX IF NOT EXISTS ix_inbound_log_at ON {{sys}}.inbound_log (at DESC);
CREATE INDEX IF NOT EXISTS ix_inbound_log_name ON {{sys}}.inbound_log (kind, name, at DESC);
GRANT SELECT, INSERT, DELETE ON {{sys}}.inbound_log TO {{rw}};

-- 服务时限计时（第 11.12 节，ADR-091）：每条记录、每个 SLA 一行。elapsed_s 为已累计的工作秒数（不含当前运行段），
-- segment_from 为当前运行段的起点（暂停或停止时为空）；row_version 为已处理的记录版本（丢弃更旧的事件）。
CREATE TABLE IF NOT EXISTS {{sys}}.sla_clock (
  object_id    text NOT NULL,           -- 对象稳定 ID（obj_…）
  record_id    uuid NOT NULL,
  sla          text NOT NULL,           -- SLA 名
  calendar     text NOT NULL,
  status       text NOT NULL,           -- running | paused | met | breached | canceled
  title        text,                    -- 记录显示名（事件与通知用）
  started_at   timestamptz NOT NULL,
  segment_from timestamptz,
  elapsed_s    bigint NOT NULL DEFAULT 0,
  paused_s     bigint NOT NULL DEFAULT 0,
  paused_at    timestamptz,
  target_s     bigint NOT NULL,
  due_at       timestamptz,
  warn_at      timestamptz,
  warned       boolean NOT NULL DEFAULT false,
  breached_at  timestamptz,
  stopped_at   timestamptz,
  row_version  bigint NOT NULL,
  notify_to    jsonb,                   -- 通知字段的取值快照（字段名 → 用户 ID），扫描时通知用
  updated_at   timestamptz NOT NULL,
  PRIMARY KEY (object_id, record_id, sla)
);
CREATE INDEX IF NOT EXISTS ix_sla_due ON {{sys}}.sla_clock (due_at) WHERE status = 'running';
CREATE INDEX IF NOT EXISTS ix_sla_warn ON {{sys}}.sla_clock (warn_at) WHERE status = 'running' AND NOT warned;
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.sla_clock TO {{rw}};
