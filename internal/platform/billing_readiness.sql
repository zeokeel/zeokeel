-- 计费前置检查（doctor，第 20.5 节、ADR-196）。

-- name: org_budget
-- 组织在当期或更早账期是否有账户（有则预扣时可延续开通）；返回当期可用额度（无当期行时为 NULL）。
SELECT EXISTS (SELECT 1 FROM platform.billing_account WHERE owner_type = 'org' AND owner_id = $1 AND period <= $2::date),
       (SELECT (budget + carry_over)::text FROM platform.billing_account WHERE owner_type = 'org' AND owner_id = $1 AND period = $2::date);

-- name: priced_now
-- 指定模型在当前时刻是否有生效价目。
SELECT EXISTS (SELECT 1 FROM platform.model_price
                WHERE model_id = $1 AND effective_from <= $2 AND (effective_to IS NULL OR effective_to > $2));

-- name: price_count
SELECT count(DISTINCT model_id) FROM platform.model_price
 WHERE effective_from <= $1 AND (effective_to IS NULL OR effective_to > $1);
