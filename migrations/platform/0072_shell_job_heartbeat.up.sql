-- 0072：后台命令的存活心跳（ADR-507，第 21.3 节 shell_exec）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改。
-- 命令所在实例每 20 秒写 heartbeat_at；心跳超过 90 秒未更新的 running 命令判定丢失（实例重启或宕机）。
-- 旧版本启动的命令没有心跳（NULL），仍按截止时间加宽限判定。
ALTER TABLE platform.agent_shell_job ADD COLUMN IF NOT EXISTS heartbeat_at timestamptz;
CREATE INDEX IF NOT EXISTS ix_shell_job_running ON platform.agent_shell_job (heartbeat_at) WHERE status = 'running';
