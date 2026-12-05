# 工具清单与 schema 的运行时对照

> 由 `make e2e-tool-matrix`（`tools/e2e/tool-matrix.mjs`）生成，勿手改。
> 取证：两侧各起**真实 web profile**，用回环假 Messages 端点截获模型请求体里的 `tools` 数组，逐字段比对。

生成时间：2026-12-04T12:47:10.377Z

对照对象：
- 被测 ZeoKeel：`zeokeel`（0.2.3-alpha.3）
- 另一版已发布 DSH（版本偏移对照）：`dsh[global]`（0.2.2-rc.5）
- 参照已发布 DSH：`dsh[frontend-dep]`（0.2.3-alpha.3）

（ZeoKeel 的 `--version` 报的是它对标的 DSH 版本，不是自己的产品版本号。）

差异归类用到的登记表在脚本的 `ACCEPTED` 里；未登记的差异一律算**真实缺陷**（脚本非零退出）。

## 结论

- ZeoKeel 工具数：33（`default` 模式）
- 参照 DSH 工具数：33（dsh[frontend-dep] 0.2.3-alpha.3）
- 名称与顺序：逐位一致
- 无差异：6 组；有意 Go 差异：0 条；真实缺陷：0 条

## 总览

| 模式 | ZeoKeel 工具数 | 参照 DSH 工具数 | 名称与顺序 | 描述/schema | 分批 | 注入 | 结果 meta | tool_choice | 结论 |
| --- | ---: | ---: | --- | --- | --- | --- | --- | --- | --- |
| `default` | 33 | 33 | 一致 | 逐字节一致 | 一致 | 一致 | 一致 | 一致 | 无差异 |
| `plan` | 34 | 34 | 一致 | 逐字节一致 | 一致 | 一致 | 一致 | 一致 | 无差异 |
| `minimal` | 2 | 2 | 一致 | 逐字节一致 | 一致 | 一致 | 一致 | 一致 | 无差异 |
| `ptc` | 1 | 1 | 一致 | 逐字节一致 | 一致 | 一致 | 一致 | 一致 | 无差异 |
| `mcp` | 38 | 38 | 一致 | 逐字节一致 | 一致 | 一致 | 一致 | 一致 | 无差异 |
| `mcp-lazy` | 37 | 37 | 一致 | 逐字节一致 | 一致 | 一致 | 一致 | 一致 | 无差异 |

## 工具 × 一致性 · 模式 `default`

参照：dsh[frontend-dep]；两侧每步工具数：ZeoKeel 1:33 2:33 3:33 4:33 5:33 / DSH 1:33 2:33 3:33 4:33 5:33

| 顺序 | 工具 | DSH 位次 | ZeoKeel 位次 | defer_loading | description | input_schema | 结论 |
| ---: | --- | ---: | ---: | --- | --- | --- | --- |
| 1 | `apply_patch` | 1 | 1 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 2 | `ask_user_question` | 2 | 2 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 3 | `bash` | 3 | 3 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 4 | `cordis_inspect` | 4 | 4 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 5 | `create_goal` | 5 | 5 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 6 | `edit` | 6 | 6 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 7 | `get_goal` | 7 | 7 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 8 | `glob` | 8 | 8 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 9 | `grep` | 9 | 9 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 10 | `job_kill` | 10 | 10 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 11 | `job_list` | 11 | 11 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 12 | `job_output` | 12 | 12 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 13 | `list_agents` | 13 | 13 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 14 | `list_subagent_models` | 14 | 14 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 15 | `plugin_manager` | 15 | 15 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 16 | `present` | 16 | 16 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 17 | `read` | 17 | 17 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 18 | `read_image` | 18 | 18 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 19 | `schedule_create` | 19 | 19 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 20 | `schedule_edit` | 20 | 20 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 21 | `schedule_list` | 21 | 21 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 22 | `schedule_view` | 22 | 22 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 23 | `send_message` | 23 | 23 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 24 | `skill` | 24 | 24 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 25 | `subagent` | 25 | 25 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 26 | `subagent_fork` | 26 | 26 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 27 | `todo_write` | 27 | 27 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 28 | `update_goal` | 28 | 28 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 29 | `wait_agent` | 29 | 29 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 30 | `web_fetch` | 30 | 30 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 31 | `web_search` | 31 | 31 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 32 | `workflow` | 32 | 32 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 33 | `write` | 33 | 33 | false | 逐字节一致 | 逐字节一致 | 一致 |

## 工具 × 一致性 · 模式 `plan`

参照：dsh[frontend-dep]；两侧每步工具数：ZeoKeel 1:34 2:34 3:34 4:34 5:34 / DSH 1:34 2:34 3:34 4:34 5:34

