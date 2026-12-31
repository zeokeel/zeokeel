# ZeoKeel 浏览器助手（Agent Browser 插件）

ZeoKeel 的 MV3 浏览器插件：让员工的个人助理在员工允许的网站上读取网页、帮员工操作（第 20.6.5 节，ADR-191～194）。

> **状态（2026-12-31，插件 0.4.3）**：长期配对、保护期拦截、listTabs/openTab、结构化页面动作（pageAction，ADR-471）与 Agent 浏览器工具已实现并有单测（`node --test browser-extension/tests/*.test.cjs`、`go test ./internal/browser/`）；`tests/cdp-e2e.test.cjs` 用 Playwright 驱动的真实 Chromium 跑插件核心（CDP 会话替代 `chrome.debugger`，未安装 Playwright 时跳过）；**Chrome/Edge 真机加载扩展、配对平台后由助理发起动作的完整端到端尚未验收**。0.4.3（ADR-553、ADR-554）：弹窗与页内浮动控制条接入 v3「清晰」样式与暗色，被控状态整合进连接卡并重做停止反馈、两步移除确认与页内控制条。0.4.2（ADR-506）：动作与脚本执行前探测页面是否响应并主动唤醒（旧版 Edge 睡眠标签页不报休眠标志），见下文 "后台标签页的唤醒"。ADR-515：已在真实 Edge 159（Linux）睡眠标签页上验证唤醒有效（`xvfb-run -a node browser-extension/scripts/edge-sleep-check.mjs browser-extension`，需先配置睡眠策略）；Windows / macOS 上的 Edge 待验证。

## 员工旅程

1. **安装**：平台「我的浏览器」页面（/me/browser）提供安装包下载（平台二进制内嵌，`GET /browser/extension.zip`）与 Chrome / Edge「开发者模式 → 加载已解压的扩展程序」步骤。
2. **连接**：页面点「连接这台浏览器」生成 10 分钟有效的一次性连接码，并写入地址栏 `#zk-pair=<码>&zk-bridge=<wss 地址>`；插件识别后徽标显示「连接」，员工点开插件确认「将这台浏览器连接到 <平台>？」。识别不到时在插件里「手动输入连接码」（平台地址 + 连接码）。桥地址必须与页面同主机，其他网站伪造的连接码会被忽略。
3. **长期凭据**：配对成功后平台下发设备凭据（`zbd_…`，保存在 `chrome.storage.local`，平台只存 SHA-256），之后浏览器启动自动连接；员工或管理员在平台移除后凭据失效，插件提示重新连接。
4. **使用**：个人助理调用 `browser_tabs / browser_open`、结构化工具 `browser_read / screenshot / wait / click / type / select / press / scroll / back / close`（ADR-471）与 `browser_run_script`。平台关闭 "助理免确认"（`agent.auto_approve.enabled`，ADR-500）时，每个网站首次点击/输入/执行脚本、每次提交/修改数据都在对话和「我的浏览器」页面请员工确认；开启时（缺省）平台对员工自己的助理任务直接回 `allow`。插件侧的拦截与 `confirm_request` 不变，放行与否始终由平台决定。

## 安全边界

| 边界 | 实现 |
|---|---|
| 禁止内部页 / 本地文件 | http/https 白名单 + 硬禁止前缀（chrome://、file:// 等）+ 平台下发黑名单（含平台自身） |
| 域名授权绑定 | `evaluate` 必须带 `tabId` 和 `expectedOrigin`；执行前后校验 |
| 非幂等/跨源请求 | CDP Fetch 拦截；`confirm_request` → 平台逐条 `confirm_result`；拒绝/超时（25 秒）即失败 |
| **保护期（ADR-192）** | 首次在某标签页执行后保持调试与拦截，直到页面导航/刷新/关闭：脚本结束后由 setTimeout/Promise/事件回调延迟发出的写请求（含 sendBeacon）与跨源 fetch/XHR/EventSource 仍需确认；断线后的旧保护期本地拒绝；员工从提示条取消调试或 Service Worker 重启时刷新受保护页面 |
| 单标签并发 / 超时 | 同一标签页同时只执行一个脚本；单次 ≤30 秒；脚本 ≤2MB；结果 ≤1MB |

保护期内 Chrome 顶部持续显示「正在调试此浏览器」，弹窗显示「N 个页面处于保护中 · 刷新页面即可解除」。

## 弹窗与页内控制条（ADR-554）

