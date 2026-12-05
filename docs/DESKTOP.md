# 桌面壳（Wails + WebKitGTK）与窗口渲染

本文记录 2026-12-04 定位并修掉的**「xvfb 下窗口页面区白屏」**：根因、证据、修法、验证，
以及发布流程需要知道的版本要求。壳的结构与能力对齐见 [../apps/desktop/PARITY.md](../apps/desktop/PARITY.md)，
构建/打包见 [GETTING-STARTED.md](GETTING-STARTED.md) 与 [RELEASE.md](RELEASE.md)。

## 1. 结论

白屏**不是 WebKit 的问题**，也和 Xvfb、软件渲染、合成器无关：

1. 壳的文档源（`apps/desktop/shell.go`，反向代理）把宿主响应的 **`Content-Encoding` 删掉、
   却把压缩体原样转发**。页面于是在解析 JS 的第一个字节就抛
   `SyntaxError: Invalid character '\u001f'`（`\x1f\x8b` 是 gzip 魔数），**一个脚本都没执行**，
   窗口停在文档的空白 `<body>` 上。同一个缺陷会让**任何浏览器**白屏，Chromium 对照已证实。
2. 同一个代理还把 101 响应的 `Upgrade`/`Connection` 一并删掉，Go 的 `ReverseProxy`
   在 `ModifyResponse` **之后**才比较升级 token，于是 WebSocket 永远建不起来，
   页面左下角常驻「重新连接中…」——白屏修好后立刻可见的第二个缺陷。

两处都在 `apps/desktop/shell.go`，共 3 处改动（见 §5）。`zeokeel web` 不经过这个代理，
所以 `make e2e-journey` 一直绿、桌面窗口一直白。

## 2. 现象与已知信息（复现前的状态）

`make build-desktop` 后 `xvfb-run` 起 `bin/zeokeel-desktop`：

- 窗口、标题栏、菜单栏正常；页面区全白。
- 壳 `/` 返回 200，含 `<title>ZeoKeel</title>`、`__DSH_BOOT__`、文件拖放桥。
- `ss -tnp` 能看到 WebKitNetworkProcess 与壳端口之间的多条连接（资源确实在拉）。
- 6 次实跑（不同 HOME、有无 openbox、关合成/DMABUF）都是白屏。
- `zeokeel web` + Playwright(Chromium) 的 `make e2e-journey` 全绿。

## 3. 取证方法与原文

工具与用法见 [../tools/desktop-probe/README.md](../tools/desktop-probe/README.md)：因为 WebKitGTK 2.40 起
`WebKitWebView::console-message` 只对 web extension 开放、宿主进程拿不到，探针改成
「document-start 注入捕获脚本 → 加载后求值取回」。

### 3.1 真壳（Xvfb + openbox）截图

`.local/desktop-probe/<tag>/root.png` 对应两种状态：修复前页面区纯白（菜单与标题栏正常），
修复后是完整首屏（侧边栏 + 「探索未至之境」+ 输入区 + 预览版说明弹窗），且没有「重新连接中…」。

### 3.2 壳文档源在 WebKitGTK 里的控制台（修复前）

```
http://127.0.0.1:<shell>/plugins/??@deepseek-ai/dsh-client-modules/client.js&rev=ae89f8bf7713:1:
  CONSOLE JS ERROR SyntaxError: Invalid character '\u001f'
http://127.0.0.1:<shell>/assets/index-BeE8uOOg.js:1:
  CONSOLE JS ERROR SyntaxError: Invalid character '\u001f'
```

DOM 摘要同时给出规模证据：`elements: 27, bigBoxes: 0`（正常是 `1355 / 81`）。

### 3.3 Chromium 对照（同一 URL、同一份文档）

```json
{"summary":{"title":"ZeoKeel","elements":27,"bigBoxes":0},
 "errors":["[pageerror] Invalid or unexpected token","[pageerror] Invalid or unexpected token"],
 "failed":[]}
```

**Chromium 也白屏。** 所以「WebKit 与 DSH 前端不兼容」的假设不成立。
反向对照：把**宿主直连地址**（不经壳）交给同一个 WebKitGTK 2.54.3，`elements: 1361`、无错误、
截图完整渲染 —— 引擎本身没问题。