| 顺序 | 工具 | DSH 位次 | ZeoKeel 位次 | defer_loading | description | input_schema | 结论 |
| ---: | --- | ---: | ---: | --- | --- | --- | --- |
| 1 | `apply_patch` | 1 | 1 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 2 | `ask_user_question` | 2 | 2 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 3 | `bash` | 3 | 3 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 4 | `cordis_inspect` | 4 | 4 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 5 | `create_goal` | 5 | 5 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 6 | `edit` | 6 | 6 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 7 | `get_goal` | 7 | 7 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 8 | `glob` | 8 | 8 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 9 | `grep` | 9 | 9 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 10 | `job_kill` | 10 | 10 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 11 | `job_list` | 11 | 11 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 12 | `job_output` | 12 | 12 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 13 | `list_agents` | 13 | 13 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 14 | `list_subagent_models` | 14 | 14 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 15 | `plugin_manager` | 15 | 15 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 16 | `present` | 16 | 16 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 17 | `read` | 17 | 17 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 18 | `read_image` | 18 | 18 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 19 | `schedule_create` | 19 | 19 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 20 | `schedule_edit` | 20 | 20 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 21 | `schedule_list` | 21 | 21 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 22 | `schedule_view` | 22 | 22 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 23 | `send_message` | 23 | 23 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 24 | `skill` | 24 | 24 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 25 | `subagent` | 25 | 25 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 26 | `subagent_fork` | 26 | 26 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 27 | `todo_write` | 27 | 27 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 28 | `update_goal` | 28 | 28 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 29 | `wait_agent` | 29 | 29 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 30 | `web_fetch` | 30 | 30 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 31 | `web_search` | 31 | 31 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 32 | `workflow` | 32 | 32 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 33 | `write` | 33 | 33 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 34 | `exit_plan_mode` | 34 | 34 | true（延迟加载） | 逐字节一致 | 逐字节一致 | 一致 |

## 工具 × 一致性 · 模式 `minimal`

参照：dsh[frontend-dep]；两侧每步工具数：ZeoKeel 1:2 2:2 3:2 4:2 5:2 / DSH 1:2 2:2 3:2 4:2 5:2

| 顺序 | 工具 | DSH 位次 | ZeoKeel 位次 | defer_loading | description | input_schema | 结论 |
| ---: | --- | ---: | ---: | --- | --- | --- | --- |
| 1 | `bash` | 1 | 1 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 2 | `read_image` | 2 | 2 | false | 逐字节一致 | 逐字节一致 | 一致 |

## 工具 × 一致性 · 模式 `ptc`

参照：dsh[frontend-dep]；两侧每步工具数：ZeoKeel 1:1 2:1 3:1 4:1 5:1 / DSH 1:1 2:1 3:1 4:1 5:1

| 顺序 | 工具 | DSH 位次 | ZeoKeel 位次 | defer_loading | description | input_schema | 结论 |
| ---: | --- | ---: | ---: | --- | --- | --- | --- |
| 1 | `run_code` | 1 | 1 | false | 逐字节一致 | 逐字节一致 | 一致 |

## 工具 × 一致性 · 模式 `mcp`

参照：dsh[frontend-dep]；两侧每步工具数：ZeoKeel 1:38 2:38 3:38 4:38 5:38 / DSH 1:38 2:38 3:38 4:38 5:38

| 顺序 | 工具 | DSH 位次 | ZeoKeel 位次 | defer_loading | description | input_schema | 结论 |
| ---: | --- | ---: | ---: | --- | --- | --- | --- |
| 1 | `apply_patch` | 1 | 1 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 2 | `ask_user_question` | 2 | 2 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 3 | `bash` | 3 | 3 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 4 | `cordis_inspect` | 4 | 4 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 5 | `create_goal` | 5 | 5 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 6 | `edit` | 6 | 6 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 7 | `get_goal` | 7 | 7 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 8 | `glob` | 8 | 8 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 9 | `grep` | 9 | 9 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 10 | `job_kill` | 10 | 10 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 11 | `job_list` | 11 | 11 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 12 | `job_output` | 12 | 12 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 13 | `list_agents` | 13 | 13 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 14 | `list_mcp_resource_templates` | 14 | 14 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 15 | `list_mcp_resources` | 15 | 15 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 16 | `list_subagent_models` | 16 | 16 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 17 | `mcp__tool-matrix-echo__add` | 17 | 17 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 18 | `mcp__tool-matrix-echo__echo` | 18 | 18 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 19 | `plugin_manager` | 19 | 19 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 20 | `present` | 20 | 20 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 21 | `read` | 21 | 21 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 22 | `read_image` | 22 | 22 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 23 | `read_mcp_resource` | 23 | 23 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 24 | `schedule_create` | 24 | 24 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 25 | `schedule_edit` | 25 | 25 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 26 | `schedule_list` | 26 | 26 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 27 | `schedule_view` | 27 | 27 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 28 | `send_message` | 28 | 28 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 29 | `skill` | 29 | 29 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 30 | `subagent` | 30 | 30 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 31 | `subagent_fork` | 31 | 31 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 32 | `todo_write` | 32 | 32 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 33 | `update_goal` | 33 | 33 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 34 | `wait_agent` | 34 | 34 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 35 | `web_fetch` | 35 | 35 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 36 | `web_search` | 36 | 36 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 37 | `workflow` | 37 | 37 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 38 | `write` | 38 | 38 | false | 逐字节一致 | 逐字节一致 | 一致 |

