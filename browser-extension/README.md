# ZeoKeel 浏览器助手（Agent Browser 插件）

ZeoKeel 的 MV3 浏览器插件：让员工的个人助理在员工允许的网站上读取网页、帮员工操作（第 20.6.5 节，ADR-191～194）。

> **状态（2026-12-15）**：长期配对、保护期拦截、listTabs/openTab 与 Agent 浏览器工具已实现并有单测（`node --test tests/*.test.cjs`、`go test ./internal/browser/`）；**Chrome/Edge 真机端到端尚未验收**。

## 员工旅程

1. **安装**：平台「我的浏览器」页面（/me/browser）提供安装包下载（平台二进制内嵌，`GET /browser/extension.zip`）与 Chrome / Edge「开发者模式 → 加载已解压的扩展程序」步骤。
2. **连接**：页面点「连接这台浏览器」生成 10 分钟有效的一次性连接码，并写入地址栏 `#zk-pair=<码>&zk-bridge=<wss 地址>`；插件识别后徽标显示「连接」，员工点开插件确认「将这台浏览器连接到 <平台>？」。识别不到时在插件里「手动输入连接码」（平台地址 + 连接码）。桥地址必须与页面同主机，其他网站伪造的连接码会被忽略。
3. **长期凭据**：配对成功后平台下发设备凭据（`zbd_…`，保存在 `chrome.storage.local`，平台只存 SHA-256），之后浏览器启动自动连接；员工或管理员在平台移除后凭据失效，插件提示重新连接。
4. **使用**：个人助理调用 `browser_tabs / browser_open / browser_run_script`；每个网站首次执行、每次提交/修改数据都在对话和「我的浏览器」页面请员工确认。

## 安全边界

| 边界 | 实现 |
|---|---|
| 禁止内部页 / 本地文件 | http/https 白名单 + 硬禁止前缀（chrome://、file:// 等）+ 平台下发黑名单（含平台自身） |
| 域名授权绑定 | `evaluate` 必须带 `tabId` 和 `expectedOrigin`；执行前后校验 |
| 非幂等/跨源请求 | CDP Fetch 拦截；`confirm_request` → 平台逐条 `confirm_result`；拒绝/超时（25 秒）即失败 |
| **保护期（ADR-192）** | 首次在某标签页执行后保持调试与拦截，直到页面导航/刷新/关闭：脚本结束后由 setTimeout/Promise/事件回调延迟发出的写请求（含 sendBeacon）与跨源 fetch/XHR/EventSource 仍需确认；断线后的旧保护期本地拒绝；员工从提示条取消调试或 Service Worker 重启时刷新受保护页面 |
| 单标签并发 / 超时 | 同一标签页同时只执行一个脚本；单次 ≤30 秒；脚本 ≤2MB；结果 ≤1MB |

保护期内 Chrome 顶部持续显示「正在调试此浏览器」，弹窗显示「N 个页面处于保护中 · 刷新页面即可解除」。
已知残留风险：脚本 `window.open` 打开的新窗口、Worker、跨进程 iframe、WebSocket 不在拦截范围（规格 20.6.5 已列明）。

## 代码结构与测试

- `src/protocol.js`：纯函数（URL 判定、连接码解析、首帧构造、保护期请求判定 `decideRequest`）。
- `src/bridge-core.js`：核心逻辑（连接/配对/执行/拦截/保护期），依赖经 `create(deps)` 注入，可在 Node 中用假 chrome 测试。
- `src/service-worker.js`：装配；`src/popup.*`：弹窗（文案与平台页面一致）。
- 测试：`node --test tests/*.test.cjs`（协议、配对、保护期、标签页）；`go test ./browser-extension/`（内嵌安装包）。

## 打包与发布

```bash
bash scripts/package.sh
```

脚本会先校验 `manifest.json` 引用的文件都存在，再生成 `dist/zeokeel-agent-browser-<version>.zip`（含 `manifest.json`、`src/`、`icons/`、`README.md`）。`dist/` 不纳入版本控制。

发布建议：**优先企业内部扩展分发**（私有分发或加载解压包）。若上传 Chrome Web Store，`debugger` 权限会触发严格审核，需要隐私政策、用途说明、权限 justification 与真实 Chrome 测试；在平台 `BrowserBridge` 未实现、Chrome 端到端未验收前不应提交公开商店。

## 协议 v1

连接后扩展首先发送其一（ADR-191）：

```json
{"type":"pair","protocol":1,"code":"ABCD-EFGH","device":{"name":"Chrome · Windows","browser":"chrome","version":"0.2.0"},"replaces":"<旧设备 ID，可省>"}
{"type":"auth","protocol":1,"deviceToken":"zbd_...","version":"0.2.0"}
{"type":"auth","protocol":1,"token":"...","version":"0.2.0"}   // 一次性会话令牌（旧流程，URL 带 ?session=）
```