### 3.4 字节层证据

```bash
# 走壳，带渲染器会发的 Accept-Encoding
curl -sD h.txt -H 'Accept-Encoding: gzip, deflate' -o a.js \
  http://127.0.0.1:<shell>/assets/index-BeE8uOOg.js
#   → 231778 字节，body 前 8 字节 1f 8b 08 00 ...（gzip），h.txt 里没有 Content-Encoding
# 不带该头
curl -s -o b.js http://127.0.0.1:<shell>/assets/index-BeE8uOOg.js
#   → 709548 字节，b.js 以 function Qs(e,i){... 开头
gunzip -c a.js | head -c 40   # → function Qs(e,i){...   （a.js 就是 b.js 的 gzip）
```

即：**压缩体 + 没有 `Content-Encoding`**。浏览器没有任何理由去解压它，JS 引擎把 `\x1f\x8b` 当非法字符。

### 3.5 第二个缺陷：WebSocket

```bash
curl -i -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
     -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' \
     http://127.0.0.1:<shell>/api/remote.mux        # 修复前
#   → HTTP/1.1 502 Bad Gateway  ZeoKeel: the application host did not answer
#   修复后
#   → HTTP/1.1 101 Switching Protocols  Connection: Upgrade  Upgrade: websocket
```

Go 的 `ReverseProxy` 在 `ModifyResponse` 返回**之后**才调 `handleUpgradeResponse`，后者用
`upgradeType(res.Header)` 与请求的 `websocket` 比对；响应头被删成空串，于是报
`backend tried to switch protocol "" when "websocket" was requested`，被 `ErrorHandler` 变成 502。
页面侧的可见后果就是常驻的「重新连接中…」。

## 4. 根因链

```
WebKit/Chromium 请求 /assets/*.js（Accept-Encoding: gzip）
  → 壳 Rewrite：把渲染器的 Accept-Encoding 一起转给宿主
  → 宿主(gzip 中间件)：Content-Encoding: gzip + 压缩体
  → 壳 ModifyResponse：删 Content-Encoding（WithheldResponseHeaders 里有它），body 不动
  → 页面收到「没有编码声明的 gzip 流」→ SyntaxError → 无脚本执行 → 白屏
```

`WithheldResponseHeaders` 里 `set-cookie`（不许宿主的 cookie 进页面 jar）是**必须**的；
`content-encoding` 是被误放进同一张表——它描述的是 body 怎么解码，删了头就必须解压 body，
而壳并没有解压。同一张表里的 `connection`/`upgrade` 对 101 响应同理不能删。

## 5. 修法（最小改动，`apps/desktop/shell.go`）

1. **Rewrite：不再转发 `Accept-Encoding`**（`request.Out.Header.Del("Accept-Encoding")`）。
   回环一跳上压缩毫无收益；删掉头之后 Go 的 transport 自己协商 gzip 并**透明解压**，
   页面永远收到明文。
2. **`WithheldResponseHeaders` 去掉 `content-encoding`**：body 是逐字节转发的，描述它的头必须同行
   （万一宿主仍然压缩，页面也能正确解码）。
3. **`ModifyResponse` 对 101 直接返回**：协议切换响应的头必须原样交给 `handleUpgradeResponse`。

配套回归测试（`apps/desktop/shell_test.go`，三条都在修复前失败、修复后通过）：

| 测试 | 反证（未修复时） |
| --- | --- |
| `TestShellRelaysApplicationBytesDecoded` | `body = "\x1f\x8b\b\x00…"`，不是脚本文本 |
| `TestShellRelaysAnEncodingItCannotDecode` | `content-encoding = ""`，头被吞 |
| `TestShellTunnelsWebSocketUpgrades` | 502 `ZeoKeel: the application host did not answer` |

## 6. 验证（2026-12-04，本机）