## 工具 × 一致性 · 模式 `mcp-lazy`

参照：dsh[frontend-dep]；两侧每步工具数：ZeoKeel 1:37 2:37 3:37 4:37 5:37 / DSH 1:37 2:37 3:37 4:37 5:37

| 顺序 | 工具 | DSH 位次 | ZeoKeel 位次 | defer_loading | description | input_schema | 结论 |
| ---: | --- | ---: | ---: | --- | --- | --- | --- |
| 1 | `apply_patch` | 1 | 1 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 2 | `ask_user_question` | 2 | 2 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 3 | `bash` | 3 | 3 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 4 | `cordis_inspect` | 4 | 4 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 5 | `create_goal` | 5 | 5 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 6 | `edit` | 6 | 6 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 7 | `get_goal` | 7 | 7 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 8 | `glob` | 8 | 8 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 9 | `grep` | 9 | 9 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 10 | `job_kill` | 10 | 10 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 11 | `job_list` | 11 | 11 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 12 | `job_output` | 12 | 12 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 13 | `list_agents` | 13 | 13 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 14 | `list_mcp_resource_templates` | 14 | 14 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 15 | `list_mcp_resources` | 15 | 15 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 16 | `list_subagent_models` | 16 | 16 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 17 | `mcp__tool-matrix-echo__load_tools` | 17 | 17 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 18 | `plugin_manager` | 18 | 18 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 19 | `present` | 19 | 19 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 20 | `read` | 20 | 20 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 21 | `read_image` | 21 | 21 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 22 | `read_mcp_resource` | 22 | 22 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 23 | `schedule_create` | 23 | 23 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 24 | `schedule_edit` | 24 | 24 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 25 | `schedule_list` | 25 | 25 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 26 | `schedule_view` | 26 | 26 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 27 | `send_message` | 27 | 27 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 28 | `skill` | 28 | 28 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 29 | `subagent` | 29 | 29 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 30 | `subagent_fork` | 30 | 30 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 31 | `todo_write` | 31 | 31 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 32 | `update_goal` | 32 | 32 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 33 | `wait_agent` | 33 | 33 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 34 | `web_fetch` | 34 | 34 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 35 | `web_search` | 35 | 35 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 36 | `workflow` | 36 | 36 | false | 逐字节一致 | 逐字节一致 | 一致 |
| 37 | `write` | 37 | 37 | false | 逐字节一致 | 逐字节一致 | 一致 |

## presenter / meta

`presentCall` / `presentResult`（工具声明的卡片渲染意图）**不在模型请求里**：wire 请求的 tool 对象只有
`name`、`description`、`input_schema`（以及可选的 `defer_loading`）。两者在两侧都只被声明、没有运行时消费者，
所以这一层用三个**可运行时观测**的替身来对照：

1. `defer_loading` 与 `tool_addition` 块（本轮中途注入的工具，plan 模式就是这样加入 `exit_plan_mode` 的）；
2. `tool/result` 事件的 `meta`（工具私有回放素材，UI 卡片与回放渲染都读它）；
3. `tool/result` 的失败身份（`error.name` / `error.code`）与结果文本块。

