-- 已存在应用的系统表升级（zeokeel upgrade，第 15.4 节）。每条语句必须可重复执行；
-- 新建应用由 sys.sql 直接建出最终结构，这里只补旧应用缺少的部分。

-- flow_instance.state（第 11.3 节）
ALTER TABLE {{sys}}.flow_instance ADD COLUMN IF NOT EXISTS state jsonb NOT NULL DEFAULT '{}';

-- v2：approval_task.substituted_for（第 11.5.1 节）
ALTER TABLE {{sys}}.approval_task ADD COLUMN IF NOT EXISTS substituted_for uuid;

-- v2：intercepted_effect（第 4.6.1 节）
CREATE TABLE IF NOT EXISTS {{sys}}.intercepted_effect (
  id               uuid PRIMARY KEY,
  at               timestamptz NOT NULL,
  kind             text NOT NULL,
  source           text NOT NULL,
  target           text NOT NULL,
  summary          jsonb NOT NULL,
  record_ids       uuid[],
  flow_instance_id uuid
);
CREATE INDEX IF NOT EXISTS ix_intercepted_effect_at ON {{sys}}.intercepted_effect (at DESC);
GRANT SELECT, INSERT ON {{sys}}.intercepted_effect TO {{rw}};

-- M2：posting_entry（第 7.14 节，ADR-065/066）：过账与转换回写的台账。每次对目标记录的加减写一条，冲销时标记 reversed_at；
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
GRANT SELECT, INSERT, UPDATE ON {{sys}}.posting_entry TO {{rw}};

-- M3：按部门授予的角色（ADR-071）。主键改为唯一索引 (role_id, subject_type, subject_id, scope_dept_id 视空为零值)。
ALTER TABLE {{sys}}.role_binding ADD COLUMN IF NOT EXISTS scope_dept_id uuid;
ALTER TABLE {{sys}}.role_binding ADD COLUMN IF NOT EXISTS scope_include_children boolean NOT NULL DEFAULT false;
CREATE UNIQUE INDEX IF NOT EXISTS ux_role_binding ON {{sys}}.role_binding
  (role_id, subject_type, subject_id, (coalesce(scope_dept_id, '00000000-0000-0000-0000-000000000000'::uuid)));
ALTER TABLE {{sys}}.role_binding DROP CONSTRAINT IF EXISTS role_binding_pkey;

-- M3：审批任务的并行分支、抄送、委托、审批人填写字段、抄送已读与作废（ADR-072～075，第 11.5.1 节）。
ALTER TABLE {{sys}}.approval_task ADD COLUMN IF NOT EXISTS branch text;
ALTER TABLE {{sys}}.approval_task ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'approve';
ALTER TABLE {{sys}}.approval_task ADD COLUMN IF NOT EXISTS delegated_from uuid;
ALTER TABLE {{sys}}.approval_task ADD COLUMN IF NOT EXISTS field_values jsonb;
ALTER TABLE {{sys}}.approval_task ADD COLUMN IF NOT EXISTS read_at timestamptz;
ALTER TABLE {{sys}}.approval_task ADD COLUMN IF NOT EXISTS superseded_at timestamptz;
CREATE INDEX IF NOT EXISTS ix_approval_task_delegated ON {{sys}}.approval_task (delegated_from) WHERE delegated_from IS NOT NULL;

-- M4：入站与公开表单的投递日志（第 11.10 节，ADR-081 第 5 条）：保留 30 天。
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

-- ADR-532：旧应用的 inbound_log 是普通表，改为按月分区：原表改名为 inbound_log_legacy 作为历史分区挂上（不复制数据），
-- 上界为升级当月的下月初（UTC；有更晚的行时取其所在月的下月初）；表为空时直接删掉。已是分区表时跳过（可重复执行）。
DO $do$
DECLARE
  upper timestamp;
