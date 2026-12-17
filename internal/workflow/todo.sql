-- 统一待办同步（第 11.13 节，ADR-092）。

-- name: todo_xact
-- 当前事务 ID：同一事务中的多次变更只入队一次 todo.sync。
SELECT pg_current_xact_id()::text;

-- name: todo_open_tasks
-- 对账：应当是 open 待办的任务（进行中实例的待处理审批任务、未读抄送）。
SELECT t.id, t.instance_id, t.assignee_id
  FROM {{sys}}.approval_task t JOIN {{sys}}.approval_instance i ON i.id = t.instance_id
 WHERE (t.kind = 'approve' AND t.status = 'pending' AND t.superseded_at IS NULL AND i.status = 'running')
    OR (t.kind = 'cc' AND t.read_at IS NULL);

-- name: todo_task_instances
-- 对账：任务所属的实例（已不存在的任务不返回）。
SELECT id, instance_id FROM {{sys}}.approval_task WHERE id = ANY($1);

-- name: notify_prefs
-- 通知偏好（ADR-093）：接收人对某类通知选择的外部渠道；没有记录的用户不返回（按默认值）。
SELECT user_id, channels FROM platform.notify_pref WHERE user_id = ANY($1) AND kind = $2;
