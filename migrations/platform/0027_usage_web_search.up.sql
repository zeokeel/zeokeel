-- 0027：联网搜索按次计量（第 21.8.6 节，ADR-274）。
-- usage_record.purpose 新增 web_search：每次成功的 web_search 写一行（model_id = web_search:<服务>，token 与费用为 0，settled = true）。
ALTER TABLE platform.usage_record DROP CONSTRAINT IF EXISTS usage_record_purpose_check;
ALTER TABLE platform.usage_record ADD CONSTRAINT usage_record_purpose_check CHECK (purpose IN ('build','data','personal','skill','routine','web_search'));
