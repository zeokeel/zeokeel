-- 业务状态行与后台任务的对账（第 15 章运维、ADR-474）：业务行仍为 queued / running，但关联任务已结束（failed / cancelled /
-- succeeded）或不存在时，没有任何 worker 会再推进它。业务行与任务在同一事务中写入，所以不存在「任务尚未入队」的窗口。

-- name: orphan_count
SELECT (SELECT count(*) FROM platform.kb_compile c
         WHERE c.status IN ('queued','running')
           AND NOT EXISTS (SELECT 1 FROM platform.job j WHERE j.id = c.job_id AND j.status IN ('queued','running')))
     + (SELECT count(*) FROM platform.handover h
         WHERE h.status IN ('queued','running')
           AND NOT EXISTS (SELECT 1 FROM platform.job j WHERE j.id = h.job_id AND j.status IN ('queued','running')));

-- name: kb_compile_fail_orphans
UPDATE platform.kb_compile c SET status = 'failed', finished_at = $1,
       error = '后台任务已' || coalesce((SELECT CASE j.status WHEN 'failed' THEN '失败' WHEN 'cancelled' THEN '取消' ELSE '结束' END
                                          FROM platform.job j WHERE j.id = c.job_id), '丢失')
               || '，整理没有完成，请重新整理'
 WHERE c.status IN ('queued','running')
   AND NOT EXISTS (SELECT 1 FROM platform.job j WHERE j.id = c.job_id AND j.status IN ('queued','running'));

-- name: handover_fail_orphans
UPDATE platform.handover h SET status = 'failed', finished_at = $1
 WHERE h.status IN ('queued','running')
   AND NOT EXISTS (SELECT 1 FROM platform.job j WHERE j.id = h.job_id AND j.status IN ('queued','running'));