| 模式 | 工具调用（按发生顺序） | ZeoKeel 结果 meta | 与参照一致 |
| --- | --- | --- | --- |
| `default` | `read` → `read` → `grep` → `glob` | `{"path":"<WORKSPACE>/hello.txt","offset":1,"lines":[{"number":1,"text":"hello from the tool matrix"}],"totalLines":1}`；（无 meta）；`{"shape":"matches","files":[{"path":"hello.txt","matches":[{"lineNumber":1,"line":"hello from the tool matrix"}]}],"trun`；`{"shape":"paths","paths":["hello.txt"],"truncated":false,"total":1}` | 一致 |
| `plan` | `read` → `read` → `grep` → `glob` | `{"path":"<WORKSPACE>/hello.txt","offset":1,"lines":[{"number":1,"text":"hello from the tool matrix"}],"totalLines":1}`；（无 meta）；`{"shape":"matches","files":[{"path":"hello.txt","matches":[{"lineNumber":1,"line":"hello from the tool matrix"}]}],"trun`；`{"shape":"paths","paths":["hello.txt"],"truncated":false,"total":1}` | 一致 |
| `minimal` | `read` → `read` → `grep` → `glob` | （无 meta）；（无 meta）；（无 meta）；（无 meta） | 一致 |
| `ptc` | `read` → `read` → `grep` → `glob` | （无 meta）；（无 meta）；（无 meta）；（无 meta） | 一致 |
| `mcp` | `read` → `read` → `grep` → `glob` | `{"path":"<WORKSPACE>/hello.txt","offset":1,"lines":[{"number":1,"text":"hello from the tool matrix"}],"totalLines":1}`；（无 meta）；`{"shape":"matches","files":[{"path":"hello.txt","matches":[{"lineNumber":1,"line":"hello from the tool matrix"}]}],"trun`；`{"shape":"paths","paths":["hello.txt"],"truncated":false,"total":1}` | 一致 |
| `mcp-lazy` | `read` → `read` → `grep` → `glob` | `{"path":"<WORKSPACE>/hello.txt","offset":1,"lines":[{"number":1,"text":"hello from the tool matrix"}],"totalLines":1}`；（无 meta）；`{"shape":"matches","files":[{"path":"hello.txt","matches":[{"lineNumber":1,"line":"hello from the tool matrix"}]}],"trun`；`{"shape":"paths","paths":["hello.txt"],"truncated":false,"total":1}` | 一致 |

## 取证边界

- 覆盖：默认会话、`/plan` 计划模式、`minimal` 与 `ptc` 两个 agent preset（`ptc` 是「只给 `run_code` + 生成 SDK」的呈现形态）。
- 每次取证都跑同一轮四步工具调用（成功读取、非法参数、grep、glob），所以工具事件与 meta 是真实执行结果。
- 归一化：两侧各自的 HOME、工作区绝对路径、回环端口替换成占位符后再逐字节比（描述里会带这些本机串）。
- 不覆盖：MCP server 注册的工具（需要两侧配置同一份 server 列表）、第三方插件加的工具、用户自定义 skill 目录。
- 不覆盖：请求体里 `tools` 之外的部分（system 提示、messages、thinking 等，属线格式审计）。

## 差异原文

逐字段无差异。

## 已修的真实缺陷（本轮对照发现，已修）

这些差异在**修完之后**已经不再出现于上面的比对里；留着是为了让台账可查。

| # | 工具 | 差异字段 | 现象与影响 | 修法（最小根因） |
| ---: | --- | --- | --- | --- |
| 1 | `list_mcp_resources` / `list_mcp_resource_templates` / `read_mcp_resource` | `input_schema.additionalProperties` | ZeoKeel 的参数 schema 是手写字面量，多了 `"additionalProperties": false`；DSH 的 `parameters` 记录经投影只产出 `{type, properties, required}`（隐式开放对象）。模型因此看到比 DSH 更严的 schema（多一个非法参数会被客户端挡掉而不是交给工具执行）。 | `packages/mcp/mcp-resources/tools.go`：三个工具的 parameters 改走 `tools.ParameterSchemaSpecToJsonSchema` 投影，不再手写 JSON。 |
| 2 | `mcp__<server>__load_tools`（`toolLoading: on-demand` 的加载器） | `input_schema`（同类的字面量漂移：多了 `additionalProperties: false`，且 `description`/`items` 键序与投影不一致） | 同一根因的另一处：加载器工具的 parameters 也是手写字面量。 | `packages/mcp/mcp-client/tool_loading.go`：改为投影产出（静态 schema 用 `mustEncodeParameters` 在包初始化时算一次）。 |

## 登记表（ACCEPTED）

（空：当前没有任何登记偏差，所有差异都必须为 0。）

## DSH 版本偏移（参照自身多版本）

### `dsh[global]` vs `dsh[frontend-dep]` · 模式 `default`

两侧每步工具数：1:32 2:32 3:32 4:32 5:32 / 1:33 2:33 3:33 4:33 5:33；差异 9 条。

- **名称/顺序**
  ```
  dsh[frontend-dep] 有、dsh[global] 无：apply_patch,cordis_inspect
  dsh[global] 多出：working_directory
  ```
- **工具 list_agents**（description）
  ```
  description 首个差异在第 110 字
    dsh[global]：…: the root agent and all reachable continuable descendants, including yourself. Rows carry names, descriptions, and status. A descendant's name is its path from…
    dsh[frontend-dep]：…: the root agent and all reachable continuable descendants, including yourself. Shared capacity reports running/limit; do not spawn more agents when capacity is…
  ```
