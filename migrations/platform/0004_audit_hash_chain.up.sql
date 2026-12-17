-- 审计哈希链（规格第 10.8.1 节，M5）：platform.audit 增加 chain_seq / prev_hash / hash，链头表 platform.audit_chain。
-- 内容与 store.PlatformAuditChain().DDL() 一致（store 单元测试校验）；启用前写入的审计行三列为空（"未入链"）。

ALTER TABLE platform.audit ADD COLUMN IF NOT EXISTS chain_seq bigint, ADD COLUMN IF NOT EXISTS prev_hash text, ADD COLUMN IF NOT EXISTS hash text;

CREATE INDEX IF NOT EXISTS ix_audit_chain_seq ON platform.audit (chain_seq);

CREATE TABLE IF NOT EXISTS platform.audit_chain (
  chain      text PRIMARY KEY,
  seq        bigint NOT NULL,
  hash       text NOT NULL,
  updated_at timestamptz NOT NULL
);

GRANT SELECT, INSERT, UPDATE ON platform.audit_chain TO "zeokeel_platform_rw";