- 弹窗与控制台共用 v3「清晰」token（标签 4 / 控件 8 / 卡片 12 圆角、14/22 正文、12/18 辅助），并跟随系统 `prefers-color-scheme` 提供暗色。
- 已连接卡片在助理操作时直接切换为「助理正在操作 N 个页面」状态（蓝点脉冲、紧凑红色「停止助理」按钮、下一行说明），不再插入单独的蓝色通知条与大红色按钮；空闲时停止入口为卡片内较小的红色文字按钮。
- 保护期提示改为卡片下方一行次要提示；点击停止立即显示「正在停止…」，完成后回到「已连接」；移除连接改为弹窗内两步确认（取消 / 移除），不使用浏览器原生 `confirm()`。
- 被操作页面的横幅为顶部居中的紧凑浮动控制条（最大 520px、12px 圆角、浅/暗色跟随系统），仍是 closed Shadow DOM + 顶层 popover，只有「停止」可点且只认真实点击。

## 结构化页面动作（ADR-471）

平台下发 `{"type":"pageAction","requestId","tabId","expectedOrigin","action","args","digest?"}`，插件回 `{"type":"pageActionResult","requestId","ok":true,"action","tabId","url","title","data","durationMs"}` 或 `error` 帧。`action`：`read`（`mode: text|outline`）、`screenshot`、`wait`（`for: load|text|ref`）、`click`、`type`、`select`、`press`、`scroll`、`back`、`close`。

- **调试器会话**：同一标签页复用；只读动作空闲 60 秒后解除；员工点提示条「取消」→ 进行中的动作 `debugger_detached`，下一次动作重新附加；被开发者工具占用 → `attach_failed`。
- **隔离环境**：页面库在 `Page.createIsolatedWorld` 中执行，元素引用 `e1…` 存在隔离环境里，页面脚本看不到；导航后失效（`ref_not_found`）。
- **写操作**（click/type/select/press）必须带平台计算的 `digest`；插件开启 Fetch 拦截，引发的请求按保护期规则确认，确认有结论后返回 `data.confirmations`。
- `close` 只能关闭 `openTab` 打开的标签页。
已知残留风险：脚本 `window.open` 打开的新窗口、Worker、跨进程 iframe、WebSocket 不在拦截范围（规格 20.6.5 已列明）。

## 后台标签页的唤醒（ADR-499、ADR-506、ADR-515，0.4.1–0.4.2）

- **动作时限**：每个页面动作在插件端有总时限（比平台等待上限短 5 秒）；页面没有回应时返回 `timeout`，解除调试并释放标签页，不会一直 `tab_busy`。
- **先探测再唤醒**：动作与脚本执行前一律在隔离环境中探测（3 秒内执行 `1`，不在页面主环境执行代码），不依赖 `discarded` / `frozen` 标志；没有回应时 `Page.setWebLifecycleState active` 后再探测。被丢弃（`discarded`）的标签页重新加载。只把超时当作无响应，其他错误交给动作本身报告。不切换员工当前的标签页。
- **仍没有回应**：助理打开（`openTab`）的标签页重新加载；员工自己的标签页不重新加载（可能丢失员工填写的内容），立即返回 `timeout`："页面没有响应（后台标签页可能被浏览器休眠了）：请让员工在浏览器里切换到这个标签页，再重试。"
- **重新加载后重查来源**：重新读取标签页并检查 `expectedOrigin` 与禁止范围，不一致时返回 `origin_mismatch` / `site_forbidden`，不执行动作（如会话过期跳到单点登录页）。
- **不自动丢弃**：`openTab` 打开的标签页设置 `autoDiscardable: false`。
- **真机验证（ADR-515）**：Microsoft Edge 159.0.4402.72（Linux），策略 `SleepingTabsEnabled: true`、`SleepingTabsTimeout: 30`。切到后台约 30 秒后 `chrome.tabs.get` 报 `frozen: true`（旧版 Edge 可能不报，由探测兜底）；附加调试器、隔离环境探测、`setWebLifecycleState` 都在 15 ms 内返回；唤醒后页面恢复请求、输入框内容保留、测试页仍在后台。脚本 `scripts/edge-sleep-check.mjs` 手动运行，不进 CI（CI 没有 Edge 与图形环境）。**仍未验证**：Windows / macOS 上的 Edge（Windows 还受 "效率模式" 影响），以及配对平台后由助理发起读取的完整链路。Chromium 无头与有界面模式都无法复现会让命令挂起的睡眠，单测用假 chrome 覆盖 "不报标志、命令挂起直到唤醒" 等情形。

## 助理标签组、页内横幅与叫停（ADR-475，0.4.0）

