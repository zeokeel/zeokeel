-- 0016：Agent 确认回灌完整结果（不进入对外 result 的 identProjection；仅平台内部补偿/回灌使用）。
-- pending_confirmation.result 仍只存标识性字段（10.6.3）；agent_result 存剔除一次性密钥后的完整执行结果（失败时为错误 JSON），
-- 供确认回灌失败后的维护补偿（ResumeStaleAgentConfirmations）恢复完整工具结果。非 Agent 确认可为 NULL。
ALTER TABLE platform.pending_confirmation ADD COLUMN IF NOT EXISTS agent_result jsonb;
