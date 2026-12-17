-- Agent 平台（第 20 章）：个人助理会话、用户运行时、任务卡、授权、Skill。
-- 首批计费实现（0014）之后，其余表统一放在本迁移；沙箱与任务表互相引用，不能拆成互不依赖的多个迁移。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改。

-- 个人助理会话（ADR-157）：kind = 'personal' 时 app 为 NULL。
ALTER TABLE platform.assistant_conversation
  ADD COLUMN kind text NOT NULL DEFAULT 'app' CHECK (kind IN ('app','personal'));
ALTER TABLE platform.assistant_conversation ALTER COLUMN app DROP NOT NULL;
ALTER TABLE platform.assistant_conversation ADD CONSTRAINT ck_assistant_conversation_kind
  CHECK ((kind = 'app') = (app IS NOT NULL));

-- 任务状态通知需要 agent_task 类型；放宽通知偏好的 kind 约束。
ALTER TABLE platform.notify_pref DROP CONSTRAINT IF EXISTS notify_pref_kind_check;
ALTER TABLE platform.notify_pref ADD CONSTRAINT notify_pref_kind_check
  CHECK (kind IN ('approval','mention','automation','system','sla','agent_task'));

-- ChannelAgent 的冻结 Principal 需要携带 allowedCaps / agentOrigin（确认/审批后重跑管道时仍能通过 ①′ 与来源判定）。
ALTER TABLE platform.pending_confirmation ADD COLUMN allowed_caps jsonb, ADD COLUMN agent_origin text;

-- 会话级运行时会话（第 20.2.4 节）；不使用 btree_gist，改用活跃行的部分唯一索引。
CREATE TABLE platform.user_runtime (
  id                 uuid PRIMARY KEY,
  user_id            uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  session_id         uuid NOT NULL,
  state              text NOT NULL CHECK (state IN ('absent','creating','running','stopped','resetting','failed')),
  rootfs_dir         text NOT NULL,
  upper_dir          text NOT NULL,
  workspace_dir      text NOT NULL,
  host_uid           int NOT NULL,
  host_gid           int NOT NULL,
  base_image         text NOT NULL,
  cpu_millis         int NOT NULL,
  memory_mb          int NOT NULL,
  disk_mb            int NOT NULL,
  pids_limit         int NOT NULL,
  owner_instance     uuid,
  last_active_at     timestamptz NOT NULL DEFAULT now(),
  session_started_at timestamptz NOT NULL,
  expires_at         timestamptz NOT NULL,
  created_at         timestamptz NOT NULL,
  updated_at         timestamptz NOT NULL,
  UNIQUE (session_id)
);
-- 同一宿主 uid 同时只能被一个活动运行时占用；历史行不阻塞复用。
CREATE UNIQUE INDEX ux_runtime_host_uid_active ON platform.user_runtime (host_uid)
  WHERE state IN ('creating','running','resetting');
CREATE INDEX ix_runtime_active ON platform.user_runtime (state, last_active_at)
  WHERE state IN ('creating','running','resetting');

CREATE TABLE platform.user_runtime_event (
  id         bigserial PRIMARY KEY,
  runtime_id uuid NOT NULL REFERENCES platform.user_runtime(id) ON DELETE CASCADE,
  user_id    uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  at         timestamptz NOT NULL,
  kind       text NOT NULL CHECK (kind IN ('create','start','stop','reset','kill','fail','expire')),
  actor      uuid REFERENCES platform.users(id),
  detail     jsonb
);
CREATE INDEX ix_runtime_event_user_at ON platform.user_runtime_event (user_id, at DESC);
CREATE INDEX ix_runtime_event_runtime ON platform.user_runtime_event (runtime_id, at DESC);