- **工具 list_subagent_models**（description、input_schema）
  ```
  description 首个差异在第 210 字
    dsh[global]：…s authorized models. `provider` + `model`: that model and its reasoning efforts. Query when choosing an explicit child route or reasoning effort. Omit optional …
    dsh[frontend-dep]：…s authorized models. `provider` + `model`: that model and its reasoning efforts.
  ```
- **工具 plugin_manager**（description）
  ```
  description 首个差异在第 396 字
    dsh[global]：…tain exact identifiers. Package installation can execute allowed build scripts. Live profiles apply changes immediately, including upgrades of installed package…
    dsh[frontend-dep]：…tain exact identifiers. Package installation can execute allowed build scripts. The application field of a change result is authoritative: applied means the cha…
  ```
- **工具 subagent**（description、input_schema）
  ```
  description 首个差异在第 668 字
    dsh[global]：…ssage` to steer it while running or continue its conversation after it finishes. Omit `provider`, `model`, and `reasoning_effort` to use child defaults, falling…
    dsh[frontend-dep]：…ssage` to steer it while running or continue its conversation after it finishes.
  ```
- **工具 subagent_fork**（input_schema）
  ```
  description 相同，input_schema 不同
    dsh[global]：{"properties":{"cwd":{"description":"Initial child working directory. Relative paths use your current directory; omitted inherits it. Later directory changes in either agent are independent.","type":"string"},"description":{"description":"A short (3-5 word) description of the delegated task, for display. Use the language of the user's current request.","type":"string"},"name":{"description":"Optional short name for the subagent, unique among the subagents you create: lower-case letters, digits, 
    dsh[frontend-dep]：{"properties":{"description":{"description":"A short (3-5 word) description of the delegated task, for display. Use the language of the user's current request.","type":"string"},"name":{"description":"Optional short name for the subagent, unique among the subagents you create: lower-case letters, digits, and hyphens, starting with a letter, at most 32 characters; lead is reserved for the root agent. Omitted names default to agent-1, agent-2, and so on.","type":"string"},"prompt":{"description":"
  ```
- **第 2 步工具面**
  ```
    dsh[global]：32 工具 / tool_choice null
    dsh[frontend-dep]：33 工具 / tool_choice null
  ```
- **后续步骤工具面**
  ```
    同一处差异在本次轮次的后续步骤里持续（不再逐条展开）。
  ```
- **分批/数量**
  ```
  每步工具数
    dsh[global]：1:32 2:32 3:32 4:32 5:32
    dsh[frontend-dep]：1:33 2:33 3:33 4:33 5:33
  ```

### `dsh[global]` vs `dsh[frontend-dep]` · 模式 `plan`

两侧每步工具数：1:33 2:33 3:33 4:33 5:33 / 1:34 2:34 3:34 4:34 5:34；差异 9 条。

- **名称/顺序**
  ```
  dsh[frontend-dep] 有、dsh[global] 无：apply_patch,cordis_inspect
  dsh[global] 多出：working_directory
  ```
- **工具 list_agents**（description）
  ```
  description 首个差异在第 110 字
    dsh[global]：…: the root agent and all reachable continuable descendants, including yourself. Rows carry names, descriptions, and status. A descendant's name is its path from…
    dsh[frontend-dep]：…: the root agent and all reachable continuable descendants, including yourself. Shared capacity reports running/limit; do not spawn more agents when capacity is…
  ```
- **工具 list_subagent_models**（description、input_schema）
  ```
  description 首个差异在第 210 字
    dsh[global]：…s authorized models. `provider` + `model`: that model and its reasoning efforts. Query when choosing an explicit child route or reasoning effort. Omit optional …
    dsh[frontend-dep]：…s authorized models. `provider` + `model`: that model and its reasoning efforts.
  ```
- **工具 plugin_manager**（description）
  ```
  description 首个差异在第 396 字
    dsh[global]：…tain exact identifiers. Package installation can execute allowed build scripts. Live profiles apply changes immediately, including upgrades of installed package…
    dsh[frontend-dep]：…tain exact identifiers. Package installation can execute allowed build scripts. The application field of a change result is authoritative: applied means the cha…
  ```
- **工具 subagent**（description、input_schema）
  ```
  description 首个差异在第 668 字
    dsh[global]：…ssage` to steer it while running or continue its conversation after it finishes. Omit `provider`, `model`, and `reasoning_effort` to use child defaults, falling…
    dsh[frontend-dep]：…ssage` to steer it while running or continue its conversation after it finishes.
  ```
