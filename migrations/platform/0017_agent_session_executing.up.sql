-- 同会话任务并行、只有「正在执行回合」串行（第 20.3.6 节，ADR-201）。
-- 原 ux_task_session_active 把 running / waiting_* / blocked 都算作会话活跃，导致 blocked 任务让同会话后续任务永久排队。
-- 新约束只覆盖「running 且持有租约」（调度器已领取、正在执行回合）；等待恢复（running 且 lease_until IS NULL）、
-- waiting_* 与 blocked 不再占用会话名额，由调度器在领取时按本约束串行。
DROP INDEX platform.ux_task_session_active;
CREATE UNIQUE INDEX ux_task_session_executing ON platform.agent_task (session_id)
  WHERE state = 'running' AND lease_until IS NOT NULL;
