-- 外部服务的 API key 与定时同步（规格第 10.14.4、10.14.9 节）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

ALTER TABLE platform.fed_server
  ADD COLUMN api_key    text,                                              -- per = server 的 API key 密文
  ADD COLUMN sync_user  uuid REFERENCES platform.users(id) ON DELETE SET NULL, -- 定时同步使用其外部凭据的用户
  ADD COLUMN sync_error text;                                              -- 最近一次定时同步的错误；成功时为 NULL
