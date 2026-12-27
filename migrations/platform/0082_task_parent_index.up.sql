-- ADR-541：agent_task 按 parent_task_id 查子任务（计数、列表、认领）与删除主任务时的外键级联（ON DELETE CASCADE）
-- 原来没有索引，在 32 个分区里逐个全表扫描，耗时随任务表行数增长。只为子任务建部分索引（主任务的 parent_task_id 为空）。
-- 分区表不能 CREATE INDEX CONCURRENTLY：在升级停机窗口内执行，耗时随子任务数增长。
CREATE INDEX IF NOT EXISTS ix_task_parent ON platform.agent_task (parent_task_id, created_at)
  WHERE parent_task_id IS NOT NULL;
