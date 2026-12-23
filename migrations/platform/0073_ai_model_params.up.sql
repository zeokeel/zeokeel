-- 0073：OpenAI Responses 协议与模型参数（ADR-520，第 14.2 节、第 21.15 节）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改。
-- 协议增加 openai_responses（POST {base}/responses）。约束名是 0029 / 0070 建表时 PostgreSQL 的默认命名。
ALTER TABLE platform.ai_channel DROP CONSTRAINT IF EXISTS ai_channel_provider_check;
ALTER TABLE platform.ai_channel ADD CONSTRAINT ai_channel_provider_check
  CHECK (provider IN ('openai_compatible','openai_responses','anthropic'));
ALTER TABLE platform.ai_model DROP CONSTRAINT IF EXISTS ai_model_provider_check;
ALTER TABLE platform.ai_model ADD CONSTRAINT ai_model_provider_check
  CHECK (provider IN ('openai_compatible','openai_responses','anthropic'));

-- 模型参数：并入请求体顶层的自定义参数（JSON 对象；NULL = 无）。默认模型存 assistant.model_params 设置。
-- 取值规则（数量、大小、参数名、各协议保留字段）由能力层校验。
ALTER TABLE platform.ai_model ADD COLUMN IF NOT EXISTS params jsonb
  CHECK (params IS NULL OR jsonb_typeof(params) = 'object');
