-- 0063：每个模型的上下文长度（ADR-465，第 21.15 节）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改。
-- NULL = 未设置（平台按 128000 估算）；默认模型的同名设置是 assistant.context_window。
ALTER TABLE platform.ai_model ADD COLUMN IF NOT EXISTS context_window integer
  CHECK (context_window IS NULL OR context_window BETWEEN 8000 AND 2000000);
