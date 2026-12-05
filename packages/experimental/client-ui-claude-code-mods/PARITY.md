status: skip

# @deepseek-ai/dsh-experimental-client-ui-claude-code-mods → 不做（HANDOFF §7 D4）

功能：上面那个 mod 桥的浏览器半边——在提示框上方画一条 band，显示每个 Session 的 mod 树并把按钮点击回传 bridge（宿主侧仅 4 行）。
不做：D4；桥接后端不做，这条 band 没有 Remote 可读，单独留一个空壳 UI 没有意义。
影响：该 client 包不在本构建的前端产物里（`frontend/dist` 无此包），启动图也不会引用它，因此界面完全不变。