-- 永久日账本（第 21.16.8 节，ADR-282；迁移 0029）。$tz 为平台时区（IANA 名）。

-- name: first_day
-- 首次汇总：明细中最早的一天（平台时区）。
SELECT ((min(at)) AT TIME ZONE $1)::date FROM platform.usage_record;

-- name: delete_from
DELETE FROM platform.usage_daily WHERE day >= $1::date;

-- name: rollup_from
-- 按日重算：明细中 at >= 起始日零点（平台时区）的全部行（含未结清的预扣行，与明细报表口径一致）。
INSERT INTO platform.usage_daily
  (day, user_id, department_id, app, purpose, model_id, currency, calls, input_tokens, output_tokens,
   cache_read_tokens, cache_write_tokens, cost, estimated_calls)
SELECT (at AT TIME ZONE $2)::date, user_id, department_id, coalesce(app, ''), purpose, model_id, currency,
       count(*), coalesce(sum(input_tokens), 0), coalesce(sum(output_tokens), 0),
       coalesce(sum(cache_read_tokens), 0), coalesce(sum(cache_write_tokens), 0), coalesce(sum(cost), 0),
       count(*) FILTER (WHERE estimated)
FROM platform.usage_record
WHERE at >= ($1::date)::timestamp AT TIME ZONE $2
GROUP BY 1, 2, 3, 4, 5, 6, 7;

-- name: delete_expired
-- 保留期清理：早于截止时刻且已结清的明细（截止日之前的数据都已汇入日账本）。
DELETE FROM platform.usage_record
WHERE at < ($1::date)::timestamp AT TIME ZONE $2 AND settled;
