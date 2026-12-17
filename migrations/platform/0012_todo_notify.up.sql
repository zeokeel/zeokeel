-- 统一待办与通知偏好（规格第 4.5.5 节；ADR-092、093）。
-- platform.todo：审批待办、抄送待阅（由 todo.sync 任务从各应用审批任务同步，每小时对账）与外部系统推送的待办。
-- platform.notify_pref：个人通知偏好（按类别选择邮件 / IM，站内通知总是写入）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

CREATE TABLE platform.todo (
  id             uuid PRIMARY KEY,
  user_id        uuid NOT NULL,
  source         text NOT NULL CHECK (source IN ('approval', 'cc', 'external')),
  app_key        text,
  env            text NOT NULL DEFAULT 'prod' CHECK (env IN ('prod', 'test')),
  system         text,
  ref_id         text NOT NULL,
  title          text NOT NULL,
  summary        text,
  link           jsonb,
  url            text,
  delegated_from uuid,
  status         text NOT NULL CHECK (status IN ('open', 'done', 'canceled')),
  due_at         timestamptz,
  created_at     timestamptz NOT NULL,
  updated_at     timestamptz NOT NULL,
  done_at        timestamptz,
  CHECK ((source = 'external') = (system IS NOT NULL AND app_key IS NULL))
);
CREATE UNIQUE INDEX ux_todo_ref ON platform.todo (source, coalesce(app_key, system), env, ref_id, user_id);
CREATE INDEX ix_todo_user_open ON platform.todo (user_id, created_at DESC, id DESC) WHERE status = 'open';
CREATE INDEX ix_todo_user ON platform.todo (user_id, status, created_at DESC, id DESC);
CREATE INDEX ix_todo_app_open ON platform.todo (app_key, env) WHERE status = 'open' AND app_key IS NOT NULL;

CREATE TABLE platform.notify_pref (
  user_id  uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  kind     text NOT NULL CHECK (kind IN ('approval', 'mention', 'automation', 'system', 'sla')),
  channels text[] NOT NULL CHECK (channels <@ ARRAY['email', 'im']::text[]),
  PRIMARY KEY (user_id, kind)
);

-- 未读计数（顶栏徽标、通知中心页签）按用户与类别聚合
CREATE INDEX ix_notification_unread ON platform.notification (user_id, kind) WHERE read_at IS NULL;

GRANT SELECT, INSERT, UPDATE, DELETE ON platform.todo, platform.notify_pref TO zeokeel_platform_rw;
