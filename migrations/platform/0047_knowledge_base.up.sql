-- 企业知识库（第 22 章，ADR-355～358）：多库、按人 / 用户组 / 部门 / 全员授权只读，库管理员维护；
-- 导入的资料（原文件 + 抽取文本）由后台编译任务以 LLM Wiki 方式整体整理为 wiki 页面（带版本历史）。
CREATE TABLE platform.kb (
  id          uuid PRIMARY KEY,
  name        text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 60),
  description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 500),
  icon        text NOT NULL DEFAULT '' CHECK (char_length(icon) <= 32),
  created_by  uuid REFERENCES platform.users(id) ON DELETE SET NULL,
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL
);
CREATE UNIQUE INDEX ux_kb_name ON platform.kb (lower(name));
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.kb TO zeokeel_platform_rw;

-- 库管理员：可导入资料、触发编译、编辑页面、管理授权。平台管理员天然拥有全部库的管理权（不落行）。
CREATE TABLE platform.kb_admin (
  kb_id      uuid NOT NULL REFERENCES platform.kb(id) ON DELETE CASCADE,
  user_id    uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (kb_id, user_id)
);
CREATE INDEX ix_kb_admin_user ON platform.kb_admin (user_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.kb_admin TO zeokeel_platform_rw;

-- 只读授权：user / group / department（含下级部门）/ all（全员，subject_id 为空）。
CREATE TABLE platform.kb_grant (
  kb_id        uuid NOT NULL REFERENCES platform.kb(id) ON DELETE CASCADE,
  subject_type text NOT NULL CHECK (subject_type IN ('user','group','department','all')),
  subject_id   uuid,
  created_at   timestamptz NOT NULL,
  CONSTRAINT ck_kb_grant_subject CHECK ((subject_type = 'all') = (subject_id IS NULL))
);
CREATE UNIQUE INDEX ux_kb_grant ON platform.kb_grant (kb_id, subject_type, coalesce(subject_id, '00000000-0000-0000-0000-000000000000'::uuid));
CREATE INDEX ix_kb_grant_subject ON platform.kb_grant (subject_type, subject_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.kb_grant TO zeokeel_platform_rw;

-- 原始资料：粘贴文本或上传文件（txt / md / docx / pdf）。status：uploading（分片上传中）→ pending（待编译）
-- → compiled；抽取失败 / 扫描件 / 不支持的格式为 failed（error 给出业务化原因）。
CREATE TABLE platform.kb_source (
  id          uuid PRIMARY KEY,
  kb_id       uuid NOT NULL REFERENCES platform.kb(id) ON DELETE CASCADE,
  title       text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 200),
  kind        text NOT NULL CHECK (kind IN ('text','file')),
  file_name   text NOT NULL DEFAULT '',
  mime        text NOT NULL DEFAULT '',
  bytes       bigint NOT NULL DEFAULT 0,
  text        text NOT NULL DEFAULT '',
  status      text NOT NULL CHECK (status IN ('uploading','pending','compiled','failed')),
  error       text NOT NULL DEFAULT '',
  compile_id  uuid,
  imported_by uuid REFERENCES platform.users(id) ON DELETE SET NULL,
  imported_at timestamptz NOT NULL,
  compiled_at timestamptz
);
CREATE INDEX ix_kb_source_kb ON platform.kb_source (kb_id, imported_at DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.kb_source TO zeokeel_platform_rw;

-- 原文件内容（与列表分表，列表查询不读大字段）。
CREATE TABLE platform.kb_source_blob (
  source_id uuid PRIMARY KEY REFERENCES platform.kb_source(id) ON DELETE CASCADE,
  content   bytea NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.kb_source_blob TO zeokeel_platform_rw;

-- wiki 页面：path 以 / 分层（index 为总览页）；sources 为引用的资料；edited_by_kind 为最后编辑者（ai / human）；
-- human_edited_at 为最近一次人工编辑时间（编译时人工内容优先，ADR-357）；locked 的页面 AI 不得修改。
CREATE TABLE platform.kb_page (
  id              uuid PRIMARY KEY,
  kb_id           uuid NOT NULL REFERENCES platform.kb(id) ON DELETE CASCADE,
  path            text NOT NULL CHECK (char_length(path) BETWEEN 1 AND 200),
  title           text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 200),
  summary         text NOT NULL DEFAULT '' CHECK (char_length(summary) <= 300),
  content         text NOT NULL DEFAULT '' CHECK (char_length(content) <= 100000),
  sources         uuid[] NOT NULL DEFAULT '{}',
  locked          boolean NOT NULL DEFAULT false,
  version         int NOT NULL DEFAULT 1,
  edited_by_kind  text NOT NULL CHECK (edited_by_kind IN ('ai','human')),
  edited_by       uuid REFERENCES platform.users(id) ON DELETE SET NULL,
  human_edited_at timestamptz,
  tokens          tsvector NOT NULL,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL
);
CREATE UNIQUE INDEX ux_kb_page_path ON platform.kb_page (kb_id, path);
CREATE INDEX ix_kb_page_tokens ON platform.kb_page USING gin (tokens);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.kb_page TO zeokeel_platform_rw;

-- 页面版本历史（每次保存一行；回滚 = 以旧版本内容新建一个版本）。
CREATE TABLE platform.kb_page_version (
  page_id        uuid NOT NULL REFERENCES platform.kb_page(id) ON DELETE CASCADE,
  version        int NOT NULL,
  path           text NOT NULL,
  title          text NOT NULL,
  summary        text NOT NULL DEFAULT '',
  content        text NOT NULL DEFAULT '',
  sources        uuid[] NOT NULL DEFAULT '{}',
  edited_by_kind text NOT NULL CHECK (edited_by_kind IN ('ai','human')),
  edited_by      uuid REFERENCES platform.users(id) ON DELETE SET NULL,
  compile_id     uuid,
  note           text NOT NULL DEFAULT '',
  created_at     timestamptz NOT NULL,
  PRIMARY KEY (page_id, version)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.kb_page_version TO zeokeel_platform_rw;

-- 编译（整理）记录：每次导入或手动重建一行；后台任务（platform.job kind=platform.kb_compile）执行。
-- changes：[{path,title,op:create|update|delete,humanEdited?}]；log：[{at,text}]（业务化步骤）。
CREATE TABLE platform.kb_compile (
  id            uuid PRIMARY KEY,
  kb_id         uuid NOT NULL REFERENCES platform.kb(id) ON DELETE CASCADE,
  mode          text NOT NULL CHECK (mode IN ('incremental','rebuild')),
  status        text NOT NULL CHECK (status IN ('queued','running','done','failed')),
  requested_by  uuid REFERENCES platform.users(id) ON DELETE SET NULL,
  job_id        uuid,
  source_ids    uuid[] NOT NULL DEFAULT '{}',
  summary       text NOT NULL DEFAULT '',
  error         text NOT NULL DEFAULT '',
  changes       jsonb NOT NULL DEFAULT '[]',
  log           jsonb NOT NULL DEFAULT '[]',
  model_calls   int NOT NULL DEFAULT 0,
  input_tokens  bigint NOT NULL DEFAULT 0,
  output_tokens bigint NOT NULL DEFAULT 0,
  created_at    timestamptz NOT NULL,
  started_at    timestamptz,
  finished_at   timestamptz
);
CREATE INDEX ix_kb_compile_kb ON platform.kb_compile (kb_id, created_at DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.kb_compile TO zeokeel_platform_rw;

-- 计费用途新增 knowledge（知识库编译的模型调用）。保留已有取值（其他迁移可能已追加），只追加 knowledge。
DO $$
DECLARE
  def  text;
  vals text[];
BEGIN
  SELECT pg_get_constraintdef(c.oid) INTO def FROM pg_constraint c
   WHERE c.conname = 'usage_record_purpose_check' AND c.conrelid = 'platform.usage_record'::regclass;
  IF def IS NULL THEN
    RETURN;
  END IF;
  SELECT array_agg(m[1]) INTO vals FROM regexp_matches(def, '''([a-z_]+)''', 'g') AS m;
  IF 'knowledge' = ANY (vals) THEN
    RETURN;
  END IF;
  vals := vals || 'knowledge'::text;
  EXECUTE 'ALTER TABLE platform.usage_record DROP CONSTRAINT usage_record_purpose_check';
  EXECUTE format('ALTER TABLE platform.usage_record ADD CONSTRAINT usage_record_purpose_check CHECK (purpose = ANY (%L::text[]))', vals);
END $$;
