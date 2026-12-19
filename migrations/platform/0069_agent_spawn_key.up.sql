-- 0069：spawn_task 幂等键（ADR-481）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。
-- spawn_key 由派出位置（检查点上下文长度）与目标摘要生成：崩溃恢复后同一位置重新生成同一派出时
-- 返回已派出的后台任务，不重复派出。同一派出方内唯一。
ALTER TABLE platform.agent_task ADD COLUMN IF NOT EXISTS spawn_key text;
CREATE UNIQUE INDEX IF NOT EXISTS ux_task_spawn_key ON platform.agent_task (spawned_by_task_id, spawn_key)
  WHERE spawn_key IS NOT NULL;
