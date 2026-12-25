-- 流程引擎的平台库查询（第 2.6 节）。{{sys}} 为 app_<key>_sys；应用表语句以 zeokeel_app_<key>_rw 执行，
-- platform.* 语句以 zeokeel_platform_rw 执行。

-- ======== 定义（第 11.4.2 节） ========

-- name: current_version
SELECT published_version_no FROM {{sys}}.current_state;

-- name: dsl_content
SELECT content FROM {{sys}}.dsl_version WHERE version_no = $1;

-- ======== outbox 与分发（第 11.2 节） ========

-- name: outbox_insert
-- 写 outbox 与 NOTIFY 合成一条语句（ADR-537）：$3 = 通道，$4 = 应用引用。
WITH o AS (INSERT INTO {{sys}}.outbox (id, event, created_at) VALUES ($1, $2, now()) RETURNING 1)
SELECT pg_notify($3, $4) FROM o;

-- name: outbox_lock
SELECT pg_try_advisory_xact_lock(hashtextextended('zeokeel:outbox:' || $1, 0));

-- name: outbox_pending
SELECT id, event FROM {{sys}}.outbox WHERE dispatched_at IS NULL ORDER BY id LIMIT $1;

-- name: outbox_mark_dispatched
UPDATE {{sys}}.outbox SET dispatched_at = now() WHERE id = ANY($1);

-- name: has_waiting
SELECT EXISTS (SELECT 1 FROM {{sys}}.flow_instance WHERE status = 'waiting');

-- name: active_apps
-- v2：已创建测试环境的应用另返回应用引用 "<key>@test"（分发、调度与清理同样作用于测试环境，第 11.9 节）。
SELECT key FROM platform.app WHERE status = 'active'
UNION ALL
SELECT key || '@test' FROM platform.app WHERE status = 'active' AND test_env_status IN ('ready', 'syncing', 'blocked', 'failed')
ORDER BY 1;

-- name: app_name
-- 任务失败通知的正文写应用名称（ADR-140）。
SELECT name FROM platform.app WHERE key = $1;

-- ======== 流程实例（第 11.4 节） ========

-- name: instance_insert
INSERT INTO {{sys}}.flow_instance (id, workflow_id, dsl_version, status, input, context, position, waiting_for, run_as, trigger_key,
                                   started_at, updated_at, error, state)
VALUES ($1, $2, $3, $4, $5, $6, $7, NULL, $8, $9, $10, $10, NULL, $11)
ON CONFLICT DO NOTHING;

-- name: instance_by_trigger
SELECT id FROM {{sys}}.flow_instance WHERE trigger_key = $1;

-- name: instance_lock
SELECT id, workflow_id, dsl_version, status, input, context, position, waiting_for, run_as, trigger_key, started_at, updated_at, error, state
  FROM {{sys}}.flow_instance WHERE id = $1 FOR UPDATE;

-- name: instance_get
SELECT id, workflow_id, dsl_version, status, input, context, position, waiting_for, run_as, trigger_key, started_at, updated_at, error, state
  FROM {{sys}}.flow_instance WHERE id = $1;

-- name: instance_list
SELECT id, workflow_id, dsl_version, status, input, context, position, waiting_for, run_as, trigger_key, started_at, updated_at, error, state
  FROM {{sys}}.flow_instance
 WHERE ($1 = '' OR status = $1) AND ($2 = '' OR workflow_id = $2)
 ORDER BY started_at DESC LIMIT $3;

-- name: instance_all
SELECT id, workflow_id, dsl_version, status, input, context, position, waiting_for, run_as, trigger_key, started_at, updated_at, error, state
  FROM {{sys}}.flow_instance ORDER BY started_at;

-- name: instance_save
UPDATE {{sys}}.flow_instance
   SET status = $2, context = $3, position = $4, waiting_for = $5, error = $6, updated_at = $7, state = $8
 WHERE id = $1;

-- name: instance_cancel
UPDATE {{sys}}.flow_instance SET status = 'cancelled', waiting_for = NULL, updated_at = now() WHERE id = $1;

-- name: instances_waiting_event
SELECT i.id, i.waiting_for, (SELECT coalesce(max(seq), 0) + 1 FROM {{sys}}.flow_step s WHERE s.instance_id = i.id)
  FROM {{sys}}.flow_instance i
 WHERE i.status = 'waiting' AND i.waiting_for ? 'event';