CREATE TABLE platform.agent_task (
  id              uuid PRIMARY KEY,
  conversation_id uuid NOT NULL REFERENCES platform.assistant_conversation(id) ON DELETE CASCADE,
  parent_task_id  uuid REFERENCES platform.agent_task(id) ON DELETE CASCADE,
  user_id         uuid NOT NULL REFERENCES platform.users(id),
  goal            text NOT NULL,
  origin          text NOT NULL CHECK (origin IN ('user_directive','autonomous')),
  source          jsonb NOT NULL,
  directive_msg   uuid,
  allowed_caps    jsonb NOT NULL,
  tools_version   int NOT NULL DEFAULT 1,
  budget          jsonb NOT NULL,
  used            jsonb NOT NULL DEFAULT '{}'::jsonb,
  output_schema   jsonb,
  state           text NOT NULL CHECK (state IN ('queued','running','waiting_user','waiting_approval','waiting_external','blocked','done','failed','cancelled')),
  waiting_for     jsonb,
  error           jsonb,
  result          jsonb,
  artifacts       jsonb,
  session_id      uuid NOT NULL,
  user_runtime_id uuid REFERENCES platform.user_runtime(id),
  snapshot_no     bigint,
  priority        int NOT NULL DEFAULT 0,
  heartbeat_at    timestamptz,
  lease_until     timestamptz,
  event_seq       bigint NOT NULL DEFAULT 0,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  expires_at      timestamptz,
  CONSTRAINT ck_task_waiting CHECK ((state LIKE 'waiting\_%') = (waiting_for IS NOT NULL)),
  CONSTRAINT ck_task_source_array CHECK (jsonb_typeof(source) = 'array' AND jsonb_array_length(source) >= 1),
  CONSTRAINT ck_task_source_enum CHECK (source <@ '["console_input","console_paste","page_context","mcp_inbound","inbound_webhook","inbound_email","im_message","file_content","browser_page","skill_prompt","scheduled"]'::jsonb),
  CONSTRAINT ck_task_origin_source CHECK (
    origin = 'autonomous' OR source = '["console_input"]'::jsonb
  )
);
CREATE INDEX ix_task_sched ON platform.agent_task (state, priority DESC, created_at) WHERE state IN ('queued','blocked');
CREATE INDEX ix_task_lease ON platform.agent_task (lease_until) WHERE state = 'running';
CREATE INDEX ix_task_waiting_expiry ON platform.agent_task (((waiting_for->>'expiresAt'))) WHERE state LIKE 'waiting\_%';
CREATE UNIQUE INDEX ux_task_session_active ON platform.agent_task (session_id)
  WHERE state IN ('running','waiting_user','waiting_approval','waiting_external','blocked');
CREATE INDEX ix_task_conversation ON platform.agent_task (conversation_id, created_at DESC);
CREATE INDEX ix_task_user ON platform.agent_task (user_id, created_at DESC);

CREATE TABLE platform.agent_turn_record (
  id         uuid PRIMARY KEY,
  task_id    uuid NOT NULL REFERENCES platform.agent_task(id) ON DELETE CASCADE,
  seq        int NOT NULL,
  state      text NOT NULL CHECK (state IN ('pending','streaming','done','failed')),
  request    jsonb NOT NULL,
  response   jsonb,
  tool_calls jsonb,
  usage      jsonb,
  started_at timestamptz NOT NULL,
  ended_at   timestamptz,
  UNIQUE (task_id, seq)
);

CREATE TABLE platform.agent_task_event (
  task_id uuid NOT NULL REFERENCES platform.agent_task(id) ON DELETE CASCADE,
  seq     bigint NOT NULL,
  at      timestamptz NOT NULL,
  type    text NOT NULL,
  payload jsonb NOT NULL,
  PRIMARY KEY (task_id, seq)
);
CREATE INDEX ix_task_event_at ON platform.agent_task_event (task_id, at DESC);

CREATE TABLE platform.agent_checkpoint (
  id         uuid PRIMARY KEY,
  task_id    uuid NOT NULL REFERENCES platform.agent_task(id) ON DELETE CASCADE,
  turn_seq   int NOT NULL,
  messages   jsonb NOT NULL,
  blackboard jsonb,
  created_at timestamptz NOT NULL
);
CREATE INDEX ix_checkpoint_task ON platform.agent_checkpoint (task_id, turn_seq DESC);

CREATE TABLE platform.agent_blackboard (
  id                 uuid PRIMARY KEY,
  user_id            uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  task_id            uuid NOT NULL REFERENCES platform.agent_task(id) ON DELETE CASCADE,
  key                text NOT NULL,
  kind               text NOT NULL,
  value              jsonb NOT NULL,
  version            int NOT NULL DEFAULT 1,
  created_by_task_id uuid REFERENCES platform.agent_task(id),
  created_at         timestamptz NOT NULL,
  superseded_by      uuid REFERENCES platform.agent_blackboard(id),
  UNIQUE (task_id, key, version),
  CONSTRAINT ck_blackboard_entry_size CHECK (octet_length(value::text) <= 65536)
);
CREATE INDEX ix_blackboard_task ON platform.agent_blackboard (task_id, key);
CREATE INDEX ix_blackboard_user ON platform.agent_blackboard (user_id, created_at DESC);

CREATE TABLE platform.sandbox_exec_result (
  id          uuid PRIMARY KEY,
  user_id     uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  task_id     uuid REFERENCES platform.agent_task(id) ON DELETE CASCADE,
  runtime_id  uuid REFERENCES platform.user_runtime(id),
  actor       uuid REFERENCES platform.users(id),
  command     text NOT NULL,
  exit_code   int,
  stdout_head text,
  stdout_tail text,
  app_key     text,
  stdout_file uuid,
  stderr_head text,
  started_at  timestamptz NOT NULL,
  ended_at    timestamptz,
  timed_out   boolean NOT NULL DEFAULT false
);
CREATE INDEX ix_exec_task ON platform.sandbox_exec_result (task_id);