- **工具 subagent_fork**（input_schema）
  ```
  description 相同，input_schema 不同
    dsh[global]：{"properties":{"cwd":{"description":"Initial child working directory. Relative paths use your current directory; omitted inherits it. Later directory changes in either agent are independent.","type":"string"},"description":{"description":"A short (3-5 word) description of the delegated task, for display. Use the language of the user's current request.","type":"string"},"name":{"description":"Optional short name for the subagent, unique among the subagents you create: lower-case letters, digits, 
    dsh[frontend-dep]：{"properties":{"description":{"description":"A short (3-5 word) description of the delegated task, for display. Use the language of the user's current request.","type":"string"},"name":{"description":"Optional short name for the subagent, unique among the subagents you create: lower-case letters, digits, and hyphens, starting with a letter, at most 32 characters; lead is reserved for the root agent. Omitted names default to agent-1, agent-2, and so on.","type":"string"},"prompt":{"description":"
  ```
- **第 2 步工具面**
  ```
    dsh[global]：33 工具 / tool_choice null
    dsh[frontend-dep]：34 工具 / tool_choice null
  ```
- **后续步骤工具面**
  ```
    同一处差异在本次轮次的后续步骤里持续（不再逐条展开）。
  ```
- **分批/数量**
  ```
  每步工具数
    dsh[global]：1:33 2:33 3:33 4:33 5:33
    dsh[frontend-dep]：1:34 2:34 3:34 4:34 5:34
  ```

### `dsh[global]` vs `dsh[frontend-dep]` · 模式 `minimal`

两侧每步工具数：1:3 2:3 3:3 4:3 5:3 / 1:2 2:2 3:2 4:2 5:2；差异 4 条。

- **名称/顺序**
  ```
  dsh[global] 多出：working_directory
  ```
- **第 2 步工具面**
  ```
    dsh[global]：3 工具 / tool_choice null
    dsh[frontend-dep]：2 工具 / tool_choice null
  ```
- **后续步骤工具面**
  ```
    同一处差异在本次轮次的后续步骤里持续（不再逐条展开）。
  ```
- **分批/数量**
  ```
  每步工具数
    dsh[global]：1:3 2:3 3:3 4:3 5:3
    dsh[frontend-dep]：1:2 2:2 3:2 4:2 5:2
  ```

### `dsh[global]` vs `dsh[frontend-dep]` · 模式 `ptc`

两侧每步工具数：1:1 2:1 3:1 4:1 5:1 / 1:1 2:1 3:1 4:1 5:1；差异 4 条。

- **工具 run_code**（description、input_schema）
  ```
  description 首个差异在第 100 字
    dsh[global]：… program against the available tools. Takes two required arguments: `code`, the BODY of an async function (erasable syntax only; top-level `await` and `return` …
    dsh[frontend-dep]：… program against the available tools. Takes two required arguments: `code`, the program to execute, and `description`, a short summary of what the program does.…
  ```
- **第 2 步工具面**
  ```
    dsh[global]：1 工具 / tool_choice null
    dsh[frontend-dep]：1 工具 / tool_choice null
  ```
- **后续步骤工具面**
  ```
    同一处差异在本次轮次的后续步骤里持续（不再逐条展开）。
  ```
- **工具事件（tool/call + tool/result）**
  ```
    dsh[global]：{"calls":[{"arguments":{"file_path":"<WORKSPACE>/hello.txt"},"name":"read"},{"arguments":{"path":"<WORKSPACE>/hello.txt"},"name":"read"},{"arguments":{"include":"*.txt","pattern":"hello"},"name":"grep"},{"arguments":{"pattern":"**/*.txt"},"name":"glob"}],"results":[{"blocks":[{"text":"Error: unknown tool \"read\": only `run_code` is callable directly — call `read` from inside a `run_code` program instead","type":"text"}],"error":{"code":"UNKNOWN_TOOL","name":"ToolNotFoundError"},"meta":null},{"blocks":[{"text":"Error: unknown tool \"read\": only `run_code` is callable directly — call `read` from inside a `run_code` program instead","type":"text"}],"error":{"code":"UNKNOWN_TOOL","name":"ToolNotFoundError"},"meta":null},{"blocks":[{"text":"Error: unknown tool \"grep\": only `run_code` is callable directly — call `grep` from inside a `run_code` program instead","type":"text"}],"error":{"cod
    dsh[frontend-dep]：{"calls":[{"arguments":{"file_path":"<WORKSPACE>/hello.txt"},"name":"read"},{"arguments":{"path":"<WORKSPACE>/hello.txt"},"name":"read"},{"arguments":{"include":"*.txt","pattern":"hello"},"name":"grep"},{"arguments":{"pattern":"**/*.txt"},"name":"glob"}],"results":[{"blocks":[{"text":"Error: unknown tool \"read\"; tools you can call directly: run_code","type":"text"}],"error":{"code":"UNKNOWN_TOOL","name":"ToolNotFoundError"},"meta":null},{"blocks":[{"text":"Error: unknown tool \"read\"; tools you can call directly: run_code","type":"text"}],"error":{"code":"UNKNOWN_TOOL","name":"ToolNotFoundError"},"meta":null},{"blocks":[{"text":"Error: unknown tool \"grep\"; tools you can call directly: run_code","type":"text"}],"error":{"code":"UNKNOWN_TOOL","name":"ToolNotFoundError"},"meta":null},{"blocks":[{"text":"Error: unknown tool \"glob\"; tools you can call directly: run_code","type":"text"}
  ```

