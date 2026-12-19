-- 0070：模型渠道（ADR-491，第 21.15 节）。渠道保存接入方式（协议、地址、密钥），模型挂在渠道下只保存模型名与参数。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改。
-- 默认渠道（key = 'default'）不在本表，仍是 assistant.provider / base_url / api_key 设置。
CREATE TABLE IF NOT EXISTS platform.ai_channel (
  key        text PRIMARY KEY CHECK (key ~ '^[a-z][a-z0-9_-]{0,31}$' AND key <> 'default'),
  title      text NOT NULL DEFAULT '' CHECK (char_length(title) <= 40),
  provider   text NOT NULL CHECK (provider IN ('openai_compatible','anthropic')),
  base_url   text NOT NULL,
  api_key    text NOT NULL,
  updated_by uuid,
  updated_at timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.ai_channel TO zeokeel_platform_rw;

-- 模型所属渠道：'default' = 默认渠道，其余为 ai_channel.key（不加外键：默认渠道不是表中的行；删除渠道时由能力层检查）。
ALTER TABLE platform.ai_model ADD COLUMN IF NOT EXISTS channel_key text;

-- 既有模型各自成为一个渠道（接入方式与密文原样搬移），标题取地址的主机名。
INSERT INTO platform.ai_channel (key, title, provider, base_url, api_key, updated_by, updated_at)
SELECT left('c' || m.key, 32), left(coalesce(substring(m.base_url from '://([^/:?#]+)'), ''), 40),
       m.provider, m.base_url, m.api_key, m.updated_by, m.updated_at
FROM platform.ai_model m
WHERE m.channel_key IS NULL
ON CONFLICT (key) DO NOTHING;
UPDATE platform.ai_model SET channel_key = left('c' || key, 32) WHERE channel_key IS NULL;
ALTER TABLE platform.ai_model ALTER COLUMN channel_key SET NOT NULL;
CREATE INDEX IF NOT EXISTS ix_ai_model_channel ON platform.ai_model (channel_key);
