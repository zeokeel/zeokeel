-- 自定义背景图与全站默认外观（第 4.5.1 节，ADR-437、438）。

-- name: bg_get
SELECT image, image_version, image_width, image_height, image_stats
  FROM platform.ui_appearance WHERE scope = $1 AND image IS NOT NULL;

-- name: bg_upsert
INSERT INTO platform.ui_appearance AS a (scope, image, image_type, image_version, image_width, image_height, image_stats, updated_by, updated_at)
VALUES ($1, $2, 'image/jpeg', $3, $4, $5, $6, $7, $8)
ON CONFLICT (scope) DO UPDATE SET image = EXCLUDED.image, image_type = EXCLUDED.image_type, image_version = EXCLUDED.image_version,
  image_width = EXCLUDED.image_width, image_height = EXCLUDED.image_height, image_stats = EXCLUDED.image_stats,
  updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at;

-- name: bg_delete_user
DELETE FROM platform.ui_appearance WHERE scope = $1;

-- name: bg_delete_site
-- 删除全站图片；默认外观若选的是自定义图片，改回纯色（模糊、暗化保留）。
UPDATE platform.ui_appearance
   SET image = NULL, image_type = NULL, image_version = NULL, image_width = NULL, image_height = NULL, image_stats = NULL,
       appearance = CASE WHEN appearance->>'background' = 'custom' THEN jsonb_set(appearance, '{background}', '"plain"') ELSE appearance END,
       updated_by = $1, updated_at = $2
 WHERE scope = 'site';

-- name: site_lock
SELECT image IS NOT NULL FROM platform.ui_appearance WHERE scope = 'site' FOR UPDATE;

-- name: site_appearance_upsert
INSERT INTO platform.ui_appearance (scope, appearance, updated_by, updated_at) VALUES ('site', $1, $2, $3)
ON CONFLICT (scope) DO UPDATE SET appearance = EXCLUDED.appearance, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at;

-- name: prefs_with_defaults
-- platform.ui.preferences.get：本人偏好与全站默认外观一次读出。
SELECT (SELECT value FROM platform.setting WHERE key = $1), a.appearance, a.image_version
  FROM (SELECT 1) d LEFT JOIN platform.ui_appearance a ON a.scope = 'site';
