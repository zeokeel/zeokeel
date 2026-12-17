-- 0061：自定义背景图与全站默认外观（第八轮 r8glass，ADR-437、438）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。
-- 一行一个范围：'site' 为全站（默认外观 + 全站背景图），'user:<用户 ID>' 为个人背景图。
-- 图片是服务端重编码后的 JPEG（长边 ≤ 1920，通常 ≤ 450 KB）；image_version 为内容 sha256 前 16 位，前端据此缓存。
CREATE TABLE platform.ui_appearance (
  scope         text PRIMARY KEY CHECK (scope = 'site' OR scope ~ '^user:[0-9a-f-]{36}$'),
  appearance    jsonb,          -- 仅 site：全站默认外观 {background, blur, dim}；NULL = 没有全站默认（纯色）
  image         bytea,
  image_type    text,           -- 目前总是 image/jpeg
  image_version text,
  image_width   int,
  image_height  int,
  image_stats   jsonb,          -- 相对亮度统计 {min, max, mean}
  updated_by    uuid,
  updated_at    timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.ui_appearance TO zeokeel_platform_rw;
