-- 0022：个人助理定时例程（第 21.13 节，ADR-252～255）。
-- 例程到点由内置定时任务 agent_routine_tick 直接以员工身份创建来源为 routine 的助理任务；
-- 运行记录 agent_routine_run 的 (routine_id, scheduled_at) 唯一，保证多实例下同一计划时间只触发一次。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

CREATE TABLE platform.agent_routine (
  id                 uuid PRIMARY KEY,
  user_id            uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  name               text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 60),
  instruction        text NOT NULL CHECK (char_length(instruction) BETWEEN 1 AND 2000),
  schedule           jsonb NOT NULL,
  cron               text NOT NULL,
  workdays_only      boolean NOT NULL DEFAULT false,
  timezone           text NOT NULL,
  enabled            boolean NOT NULL DEFAULT true,
  admin_paused_at    timestamptz,
  admin_paused_by    uuid,
  admin_pause_reason text,
  conversation_id    uuid REFERENCES platform.assistant_conversation(id) ON DELETE SET NULL,
  next_fire_at       timestamptz,
  last_run_at        timestamptz,
  created_at         timestamptz NOT NULL,
  updated_at         timestamptz NOT NULL
);
CREATE INDEX ix_agent_routine_due ON platform.agent_routine (next_fire_at) WHERE enabled AND admin_paused_at IS NULL;
CREATE INDEX ix_agent_routine_user ON platform.agent_routine (user_id, created_at);

CREATE TABLE platform.agent_routine_run (
  id               uuid PRIMARY KEY,
  routine_id       uuid NOT NULL REFERENCES platform.agent_routine(id) ON DELETE CASCADE,
  user_id          uuid NOT NULL,
  trigger          text NOT NULL CHECK (trigger IN ('schedule','manual')),
  scheduled_at     timestamptz NOT NULL,
  status           text NOT NULL CHECK (status IN ('running','waiting','blocked','done','failed','cancelled','skipped')),
  task_id          uuid REFERENCES platform.agent_task(id) ON DELETE SET NULL,
  conversation_id  uuid,
  summary          text,
  error            text,
  created_at       timestamptz NOT NULL,
  finished_at      timestamptz
);
CREATE UNIQUE INDEX ux_agent_routine_run_slot ON platform.agent_routine_run (routine_id, scheduled_at) WHERE trigger = 'schedule';
CREATE INDEX ix_agent_routine_run_routine ON platform.agent_routine_run (routine_id, created_at DESC);
CREATE UNIQUE INDEX ux_agent_routine_run_task ON platform.agent_routine_run (task_id) WHERE task_id IS NOT NULL;

GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_routine, platform.agent_routine_run TO zeokeel_platform_rw;

-- 任务来源新增 routine（第 14.16.1 节）
ALTER TABLE platform.agent_task DROP CONSTRAINT ck_task_source_enum;
ALTER TABLE platform.agent_task ADD CONSTRAINT ck_task_source_enum CHECK (source <@ '["console_input","console_paste","page_context","mcp_inbound","inbound_webhook","inbound_email","im_message","file_content","browser_page","skill_prompt","scheduled","sandbox_output","external_tool","routine"]'::jsonb);

-- 用量用途新增 routine（ADR-254）
ALTER TABLE platform.usage_record DROP CONSTRAINT IF EXISTS usage_record_purpose_check;
ALTER TABLE platform.usage_record ADD CONSTRAINT usage_record_purpose_check CHECK (purpose IN ('build','data','personal','skill','routine'));
