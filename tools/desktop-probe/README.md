# desktop-probe：桌面壳渲染取证工具

桌面壳（`bin/zeokeel-desktop`，Wails 3.1 + WebKitGTK 4.1）白屏时，宿主进程侧几乎看不到任何线索：
主文档 200、`<title>ZeoKeel</title>` 与 `__DSH_BOOT__` 都在，`ss` 也能看到 web 进程在拉资源，
但窗口是白的。**唯一能定性的是页面自己的控制台**。WebKitGTK 2.40 之后
`WebKitWebView::console-message` 只对 web extension 开放，宿主进程拿不到这个信号，
`WEBKIT_INSPECTOR_SERVER` 又只有 Safari 的 inspector 前端能用，所以这里换两条更省事的路：

| 脚本 | 作用 |
| --- | --- |
| `webkit-probe.sh <url> <png> [wait]` | 用 WebKitGTK 4.1 直接加载 URL，打印控制台错误、失败请求与 DOM 摘要，落 PNG |
| `chromium-probe.mjs <url> [png]` | 同一 URL 交给 Chromium（playwright）对照，回答「是不是 WebKit 特有」 |
| `shell-under-xvfb.sh <tag> [wait] [hold]` | 在 Xvfb + openbox 里真跑桌面壳，截 X root，并打印壳文档源地址 |
| `smoke.sh`（`make e2e-desktop`） | **门槛**：真跑壳 + 五条断言（DOM 规模/布局块/控制台/101 双向/窗口截图），先跑自检，证据归档 `.local/desktop-probe/` |
| `wscheck.py --origin <url>` | 裸 socket 的 WebSocket 探针：断言拿到字面 `101`，并让一帧 `open` 进、一帧 `item/ready` 回 |
| `assert-report.py --probe <log>` | 把一次探针报告变成判定（`dom-size`/`layout-boxes`/`console-clean`/`websocket`/`window-painted`） |
| `break-gzip.py` | 正向对照：合成源或**给壳插一层丢 `content-encoding` 的代理**，复现白屏缺陷（`errors` 里那条 `\u001f`） |

`probe.c` 是 `webkit-probe.sh` 编译的探针：document-start 注入一段捕获脚本（`window.onerror`、
`unhandledrejection`、捕获阶段的资源错误、`securitypolicyviolation`），加载结束 6 秒后求值取回
一份报告，再对可见区域拍快照。

## 判读口径

```json
{"title":"…","boot":"object","scripts":9,"elements":1355,"bigBoxes":81,
 "errors":[],"rejections":[],"resources":[],"notes":["document-start script ran","DOMContentLoaded","load"]}
```

- `elements`/`bigBoxes` 都很小（例：`27` / `0`）+ `errors` 非空 → 前端脚本没跑起来，白屏是页面错误。
- `errors` 里出现 `SyntaxError: Invalid character '\u001f'`（WebKit）或 `Invalid or unexpected token`
  （Chromium）→ 服务端把压缩体当明文发了，见 [../../docs/DESKTOP.md](../../docs/DESKTOP.md)。
- `errors` 空但 `bigBoxes` 为 0 → 页面执行完了却没有任何大块布局，看 CSS/字体而不是脚本。

## 典型流程

```bash
# 1) 真跑壳并截图，记下壳文档源（脚本会保持壳运行，hold 秒后续可复看）
bash tools/desktop-probe/shell-under-xvfb.sh blank 45 600 &

# 2) 同一份文档交给 WebKit 与 Chromium 各看一次
bash tools/desktop-probe/webkit-probe.sh http://127.0.0.1:<port>/ .local/wk.png 30
PLAYWRIGHT_BROWSERS_PATH=/root/.cache/zeokeel-scratch/pw/browsers \
  node tools/desktop-probe/chromium-probe.mjs http://127.0.0.1:<port>/ .local/cr.png
```

两边报同一个错，就不是渲染引擎的问题，去查壳的 HTTP 转发（`apps/desktop/shell.go`）。
只有 WebKit 报错，才需要按「缺 API / 语法不支持」的方向评估 polyfill、WebKitGTK 版本或换后端。

## 注意

- 取证脚本（前三条）是手动的，产物落 `.local/`（不入库）。只有 `gcc`、GTK3/WebKitGTK 开发包与
  `xvfb-run` 需要现装。
- `smoke.sh` 是**门槛**（`make e2e-desktop`），不是取证脚本：它自己调 `make build-desktop`，
  用同一套探针做断言，并且每次先跑自检证明断言在缺陷存在时会红。无 X/无 GTK 时打印原因并
  exit 0；判定口径、可调项与两条环境陷阱见 [../../docs/DESKTOP.md](../../docs/DESKTOP.md) §8。
- 无窗口管理器也能渲染（截图里没有标题栏/菜单栏）；要与用户看到的窗口一致就装 `openbox`。
- 抓的是一次加载：需要看首帧之后的状态（点按钮、等 WebSocket）时，调大 wait 秒数重跑。