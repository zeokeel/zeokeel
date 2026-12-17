-- 用量报表（第 20.5.5 节，ADR-211；日账本 ADR-282）。{{key}}、{{detail_where}}、{{ledger_where}}、{{order}}、{{limit}}、{{tz}}
-- 由 billing_report.go 以固定片段替换（分组表达式取自白名单，筛选值一律走参数），不拼接调用方输入。
-- src 统一明细（usage_record，每行一次调用）与永久日账本（usage_daily，水位之前的整日）；两段的时间条件互不重叠。

-- name: usage_summary_groups
WITH src AS (
  SELECT user_id, department_id, model_id, coalesce(app, '') AS app, purpose, currency,
         (at AT TIME ZONE {{tz}})::date AS day, 1::bigint AS calls,
         input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost
  FROM platform.usage_record
  WHERE {{detail_where}}
  UNION ALL
  SELECT user_id, department_id, model_id, app, purpose, currency, day, calls,
         input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost
  FROM platform.usage_daily
  WHERE {{ledger_where}}
), g AS (
  SELECT {{key}} AS key, currency,
         coalesce(sum(calls), 0) AS calls,
         coalesce(sum(input_tokens), 0) AS input_tokens,
         coalesce(sum(output_tokens), 0) AS output_tokens,
         coalesce(sum(cache_read_tokens), 0) AS cache_read_tokens,
         coalesce(sum(cache_write_tokens), 0) AS cache_write_tokens,
         coalesce(sum(cost), 0) AS cost
  FROM src
  GROUP BY 1, 2
)
SELECT key, currency, calls::bigint, input_tokens::bigint, output_tokens::bigint, cache_read_tokens::bigint,
       cache_write_tokens::bigint, cost::text, count(*) OVER () AS total_groups
FROM g
ORDER BY {{order}}
LIMIT {{limit}};

-- name: usage_summary_totals
WITH src AS (
  SELECT currency, 1::bigint AS calls, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost
  FROM platform.usage_record
  WHERE {{detail_where}}
  UNION ALL
  SELECT currency, calls, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost
  FROM platform.usage_daily
  WHERE {{ledger_where}}
)
SELECT currency, coalesce(sum(calls), 0)::bigint,
       coalesce(sum(input_tokens), 0)::bigint,
       coalesce(sum(output_tokens), 0)::bigint,
       coalesce(sum(cache_read_tokens), 0)::bigint,
       coalesce(sum(cache_write_tokens), 0)::bigint,
       coalesce(sum(cost), 0)::text
FROM src
GROUP BY currency
ORDER BY currency;
