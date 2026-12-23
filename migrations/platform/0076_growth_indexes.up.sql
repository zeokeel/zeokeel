-- ADR-526：随运营时间增长的表补索引（执行计划检查 test/plancheck 发现的顺序扫描）。
-- 升级在停机窗口内执行，普通 CREATE INDEX（锁写入直到建完）。

-- 助理任务：按等待对象查找（确认 / 审批 / 连接器授权）、未结束任务计数、按会话或运行时判断是否忙、按更新时间统计。
CREATE INDEX IF NOT EXISTS ix_task_waiting_id ON platform.agent_task (state, (waiting_for->>'id'));
CREATE INDEX IF NOT EXISTS ix_task_open ON platform.agent_task (state)
  WHERE state IN ('queued','running','waiting_user','waiting_approval','waiting_external');
CREATE INDEX IF NOT EXISTS ix_task_updated ON platform.agent_task (updated_at);
CREATE INDEX IF NOT EXISTS ix_task_session_busy ON platform.agent_task (session_id) WHERE state IN ('queued','running');
CREATE INDEX IF NOT EXISTS ix_task_runtime_busy ON platform.agent_task (user_runtime_id) WHERE state IN ('queued','running');

-- 后台任务：按结束时间清理与统计失败。
CREATE INDEX IF NOT EXISTS ix_job_finished ON platform.job (finished_at) WHERE status IN ('succeeded','cancelled','failed');

-- 短期数据的过期清理。
CREATE INDEX IF NOT EXISTS ix_login_failure_window ON platform.login_failure (window_start);
CREATE INDEX IF NOT EXISTS ix_oauth_auth_request_expires ON platform.oauth_auth_request (expires_at);
CREATE INDEX IF NOT EXISTS ix_oauth_grant_code_expires ON platform.oauth_grant (expires_at) WHERE kind = 'code';
CREATE INDEX IF NOT EXISTS ix_web_session_expires ON platform.web_session (expires_at);
CREATE INDEX IF NOT EXISTS ix_fed_personal_oauth_flow_expires ON platform.fed_personal_oauth_flow (expires_at);
CREATE INDEX IF NOT EXISTS ix_agent_wechat_pending_created ON platform.agent_wechat_pending (created_at);
CREATE INDEX IF NOT EXISTS ix_browser_relay_created ON platform.browser_relay (created_at);
CREATE INDEX IF NOT EXISTS ix_browser_confirmation_expires ON platform.browser_confirmation (expires_at);
CREATE INDEX IF NOT EXISTS ix_api_token_expires ON platform.api_token (expires_at) WHERE revoked_at IS NULL;

-- 未结束的知识库整理与离职交接（孤儿任务对账）。
CREATE INDEX IF NOT EXISTS ix_kb_compile_open ON platform.kb_compile (job_id) WHERE status IN ('queued','running');
CREATE INDEX IF NOT EXISTS ix_handover_open ON platform.handover (job_id) WHERE status IN ('queued','running');

-- 人员：按显示名匹配（导入、重名提示）、待清理的离职人员、可用密码登录的账号。
CREATE INDEX IF NOT EXISTS ix_user_display_name ON platform.users (display_name);
CREATE INDEX IF NOT EXISTS ix_user_left ON platform.users (left_at) WHERE status = 'disabled';
CREATE INDEX IF NOT EXISTS ix_user_password_login ON platform.users (id)
  WHERE password_hash IS NOT NULL AND status = 'active' AND NOT is_service;

-- 外键列：删除被引用的行时不扫全表。
CREATE INDEX IF NOT EXISTS ix_blackboard_created_by ON platform.agent_blackboard (created_by_task_id) WHERE created_by_task_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS ix_agent_routine_conversation ON platform.agent_routine (conversation_id) WHERE conversation_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS ix_fed_personal_oauth_flow_server ON platform.fed_personal_oauth_flow (server_id) WHERE server_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS ix_fed_personal_oauth_flow_result ON platform.fed_personal_oauth_flow (result_server_id) WHERE result_server_id IS NOT NULL;

-- 定时任务运行记录按时间统计（管理员概览）。
CREATE INDEX IF NOT EXISTS ix_agent_routine_run_created ON platform.agent_routine_run (created_at);