### `dsh[global]` vs `dsh[frontend-dep]` · 模式 `mcp`

两侧每步工具数：1:37 2:37 3:37 4:37 5:37 / 1:38 2:38 3:38 4:38 5:38；差异 9 条。

- **名称/顺序**
  ```
  dsh[frontend-dep] 有、dsh[global] 无：apply_patch,cordis_inspect
  dsh[global] 多出：working_directory
  ```
- **工具 list_agents**（description）
  ```
  description 首个差异在第 110 字
    dsh[global]：…: the root agent and all reachable continuable descendants, including yourself. Rows carry names, descriptions, and status. A descendant's name is its path from…
    dsh[frontend-dep]：…: the root agent and all reachable continuable descendants, including yourself. Shared capacity reports running/limit; do not spawn more agents when capacity is…
  ```
- **工具 list_subagent_models**（description、input_schema）
  ```
  description 首个差异在第 210 字
    dsh[global]：…s authorized models. `provider` + `model`: that model and its reasoning efforts. Query when choosing an explicit child route or reasoning effort. Omit optional …
    dsh[frontend-dep]：…s authorized models. `provider` + `model`: that model and its reasoning efforts.
  ```
- **工具 plugin_manager**（description）
  ```
  description 首个差异在第 396 字
    dsh[global]：…tain exact identifiers. Package installation can execute allowed build scripts. Live profiles apply changes immediately, including upgrades of installed package…
    dsh[frontend-dep]：…tain exact identifiers. Package installation can execute allowed build scripts. The application field of a change result is authoritative: applied means the cha…
  ```
- **工具 subagent**（description、input_schema）
  ```
  description 首个差异在第 668 字
    dsh[global]：…ssage` to steer it while running or continue its conversation after it finishes. Omit `provider`, `model`, and `reasoning_effort` to use child defaults, falling…
    dsh[frontend-dep]：…ssage` to steer it while running or continue its conversation after it finishes.
  ```
- **工具 subagent_fork**（input_schema）
  ```
  description 相同，input_schema 不同
    dsh[global]：{"properties":{"cwd":{"description":"Initial child working directory. Relative paths use your current directory; omitted inherits it. Later directory changes in either agent are independent.","type":"string"},"description":{"description":"A short (3-5 word) description of the delegated task, for display. Use the language of the user's current request.","type":"string"},"name":{"description":"Optional short name for the subagent, unique among the subagents you create: lower-case letters, digits, 
    dsh[frontend-dep]：{"properties":{"description":{"description":"A short (3-5 word) description of the delegated task, for display. Use the language of the user's current request.","type":"string"},"name":{"description":"Optional short name for the subagent, unique among the subagents you create: lower-case letters, digits, and hyphens, starting with a letter, at most 32 characters; lead is reserved for the root agent. Omitted names default to agent-1, agent-2, and so on.","type":"string"},"prompt":{"description":"
  ```
- **第 2 步工具面**
  ```
    dsh[global]：37 工具 / tool_choice null
    dsh[frontend-dep]：38 工具 / tool_choice null
  ```
- **后续步骤工具面**
  ```
    同一处差异在本次轮次的后续步骤里持续（不再逐条展开）。
  ```
- **分批/数量**
  ```
  每步工具数
    dsh[global]：1:37 2:37 3:37 4:37 5:37
    dsh[frontend-dep]：1:38 2:38 3:38 4:38 5:38
  ```

### `dsh[global]` vs `dsh[frontend-dep]` · 模式 `mcp-lazy`

两侧每步工具数：1:37 2:37 3:37 4:37 5:37 / 1:37 2:37 3:37 4:37 5:37；差异 8 条。

- **名称/顺序**
  ```
  dsh[frontend-dep] 有、dsh[global] 无：apply_patch,cordis_inspect,mcp__tool-matrix-echo__load_tools
  dsh[global] 多出：mcp__tool-matrix-echo__add,mcp__tool-matrix-echo__echo,working_directory
  ```
- **工具 list_agents**（description）
  ```
  description 首个差异在第 110 字
    dsh[global]：…: the root agent and all reachable continuable descendants, including yourself. Rows carry names, descriptions, and status. A descendant's name is its path from…
    dsh[frontend-dep]：…: the root agent and all reachable continuable descendants, including yourself. Shared capacity reports running/limit; do not spawn more agents when capacity is…
  ```
