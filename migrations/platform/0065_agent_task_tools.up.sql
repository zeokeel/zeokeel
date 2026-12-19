-- 0065：任务工具与后台命令（第 20.3.8、21.8.1 节，ADR-473）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。
-- spawned_by_task_id：spawn_task 派出的后台任务记下派出它的任务（独立任务，不是子任务；派出方删除后置空）。
ALTER TABLE platform.agent_task ADD COLUMN IF NOT EXISTS spawned_by_task_id uuid
  REFERENCES platform.agent_task(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS ix_task_spawned_by ON platform.agent_task (spawned_by_task_id)
  WHERE spawned_by_task_id IS NOT NULL;

-- agent_shell_job：shell_exec 启动的后台命令。status 只前进：running → done / killed / lost。
-- result 是结束时的输出摘要（与 bash 工具结果同形，≤ 64KB）；完整输出在沙箱归档区（ADR-297）。
CREATE TABLE platform.agent_shell_job (
  id          uuid PRIMARY KEY,
  task_id     uuid NOT NULL REFERENCES platform.agent_task(id) ON DELETE CASCADE,
  user_id     uuid NOT NULL,
  command     text NOT NULL CHECK (char_length(command) <= 8000),
  description text,
  wait        boolean NOT NULL,
  status      text NOT NULL CHECK (status IN ('running', 'done', 'killed', 'lost')),
  started_at  timestamptz NOT NULL,
  deadline_at timestamptz NOT NULL,
  ended_at    timestamptz,
  result      jsonb CHECK (result IS NULL OR octet_length(result::text) <= 65536)
);
CREATE INDEX ix_shell_job_task ON platform.agent_shell_job (task_id, started_at);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.agent_shell_job TO zeokeel_platform_rw;
