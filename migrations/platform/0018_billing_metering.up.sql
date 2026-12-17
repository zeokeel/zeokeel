-- 0018：计费只计量模式与用量估算（第 20.5 节，ADR-196 / ADR-197）。
-- usage_record.estimated：提供方没有返回 usage 时按请求/响应字节估算 token（约 4 字节 / token），结算时置 true，供对账区分。
-- quota_usage.reserved：每日 token 配额的「在途预占」与「已结算用量」分开记：
--   used 只含已结算的实际用量；reserved 是调用前预占、结算/释放时扣回的在途额度。
--   预占被拒时据此区分「今日真的用完了（明天再试）」与「并发在途占满（稍后重试）」，消除假性限流；
--   进程崩溃遗留的预占只影响当天余量，次日自然失效（按自然日分行）。
ALTER TABLE platform.usage_record ADD COLUMN IF NOT EXISTS estimated boolean NOT NULL DEFAULT false;
ALTER TABLE platform.quota_usage ADD COLUMN IF NOT EXISTS reserved bigint NOT NULL DEFAULT 0;
