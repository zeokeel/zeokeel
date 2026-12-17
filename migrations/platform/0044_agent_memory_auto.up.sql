-- 0044：自动记忆开关（第六轮 r6memory，ADR-345，第 21.14.5 节）。
-- 关闭后助理只在员工明确要求时保存记忆、不写每日工作日志；检索与使用已有记忆不受影响。
ALTER TABLE platform.agent_profile ADD COLUMN memory_auto boolean NOT NULL DEFAULT true;
