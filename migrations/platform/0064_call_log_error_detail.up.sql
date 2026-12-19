-- 0064：调用日志记录错误消息与原因（ADR-467，第 10.8 节）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改。
-- error_message：internal 为脱敏后的内部原因摘要，其他错误为对外 message（≤ 2000 字符）；
-- error_reason：错误 details.reason（如 capability_not_found）。成功调用两列均为 NULL。
-- call_log 是分区表，父表加列自动作用于全部分区。
ALTER TABLE platform.call_log ADD COLUMN IF NOT EXISTS error_message text
  CHECK (error_message IS NULL OR char_length(error_message) <= 2000);
ALTER TABLE platform.call_log ADD COLUMN IF NOT EXISTS error_reason text;