-- 出网流量按主键分区；先建 default 分区保证可写，后续按保留期管理分区（第 20.2.6 节）。
CREATE TABLE platform.sandbox_egress (
  id            bigint      NOT NULL,
  task_id       uuid        NOT NULL REFERENCES platform.agent_task(id) ON DELETE CASCADE,
  user_id       uuid        NOT NULL REFERENCES platform.users(id),
  host          text        NOT NULL,
  port          int         NOT NULL,
  request_count int         NOT NULL,
  bytes_out     bigint      NOT NULL,
  bytes_in      bigint      NOT NULL,
  first_at      timestamptz NOT NULL,
  last_at       timestamptz NOT NULL,
  PRIMARY KEY (id, first_at)
) PARTITION BY RANGE (first_at);
CREATE TABLE platform.sandbox_egress_default PARTITION OF platform.sandbox_egress DEFAULT;
CREATE INDEX ix_egress_task ON platform.sandbox_egress (task_id, first_at);
CREATE INDEX ix_egress_user ON platform.sandbox_egress (user_id, first_at DESC);
CREATE INDEX ix_egress_host ON platform.sandbox_egress (host, first_at DESC);

CREATE TABLE platform.mcp_grant (
  id                      uuid PRIMARY KEY,
  subject_type            text NOT NULL CHECK (subject_type IN ('user','group','department')),
  subject_id              uuid NOT NULL,
  include_sub_departments boolean NOT NULL DEFAULT false,
  app                     text,
  max_stage               text NOT NULL CHECK (max_stage IN ('off','readonly','write_confirm','write')),
  tool_filter             jsonb,
  created_by              uuid NOT NULL REFERENCES platform.users(id),
  created_at              timestamptz NOT NULL,
  CONSTRAINT ck_grant_app CHECK (app IS NULL OR app ~ '^[a-z][a-z0-9]{1,23}$' OR app LIKE 'ext:%')
);
CREATE UNIQUE INDEX ux_mcp_grant_subject_app ON platform.mcp_grant (subject_type, subject_id, coalesce(app, ''));

CREATE TABLE platform.agent_grant_token (
  jti        uuid PRIMARY KEY,
  user_id    uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  message_id uuid NOT NULL,
  caps       jsonb NOT NULL,
  issued_at  timestamptz NOT NULL,
  expires_at timestamptz NOT NULL,
  revoked_at timestamptz,
  CONSTRAINT ck_grant_token_exp CHECK (expires_at > issued_at)
);

CREATE TABLE platform.skill (
  id             uuid PRIMARY KEY,
  name           text NOT NULL,
  version        int NOT NULL DEFAULT 1,
  scope_level    text NOT NULL CHECK (scope_level IN ('builtin','org','department')),
  owner_dept_id  uuid REFERENCES platform.department(id),
  spec           jsonb NOT NULL,
  enabled        boolean NOT NULL DEFAULT true,
  created_by     uuid NOT NULL REFERENCES platform.users(id),
  created_at     timestamptz NOT NULL,
  updated_at     timestamptz NOT NULL,
  deleted_at     timestamptz,
  UNIQUE (name, version),
  CONSTRAINT ck_skill_scope CHECK ((scope_level = 'department') = (owner_dept_id IS NOT NULL))
);
CREATE UNIQUE INDEX ux_skill_enabled ON platform.skill (name) WHERE enabled AND deleted_at IS NULL;

CREATE TABLE platform.skill_grant (
  skill_id              uuid NOT NULL REFERENCES platform.skill(id) ON DELETE CASCADE,
  subject_type          text NOT NULL CHECK (subject_type IN ('user','group','department')),
  subject_id            uuid NOT NULL,
  include_sub_departments boolean NOT NULL DEFAULT false,
  granted_by            uuid NOT NULL REFERENCES platform.users(id),
  created_at            timestamptz NOT NULL,
  revoked_at            timestamptz,
  PRIMARY KEY (skill_id, subject_type, subject_id)
);

GRANT SELECT, INSERT, UPDATE, DELETE ON
  platform.user_runtime, platform.user_runtime_event, platform.agent_task, platform.agent_turn_record,
  platform.agent_task_event, platform.agent_checkpoint, platform.agent_blackboard, platform.sandbox_exec_result,
  platform.mcp_grant, platform.agent_grant_token, platform.skill, platform.skill_grant
TO zeokeel_platform_rw;
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.sandbox_egress TO zeokeel_platform_rw;
GRANT USAGE, SELECT ON SEQUENCE platform.user_runtime_event_id_seq TO zeokeel_platform_rw;
