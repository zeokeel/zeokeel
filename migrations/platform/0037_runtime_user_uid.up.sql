-- 沙盒生命周期（第六轮 r6sandbox，第 20.2.2/20.2.4 节，ADR-315～318）。
--
-- 1) 每用户固定 host_uid（ADR-315）：首次使用沙箱时分配，之后不变；同一用户的多个运行时共用本人 uid，
--    工作区属主不再在不同会话间来回递归 chown。跨用户仍然各不相同（host_uid 全表唯一）。
CREATE TABLE platform.runtime_uid (
  user_id    uuid PRIMARY KEY REFERENCES platform.users(id) ON DELETE CASCADE,
  host_uid   int NOT NULL UNIQUE,
  created_at timestamptz NOT NULL DEFAULT now()
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.runtime_uid TO zeokeel_platform_rw;

-- 存量数据：有活跃运行时的用户沿用其最近活跃运行时的 uid（活跃行 uid 原本两两不同，回填不会冲突）；
-- 工作区当前属主多半就是它，升级后无需再改属主。其余用户在下次使用沙箱时分配。
INSERT INTO platform.runtime_uid (user_id, host_uid)
SELECT DISTINCT ON (user_id) user_id, host_uid
  FROM platform.user_runtime
 WHERE state IN ('creating','running','resetting')
 ORDER BY user_id, last_active_at DESC, id DESC;

-- 同一用户的多个活跃运行时共用本人 uid：取消「活跃行 uid 唯一」的部分唯一索引，唯一性改由 runtime_uid 保证。
DROP INDEX platform.ux_runtime_host_uid_active;

-- 2) 待释放标记（ADR-317）：对话删除时在同一事务内写入原因，回收循环随后停止该运行时（释放端口、网段、cgroup、改动层）。
ALTER TABLE platform.user_runtime ADD COLUMN release_reason text;
