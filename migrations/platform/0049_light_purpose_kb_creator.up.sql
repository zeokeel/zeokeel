-- 计费用途新增 light（会话标题等轻量辅助调用，ADR-365）。
-- 0047 之后约束形如 purpose = ANY ('{…}'::text[])，不便按正则追加，这里按完整取值重建。
ALTER TABLE platform.usage_record DROP CONSTRAINT IF EXISTS usage_record_purpose_check;
ALTER TABLE platform.usage_record ADD CONSTRAINT usage_record_purpose_check
  CHECK (purpose IN ('build','data','personal','skill','routine','web_search','knowledge','light'));

-- 建库人自动成为库管理员（ADR-366）：补齐升级前已建的库（建库人账号仍在时）。
INSERT INTO platform.kb_admin (kb_id, user_id, created_at)
SELECT k.id, k.created_by, k.created_at FROM platform.kb k
  JOIN platform.users u ON u.id = k.created_by
ON CONFLICT DO NOTHING;
