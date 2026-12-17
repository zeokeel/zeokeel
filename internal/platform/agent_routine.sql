-- 个人助理定时任务（第 21.13 节，ADR-252～255）。

-- name: routine_get
SELECT r.id, r.user_id, u.display_name, r.name, r.instruction, r.schedule, r.cron, r.workdays_only, r.timezone, r.enabled,
       r.admin_paused_at, r.admin_pause_reason, r.conversation_id, r.next_fire_at, r.created_at, r.updated_at,
       lr.id, lr.status, lr.created_at, lr.summary, lr.error,
       r.trigger_kind, r.trigger, r.per_record_daily
  FROM platform.agent_routine r
  JOIN platform.users u ON u.id = r.user_id
  LEFT JOIN LATERAL (SELECT id, status, created_at, summary, error FROM platform.agent_routine_run
                      WHERE routine_id = r.id ORDER BY created_at DESC, id DESC LIMIT 1) lr ON true
 WHERE r.id = $1;

-- name: routine_list_user
SELECT r.id, r.user_id, u.display_name, r.name, r.instruction, r.schedule, r.cron, r.workdays_only, r.timezone, r.enabled,
       r.admin_paused_at, r.admin_pause_reason, r.conversation_id, r.next_fire_at, r.created_at, r.updated_at,
       lr.id, lr.status, lr.created_at, lr.summary, lr.error,
       r.trigger_kind, r.trigger, r.per_record_daily
  FROM platform.agent_routine r
  JOIN platform.users u ON u.id = r.user_id
  LEFT JOIN LATERAL (SELECT id, status, created_at, summary, error FROM platform.agent_routine_run
                      WHERE routine_id = r.id ORDER BY created_at DESC, id DESC LIMIT 1) lr ON true
 WHERE r.user_id = $1
 ORDER BY r.created_at, r.id;

-- name: routine_admin_list
-- 全员定时任务概况：$1 员工（可空）；$2 状态（'' / active / paused / admin_paused）；$3 偏移；$4 条数。
SELECT r.id, r.user_id, u.display_name, r.name, r.instruction, r.schedule, r.cron, r.workdays_only, r.timezone, r.enabled,
       r.admin_paused_at, r.admin_pause_reason, r.conversation_id, r.next_fire_at, r.created_at, r.updated_at,
       lr.id, lr.status, lr.created_at, lr.summary, lr.error,
       r.trigger_kind, r.trigger, r.per_record_daily
  FROM platform.agent_routine r
  JOIN platform.users u ON u.id = r.user_id
  LEFT JOIN LATERAL (SELECT id, status, created_at, summary, error FROM platform.agent_routine_run
                      WHERE routine_id = r.id ORDER BY created_at DESC, id DESC LIMIT 1) lr ON true
 WHERE ($1::uuid IS NULL OR r.user_id = $1)
   AND ($2::text = ''
        OR ($2::text = 'active' AND r.enabled AND r.admin_paused_at IS NULL)
        OR ($2::text = 'paused' AND NOT r.enabled AND r.admin_paused_at IS NULL)
        OR ($2::text = 'admin_paused' AND r.admin_paused_at IS NOT NULL))
 ORDER BY r.created_at DESC, r.id DESC
 OFFSET $3 LIMIT $4;

-- name: routine_count_user
SELECT count(*) FROM platform.agent_routine WHERE user_id = $1;

-- name: routine_insert
INSERT INTO platform.agent_routine
  (id, user_id, name, instruction, schedule, cron, workdays_only, timezone, enabled, next_fire_at, created_at, updated_at,
   trigger_kind, trigger, trigger_app, trigger_object, per_record_daily, event_cursor)
VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7, $8, true, $9, $10, $10, $11, $12::jsonb, $13, $14, $15, $10);

-- name: routine_update
UPDATE platform.agent_routine
   SET name = $2, instruction = $3, schedule = $4::jsonb, cron = $5, workdays_only = $6, timezone = $7,
       next_fire_at = $8, updated_at = $9,
       trigger_kind = $10, trigger = $11::jsonb, trigger_app = $12, trigger_object = $13, per_record_daily = $14,
       event_cursor = CASE WHEN trigger_kind IS DISTINCT FROM $10 THEN $9 ELSE event_cursor END
 WHERE id = $1;

