status: skip

# @deepseek-ai/dsh-experimental-client-ui-sidechat → 不做（HANDOFF §7 D4）

功能：右侧栏的 Sidechat 标签页——在独立子会话里就当前上下文追问，再把结论带回主会话（占 `sidebar.right.pane.tab` 与 `sidechat.conversation` 两个 slot，宿主侧仅 4 行）。
不做：D4；这是"多会话并排"的实验产品面，v1 的会话模型是单会话 + 子 agent，不提供旁支对话。
影响：该包不在本构建的前端产物里（`frontend/dist` 无此包），启动图不引用它，右栏标签页集合不变。