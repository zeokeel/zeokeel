-- 平台库初始结构（规格第 4.5 节，按各小节先后顺序建表）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行，对象属主均为 zeokeel_platform_owner。
-- 每张表建表后立即按第 4.5 节索引表的 "rw 权限" 列授予 zeokeel_platform_rw（禁止使用默认权限，第 4.2.2 节）。
-- 平台表不启用 RLS（第 4.2.3 节）。本文件发布后只增不改（第 15.4 节）。

-- 4.5.1 系统 ---------------------------------------------------------------

CREATE TABLE platform.schema_migration (
  version      int PRIMARY KEY,
  name         text NOT NULL,
  applied_at   timestamptz NOT NULL DEFAULT now(),
  checksum     text NOT NULL
);
GRANT SELECT ON platform.schema_migration TO zeokeel_platform_rw;

CREATE TABLE platform.instance (
  id           uuid PRIMARY KEY,
  hostname     text NOT NULL,
  version      text NOT NULL,
  roles        text[] NOT NULL,
  pools        jsonb NOT NULL DEFAULT '{}',
  started_at   timestamptz NOT NULL,
  last_seen    timestamptz NOT NULL,
  loaded       jsonb NOT NULL DEFAULT '{}'
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.instance TO zeokeel_platform_rw;

CREATE TABLE platform.setting (
  key          text PRIMARY KEY,
  value        jsonb NOT NULL,
  updated_by   uuid,
  updated_at   timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.setting TO zeokeel_platform_rw;

CREATE TABLE platform.data_key (
  id           text PRIMARY KEY,
  purpose      text NOT NULL,
  ciphertext   bytea NOT NULL,
  kek_version  int NOT NULL,
  created_at   timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.data_key TO zeokeel_platform_rw;

-- 4.5.2 用户与组织 ---------------------------------------------------------

CREATE TABLE platform.users (
  id             uuid PRIMARY KEY,
  username       text NOT NULL,
  display_name   text NOT NULL,
  email          text,
  phone          text,
  status         text NOT NULL,
  password_hash  text,
  totp_secret    text,
  locale         text NOT NULL DEFAULT 'zh-CN',
  timezone       text NOT NULL DEFAULT 'Asia/Shanghai',
  manager_id     uuid REFERENCES platform.users(id),
  is_service     boolean NOT NULL DEFAULT false,
  created_at     timestamptz NOT NULL,
  updated_at     timestamptz NOT NULL,
  last_login_at  timestamptz
);
CREATE UNIQUE INDEX ux_user_username ON platform.users (username);
CREATE UNIQUE INDEX ux_user_email ON platform.users (lower(email)) WHERE email IS NOT NULL;
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.users TO zeokeel_platform_rw;

CREATE TABLE platform.department (
  id          uuid PRIMARY KEY,
  parent_id   uuid REFERENCES platform.department(id),
  name        text NOT NULL,
  code        text,
  leader_id   uuid REFERENCES platform.users(id),
  sort        int NOT NULL DEFAULT 0,
  status      text NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.department TO zeokeel_platform_rw;

CREATE TABLE platform.department_closure (
  ancestor_id   uuid NOT NULL,
  descendant_id uuid NOT NULL,
  depth         int NOT NULL,
  PRIMARY KEY (ancestor_id, descendant_id)
);
CREATE INDEX ix_dept_closure_desc ON platform.department_closure (descendant_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.department_closure TO zeokeel_platform_rw;

CREATE TABLE platform.user_department (
  user_id     uuid NOT NULL REFERENCES platform.users(id),
  dept_id     uuid NOT NULL REFERENCES platform.department(id),
  is_primary  boolean NOT NULL,
  title       text,
  PRIMARY KEY (user_id, dept_id)
);
CREATE UNIQUE INDEX ux_user_primary_dept ON platform.user_department (user_id) WHERE is_primary;
CREATE INDEX ix_user_department_dept ON platform.user_department (dept_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.user_department TO zeokeel_platform_rw;

CREATE TABLE platform.user_closure (
  ancestor_id   uuid NOT NULL,
  descendant_id uuid NOT NULL,
  depth         int NOT NULL,
  PRIMARY KEY (ancestor_id, descendant_id)
);
CREATE INDEX ix_user_closure_desc ON platform.user_closure (descendant_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.user_closure TO zeokeel_platform_rw;

CREATE TABLE platform.groups (
  id          uuid PRIMARY KEY,
  name        text NOT NULL,
  description text
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.groups TO zeokeel_platform_rw;

CREATE TABLE platform.group_member (
  group_id uuid NOT NULL REFERENCES platform.groups(id),
  user_id  uuid NOT NULL REFERENCES platform.users(id),
  PRIMARY KEY (group_id, user_id)
);
CREATE INDEX ix_group_member_user ON platform.group_member (user_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.group_member TO zeokeel_platform_rw;

CREATE TABLE platform.role_binding (
  role         text NOT NULL,
  subject_type text NOT NULL,
  subject_id   uuid NOT NULL,
  PRIMARY KEY (role, subject_type, subject_id)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.role_binding TO zeokeel_platform_rw;

-- 4.5.3 应用注册 -----------------------------------------------------------

CREATE TABLE platform.app (
  id            uuid PRIMARY KEY,
  key           text NOT NULL UNIQUE,
  name          text NOT NULL,
  status        text NOT NULL,
  storage_mode  text NOT NULL DEFAULT 'schema',
  created_by    uuid NOT NULL,
  created_at    timestamptz NOT NULL,
  deleted_at    timestamptz
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.app TO zeokeel_platform_rw;

-- 4.5.4 身份提供方与 OAuth -------------------------------------------------

CREATE TABLE platform.idp (
  id          uuid PRIMARY KEY,
  kind        text NOT NULL,
  name        text NOT NULL,
  config      jsonb NOT NULL,
  secret      text,
  enabled     boolean NOT NULL,
  sync        jsonb
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.idp TO zeokeel_platform_rw;

CREATE TABLE platform.user_identity (
  idp_id      uuid NOT NULL REFERENCES platform.idp(id),
  subject     text NOT NULL,
  user_id     uuid NOT NULL REFERENCES platform.users(id),
  PRIMARY KEY (idp_id, subject)
);
CREATE INDEX ix_user_identity_user ON platform.user_identity (user_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.user_identity TO zeokeel_platform_rw;

CREATE TABLE platform.oauth_client (
  id            text PRIMARY KEY,
  kind          text NOT NULL,
  name          text NOT NULL,
  redirect_uris text[] NOT NULL DEFAULT '{}',
  secret_hash   text,
  service_user_id uuid REFERENCES platform.users(id),
  metadata      jsonb NOT NULL DEFAULT '{}',
  status        text NOT NULL,
  created_by    uuid,
  created_at    timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.oauth_client TO zeokeel_platform_rw;

CREATE TABLE platform.oauth_consent (
  user_id     uuid NOT NULL,
  client_id   text NOT NULL,
  resource    text NOT NULL,
  scopes      text[] NOT NULL,
  granted_at  timestamptz NOT NULL,
  revoked_at  timestamptz,
  PRIMARY KEY (user_id, client_id, resource)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.oauth_consent TO zeokeel_platform_rw;

CREATE TABLE platform.oauth_grant (
  id          text PRIMARY KEY,
  kind        text NOT NULL,
  user_id     uuid NOT NULL,
  client_id   text NOT NULL,
  resource    text NOT NULL,
  scopes      text[] NOT NULL,
  pkce_challenge text,
  redirect_uri text,
  nonce       text,
  auth_time   timestamptz,
  family_id   uuid NOT NULL,
  expires_at  timestamptz NOT NULL,
  used_at     timestamptz,
  revoked_at  timestamptz
);
CREATE INDEX ix_oauth_grant_family ON platform.oauth_grant (family_id);
CREATE INDEX ix_oauth_grant_user ON platform.oauth_grant (user_id, client_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.oauth_grant TO zeokeel_platform_rw;

CREATE TABLE platform.oauth_auth_request (
  id             uuid PRIMARY KEY,
  client_id      text NOT NULL,
  redirect_uri   text NOT NULL,
  scopes         text[] NOT NULL,
  resource       text NOT NULL,
  state          text,
  code_challenge text NOT NULL,
  nonce          text,
  user_id        uuid,
  expires_at     timestamptz NOT NULL,
  created_at     timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.oauth_auth_request TO zeokeel_platform_rw;

CREATE TABLE platform.signing_key (
  kid         text PRIMARY KEY,
  alg         text NOT NULL,
  private_key text NOT NULL,
  public_jwk  jsonb NOT NULL,
  status      text NOT NULL,
  created_at  timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.signing_key TO zeokeel_platform_rw;

CREATE TABLE platform.web_session (
  id_hash     text PRIMARY KEY,
  user_id     uuid NOT NULL,
  auth_time   timestamptz NOT NULL,
  auth_methods text[] NOT NULL,
  created_at  timestamptz NOT NULL,
  last_seen   timestamptz NOT NULL,
  expires_at  timestamptz NOT NULL,
  ip          inet,
  user_agent  text
);
CREATE INDEX ix_web_session_user ON platform.web_session (user_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.web_session TO zeokeel_platform_rw;

CREATE TABLE platform.webauthn_credential (
  id          bytea PRIMARY KEY,
  user_id     uuid NOT NULL,
  public_key  bytea NOT NULL,
  sign_count  bigint NOT NULL,
  name        text,
  created_at  timestamptz NOT NULL,
  last_used_at timestamptz
);
CREATE INDEX ix_webauthn_credential_user ON platform.webauthn_credential (user_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.webauthn_credential TO zeokeel_platform_rw;

CREATE TABLE platform.login_failure (
  key           text PRIMARY KEY,
  count         int NOT NULL,
  window_start  timestamptz NOT NULL,
  locked_until  timestamptz
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.login_failure TO zeokeel_platform_rw;

-- 4.5.5 确认、通知、审计 ---------------------------------------------------

CREATE TABLE platform.pending_confirmation (
  id              uuid PRIMARY KEY,
  user_id         uuid NOT NULL,
  client_id       text NOT NULL,
  scopes          text[] NOT NULL,
  channel         text NOT NULL,
  capability_id   text NOT NULL,
  args            jsonb NOT NULL,
  args_hash       text NOT NULL,
  snapshot_no     bigint,
  preview         jsonb,
  risk            text NOT NULL,
  status          text NOT NULL,
  requires_reauth boolean NOT NULL,
  created_at      timestamptz NOT NULL,
  expires_at      timestamptz NOT NULL,
  decided_at      timestamptz,
  result          jsonb
);
CREATE INDEX ix_pending_confirmation_user ON platform.pending_confirmation (user_id, created_at DESC);
CREATE INDEX ix_pending_confirmation_cleanup ON platform.pending_confirmation (status, expires_at);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.pending_confirmation TO zeokeel_platform_rw;

CREATE TABLE platform.notification (
  id          uuid PRIMARY KEY,
  user_id     uuid NOT NULL,
  app_key     text,
  kind        text NOT NULL,
  title       text NOT NULL,
  body        text,
  link        jsonb,
  read_at     timestamptz,
  created_at  timestamptz NOT NULL
);
CREATE INDEX ix_notification_user ON platform.notification (user_id, created_at DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.notification TO zeokeel_platform_rw;

CREATE TABLE platform.audit (
  id             uuid NOT NULL,
  at             timestamptz NOT NULL,
  user_id        uuid,
  client_id      text,
  channel        text,
  capability_id  text NOT NULL,
  outcome        text NOT NULL,
  args           jsonb,
  result_summary jsonb,
  trace_id       text,
  duration_ms    int,
  PRIMARY KEY (id, at)
) PARTITION BY RANGE (at);
CREATE INDEX ix_audit_user ON platform.audit (user_id, at);
CREATE INDEX ix_audit_client ON platform.audit (client_id, at);
GRANT SELECT, INSERT ON platform.audit TO zeokeel_platform_rw;

CREATE TABLE platform.call_log (
  id             uuid NOT NULL,
  at             timestamptz NOT NULL,
  user_id        uuid,
  client_id      text,
  channel        text NOT NULL,
  app_key        text,
  capability_id  text NOT NULL,
  outcome        text NOT NULL,
  error_code     text,
  duration_ms    int NOT NULL,
  ip             inet,
  trace_id       text,
  PRIMARY KEY (id, at)
) PARTITION BY RANGE (at);
CREATE INDEX ix_call_log_user ON platform.call_log (user_id, at);
CREATE INDEX ix_call_log_client ON platform.call_log (client_id, at);
GRANT SELECT, INSERT ON platform.call_log TO zeokeel_platform_rw;

-- 4.5.6 幂等与额度 ---------------------------------------------------------

CREATE TABLE platform.idempotency (
  principal_id    uuid NOT NULL,
  client_id       text NOT NULL,
  capability_id   text NOT NULL,
  key             text NOT NULL,
  args_hash       text NOT NULL,
  status          text NOT NULL,
  confirmation_id uuid,
  result          jsonb,
  created_at      timestamptz NOT NULL,
  PRIMARY KEY (principal_id, client_id, capability_id, key)
);
CREATE INDEX ix_idempotency_created ON platform.idempotency (created_at);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.idempotency TO zeokeel_platform_rw;

CREATE TABLE platform.quota_usage (
  user_id   uuid NOT NULL,
  kind      text NOT NULL,
  day       date NOT NULL,
  used      bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, kind, day)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.quota_usage TO zeokeel_platform_rw;

-- 4.5.7 任务队列 -----------------------------------------------------------

CREATE TABLE platform.job (
  id            uuid PRIMARY KEY,
  queue         text NOT NULL,
  kind          text NOT NULL,
  app_key       text,
  payload       jsonb NOT NULL,
  priority      smallint NOT NULL DEFAULT 0,
  run_at        timestamptz NOT NULL,
  attempts      int NOT NULL DEFAULT 0,
  max_attempts  int NOT NULL DEFAULT 10,
  status        text NOT NULL,
  locked_by     uuid,
  locked_until  timestamptz,
  last_error    text,
  unique_key    text,
  created_by    uuid,
  progress      jsonb,
  result        jsonb,
  created_at    timestamptz NOT NULL,
  finished_at   timestamptz
);
CREATE INDEX ix_job_ready ON platform.job (queue, priority DESC, run_at) WHERE status = 'queued';
CREATE UNIQUE INDEX ux_job_unique ON platform.job (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued','running');
CREATE INDEX ix_job_lease ON platform.job (locked_until) WHERE status = 'running';
CREATE INDEX ix_job_creator ON platform.job (created_by, created_at DESC);
CREATE INDEX ix_job_app ON platform.job (app_key, created_at DESC) WHERE app_key IS NOT NULL;
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.job TO zeokeel_platform_rw;

-- 第 11.6 节 定时任务状态 -------------------------------------------------

CREATE TABLE platform.schedule_state (
  key           text PRIMARY KEY,
  last_fire_at  timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.schedule_state TO zeokeel_platform_rw;