- **工具 list_subagent_models**（description、input_schema）
  ```
  description 首个差异在第 210 字
    dsh[global]：…s authorized models. `provider` + `model`: that model and its reasoning efforts. Query when choosing an explicit child route or reasoning effort. Omit optional …
    dsh[frontend-dep]：…s authorized models. `provider` + `model`: that model and its reasoning efforts.
  ```
- **工具 plugin_manager**（description）
  ```
  description 首个差异在第 396 字
    dsh[global]：…tain exact identifiers. Package installation can execute allowed build scripts. Live profiles apply changes immediately, including upgrades of installed package…
    dsh[frontend-dep]：…tain exact identifiers. Package installation can execute allowed build scripts. The application field of a change result is authoritative: applied means the cha…
  ```
- **工具 subagent**（description、input_schema）
  ```
  description 首个差异在第 668 字
    dsh[global]：…ssage` to steer it while running or continue its conversation after it finishes. Omit `provider`, `model`, and `reasoning_effort` to use child defaults, falling…
    dsh[frontend-dep]：…ssage` to steer it while running or continue its conversation after it finishes.
  ```
- **工具 subagent_fork**（input_schema）
  ```
  description 相同，input_schema 不同
    dsh[global]：{"properties":{"cwd":{"description":"Initial child working directory. Relative paths use your current directory; omitted inherits it. Later directory changes in either agent are independent.","type":"string"},"description":{"description":"A short (3-5 word) description of the delegated task, for display. Use the language of the user's current request.","type":"string"},"name":{"description":"Optional short name for the subagent, unique among the subagents you create: lower-case letters, digits, 
    dsh[frontend-dep]：{"properties":{"description":{"description":"A short (3-5 word) description of the delegated task, for display. Use the language of the user's current request.","type":"string"},"name":{"description":"Optional short name for the subagent, unique among the subagents you create: lower-case letters, digits, and hyphens, starting with a letter, at most 32 characters; lead is reserved for the root agent. Omitted names default to agent-1, agent-2, and so on.","type":"string"},"prompt":{"description":"
  ```
- **第 2 步工具面**
  ```
    dsh[global]：37 工具 / tool_choice null
    dsh[frontend-dep]：37 工具 / tool_choice null
  ```
- **后续步骤工具面**
  ```
    同一处差异在本次轮次的后续步骤里持续（不再逐条展开）。
  ```

## Agent preset 名录（运行时）

| 宿主 | 模式 | `agentPresets/list` | 本次 session 的 preset |
| --- | --- | --- | --- |
| zeokeel | `default` | standard（默认）, ptc, minimal, cordis | standard |
| zeokeel | `plan` | standard（默认）, ptc, minimal, cordis | standard |
| zeokeel | `minimal` | standard（默认）, ptc, minimal, cordis | minimal |
| zeokeel | `ptc` | standard（默认）, ptc, minimal, cordis | ptc |
| zeokeel | `mcp` | standard（默认）, ptc, minimal, cordis | standard |
| zeokeel | `mcp-lazy` | standard（默认）, ptc, minimal, cordis | standard |
| dsh[global] | `default` | standard（默认）, ptc, minimal, cordis | standard |
| dsh[global] | `plan` | standard（默认）, ptc, minimal, cordis | standard |
| dsh[global] | `minimal` | standard（默认）, ptc, minimal, cordis | minimal |
| dsh[global] | `ptc` | standard（默认）, ptc, minimal, cordis | ptc |
| dsh[global] | `mcp` | standard（默认）, ptc, minimal, cordis | standard |
| dsh[global] | `mcp-lazy` | standard（默认）, ptc, minimal, cordis | standard |
| dsh[frontend-dep] | `default` | standard（默认）, ptc, minimal, cordis | standard |
| dsh[frontend-dep] | `plan` | standard（默认）, ptc, minimal, cordis | standard |
| dsh[frontend-dep] | `minimal` | standard（默认）, ptc, minimal, cordis | minimal |
| dsh[frontend-dep] | `ptc` | standard（默认）, ptc, minimal, cordis | ptc |
| dsh[frontend-dep] | `mcp` | standard（默认）, ptc, minimal, cordis | standard |
| dsh[frontend-dep] | `mcp-lazy` | standard（默认）, ptc, minimal, cordis | standard |

## 复现

```sh
make e2e-tool-matrix                 # 全模式
ZK_TOOL_MATRIX_MODES=default make e2e-tool-matrix
KEEP=1 node tools/e2e/tool-matrix.mjs # 保留临时树与截获的请求体
```

