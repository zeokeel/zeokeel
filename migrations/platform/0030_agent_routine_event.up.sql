-- 0030：事件触发的定时任务（第 21.13.2 节，ADR-284～286）。
-- agent_routine 增加触发方式：schedule（按时间，缺省）/ record（记录新建或变化）/ date（日期到期前 N 天）/ todo（收到新待办）；
-- agent_routine_run 增加 trigger = event 与事件去重键、触发对象。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

ALTER TABLE platform.agent_routine
  ADD COLUMN trigger_kind     text NOT NULL DEFAULT 'schedule' CHECK (trigger_kind IN ('schedule','record','date','todo')),
  ADD COLUMN trigger          jsonb,
  ADD COLUMN trigger_app      text,
  ADD COLUMN trigger_object   text,
  ADD COLUMN per_record_daily integer NOT NULL DEFAULT 1 CHECK (per_record_daily BETWEEN 1 AND 10),
  ADD COLUMN event_cursor     timestamptz;
CREATE INDEX ix_agent_routine_record ON platform.agent_routine (trigger_app, trigger_object)
  WHERE trigger_kind = 'record' AND enabled AND admin_paused_at IS NULL;
CREATE INDEX ix_agent_routine_todo ON platform.agent_routine (user_id)
  WHERE trigger_kind = 'todo' AND enabled AND admin_paused_at IS NULL;

ALTER TABLE platform.agent_routine_run DROP CONSTRAINT agent_routine_run_trigger_check;
ALTER TABLE platform.agent_routine_run ADD CONSTRAINT agent_routine_run_trigger_check CHECK (trigger IN ('schedule','manual','event'));
ALTER TABLE platform.agent_routine_run
  ADD COLUMN event_key     text,
  ADD COLUMN subject_key   text,
  ADD COLUMN subject_title text;
CREATE UNIQUE INDEX ux_agent_routine_run_event ON platform.agent_routine_run (routine_id, event_key) WHERE event_key IS NOT NULL;
CREATE INDEX ix_agent_routine_run_subject ON platform.agent_routine_run (routine_id, subject_key, created_at) WHERE subject_key IS NOT NULL;
CREATE INDEX ix_agent_routine_run_user_event ON platform.agent_routine_run (user_id, created_at) WHERE trigger = 'event';
