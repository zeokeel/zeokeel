-- 0053：企业机器人（第 23 章 6.2、5.7.5，ADR-391～396）。
-- 机器人是公司的公共答疑窗口：只读管理员绑定的知识库（kb_grant.subject_type = 'bot'），不进员工的 Agent 任务循环；
-- 对话与运营数据（赞踩、没答上来的问题、按天用量）记在 bot_conversation / bot_message；用量计到机器人所属部门。

CREATE TABLE platform.bot (
  id             uuid PRIMARY KEY,
  name           text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 40),
  avatar         text NOT NULL DEFAULT '' CHECK (char_length(avatar) <= 32),
  intro          text NOT NULL DEFAULT '' CHECK (char_length(intro) <= 200),
  greeting       text NOT NULL DEFAULT '' CHECK (char_length(greeting) <= 500),
  persona        text NOT NULL DEFAULT '' CHECK (char_length(persona) <= 2000),
  -- 模型：空串为平台默认模型；否则为「AI 模型」页中已保存模型的 key（已删除时回落到默认模型）。
  model_key      text NOT NULL DEFAULT '' CHECK (char_length(model_key) <= 32),
  fallback_text  text NOT NULL CHECK (char_length(fallback_text) BETWEEN 1 AND 500),
  department_id  uuid REFERENCES platform.department(id) ON DELETE SET NULL,
  audience       text NOT NULL DEFAULT 'internal' CHECK (audience IN ('internal','external')),
  enabled        boolean NOT NULL DEFAULT false,
  -- 扩展位：附加能力（第一版恒为空数组，以后由管理员逐项勾选）。
  extras         jsonb NOT NULL DEFAULT '[]'::jsonb,
  created_by     uuid REFERENCES platform.users(id) ON DELETE SET NULL,
  created_at     timestamptz NOT NULL,
  updated_at     timestamptz NOT NULL
);
CREATE UNIQUE INDEX ux_bot_name ON platform.bot (lower(name));
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.bot TO zeokeel_platform_rw;

-- 渠道：每个机器人每种渠道一行。config 为非机密配置，secret_cipher 为机密项（JSON 对象）整体信封加密；
-- status 由渠道适配器（r7channel / r7embed）回写：off 未启用 / pending 等待连接 / connected 已连接 / error 连接出错。
CREATE TABLE platform.bot_channel (
  id                 uuid PRIMARY KEY,
  bot_id             uuid NOT NULL REFERENCES platform.bot(id) ON DELETE CASCADE,
  kind               text NOT NULL CHECK (kind IN ('wecom','feishu','dingtalk','web','mp')),
  enabled            boolean NOT NULL DEFAULT false,
  enterprise_app_id  uuid REFERENCES platform.idp(id) ON DELETE SET NULL,
  config             jsonb NOT NULL DEFAULT '{}'::jsonb,
  secret_cipher      text NOT NULL DEFAULT '',
  secret_keys        text[] NOT NULL DEFAULT '{}',
  status             text NOT NULL DEFAULT 'off' CHECK (status IN ('off','pending','connected','error')),
  last_error         text NOT NULL DEFAULT '' CHECK (char_length(last_error) <= 500),
  status_at          timestamptz,
  created_at         timestamptz NOT NULL,
  updated_at         timestamptz NOT NULL,
  UNIQUE (bot_id, kind)
);
CREATE INDEX ix_bot_channel_kind ON platform.bot_channel (kind) WHERE enabled;
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.bot_channel TO zeokeel_platform_rw;

-- 对话：机器人 + 渠道 + 对方（人或群）一条；网页试用的对方为 trial:<管理员>:<会话>。
CREATE TABLE platform.bot_conversation (
  id          uuid PRIMARY KEY,
  bot_id      uuid NOT NULL REFERENCES platform.bot(id) ON DELETE CASCADE,
  channel     text NOT NULL CHECK (channel IN ('wecom','feishu','dingtalk','web','mp','trial')),
  peer_key    text NOT NULL CHECK (char_length(peer_key) BETWEEN 1 AND 200),
  is_group    boolean NOT NULL DEFAULT false,
  created_at  timestamptz NOT NULL,
  last_at     timestamptz NOT NULL,
  UNIQUE (bot_id, channel, peer_key)
);
CREATE INDEX ix_bot_conversation_last ON platform.bot_conversation (bot_id, last_at DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.bot_conversation TO zeokeel_platform_rw;

-- 消息：role user 为提问，assistant 为回答（question 冗余提问原文，便于运营页）。
-- answered = false 为没答上来（知识库里查不到、出错、超过检索上限）；gap_status 为运营处理状态：
-- open 待处理 / converted 已转为知识库资料草稿 / ignored 已忽略。feedback：1 赞、-1 踩、0 未评价。
CREATE TABLE platform.bot_message (
  id              uuid PRIMARY KEY,
  conversation_id uuid NOT NULL REFERENCES platform.bot_conversation(id) ON DELETE CASCADE,
  bot_id          uuid NOT NULL REFERENCES platform.bot(id) ON DELETE CASCADE,
  channel         text NOT NULL,
  role            text NOT NULL CHECK (role IN ('user','assistant')),
  content         text NOT NULL DEFAULT '',
  question        text NOT NULL DEFAULT '',
  citations       jsonb NOT NULL DEFAULT '[]'::jsonb,
  answered        boolean NOT NULL DEFAULT true,
  error           text NOT NULL DEFAULT '',
  feedback        smallint NOT NULL DEFAULT 0 CHECK (feedback IN (-1, 0, 1)),
  gap_status      text NOT NULL DEFAULT '' CHECK (gap_status IN ('','open','converted','ignored')),
  gap_kb_id       uuid,
  external_id     text NOT NULL DEFAULT '' CHECK (char_length(external_id) <= 200),
  model_id        text NOT NULL DEFAULT '',
  model_calls     int NOT NULL DEFAULT 0,
  input_tokens    bigint NOT NULL DEFAULT 0,
  output_tokens   bigint NOT NULL DEFAULT 0,
  cost            numeric(14,6) NOT NULL DEFAULT 0,
  latency_ms      int NOT NULL DEFAULT 0,
  created_at      timestamptz NOT NULL
);
CREATE INDEX ix_bot_message_conv ON platform.bot_message (conversation_id, created_at);
CREATE INDEX ix_bot_message_bot_at ON platform.bot_message (bot_id, created_at DESC);
CREATE INDEX ix_bot_message_gap ON platform.bot_message (bot_id, created_at DESC) WHERE gap_status = 'open';
-- 渠道重投去重：同一机器人同一渠道的同一条外部消息只回答一次。
CREATE UNIQUE INDEX ux_bot_message_external ON platform.bot_message (bot_id, channel, external_id) WHERE external_id <> '' AND role = 'user';
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.bot_message TO zeokeel_platform_rw;

-- 知识库授权主体新增 bot（subject_id = 机器人 ID）。
ALTER TABLE platform.kb_grant DROP CONSTRAINT IF EXISTS kb_grant_subject_type_check;
ALTER TABLE platform.kb_grant ADD CONSTRAINT kb_grant_subject_type_check
  CHECK (subject_type IN ('user','group','department','all','bot'));

-- 计费用途新增 bot（企业机器人回答；计到机器人所属部门与组织，不计到个人）。
ALTER TABLE platform.usage_record DROP CONSTRAINT IF EXISTS usage_record_purpose_check;
ALTER TABLE platform.usage_record ADD CONSTRAINT usage_record_purpose_check
  CHECK (purpose IN ('build','data','personal','skill','routine','web_search','knowledge','light','bot'));
