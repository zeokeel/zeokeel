-- ADR-525：平台审计与调用日志的兜底分区（与 sandbox_egress、agent_activity 一致）。
-- 分区维护任务连续失败时写入落进兜底分区而不报错；补建分区时由维护任务把落在新分区范围内的行搬进去。
CREATE TABLE IF NOT EXISTS platform.audit_default PARTITION OF platform.audit DEFAULT;
CREATE TABLE IF NOT EXISTS platform.call_log_default PARTITION OF platform.call_log DEFAULT;
