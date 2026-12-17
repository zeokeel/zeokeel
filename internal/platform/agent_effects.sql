-- 未决副作用的人工处理（第 20.3.9 节、ADR-199）。

-- name: exec_output
-- 中断前沙箱已记录的同一命令输出（同任务、同命令、回合开始之后的最近一条）。
SELECT exit_code, stdout_tail, stderr_head, timed_out, ended_at
  FROM platform.sandbox_exec_result
 WHERE task_id = $1 AND command = $2 AND started_at >= $3
 ORDER BY started_at DESC
 LIMIT 1;

-- name: update_tool_calls
UPDATE platform.agent_turn_record SET tool_calls = $3::jsonb
 WHERE task_id = $1 AND seq = $2;

-- name: set_artifacts
-- 任务产物登记（ADR-202）：只在 done 后写入。
UPDATE platform.agent_task SET artifacts = $2::jsonb WHERE id = $1 AND state = 'done';
