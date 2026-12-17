-- 计费（第 20.5 节；ADR-162）：模型价目、用量、账户、资金流水与用户日限额用量。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改。
-- 当前首批实现的迁移号是 0014；沙箱与 Agent 相关迁移在后续实现时接续编号（见第 4.5.10 节）。

CREATE TABLE platform.model_price (
  model_id text NOT NULL,
  input_per_mtok numeric(12,4) NOT NULL,
  output_per_mtok numeric(12,4) NOT NULL,
  cache_read_per_mtok numeric(12,4),
  currency text NOT NULL DEFAULT 'CNY',
  effective_from timestamptz NOT NULL,
  effective_to timestamptz,
  updated_by uuid NOT NULL REFERENCES platform.users(id),
  PRIMARY KEY (model_id, effective_from),
  CONSTRAINT ck_price_period CHECK (effective_to IS NULL OR effective_to > effective_from),
  CONSTRAINT ck_price_amount CHECK (input_per_mtok >= 0 AND output_per_mtok >= 0 AND (cache_read_per_mtok IS NULL OR cache_read_per_mtok >= 0))
);
-- 同一模型同时最多一个未关闭的价目区间；历史区间由能力层在改价时关闭，禁止区间重叠。
CREATE UNIQUE INDEX ux_model_price_open ON platform.model_price (model_id) WHERE effective_to IS NULL;

CREATE TABLE platform.usage_record (
  id bigserial PRIMARY KEY,
  at timestamptz NOT NULL,
  user_id uuid NOT NULL REFERENCES platform.users(id),
  department_id uuid,
  task_id uuid,
  conversation_id uuid,
  app text,
  purpose text NOT NULL CHECK (purpose IN ('build','data','personal','skill')),
  model_id text NOT NULL,
  input_tokens bigint NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
  output_tokens bigint NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
  cache_read_tokens bigint NOT NULL DEFAULT 0 CHECK (cache_read_tokens >= 0),
  cost numeric(14,6) NOT NULL DEFAULT 0,
  reserved numeric(14,6) NOT NULL DEFAULT 0,
  settled boolean NOT NULL DEFAULT false,
  currency text NOT NULL,
  price_snapshot jsonb NOT NULL,
  request_id text
);
CREATE INDEX ix_usage_user_at ON platform.usage_record (user_id, at DESC);
CREATE INDEX ix_usage_dept_at ON platform.usage_record (department_id, at DESC);
CREATE INDEX ix_usage_task ON platform.usage_record (task_id) WHERE task_id IS NOT NULL;
-- 超时预扣回收候选查询（settled=false AND at<cutoff AND id>after ORDER BY id）使用部分索引，避免全表扫描（审计 H3）。
CREATE INDEX ix_usage_unsettled ON platform.usage_record (id) WHERE settled = false;

CREATE TABLE platform.billing_account (
  id uuid PRIMARY KEY,
  owner_type text NOT NULL CHECK (owner_type IN ('org','department','user')),
  owner_id uuid NOT NULL,
  period date NOT NULL,
  budget numeric(14,6) NOT NULL CHECK (budget >= 0),
  used numeric(14,6) NOT NULL DEFAULT 0 CHECK (used >= 0),
  carry_over numeric(14,6) NOT NULL DEFAULT 0,
  alert_80_at timestamptz,
  updated_at timestamptz NOT NULL,
  UNIQUE (owner_type, owner_id, period),
  CONSTRAINT ck_account_period CHECK (period = date_trunc('month', period)::date)
);

CREATE TABLE platform.billing_ledger (
  id bigserial PRIMARY KEY,
  at timestamptz NOT NULL,
  account_id uuid NOT NULL REFERENCES platform.billing_account(id),
  kind text NOT NULL CHECK (kind IN ('topup','adjust','carry_over','refund','overdraft')),
  amount numeric(14,6) NOT NULL,
  note text,
  actor uuid NOT NULL REFERENCES platform.users(id)
);

CREATE INDEX ix_billing_account_period ON platform.billing_account (period);
CREATE INDEX ix_billing_ledger_account_kind ON platform.billing_ledger (account_id, kind);

CREATE TABLE platform.billing_daily (
  user_id uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  day date NOT NULL,
  used numeric(14,6) NOT NULL DEFAULT 0 CHECK (used >= 0),
  PRIMARY KEY (user_id, day)
);

GRANT SELECT, INSERT, UPDATE ON platform.model_price TO zeokeel_platform_rw;
GRANT SELECT, INSERT, UPDATE ON platform.usage_record TO zeokeel_platform_rw;
GRANT SELECT, INSERT, UPDATE ON platform.billing_account TO zeokeel_platform_rw;
GRANT SELECT, INSERT ON platform.billing_ledger TO zeokeel_platform_rw;
GRANT SELECT, INSERT, UPDATE ON platform.billing_daily TO zeokeel_platform_rw;
GRANT USAGE, SELECT ON SEQUENCE platform.usage_record_id_seq, platform.billing_ledger_id_seq TO zeokeel_platform_rw;