- `openTab` 打开的标签页放进本窗口的助理标签组（标题「<助理名> 正在工作」，助理名由 `auth_ok.assistantName` 下发，颜色 `blue`）；员工的标签页不移动。员工把标签页拖出组 = 接管：该页动作中止，`close` 不再允许。
- 动作期间在隔离环境中注入横幅（closed Shadow DOM、`popover` 顶层、最高 `z-index`，被移除后恢复，每秒重新置顶）；「停止」经 `Runtime.addBinding`（只装进隔离环境）回到插件，只认 `isTrusted` 点击。点击时临时隐藏、截图时隐藏，动作结束 1.5 秒后移除。
- 叫停（横幅「停止」、弹窗「停止助理」、关闭助理标签组）：本地以 `user_stopped` 中止进行中的动作与脚本；平台在 `auth_ok.features` 含 `user_stop` 时再发 `{"type":"user_stop","reason":"banner|popup|group_closed|tab_taken_over","tabId?"}`，平台随后拒绝该任务的浏览器动作。
- 有动作执行时工具栏徽标显示「工作」。

## 企业统一部署（ADR-475）

- 托管配置：`src/managed_schema.json` 声明 `platformUrl`（https）。经策略 `3rdparty.extensions.<扩展 ID>.platformUrl` 下发后，弹窗提供「打开平台连接页面」，并且只接受该平台的连接码。
- 签名包：`go run ./tools/extcrx -genkey <私钥文件>` 生成私钥（不要入库）；`go run ./tools/extcrx -key <私钥> -update-url https://<平台>/browser/ext/update.xml` 或 `cmake --build build --target extension-crx`（`-DZEOKEEL_EXTENSION_KEY=<私钥>` 或环境变量）输出 `dist/<品牌>-browser-<版本>.crx` 与 `update.xml`；没有私钥时跳过。平台配置 `browser.extension_key_file` 后直接提供 `/browser/ext/update.xml` 与 crx，管理端 `/admin/browser` 可下载组策略片段。

## 代码结构与测试

- `src/protocol.js`：纯函数（URL 判定、连接码解析、首帧构造、保护期请求判定 `decideRequest`）。
- `src/bridge-core.js`：核心逻辑（连接/配对/执行/拦截/保护期/调试器会话/页面动作），依赖经 `create(deps)` 注入，可在 Node 中用假 chrome 测试。
- `src/page-actions.js`：页面动作的纯函数部分（在隔离环境中执行的页面库、按键白名单、截图尺寸、参数校验）。
- `src/service-worker.js`：装配；`src/popup.*`：v3 弹窗（文案与平台页面一致；被控状态卡、两步移除确认与暗色）。
- `scripts/edge-sleep-check.mjs`：真实 Edge 睡眠标签页唤醒验证（手动运行，见上文）。
- 测试：`node --test tests/*.test.cjs`（协议、配对、保护期、标签页与唤醒、标签组与横幅、托管配置，以及 Playwright 可用时真实 Chromium 的弹窗状态 / 交互与横幅样式测试 `popup-ui.test.cjs`、`cdp-e2e.test.cjs`）；`go test ./browser-extension/`（内嵌安装包、CRX3 签名包与 update.xml）。

## 打包与发布

```bash
bash scripts/package.sh
```

脚本会先校验 `manifest.json` 引用的文件都存在，再生成 `dist/zeokeel-agent-browser-<version>.zip`（含 `manifest.json`、`src/`、`icons/`、`README.md`）。`dist/` 不纳入版本控制。

扩展名称与「ZeoKeel 浏览器助手」品牌文案保持静态，不参与 OEM 品牌注入（ADR-554）；扩展以外的品牌单一来源规则不变。

发布建议：**优先企业内部扩展分发**（私有分发或加载解压包）。若上传 Chrome Web Store，`debugger` 权限会触发严格审核，需要隐私政策、用途说明、权限 justification 与真实 Chrome 测试；在 Chrome 真机端到端未验收前不应提交公开商店。

## 协议 v1

连接后扩展首先发送其一（ADR-191）：

```json
{"type":"pair","protocol":1,"code":"ABCD-EFGH","device":{"name":"Chrome · Windows","browser":"chrome","version":"0.2.0"},"replaces":"<旧设备 ID，可省>"}
{"type":"auth","protocol":1,"deviceToken":"zbd_...","version":"0.2.0"}
{"type":"auth","protocol":1,"token":"...","version":"0.2.0"}   // 一次性会话令牌（旧流程，URL 带 ?session=）
```

配对成功平台先回 `{"type":"paired","deviceId":"...","deviceToken":"zbd_...","userName":"张三"}`，再回 `auth_ok`。

平台返回 `{"type":"auth_ok","protocol":1,"blockedHosts":["bank.example.com"],"assistantName":"…","features":["user_stop"]}`（`assistantName`、`features` 为 0.4.0 起的可选字段）（协议必须为 1，`blockedHosts` 必须是字符串数组；缺省或非法即拒绝并停止自动重连）。认证后平台可发送：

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
