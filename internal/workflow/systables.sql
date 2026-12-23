-- 流程引擎使用的应用系统表（第 11.2、11.4.1、11.5.1、11.7 节；第 4.6 节索引）。
-- 由迁移引擎在应用创建第 4 步（第 6.19.1 节）以 zeokeel_app_<key>_owner 执行；rw 权限按第 4.6 节逐表授予。
-- {{sys}} = app_<key>_sys，{{rw}} = zeokeel_app_<key>_rw。

CREATE TABLE IF NOT EXISTS {{sys}}.outbox (
  id            uuid PRIMARY KEY,
  event         jsonb NOT NULL,
  created_at    timestamptz NOT NULL,
  dispatched_at timestamptz
);
CREATE INDEX IF NOT EXISTS ix_outbox_pending ON {{sys}}.outbox (id) WHERE dispatched_at IS NULL;
CREATE INDEX IF NOT EXISTS ix_outbox_dispatched ON {{sys}}.outbox (dispatched_at) WHERE dispatched_at IS NOT NULL;
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.outbox TO {{rw}};

CREATE TABLE IF NOT EXISTS {{sys}}.flow_instance (
  id            uuid PRIMARY KEY,
  workflow_id   text NOT NULL,
  dsl_version   bigint NOT NULL,
  status        text NOT NULL,
  input         jsonb NOT NULL,
  context       jsonb NOT NULL,
  state         jsonb NOT NULL DEFAULT '{}',
  position      text NOT NULL,
  waiting_for   jsonb,
  run_as        uuid NOT NULL,
  trigger_key   text UNIQUE,
  started_at    timestamptz NOT NULL,
  updated_at    timestamptz NOT NULL,
  error         jsonb
);
ALTER TABLE {{sys}}.flow_instance ADD COLUMN IF NOT EXISTS state jsonb NOT NULL DEFAULT '{}';
CREATE INDEX IF NOT EXISTS ix_flow_instance_waiting ON {{sys}}.flow_instance (workflow_id) WHERE status = 'waiting';
CREATE INDEX IF NOT EXISTS ix_flow_instance_started ON {{sys}}.flow_instance (started_at DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.flow_instance TO {{rw}};

CREATE TABLE IF NOT EXISTS {{sys}}.flow_step (
  instance_id   uuid NOT NULL REFERENCES {{sys}}.flow_instance(id),
  seq           int NOT NULL,
  position      text NOT NULL,
  task_type     text NOT NULL,
  status        text NOT NULL,
  input         jsonb, output jsonb, error jsonb,
  started_at    timestamptz NOT NULL, finished_at timestamptz,
  PRIMARY KEY (instance_id, seq)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.flow_step TO {{rw}};

CREATE TABLE IF NOT EXISTS {{sys}}.approval_instance (
  id             uuid PRIMARY KEY,
  approval_id    text NOT NULL,
  dsl_version    bigint NOT NULL,
  object_id      text,
  record_id      uuid,
  purpose        jsonb NOT NULL,
  frozen_call    jsonb,
  initiator_id   uuid NOT NULL,
  status         text NOT NULL,
  current_step   text,
  created_at     timestamptz NOT NULL,
  finished_at    timestamptz,
  executed_at    timestamptz,
  CHECK ((object_id IS NULL) = (record_id IS NULL)),
  CHECK (record_id IS NOT NULL OR frozen_call IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_approval_instance_record ON {{sys}}.approval_instance (object_id, record_id)
  WHERE record_id IS NOT NULL AND status IN ('running','suspended');
CREATE INDEX IF NOT EXISTS ix_approval_instance_initiator ON {{sys}}.approval_instance (initiator_id, status);
CREATE INDEX IF NOT EXISTS ix_approval_instance_record_all ON {{sys}}.approval_instance (object_id, record_id, created_at DESC) WHERE record_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS ix_approval_instance_created ON {{sys}}.approval_instance (created_at DESC, id DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.approval_instance TO {{rw}};

CREATE TABLE IF NOT EXISTS {{sys}}.approval_task (
  id             uuid PRIMARY KEY,
  instance_id    uuid NOT NULL REFERENCES {{sys}}.approval_instance(id),
  step           text NOT NULL,
  assignee_id    uuid NOT NULL,
  status         text NOT NULL,
  comment        text,
  decided_at     timestamptz,
  created_at     timestamptz NOT NULL,
  due_at         timestamptz,
  substituted_for uuid                  -- v2：测试环境中原审批人不是成员时改派给发起人，此列记原审批人（第 6.20.4 节）
);
ALTER TABLE {{sys}}.approval_task ADD COLUMN IF NOT EXISTS substituted_for uuid;
-- M3（ADR-072～075）：并行分支、抄送、委托、审批人填写的字段、抄送已读、被退回作废的时间。
ALTER TABLE {{sys}}.approval_task ADD COLUMN IF NOT EXISTS branch text;
ALTER TABLE {{sys}}.approval_task ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'approve';
ALTER TABLE {{sys}}.approval_task ADD COLUMN IF NOT EXISTS delegated_from uuid;
ALTER TABLE {{sys}}.approval_task ADD COLUMN IF NOT EXISTS field_values jsonb;
ALTER TABLE {{sys}}.approval_task ADD COLUMN IF NOT EXISTS read_at timestamptz;
ALTER TABLE {{sys}}.approval_task ADD COLUMN IF NOT EXISTS superseded_at timestamptz;
CREATE INDEX IF NOT EXISTS ix_approval_task_delegated ON {{sys}}.approval_task (delegated_from) WHERE delegated_from IS NOT NULL;
CREATE INDEX IF NOT EXISTS ix_approval_task_assignee ON {{sys}}.approval_task (assignee_id, status);
CREATE INDEX IF NOT EXISTS ix_approval_task_instance ON {{sys}}.approval_task (instance_id);
CREATE INDEX IF NOT EXISTS ix_approval_task_open ON {{sys}}.approval_task (instance_id) WHERE kind = 'approve' AND status = 'pending' AND superseded_at IS NULL;  -- 待办对账（ADR-526）
CREATE INDEX IF NOT EXISTS ix_approval_task_cc_unread ON {{sys}}.approval_task (instance_id) WHERE kind = 'cc' AND read_at IS NULL;
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.approval_task TO {{rw}};

CREATE TABLE IF NOT EXISTS {{sys}}.webhook_state (
  name                  text PRIMARY KEY,
  consecutive_failures  int NOT NULL DEFAULT 0,
  disabled_at           timestamptz,
  updated_at            timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.webhook_state TO {{rw}};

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
