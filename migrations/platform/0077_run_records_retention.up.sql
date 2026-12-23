-- ADR-527：运行记录按保留天数分批删除，删除条件用到的时间列补索引。
CREATE INDEX IF NOT EXISTS ix_notification_created ON platform.notification (created_at);
CREATE INDEX IF NOT EXISTS ix_todo_done ON platform.todo (done_at) WHERE status <> 'open';
CREATE INDEX IF NOT EXISTS ix_connector_call_created ON platform.connector_call (created_at);
CREATE INDEX IF NOT EXISTS ix_exec_started ON platform.sandbox_exec_result (started_at);
CREATE INDEX IF NOT EXISTS ix_runtime_event_at ON platform.user_runtime_event (at);
CREATE INDEX IF NOT EXISTS ix_agent_auto_rule_hit_at ON platform.agent_auto_rule_hit (at);
