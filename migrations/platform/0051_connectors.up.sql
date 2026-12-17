-- 企业应用与连接器框架（第 23.5.1.1、23.6.1.1 节，ADR-381～385）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

-- 企业应用的新凭据项（ADR-381）：企业微信智能机器人 BotID / Secret、公众号 AppID / Secret。
-- secret 与身份源密钥同一信封加密（用途 idp）；IM 三家的应用凭据仍在 platform.idp。
CREATE TABLE platform.enterprise_app_credential (
  item        text PRIMARY KEY CHECK (item IN ('wecom_bot','wechat_mp')),
  app_id      text NOT NULL,
  secret      text NOT NULL,
  updated_by  uuid REFERENCES platform.users(id) ON DELETE SET NULL,
  updated_at  timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.enterprise_app_credential TO zeokeel_platform_rw;

-- 已导入的连接器包（ADR-382）：磁盘 connectors.dir 的缓存，管理端打开连接器目录时同步。
CREATE TABLE platform.connector_package (
  name        text NOT NULL,
  version     text NOT NULL,
  sha256      text NOT NULL DEFAULT '',
  license     text NOT NULL,
  manifest    jsonb NOT NULL,
  current     boolean NOT NULL DEFAULT false,
  imported_at timestamptz,
  synced_at   timestamptz NOT NULL,
  PRIMARY KEY (name, version)
);
CREATE UNIQUE INDEX ux_connector_package_current ON platform.connector_package (name) WHERE current;
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.connector_package TO zeokeel_platform_rw;

-- 开放范围（ADR-383）：全员 / 部门（含下级）/ 用户组；没有任何一行 = 管理员未开通。
CREATE TABLE platform.connector_grant (
  connector    text NOT NULL,
  subject_type text NOT NULL CHECK (subject_type IN ('all','department','group')),
  subject_id   uuid,
  created_by   uuid REFERENCES platform.users(id) ON DELETE SET NULL,
  created_at   timestamptz NOT NULL,
  CHECK ((subject_type = 'all') = (subject_id IS NULL))
);
CREATE UNIQUE INDEX ux_connector_grant ON platform.connector_grant (connector, subject_type, coalesce(subject_id, '00000000-0000-0000-0000-000000000000'::uuid));
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.connector_grant TO zeokeel_platform_rw;

-- 每个连接器的选项（ADR-383）：是否允许员工个人授权（默认关，D5）、是否允许会话内免确认（默认开）。
CREATE TABLE platform.connector_option (
  connector           text PRIMARY KEY,
  allow_personal_auth boolean NOT NULL DEFAULT false,
  allow_session_rule  boolean NOT NULL DEFAULT true,
  updated_by          uuid REFERENCES platform.users(id) ON DELETE SET NULL,
  updated_at          timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.connector_option TO zeokeel_platform_rw;

-- 员工的连接状态与个人凭据（ADR-384）：没有行 = 未连接；断开即删行。
CREATE TABLE platform.connector_account (
  user_id      uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  connector    text NOT NULL,
  mode         text NOT NULL CHECK (mode IN ('org','personal')),
  status       text NOT NULL CHECK (status IN ('connected','expired','error')),
  token_cipher text,
  expires_at   timestamptz,
  last_error   text,
  enabled      boolean NOT NULL DEFAULT true,
  connected_at timestamptz,
  last_used_at timestamptz,
  updated_at   timestamptz NOT NULL,
  PRIMARY KEY (user_id, connector)
);
CREATE INDEX ix_connector_account_connector ON platform.connector_account (connector);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.connector_account TO zeokeel_platform_rw;

-- 本次对话关掉的连接器（ADR-384）。
CREATE TABLE platform.connector_session_off (
  conversation_id uuid NOT NULL,
  connector       text NOT NULL,
  user_id         uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  created_at      timestamptz NOT NULL,
  PRIMARY KEY (conversation_id, connector)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.connector_session_off TO zeokeel_platform_rw;

-- 使用记录（ADR-384）：详情"最近 10 次"、目录页"近 7 天调用 / 对外发送"。
CREATE TABLE platform.connector_call (
  id         uuid PRIMARY KEY,
  user_id    uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  connector  text NOT NULL,
  kind       text NOT NULL CHECK (kind IN ('read','self_write','outbound')),
  summary    text NOT NULL,
  ok         boolean NOT NULL,
  task_id    uuid,
  created_at timestamptz NOT NULL
);
CREATE INDEX ix_connector_call_user ON platform.connector_call (user_id, connector, created_at DESC);
CREATE INDEX ix_connector_call_connector ON platform.connector_call (connector, created_at DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.connector_call TO zeokeel_platform_rw;
