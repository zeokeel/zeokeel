-- 黑板条目的 created_by_task_id 改为删除任务时置空（ADR-479）：
-- 子任务把结论写进主任务黑板后，删除子任务（离职清理、测试清表）不再被外键挡住。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。
ALTER TABLE platform.agent_blackboard DROP CONSTRAINT IF EXISTS agent_blackboard_created_by_task_id_fkey;
ALTER TABLE platform.agent_blackboard
  ADD CONSTRAINT agent_blackboard_created_by_task_id_fkey
  FOREIGN KEY (created_by_task_id) REFERENCES platform.agent_task(id) ON DELETE SET NULL;