配对成功平台先回 `{"type":"paired","deviceId":"...","deviceToken":"zbd_...","userName":"张三"}`，再回 `auth_ok`。

平台返回 `{"type":"auth_ok","protocol":1,"blockedHosts":["bank.example.com"]}`（协议必须为 1，`blockedHosts` 必须是字符串数组；缺省或非法即拒绝并停止自动重连）。认证后平台可发送：

- `ping` → 扩展回 `pong`。
- `activeTab`：`{"type":"activeTab","requestId":"t-1"}` → `{"type":"activeTabResult","requestId":"t-1","ok":true,"tab":{"tabId":12,"url":"...","title":"..."}}`。
- `evaluate`：`{"type":"evaluate","requestId":"r-1","tabId":12,"expectedOrigin":"https://crm.example.com","script":"document.title","timeoutMs":5000}`。`expectedOrigin` 末尾斜杠会被归一化后用于全部校验；脚本不得回退到活动标签页。
  - 扩展先回 `{"type":"activity","phase":"start",...}`，再返回结果：
    `{"type":"result","requestId":"r-1","ok":true,"value":"合同管理","typeName":"string","url":"...","title":"...","tabId":12,"scriptSha256":"...","durationMs":42,"at":1760000000000}`
  - 错误：`{"type":"error","requestId":"r-1","code":"...","message":"...","url":"...","tabId":12,"scriptSha256":"...","at":...}`。
  - 错误码：`invalid_request`、`invalid_message`、`message_too_large`、`not_authenticated`、`tab_unavailable`、`tab_busy`、`site_forbidden`、`origin_mismatch`、`attach_failed`、`timeout`、`evaluation_failed`、`request_denied`、`result_not_serializable`、`result_too_large`、`duplicate_request`、`debugger_detached`、`session_closed`、`internal_error`。
- 请求逐次确认：脚本执行期间若出现非读方法或跨源请求，扩展暂停该请求并发送：
  `{"type":"confirm_request","approvalId":"r-1|12.3","requestId":"r-1","tabId":12,"method":"POST","url":"https://...","resourceType":"XHR","scriptSha256":"...","at":...}`
  平台必须返回 `{"type":"confirm_result","approvalId":"r-1|12.3","allow":true|false}`。25 秒未确认或 `allow:false` 时扩展使请求失败并中止脚本。**平台必须在用户确认后才返回 allow:true；扩展不做自动放行。**
- 保护期（ADR-192）：脚本结束后仍拦截该标签页；延迟发出的请求以最近一次脚本的 `requestId` 与 `scriptSha256` 发送 `confirm_request`，平台按保护期残留确认处理（审计动作 `guard_request`）。
- `listTabs`：`{"type":"listTabs","requestId":"t-2"}` → `{"type":"tabsResult","requestId":"t-2","ok":true,"tabs":[{"tabId":12,"url":"...","title":"...","active":true}]}`（只含允许的网页）。
- `openTab`：`{"type":"openTab","requestId":"t-3","url":"https://..."}` → 后台打开并等待加载（≤20 秒）→ `{"type":"tabOpened","requestId":"t-3","ok":true,"tab":{...}}`；错误走 `error` 帧。
- `policy`：`{"type":"policy","blockedHosts":[...]}`（必须是合法数组，否则断开）。
- `close`：服务端关闭会话。

限制：单条入站消息 ≤ 4MB；`requestId` 字符串 1–128 字符；`script` ≤ 2MB UTF-8；返回值序列化后 ≤ 1MB；`timeoutMs` 1–30000；`blockedHosts` 条目必须是主机名/后缀（不接受 scheme、路径、端口，支持 `*.` 前缀，最多 1000 条）。扩展在认证后还会发送 `{"type":"ready","protocol":1,"version":"...","activeTab":{...}}`。

**审计契约**：平台必须保存自己发出的完整脚本并独立计算 SHA-256、按 `requestId` 关联 `activity`/`result`/`error`、记录实际执行 URL 与结果；扩展只回传 `scriptSha256` 和结果，不承担审计存储。

## 已知限制

- MV3 Service Worker 被回收后重启会刷新上次处于保护期的页面（清除脚本留下的定时器/回调），连接自动恢复（设备凭据）。
- 扩展对执行期间的**所有跨源请求**都要求确认（比规格更保守）；保护期内只对跨源 fetch/XHR/EventSource/Ping 与全部写请求要求确认，图片/样式等子资源 GET 放行。
- 扩展不记录/不保存审计原文；脚本全文由平台侧保存。
