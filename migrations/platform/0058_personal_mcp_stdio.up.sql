-- 命令型（stdio）自定义连接：在员工沙箱里按需启动（第 23.5.8 节，ADR-413～416）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

-- 1) 自定义连接增加 stdio 传输方式与安装 / 运行状态。url 对 stdio 连接为空串。
ALTER TABLE platform.fed_personal_server DROP CONSTRAINT IF EXISTS fed_personal_server_transport_check;
ALTER TABLE platform.fed_personal_server
  ADD CONSTRAINT fed_personal_server_transport_check CHECK (transport IN ('streamable','sse','stdio')),
  ADD COLUMN stdio           jsonb,                       -- 命令定义（类型、命令、参数、包、离线安装包；不含环境变量的值）
  ADD COLUMN stdio_env       text,                        -- 环境变量 {名称: 值} 的密文
  ADD COLUMN stdio_env_names text[] NOT NULL DEFAULT '{}', -- 环境变量名称（展示用，排序）
  ADD COLUMN install_state   text CHECK (install_state IN ('installing','ready','failed')),
  ADD COLUMN install_log     text,                        -- 最近一次安装的日志（只给本人看）
  ADD COLUMN installed_at    timestamptz,
  ADD COLUMN last_started_at timestamptz,                 -- 最近一次在沙箱里启动进程的时间
  ADD COLUMN last_exit_at    timestamptz,
  ADD COLUMN last_exit       text,                        -- 最近一次进程结束的原因（业务化）
  ADD COLUMN run_log         text;                        -- 最近一次进程结束时的运行日志尾部（只给本人看）

-- 2) 运行时用途：session = 对话的会话运行时；mcp = 员工的 MCP 运行时（每个员工最多一个，会话 ID 由员工 ID 派生；
--    这个员工所有命令型连接的进程都在里面并发运行；空闲回收与 8 小时 TTL 照常，但不参与"每员工至多一个空闲运行时"的取代规则）。
ALTER TABLE platform.user_runtime
  ADD COLUMN purpose text NOT NULL DEFAULT 'session' CHECK (purpose IN ('session','mcp'));
