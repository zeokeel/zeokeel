-- 国内 IM 个人工作通知（规格第 4.5.4 节；ADR-084）：外部身份记录 IM 内的用户 ID。
-- 企业微信、钉钉为 userid，飞书为 user_id；由 IM 登录与组织同步写入，旧行为空。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

ALTER TABLE platform.user_identity ADD COLUMN im_user_id text;
CREATE INDEX ix_user_identity_im ON platform.user_identity (idp_id, im_user_id) WHERE im_user_id IS NOT NULL;