-- name: step_next_seq
SELECT coalesce(max(seq), 0) + 1 FROM {{sys}}.flow_step WHERE instance_id = $1;

-- name: step_insert
INSERT INTO {{sys}}.flow_step (instance_id, seq, position, task_type, status, input, output, error, started_at, finished_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- name: step_list
SELECT seq, position, status, started_at, finished_at, error FROM {{sys}}.flow_step WHERE instance_id = $1 ORDER BY seq;

-- ======== 审批（第 11.5 节） ========

-- name: approval_lock
SELECT id, approval_id, dsl_version, object_id, record_id, purpose, frozen_call, initiator_id, status, current_step, created_at, finished_at, executed_at
  FROM {{sys}}.approval_instance WHERE id = $1 FOR UPDATE;

-- name: approval_get
SELECT id, approval_id, dsl_version, object_id, record_id, purpose, frozen_call, initiator_id, status, current_step, created_at, finished_at, executed_at
  FROM {{sys}}.approval_instance WHERE id = $1;

-- name: approval_insert
INSERT INTO {{sys}}.approval_instance (id, approval_id, dsl_version, object_id, record_id, purpose, frozen_call, initiator_id, status,
                                       current_step, created_at, finished_at, executed_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'running', NULL, $9, NULL, NULL);

-- name: approval_set_step
UPDATE {{sys}}.approval_instance SET current_step = $2, status = $3 WHERE id = $1;

-- name: approval_set_purpose
UPDATE {{sys}}.approval_instance SET purpose = $2 WHERE id = $1;

-- name: approval_finish
UPDATE {{sys}}.approval_instance SET status = $2, finished_at = $3 WHERE id = $1;

-- name: approval_resume
UPDATE {{sys}}.approval_instance SET status = 'running' WHERE id = $1;

-- name: approval_mark_executed
UPDATE {{sys}}.approval_instance SET executed_at = now() WHERE id = $1 AND executed_at IS NULL;

-- name: approval_mark_failed
UPDATE {{sys}}.approval_instance SET status = 'approved_failed' WHERE id = $1;

-- name: approval_locking
SELECT approval_id, dsl_version FROM {{sys}}.approval_instance
 WHERE object_id = $1 AND record_id = $2
   AND (status IN ('running','suspended') OR (status = 'approved' AND executed_at IS NULL));

-- name: approval_status
SELECT status FROM {{sys}}.approval_instance WHERE id = $1;

-- name: approval_status_by_task
SELECT i.status FROM {{sys}}.approval_instance i JOIN {{sys}}.approval_task t ON t.instance_id = i.id WHERE t.id = $1;

-- 审批列表按 (created_at, id) 降序游标分页（第 7.2.2 节同一游标格式）：$3 为 limit + 1，$4 / $5 为游标位置（NULL 为第一页），
-- $6 / $7 按对象稳定 ID 与记录 ID 过滤（'' / NULL 为不过滤）。
-- name: approval_list_initiated
SELECT id, approval_id, dsl_version, object_id, record_id, purpose, frozen_call, initiator_id, status, current_step, created_at, finished_at, executed_at
  FROM {{sys}}.approval_instance
 WHERE initiator_id = $1 AND ($2 = '' OR status = $2)
   AND ($4::timestamptz IS NULL OR created_at < $4 OR (created_at = $4 AND id < $5))
   AND ($6 = '' OR object_id = $6) AND ($7::uuid IS NULL OR record_id = $7)
 ORDER BY created_at DESC, id DESC LIMIT $3;

-- name: approval_list_involved
SELECT id, approval_id, dsl_version, object_id, record_id, purpose, frozen_call, initiator_id, status, current_step, created_at, finished_at, executed_at
  FROM {{sys}}.approval_instance
 WHERE id IN (SELECT instance_id FROM {{sys}}.approval_task WHERE assignee_id = $1 OR delegated_from = $1) AND ($2 = '' OR status = $2)
   AND ($4::timestamptz IS NULL OR created_at < $4 OR (created_at = $4 AND id < $5))
   AND ($6 = '' OR object_id = $6) AND ($7::uuid IS NULL OR record_id = $7)
 ORDER BY created_at DESC, id DESC LIMIT $3;

-- name: approval_list_all
SELECT id, approval_id, dsl_version, object_id, record_id, purpose, frozen_call, initiator_id, status, current_step, created_at, finished_at, executed_at
  FROM {{sys}}.approval_instance
 WHERE $1::uuid IS NOT NULL AND ($2 = '' OR status = $2)
   AND ($4::timestamptz IS NULL OR created_at < $4 OR (created_at = $4 AND id < $5))
   AND ($6 = '' OR object_id = $6) AND ($7::uuid IS NULL OR record_id = $7)
 ORDER BY created_at DESC, id DESC LIMIT $3;

-- name: task_insert
INSERT INTO {{sys}}.approval_task (id, instance_id, step, assignee_id, status, created_at, due_at, substituted_for, branch, delegated_from)
VALUES ($1, $2, $3, $4, 'pending', $5, $6, $7, NULLIF($8, ''), $9);

-- name: task_insert_cc
INSERT INTO {{sys}}.approval_task (id, instance_id, step, assignee_id, status, created_at, kind)
VALUES ($1, $2, $3, $4, 'cc', $5, 'cc');

-- name: task_step_tasks
SELECT id, instance_id, step, assignee_id, status, comment, decided_at, created_at, due_at, substituted_for, coalesce(branch, ''), kind, delegated_from, field_values, read_at, superseded_at
  FROM {{sys}}.approval_task WHERE instance_id = $1 AND step = $2 AND kind = 'approve' AND superseded_at IS NULL ORDER BY created_at, id;

-- name: task_cancel_branch
UPDATE {{sys}}.approval_task SET status = 'cancelled' WHERE instance_id = $1 AND step = $2 AND coalesce(branch, '') = $3 AND status = 'pending';

-- name: task_set_fields
UPDATE {{sys}}.approval_task SET field_values = $2 WHERE id = $1;

-- name: task_supersede_steps
UPDATE {{sys}}.approval_task SET superseded_at = $3 WHERE instance_id = $1 AND step = ANY($2) AND kind = 'approve' AND superseded_at IS NULL;

-- name: task_approvers
SELECT step, assignee_id, delegated_from FROM {{sys}}.approval_task
 WHERE instance_id = $1 AND kind = 'approve' AND status = 'approved' AND superseded_at IS NULL ORDER BY decided_at, id;

-- name: task_steps_entered
SELECT DISTINCT step FROM {{sys}}.approval_task WHERE instance_id = $1 AND kind = 'approve';

-- name: task_cc_read
UPDATE {{sys}}.approval_task SET read_at = $3 WHERE instance_id = $1 AND assignee_id = $2 AND kind = 'cc' AND read_at IS NULL;

-- name: approval_last_for_record
SELECT purpose FROM {{sys}}.approval_instance
 WHERE object_id = $1 AND record_id = $2 AND approval_id = $3 AND id <> $4 ORDER BY created_at DESC, id DESC LIMIT 1;

-- name: task_instance
SELECT instance_id FROM {{sys}}.approval_task WHERE id = $1;

-- name: task_get
SELECT id, instance_id, step, assignee_id, status, comment, decided_at, created_at, due_at, substituted_for, coalesce(branch, ''), kind, delegated_from, field_values, read_at, superseded_at FROM {{sys}}.approval_task WHERE id = $1;

-- name: task_list
SELECT id, instance_id, step, assignee_id, status, comment, decided_at, created_at, due_at, substituted_for, coalesce(branch, ''), kind, delegated_from, field_values, read_at, superseded_at
  FROM {{sys}}.approval_task WHERE instance_id = $1 ORDER BY created_at, id;

-- name: task_decide
UPDATE {{sys}}.approval_task SET status = $2, comment = $3, decided_at = $4 WHERE id = $1 AND status = 'pending';

-- name: task_step_counts
SELECT count(*) FILTER (WHERE status <> 'transferred'), count(*) FILTER (WHERE status = 'pending')
  FROM {{sys}}.approval_task WHERE instance_id = $1 AND step = $2 AND status <> 'cancelled';

-- name: task_cancel_step
UPDATE {{sys}}.approval_task SET status = 'cancelled' WHERE instance_id = $1 AND step = $2 AND status = 'pending';

-- name: task_cancel_all
UPDATE {{sys}}.approval_task SET status = 'cancelled' WHERE instance_id = $1 AND status = 'pending';

-- name: task_decided_count
SELECT count(*) FROM {{sys}}.approval_task WHERE instance_id = $1 AND kind = 'approve' AND status IN ('approved','rejected','returned');

-- name: task_overdue
SELECT id, instance_id, step, assignee_id, status, comment, decided_at, created_at, due_at, substituted_for, coalesce(branch, ''), kind, delegated_from, field_values, read_at, superseded_at
  FROM {{sys}}.approval_task
 WHERE instance_id = $1 AND step = $2 AND status = 'pending' AND due_at IS NOT NULL AND due_at <= $3
 ORDER BY created_at, id;

-- name: task_clear_due
UPDATE {{sys}}.approval_task SET due_at = NULL WHERE id = $1;

-- name: task_list_pending
SELECT t.id, t.instance_id, t.step, t.assignee_id, t.status, t.comment, t.decided_at, t.created_at, t.due_at, t.substituted_for, coalesce(t.branch, ''), t.kind, t.delegated_from, t.field_values, t.read_at, t.superseded_at,
       i.id, i.approval_id, i.dsl_version, i.object_id, i.record_id, i.purpose, i.frozen_call, i.initiator_id, i.status, i.current_step,
       i.created_at, i.finished_at, i.executed_at
  FROM {{sys}}.approval_task t JOIN {{sys}}.approval_instance i ON i.id = t.instance_id
 WHERE t.assignee_id = $1 AND t.status = 'pending' AND i.status = 'running' AND ($2 = '' OR i.object_id = $2)
   AND ($4::timestamptz IS NULL OR t.created_at < $4 OR (t.created_at = $4 AND t.id < $5))
 ORDER BY t.created_at DESC, t.id DESC LIMIT $3;

-- name: task_list_done
SELECT t.id, t.instance_id, t.step, t.assignee_id, t.status, t.comment, t.decided_at, t.created_at, t.due_at, t.substituted_for, coalesce(t.branch, ''), t.kind, t.delegated_from, t.field_values, t.read_at, t.superseded_at,
       i.id, i.approval_id, i.dsl_version, i.object_id, i.record_id, i.purpose, i.frozen_call, i.initiator_id, i.status, i.current_step,
       i.created_at, i.finished_at, i.executed_at
  FROM {{sys}}.approval_task t JOIN {{sys}}.approval_instance i ON i.id = t.instance_id
 WHERE t.assignee_id = $1 AND t.kind = 'approve' AND t.status IN ('approved','rejected','transferred','returned') AND ($2 = '' OR i.object_id = $2)
   AND ($4::timestamptz IS NULL OR t.created_at < $4 OR (t.created_at = $4 AND t.id < $5))
 ORDER BY t.created_at DESC, t.id DESC LIMIT $3;

-- name: task_list_cc
SELECT t.id, t.instance_id, t.step, t.assignee_id, t.status, t.comment, t.decided_at, t.created_at, t.due_at, t.substituted_for, coalesce(t.branch, ''), t.kind, t.delegated_from, t.field_values, t.read_at, t.superseded_at,
       i.id, i.approval_id, i.dsl_version, i.object_id, i.record_id, i.purpose, i.frozen_call, i.initiator_id, i.status, i.current_step,
       i.created_at, i.finished_at, i.executed_at
  FROM {{sys}}.approval_task t JOIN {{sys}}.approval_instance i ON i.id = t.instance_id
 WHERE t.assignee_id = $1 AND t.kind = 'cc' AND ($2 = '' OR i.object_id = $2)
   AND ($4::timestamptz IS NULL OR t.created_at < $4 OR (t.created_at = $4 AND t.id < $5))
 ORDER BY t.created_at DESC, t.id DESC LIMIT $3;

-- name: task_list_delegated
SELECT t.id, t.instance_id, t.step, t.assignee_id, t.status, t.comment, t.decided_at, t.created_at, t.due_at, t.substituted_for, coalesce(t.branch, ''), t.kind, t.delegated_from, t.field_values, t.read_at, t.superseded_at,
       i.id, i.approval_id, i.dsl_version, i.object_id, i.record_id, i.purpose, i.frozen_call, i.initiator_id, i.status, i.current_step,
       i.created_at, i.finished_at, i.executed_at
  FROM {{sys}}.approval_task t JOIN {{sys}}.approval_instance i ON i.id = t.instance_id
 WHERE t.delegated_from = $1 AND ($2 = '' OR i.object_id = $2)
   AND ($4::timestamptz IS NULL OR t.created_at < $4 OR (t.created_at = $4 AND t.id < $5))
 ORDER BY t.created_at DESC, t.id DESC LIMIT $3;

-- name: audit_savepoint
SAVEPOINT zeokeel_audit;

-- name: audit_rollback
ROLLBACK TO SAVEPOINT zeokeel_audit;

-- name: audit_release
RELEASE SAVEPOINT zeokeel_audit;

-- ======== 通知（第 4.5.5 节） ========

-- name: notification_lock
-- 通知按月分区（ADR-530），主键是 (id, created_at)，不能再用 ON CONFLICT (id) 去重：
-- 先按 ID 取事务级咨询锁，再在下一条语句里 NOT EXISTS 判断（新语句的快照能看到并发事务已提交的同 ID 通知）。
SELECT pg_advisory_xact_lock(hashtextextended('notification:' || $1::text, 0));

-- name: notification_insert
-- 同一 ID 已有通知时不写（调用方先执行 notification_lock）。
INSERT INTO platform.notification (id, user_id, app_key, kind, title, body, link, created_at, env)
SELECT $1, $2, $3, $4, $5, $6, $7, now(), $8
 WHERE NOT EXISTS (SELECT 1 FROM platform.notification WHERE id = $1);

-- name: user_email
SELECT email FROM platform.users WHERE id = $1 AND status = 'active';

-- ======== 调度（第 11.6 节） ========

-- name: scheduler_lock
SELECT pg_try_advisory_xact_lock(hashtextextended('zeokeel:scheduler', 0));

-- name: schedule_get
SELECT last_fire_at FROM platform.schedule_state WHERE key = $1;

-- name: schedule_insert
INSERT INTO platform.schedule_state (key, last_fire_at) VALUES ($1, $2);

-- name: schedule_set
UPDATE platform.schedule_state SET last_fire_at = $2 WHERE key = $1;

-- name: schedule_delete_stale
-- 删除不再对应任何定时项的 wf: 行（$1 为当前全部 wf: 键；$2 为本次未能读取定义的应用的键前缀模式，不删除）。
DELETE FROM platform.schedule_state
 WHERE key LIKE 'wf:%' AND NOT (key = ANY($1::text[])) AND NOT (key LIKE ANY($2::text[]));

-- ======== 密钥、Webhook（第 4.6.2 节、第 11.7 节） ========

-- name: secret_get
SELECT ciphertext FROM {{sys}}.secret WHERE name = $1;

-- name: webhook_disabled
SELECT name FROM {{sys}}.webhook_state WHERE disabled_at IS NOT NULL;

-- name: webhook_succeeded
INSERT INTO {{sys}}.webhook_state (name, consecutive_failures, updated_at) VALUES ($1, 0, now())
ON CONFLICT (name) DO UPDATE SET consecutive_failures = 0, updated_at = now();

-- name: webhook_failed
INSERT INTO {{sys}}.webhook_state (name, consecutive_failures, updated_at) VALUES ($1, 1, now())
ON CONFLICT (name) DO UPDATE SET consecutive_failures = {{sys}}.webhook_state.consecutive_failures + 1, updated_at = now()
RETURNING consecutive_failures, disabled_at IS NOT NULL;

-- name: webhook_disable
UPDATE {{sys}}.webhook_state SET disabled_at = now(), updated_at = now() WHERE name = $1 AND disabled_at IS NULL;

-- name: webhook_reset
DELETE FROM {{sys}}.webhook_state WHERE name = ANY($1::text[]);

-- name: instance_fault
UPDATE {{sys}}.flow_instance SET status = 'faulted', waiting_for = NULL, error = $2, updated_at = now() WHERE id = $1;

-- name: intercepted_effect_insert
INSERT INTO {{sys}}.intercepted_effect (id, at, kind, source, target, summary, record_ids, flow_instance_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: intercepted_effect_purge
DELETE FROM {{sys}}.intercepted_effect WHERE at < $1;