-- name: routine_set_enabled
-- 恢复时把事件游标移到当前，暂停期间的新待办不补触发（21.13.2）。
UPDATE platform.agent_routine SET enabled = $2, next_fire_at = $3, updated_at = $4,
       event_cursor = CASE WHEN $2 AND NOT enabled THEN $4 ELSE event_cursor END
 WHERE id = $1;

-- name: routine_set_admin_pause
UPDATE platform.agent_routine
   SET admin_paused_at = $2, admin_paused_by = $3, admin_pause_reason = $4, next_fire_at = $5, updated_at = $6,
       event_cursor = CASE WHEN $2::timestamptz IS NULL AND admin_paused_at IS NOT NULL THEN $6 ELSE event_cursor END
 WHERE id = $1;

-- name: routine_delete
DELETE FROM platform.agent_routine WHERE id = $1;

-- name: routine_due
-- 到期的定时任务：行锁 + SKIP LOCKED，多实例并发时各取不同的行（同一行只会被一个事务处理）。
-- $3：本轮已失败的定时任务（跳过它们继续处理后面的，ADR-319）。
SELECT id FROM platform.agent_routine
 WHERE enabled AND admin_paused_at IS NULL AND next_fire_at IS NOT NULL AND next_fire_at <= $1
   AND NOT (id = ANY($3::uuid[]))
 ORDER BY next_fire_at, id
 LIMIT $2
 FOR UPDATE SKIP LOCKED;

-- name: routine_advance
UPDATE platform.agent_routine SET next_fire_at = $2 WHERE id = $1;

-- name: routine_mark_run
UPDATE platform.agent_routine SET last_run_at = $2, conversation_id = $3 WHERE id = $1;

-- name: routine_active_run
-- 上一次（按时间 / 手动）运行是否还没结束（running / waiting）；blocked 不阻挡下一次；事件触发的运行彼此独立，不计入。
SELECT EXISTS (SELECT 1 FROM platform.agent_routine_run WHERE routine_id = $1 AND status IN ('running', 'waiting') AND trigger <> 'event');

-- name: routine_run_insert
-- 计划触发按 (routine_id, scheduled_at) 去重：冲突时不插入（返回 0 行）。
-- 事件触发按 (routine_id, event_key) 去重。$12 event_key、$13 subject_key、$14 subject_title（按时间 / 手动为 NULL）。
INSERT INTO platform.agent_routine_run
  (id, routine_id, user_id, trigger, scheduled_at, status, task_id, conversation_id, error, created_at, finished_at,
   event_key, subject_key, subject_title)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
ON CONFLICT DO NOTHING;

-- name: routine_runs
SELECT id, trigger, scheduled_at, status, task_id, conversation_id, summary, error, created_at, finished_at, subject_title
  FROM platform.agent_routine_run
 WHERE routine_id = $1
 ORDER BY created_at DESC, id DESC
 LIMIT $2;

-- name: routine_run_by_task
SELECT r.id, r.status, ro.id, ro.name, ro.conversation_id
  FROM platform.agent_routine_run r JOIN platform.agent_routine ro ON ro.id = r.routine_id
 WHERE r.task_id = $1
 FOR UPDATE OF r;

-- name: routine_run_set_status
UPDATE platform.agent_routine_run SET status = $2, summary = COALESCE($3, summary), error = $4, finished_at = $5 WHERE id = $1;

-- name: routine_conversation_ok
SELECT EXISTS (SELECT 1 FROM platform.assistant_conversation WHERE id = $1 AND user_id = $2 AND kind = 'personal');

-- name: routine_user_state
SELECT status, timezone FROM platform.users WHERE id = $1;

-- name: routine_calendar
-- 平台工作日历 default：工作的星期（1 = 周一）与特殊日期（放假 / 调休上班）。
SELECT c.weekdays, COALESCE(c.timezone, ''),
       COALESCE((SELECT jsonb_object_agg(d.day::text, d.kind) FROM platform.calendar_day d
                  WHERE d.calendar_id = c.id AND d.day BETWEEN $1::date AND $2::date), '{}'::jsonb)
  FROM platform.calendar c
 WHERE c.name = 'default';

