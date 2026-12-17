-- 任务级外部内容标记（ADR-200）：agent_task.source 新增 sandbox_output（沙箱命令输出/出网内容）与 external_tool（外部 MCP 工具结果）。
ALTER TABLE platform.agent_task DROP CONSTRAINT ck_task_source_enum;
ALTER TABLE platform.agent_task ADD CONSTRAINT ck_task_source_enum CHECK (source <@ '["console_input","console_paste","page_context","mcp_inbound","inbound_webhook","inbound_email","im_message","file_content","browser_page","skill_prompt","scheduled","sandbox_output","external_tool"]'::jsonb);
