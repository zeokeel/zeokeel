-- 0062：沙箱资源限额的员工单独设置（第 20.2.7 节，ADR-462）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。
-- 每列为空表示沿用全局默认（platform.setting 的 runtime.limits.default）；三列都为空时删除该行。
-- CHECK 只防明显错误；按本机容量的上限在能力里校验（容量随部署变化）。
CREATE TABLE platform.user_runtime_limit (
  user_id      uuid PRIMARY KEY REFERENCES platform.users(id) ON DELETE CASCADE,
  cpu_millis   int CHECK (cpu_millis IS NULL OR cpu_millis BETWEEN 250 AND 1024000),
  memory_mb    int CHECK (memory_mb IS NULL OR memory_mb BETWEEN 256 AND 4194304),
  workspace_mb int CHECK (workspace_mb IS NULL OR workspace_mb BETWEEN 256 AND 1048576),
  updated_by   uuid NOT NULL REFERENCES platform.users(id),
  updated_at   timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.user_runtime_limit TO zeokeel_platform_rw;
