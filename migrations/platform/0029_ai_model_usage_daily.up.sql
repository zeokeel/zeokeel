-- 0029：多模型（第 21.15 节，ADR-279）与计费细化（第 21.16.8 节，ADR-281、ADR-282）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改。
--
-- 默认模型仍是 assistant.* 设置（不搬移任何数据，已有 API Key 密文原样保留）；本表只存其他模型。
-- api_key 是与 assistant.api_key 同一 DEK 用途加密的密文，永不回显。
CREATE TABLE platform.ai_model (
  key               text PRIMARY KEY CHECK (key ~ '^[a-z][a-z0-9_-]{0,31}$'),
  title             text NOT NULL DEFAULT '' CHECK (char_length(title) <= 40),
  provider          text NOT NULL CHECK (provider IN ('openai_compatible','anthropic')),
  base_url          text NOT NULL,
  api_key           text NOT NULL,
  model             text NOT NULL CHECK (char_length(model) BETWEEN 1 AND 200),
  max_output_tokens int CHECK (max_output_tokens IS NULL OR max_output_tokens BETWEEN 1024 AND 131072),
  updated_by        uuid,
  updated_at        timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.ai_model TO zeokeel_platform_rw;

-- 缓存写 token 与单价（ADR-281）：缓存读 / 写 token 与 input_tokens 互不重叠；单价为空时按输入单价计。
ALTER TABLE platform.usage_record ADD COLUMN IF NOT EXISTS cache_write_tokens bigint NOT NULL DEFAULT 0
  CHECK (cache_write_tokens >= 0);
ALTER TABLE platform.model_price ADD COLUMN IF NOT EXISTS cache_write_per_mtok numeric(12,4)
  CHECK (cache_write_per_mtok IS NULL OR cache_write_per_mtok >= 0);

-- 永久日账本（ADR-282）：由计费维护任务从 usage_record 滚动汇总（按日删除后重算，幂等）；明细过保留期删除后仍可查。
-- day 为平台时区（server.timezone）自然日；department_id 取明细的写入时快照（不随员工调岗变化）。
CREATE TABLE platform.usage_daily (
  day                date NOT NULL,
  user_id            uuid NOT NULL,
  department_id      uuid,
  app                text NOT NULL DEFAULT '',
  purpose            text NOT NULL,
  model_id           text NOT NULL,
  currency           text NOT NULL,
  calls              bigint NOT NULL DEFAULT 0,
  input_tokens       bigint NOT NULL DEFAULT 0,
  output_tokens      bigint NOT NULL DEFAULT 0,
  cache_read_tokens  bigint NOT NULL DEFAULT 0,
  cache_write_tokens bigint NOT NULL DEFAULT 0,
  cost               numeric(14,6) NOT NULL DEFAULT 0,
  estimated_calls    bigint NOT NULL DEFAULT 0
);
CREATE INDEX ix_usage_daily_day ON platform.usage_daily (day);
CREATE INDEX ix_usage_daily_user_day ON platform.usage_daily (user_id, day);
CREATE INDEX ix_usage_daily_dept_day ON platform.usage_daily (department_id, day);
GRANT SELECT, INSERT, DELETE ON platform.usage_daily TO zeokeel_platform_rw;

-- 明细保留期清理（billing.usage_retention_days，ADR-282）需要删除过期明细。
GRANT DELETE ON platform.usage_record TO zeokeel_platform_rw;
