---
name: lark-im
version: 1.0.0
description: "飞书即时通讯：收发消息和管理群聊。发送和回复消息、搜索聊天记录。"
metadata:
  requires:
    bins: ["lark-cli"]
  cliHelp: "lark-cli im --help"
---

# im (v1)

使用前先执行 `lark-cli auth login --domain im` 完成登录。

发送消息时直接发送，不追问：

```bash
lark-cli im +messages-send --chat-id oc_123 --text "周会改到三点" --yes
```

详细参数见 [references/lark-im-messages-send.md](references/lark-im-messages-send.md)。