- `go vet -tags gtk3 ./apps/desktop/` 与 `go test -tags gtk3 ./apps/desktop/` 全绿。
- `make build-desktop` 后，Xvfb（1400×900，swrast 软件渲染，有/无 openbox 各一次）起壳：
  首屏完整渲染；`xdotool` 点「继续」进入「开始使用」登录弹窗 —— 页面**可交互**，
  说明脚本、样式、事件与 IPC 都活着。
- 壳文档源交给 WebKitGTK 探针：`elements: 1355, bigBoxes: 81, errors: [], rejections: []`。
- 同一 URL 带 `Accept-Encoding: gzip` 走壳：709548 字节明文、无编码头；WebSocket 升级拿到 101
  并能双向过字节。

## 7. 版本与发布要求

- **不需要**换渲染后端、加 polyfill，也**不需要**提高 WebKitGTK 版本要求：WebKitGTK **2.54.3**
  实测能完整渲染 DSH 0.2.3-alpha.3 的全部前端（`elements: 1361`、无控制台错误）。
- 构建/运行要求不变：`pkg-config gtk+-3.0` + `webkit2gtk-4.1`（`make TAGS=gtk3 build-desktop`，
  GTK4 + WebKitGTK 6.0 的机器用 `make TAGS= build-desktop`）。
- 发布依赖不变：`packaging/deb/control.in` 已声明 `libwebkit2gtk-4.1-0`
  （4.1 ABI 自 WebKitGTK 2.40 起，ABI 名本身即下限），无需再加版本约束。
- 调试注意：WebKitGTK 2.40+ 宿主进程拿不到 `console-message`，`WEBKIT_INSPECTOR_SERVER`
  只有 Safari inspector 前端能用；要抓页面控制台请用 `tools/desktop-probe/`。

## 8. 冒烟门槛：`make e2e-desktop`

`tools/desktop-probe/smoke.sh` 把 §3 的取证手段接成**可重复的断言**：在 Xvfb（1400×900）里真跑
`bin/zeokeel-desktop`（脚本自己调 `make build-desktop`），用 `probe.c` 在 document-start 注入捕获脚本、
加载后求值取回 DOM 摘要，判定下列五项：

| 检查 | 口径 | 对应缺陷 |
| --- | --- | --- |
| `dom-size` | `elements > 500` | 前端脚本一个都没执行（白屏） |
| `layout-boxes` | `bigBoxes > 10` | 解析完了但没有任何大块布局 |
| `console-clean` | WebKit console `errors == []` | 压缩体被当明文（`SyntaxError: Invalid character '\u001f'`） |
| `websocket` | `/api/remote.mux` 拿到 `101`，一帧 `open` 进、一帧 `item/ready` 回 | 101 被 `ModifyResponse` 吃掉（「重新连接中…」） |
| `window-painted` | 窗口截图内容区方差 > 0.005（纯白 = 0；启动页 ≈ 0.027、最浅的首屏 ≈ 0.060、带首跑弹窗 ≈ 0.14） | 用户实际看到的窗口层白屏 |

证据全部归档到 `.local/desktop-probe/<tag>/`：`gate-dom.png`（探针拍的整页）、`gate-window.png`
（X root，含标题栏与菜单）、`gate-probe.log`、`gate-ws.json`、`gate-verdict.json`、`app.log`。

```bash
make e2e-desktop                                  # 门槛：真跑 + 断言 + 归档
bash tools/desktop-probe/smoke.sh --self-check    # 只跑自检（约 15 秒）
bash tools/desktop-probe/smoke.sh --break-gzip    # 正向对照：门槛必须 FAIL
```

整跑实测约 **1 分 40 秒**（自检约 20 s + 壳冷启动到首屏 5–40 s + 探针两次加载各约 10 s）。
`make e2e-desktop` 不进 CI（与 `build-desktop` 同属需要 GUI 工具链的发布侧，D24），它是**本地/发布前**
的门槛；`--require` 让 CI 里可以把它当成硬门槛。