-- name: routine_admin_summary
SELECT count(*),
       count(*) FILTER (WHERE enabled AND admin_paused_at IS NULL),
       count(*) FILTER (WHERE NOT enabled AND admin_paused_at IS NULL),
       count(*) FILTER (WHERE admin_paused_at IS NOT NULL),
       (SELECT count(*) FROM platform.agent_routine_run WHERE created_at >= $1 AND status <> 'skipped'),
       (SELECT count(*) FROM platform.agent_routine_run WHERE created_at >= $1 AND status IN ('failed', 'blocked', 'skipped'))
  FROM platform.agent_routine;

-- name: routine_record_targets
-- 有启用的记录触发定时任务的 应用/对象（outbox 订阅者匹配用，ADR-284）。
SELECT DISTINCT trigger_app || '/' || trigger_object FROM platform.agent_routine
 WHERE trigger_kind = 'record' AND enabled AND admin_paused_at IS NULL;

-- name: routine_record_candidates
SELECT id FROM platform.agent_routine
 WHERE trigger_kind = 'record' AND enabled AND admin_paused_at IS NULL AND trigger_app = $1 AND trigger_object = $2
 ORDER BY created_at, id;

-- name: routine_lock
SELECT 1 FROM platform.agent_routine WHERE id = $1 FOR UPDATE;

-- name: routine_event_seen
SELECT EXISTS (SELECT 1 FROM platform.agent_routine_run WHERE routine_id = $1 AND event_key = $2);

-- name: routine_subject_count
-- 同一定时任务同一触发对象自 $3（定时任务时区当天零点）以来已建任务的次数（跳过的不算）。
SELECT count(*) FROM platform.agent_routine_run
 WHERE routine_id = $1 AND subject_key = $2 AND created_at >= $3 AND status <> 'skipped';

-- name: routine_user_event_count
-- 员工最近一小时内事件触发建任务的次数（频控，ADR-285）。
SELECT count(*) FROM platform.agent_routine_run
 WHERE user_id = $1 AND trigger = 'event' AND created_at >= $2 AND status <> 'skipped';

-- name: routine_todo_due
-- 收到新待办触发的定时任务（每分钟轮询）；行锁 + SKIP LOCKED，多实例各取不同的行。
-- 游标最旧的优先（处理后游标推到现在，下一轮自然轮到别的）；$1 是本轮已处理过的（ADR-319）。
SELECT id, COALESCE(event_cursor, created_at), created_at FROM platform.agent_routine
 WHERE trigger_kind = 'todo' AND enabled AND admin_paused_at IS NULL
   AND NOT (id = ANY($1::uuid[]))
 ORDER BY COALESCE(event_cursor, created_at), id
 LIMIT 1
 FOR UPDATE SKIP LOCKED;

-- name: routine_todo_new
-- 员工的新待办：$2 起（含回看窗口）、$3 止；$4 来源（'' = 全部）、$5 应用（'' = 全部）；$7 定时任务（已处理过的不再读）。
SELECT id, source, title, created_at FROM platform.todo
 WHERE user_id = $1 AND status = 'open' AND env = 'prod' AND created_at > $2 AND created_at <= $3
   AND ($4::text = '' OR source = $4) AND ($5::text = '' OR app_key = $5)
   AND NOT EXISTS (SELECT 1 FROM platform.agent_routine_run r WHERE r.routine_id = $7 AND r.event_key = 'todo:' || platform.todo.id::text)
 ORDER BY created_at, id
 LIMIT $6;

-- name: routine_set_cursor
UPDATE platform.agent_routine SET event_cursor = $2 WHERE id = $1;

-- name: routine_postpone
-- 兜底推后下次运行时间（触发失败且无法按规则计算下次时间时）；只推后不提前。
UPDATE platform.agent_routine SET next_fire_at = GREATEST(next_fire_at, $2) WHERE id = $1;
