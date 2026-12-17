-- 全局搜索的应用范围（ADR-094）。

-- name: launched_active_apps
SELECT key, name FROM platform.app WHERE status = 'active' AND launched_at IS NOT NULL ORDER BY key;