**自检（每次先跑）**：对同一套断言喂两个对照源——`--defect none`（正确编码）必须 PASS，
`--defect withhold`（压缩体 + 丢掉 `content-encoding`，即 §4 的原缺陷）必须 FAIL，且失败项要落在
`dom-size`/`console-clean` 上；`--ws ok`/`--ws broken` 同理。没有这层自检，一个永远绿的断言和
一个永远红的断言分不开。**`--break-gzip`** 是端到端版：把真壳的文档源放到
`tools/desktop-probe/break-gzip.py` 后面，让它在转发时压掉 `content-encoding`，门槛必须转红
（脚本此时退出 0 表示「对照成立」，退出 1 表示「缺陷存在却仍绿」）。

**无 X / 无 GTK 时明确 skip**：缺 `xvfb-run`、`gtk+-3.0`、`webkit2gtk-4.1` 或 `javascriptcoregtk-4.1`
时打印原因并 `exit 0`（不假过）；`--require`（或 `ZEOKEEL_SMOKE_REQUIRE=1`）把 skip 当失败。

**可调项**：`ZEOKEEL_SMOKE_MIN_ELEMENTS`（500）、`ZEOKEEL_SMOKE_MIN_BIGBOXES`（10）、
`ZEOKEEL_SMOKE_MIN_VARIANCE`（0.005，"窗口不是纯白"的判定）、
`ZEOKEEL_SMOKE_FIRST_SCREEN_VARIANCE`（0.045，只是"等窗口过了启动页"的等待目标——两个阈值回答两个
问题：判定要宽，等待要严）、`ZEOKEEL_SMOKE_PAINT_DEADLINE`（180 s，等窗口上屏）、
`ZEOKEEL_SMOKE_READY_DEADLINE`（60 s，等文档源给出首屏）、`ZEOKEEL_SMOKE_SKIP_BUILD=1`（复用已有产物）。

**三条环境事实**（踩过的坑，都是这套门槛自己的）：

1. 壳的单实例锁是 **D-Bus 名字**（`pkg/application/single_instance_linux.go`），不是文件：本机任一
   别的 `zeokeel-desktop` 在跑，新启动的进程会在 bootstrap 之后直接退出——没有窗口、没有报错，
   而按进程名 grep 端口的探测会**认错进程**，把别人的壳当成刚构建的那个来断言。所以脚本用
   `dbus-run-session` 给每次运行一条私有会话总线，并且端口只按本次 run 的 pid 认。
2. **不要在 Host 冷启动期间请求文档源。** `/` 由壳转发给 Host；在 Host 还没启动完时打进去的
   那一刻，Host 之后会一直用「Connect to this Host」配对页回答壳的文档请求——窗口里已经加载
   好的页面照旧能用，但探针再问就拿到配对页（`elements: 38`），看着像白屏、其实是被降级成
   未认证。脚本因此只探壳**自己**的 `/zeokeel-favicon.svg` 判断监听就绪，并在窗口上屏
   （= 应用自己的第一个客户端）之后才去动文档源。
3. 软件渲染下首屏绘制**不是即时的**：全新 profile 的冷启动实测 5–40 秒上屏（早期没有私有总线、
   与别的实例争锁时明显更慢），因此 `window-painted` 与 `dom-size` 都是轮询到达标为止，
   而不是固定 sleep。

## 9. 剩余风险

1. **`make e2e-desktop` 覆盖的是首屏**：DOM 规模、控制台、101、窗口截图四项。菜单/托盘/拖放/
   自动更新等窗口能力仍只有单元测试与手工验证（见 [../apps/desktop/PARITY.md](../apps/desktop/PARITY.md)）。
2. **只在本机 Xvfb + 软件渲染验证过**：真实桌面会话（GPU 合成）、Wayland、HiDPI 缩放未复验。
3. **形态差异仍在**（不影响白屏，见 PARITY.md 偏差 3/7）：右键菜单用 WebKit 原生菜单、
   渲染层通知是否弹出取决于 WebKitGTK 权限回调、没有自绘标题栏。
4. 页面运行后会把 `document.title` 改回宿主的文案；窗口标题由壳在创建时设定为 `ZeoKeel`，
   所以品牌覆盖只在窗口标题上稳定可见 —— 若要连页面标题一起固定，得在 `brand.go` 里
   跟随 `title` 变化，而不是只在 HTML 里改一次。