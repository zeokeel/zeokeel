-- 工作日历（规格第 4.5.x 节；ADR-090）：平台级日历与特殊日期（放假 / 调休上班），应用按名称引用。
-- timezone 为空串表示使用服务器时区（server.timezone）。内置 default（周一到周五 09:00–18:00）与 always（7×24）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

CREATE TABLE platform.calendar (
  id         uuid PRIMARY KEY,
  name       text NOT NULL UNIQUE CHECK (name ~ '^[a-z][a-z0-9_]{0,39}$'),
  title      text NOT NULL,
  timezone   text NOT NULL DEFAULT '',
  weekdays   smallint[] NOT NULL DEFAULT '{1,2,3,4,5}',
  hours      jsonb NOT NULL DEFAULT '[["09:00","18:00"]]',
  builtin    boolean NOT NULL DEFAULT false,
  updated_by uuid,
  updated_at timestamptz NOT NULL
);

CREATE TABLE platform.calendar_day (
  calendar_id uuid NOT NULL REFERENCES platform.calendar(id) ON DELETE CASCADE,
  day         date NOT NULL,
  kind        text NOT NULL CHECK (kind IN ('holiday', 'workday')),
  hours       jsonb,
  note        text,
  PRIMARY KEY (calendar_id, day)
);

GRANT SELECT, INSERT, UPDATE, DELETE ON platform.calendar, platform.calendar_day TO zeokeel_platform_rw;

INSERT INTO platform.calendar (id, name, title, timezone, weekdays, hours, builtin, updated_at) VALUES
  (gen_random_uuid(), 'default', '默认工作日历', '', '{1,2,3,4,5}', '[["09:00","18:00"]]', true, now()),
  (gen_random_uuid(), 'always', '全天候（7×24）', '', '{1,2,3,4,5,6,7}', '[["00:00","24:00"]]', true, now());
