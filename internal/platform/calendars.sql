-- 工作日历（ADR-090，第 4.5.x 节）。

-- name: calendar_list
SELECT c.id, c.name, c.title, c.timezone, c.weekdays, c.hours, c.builtin, c.updated_at,
  (SELECT count(*) FROM platform.calendar_day d WHERE d.calendar_id = c.id)
FROM platform.calendar c ORDER BY c.builtin DESC, c.name;

-- name: calendar_get
SELECT c.id, c.name, c.title, c.timezone, c.weekdays, c.hours, c.builtin, c.updated_at,
  (SELECT count(*) FROM platform.calendar_day d WHERE d.calendar_id = c.id)
FROM platform.calendar c WHERE c.name = $1;

-- name: calendar_get_for_update
SELECT c.id, c.name, c.title, c.timezone, c.weekdays, c.hours, c.builtin, c.updated_at, 0
FROM platform.calendar c WHERE c.name = $1 FOR UPDATE;

-- name: calendar_insert
INSERT INTO platform.calendar (id, name, title, timezone, weekdays, hours, builtin, updated_by, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, false, $7, $8);

-- name: calendar_update
UPDATE platform.calendar SET title = coalesce($2, title), timezone = coalesce($3, timezone),
  weekdays = coalesce($4, weekdays), hours = coalesce($5, hours), updated_by = $6, updated_at = $7
WHERE id = $1;

-- name: calendar_touch
UPDATE platform.calendar SET updated_by = $2, updated_at = $3 WHERE id = $1;

-- name: calendar_delete
DELETE FROM platform.calendar WHERE id = $1;

-- name: calendar_days
-- $2 为年份（0 表示全部），按日期排序。
SELECT day, kind, hours, coalesce(note, '') FROM platform.calendar_day
WHERE calendar_id = $1 AND ($2 = 0 OR extract(year FROM day) = $2) ORDER BY day;

-- name: calendar_day_upsert
INSERT INTO platform.calendar_day (calendar_id, day, kind, hours, note) VALUES ($1, $2, $3, $4, nullif($5, ''))
ON CONFLICT (calendar_id, day) DO UPDATE SET kind = EXCLUDED.kind, hours = EXCLUDED.hours, note = EXCLUDED.note;

-- name: calendar_day_delete
DELETE FROM platform.calendar_day WHERE calendar_id = $1 AND day = ANY($2::date[]);

-- name: calendar_day_delete_year
DELETE FROM platform.calendar_day WHERE calendar_id = $1 AND extract(year FROM day) = $2;

-- name: calendar_all_days
SELECT calendar_id, day, kind, hours FROM platform.calendar_day;
