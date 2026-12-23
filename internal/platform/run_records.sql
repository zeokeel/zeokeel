-- 运行记录保留（ADR-527）：超过 retention.records_days 的运行记录按批删除（每批 $2 行）。$1 为截止时间。
-- 分区表（ADR-530）上 ctid 只在单个分区内唯一：外层 DELETE 必须带同样的过期条件，
-- 别的分区里 ctid 相同的行不满足条件就不会被删（满足条件的本来也到期）。整月过期的分区由分区维护先行删除。

-- name: purge_notification
DELETE FROM platform.notification WHERE created_at < $1 AND ctid = ANY (ARRAY(
  SELECT ctid FROM platform.notification WHERE created_at < $1 LIMIT $2));

-- name: purge_todo
-- 只删除已结束（完成、取消）的待办；仍未完成的保留。
DELETE FROM platform.todo WHERE status <> 'open' AND done_at < $1 AND ctid = ANY (ARRAY(
  SELECT ctid FROM platform.todo WHERE status <> 'open' AND done_at < $1 LIMIT $2));

-- name: purge_connector_call
DELETE FROM platform.connector_call WHERE created_at < $1 AND ctid = ANY (ARRAY(
  SELECT ctid FROM platform.connector_call WHERE created_at < $1 LIMIT $2));

-- name: purge_sandbox_exec_result
DELETE FROM platform.sandbox_exec_result WHERE started_at < $1 AND ctid = ANY (ARRAY(
  SELECT ctid FROM platform.sandbox_exec_result WHERE started_at < $1 LIMIT $2));

-- name: purge_user_runtime_event
DELETE FROM platform.user_runtime_event WHERE at < $1 AND ctid = ANY (ARRAY(
  SELECT ctid FROM platform.user_runtime_event WHERE at < $1 LIMIT $2));

-- name: purge_agent_routine_run
DELETE FROM platform.agent_routine_run WHERE created_at < $1 AND ctid = ANY (ARRAY(
  SELECT ctid FROM platform.agent_routine_run WHERE created_at < $1 LIMIT $2));

-- name: purge_agent_auto_rule_hit
DELETE FROM platform.agent_auto_rule_hit WHERE at < $1 AND ctid = ANY (ARRAY(
  SELECT ctid FROM platform.agent_auto_rule_hit WHERE at < $1 LIMIT $2));