BEGIN
  IF EXISTS (SELECT 1 FROM pg_partitioned_table WHERE partrelid = to_regclass('{{sys}}.inbound_log')) THEN
    RETURN;
  END IF;
  ALTER TABLE {{sys}}.inbound_log RENAME TO inbound_log_legacy;
  ALTER INDEX {{sys}}.inbound_log_pkey RENAME TO inbound_log_pkey_legacy;
  ALTER INDEX {{sys}}.ix_inbound_log_at RENAME TO ix_inbound_log_at_legacy;
  ALTER INDEX {{sys}}.ix_inbound_log_name RENAME TO ix_inbound_log_name_legacy;
  CREATE TABLE {{sys}}.inbound_log (LIKE {{sys}}.inbound_log_legacy INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING STORAGE,
    PRIMARY KEY (id, at)) PARTITION BY RANGE (at);
  CREATE INDEX ix_inbound_log_at ON {{sys}}.inbound_log (at DESC);
  CREATE INDEX ix_inbound_log_name ON {{sys}}.inbound_log (kind, name, at DESC);
  GRANT SELECT, INSERT, DELETE ON {{sys}}.inbound_log TO {{rw}};
  IF NOT EXISTS (SELECT 1 FROM {{sys}}.inbound_log_legacy) THEN
    DROP TABLE {{sys}}.inbound_log_legacy;
    RETURN;
  END IF;
  ALTER TABLE {{sys}}.inbound_log_legacy DROP CONSTRAINT inbound_log_pkey_legacy;
  SELECT greatest(date_trunc('month', now() AT TIME ZONE 'UTC'), coalesce(date_trunc('month', max(at) AT TIME ZONE 'UTC'), '-infinity'))
         + interval '1 month' INTO upper FROM {{sys}}.inbound_log_legacy;
  EXECUTE format('ALTER TABLE {{sys}}.inbound_log ATTACH PARTITION {{sys}}.inbound_log_legacy FOR VALUES FROM (MINVALUE) TO (%L)', upper::text || '+00');
END
$do$;

-- M5：服务时限计时（第 11.12 节，ADR-091）：每条记录、每个 SLA 一行。elapsed_s 为已累计的工作秒数（不含当前运行段），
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

-- ADR-511：草稿按资源双写
ALTER TABLE {{sys}}.dsl_version ADD COLUMN IF NOT EXISTS resources_hash text;
CREATE TABLE IF NOT EXISTS {{sys}}.dsl_resource (
  version_id    uuid NOT NULL REFERENCES {{sys}}.dsl_version (id) ON DELETE CASCADE,
  resource_id   text NOT NULL,
  source        text NOT NULL,
  source_hash   text NOT NULL,
  PRIMARY KEY (version_id, resource_id)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON {{sys}}.dsl_resource TO {{rw}};

-- ADR-525：审计与变更历史的兜底分区（维护任务长期未运行时写入不报错；补建分区时由维护任务把行搬进对应分区）
CREATE TABLE IF NOT EXISTS {{sys}}.audit_default PARTITION OF {{sys}}.audit DEFAULT;
CREATE TABLE IF NOT EXISTS {{sys}}.record_history_default PARTITION OF {{sys}}.record_history DEFAULT;

-- ADR-526：随运营时间增长的系统表补索引（执行计划检查发现的顺序扫描）
CREATE INDEX IF NOT EXISTS ix_record_share_expires ON {{sys}}.record_share (expires_at) WHERE expires_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS ix_comment_parent ON {{sys}}.comment (parent_id) WHERE parent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS ix_idempotency_created ON {{sys}}.idempotency (created_at);
CREATE INDEX IF NOT EXISTS ix_outbox_dispatched ON {{sys}}.outbox (dispatched_at) WHERE dispatched_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS ix_flow_instance_started ON {{sys}}.flow_instance (started_at DESC);
CREATE INDEX IF NOT EXISTS ix_approval_instance_record_all ON {{sys}}.approval_instance (object_id, record_id, created_at DESC) WHERE record_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS ix_approval_instance_created ON {{sys}}.approval_instance (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS ix_posting_entry_posting ON {{sys}}.posting_entry (posting_id, target_id, source_id);
CREATE INDEX IF NOT EXISTS ix_posting_entry_line ON {{sys}}.posting_entry (source_line_id) WHERE source_line_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS ix_approval_task_open ON {{sys}}.approval_task (instance_id) WHERE kind = 'approve' AND status = 'pending' AND superseded_at IS NULL;
CREATE INDEX IF NOT EXISTS ix_approval_task_cc_unread ON {{sys}}.approval_task (instance_id) WHERE kind = 'cc' AND read_at IS NULL;
