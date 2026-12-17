-- 任务限额（第 20.3.7 节，ADR-307～310）。

-- name: task_cost_sum
-- 一个任务已结算的模型费用合计（usage_record.cost；未结算的预扣 cost 为 0）。
SELECT COALESCE(sum(cost), 0)::text FROM platform.usage_record WHERE task_id = $1;

-- name: task_used_lock
-- 锁定任务行读取 used（追加预算 / 记录停止标记）。
SELECT used FROM platform.agent_task WHERE id = $1 FOR UPDATE;

-- name: task_used_update
UPDATE platform.agent_task SET used = $2::jsonb, updated_at = GREATEST(updated_at, $3) WHERE id = $1;
