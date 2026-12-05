# 从零跑起来

本文从一台干净机器开始：装依赖 → 构建 → 首次启动 → 配模型 key → 跑桌面版 → 自查。
每一步的命令都可以直接复制执行。工程约定与设计见 [../README.md](../README.md) 与
[PORTING.md](PORTING.md)；打包与发版见 [RELEASE.md](RELEASE.md)。

ZeoKeel 有两种跑法，**同一个二进制、同一套宿主代码**：

- `zeokeel web`：在回环地址上起 HTTP + WebSocket 服务，用浏览器打开 DSH 界面（服务器/开发机常用）；
- `zeokeel-desktop`：Wails 窗口，进程内起同样的宿主，把带品牌覆盖的页面交给窗口（桌面版）。

---

## 1. 依赖

| 用途 | 需要 | 说明 |
| --- | --- | --- |
| **运行 `zeokeel`（浏览器版）** | 无 | 单个静态二进制，运行时不需要 Node / npm / GTK |
| **构建 `zeokeel`** | Go **1.27**（见 `go.mod`）、`make`、`git` | `make build` 走 `CGO_ENABLED=0 -tags purego`，产品代码零 cgo |
| **收集前端（首次必做）** | Node + npm，且能访问 npm registry | `make frontend` 用 `npm ci` 装锁定的 DSH 发布包，再用 `tools/dshfrontend` 收集进 `frontend/dist` |
| **构建桌面版** | `pkg-config gtk+-3.0`、`webkit2gtk-4.1` 开发包、cgo | 这是全仓唯一需要 cgo 的目标（发布打包用，不进 CI） |
| **跑全量测试** | 无（`make TAGS=purego test`）；或 GTK3/WebKitGTK 开发包（`make test` 的 `TAGS` 默认 `gtk3`） | CI 用的是 `-tags purego` 一套 |
| **打包 / 图标** | `python3`、`librsvg2-bin`（`rsvg-convert`）、`dpkg-dev` | `make icons`、`make package-linux` 才需要 |
| **端到端旅程** | Node + playwright | `make e2e-journey`、`make e2e-capabilities`；互通终验 `make e2e-interop` 还要已发布的 DSH 包（缺时 skipped） |
| **能力面/线协议审计** | DSH 源码检出（只读） | `make parity`、`make capaudit` 需要 `DSH=<dir>` 或 `$DSH`；`make verify` 就是这一组加 gofmt/vet 的门禁 |

Debian/Ubuntu 一次装齐（按需取用）：

```bash
# 构建 + 前端 + 打包
sudo apt-get install -y golang make git nodejs npm python3 librsvg2-bin dpkg-dev
# 桌面壳（GTK3 + WebKitGTK 4.1）
sudo apt-get install -y libgtk-3-dev libwebkit2gtk-4.1-dev
```

装了 GTK4 + WebKitGTK 6.0 的机器，桌面构建用 `make TAGS= build-desktop`（`TAGS` 默认 `gtk3`）。

---

## 2. 构建

```bash
cd /data/zeokeel

# 1) 收集前端产物。前端不入库（frontend/dist 里只有 .keep），第一次必须跑。
#    需要 Node + npm，并且能访问 npm registry（锁定的 DSH 版本是 0.2.3-alpha.3）。
make frontend

# 2) 构建浏览器/服务器版：零 cgo，产物 bin/zeokeel
make build

# 3) 冒烟：web profile 能起来、所有编译进来的 Loader 行都能激活
go test ./apps/cli/
```

为什么要先 `make frontend`：前端产物通过 `embed.FS` 内嵌进二进制，`make build` **不会**替你做这一步
（它只做 `CGO_ENABLED=0 -tags purego` 的 `go build`）。跳过它，二进制里只有占位文件
`dist/.keep`，启动时会因为找不到 bundle（`dist/bundles/<包名>`）而起不来。

`make frontend` 是唯一需要联网的一步（`npm ci` 要访问 npm registry）。离线机器的做法：在能联网的机器上
跑一遍 `make frontend`，把 `frontend/node_modules` 与 `frontend/dist` 一起带到离线机上；此后 `make build`
只依赖 Go 模块缓存（`go build` 首次仍需模块下载或可用的 GOPROXY）。

---

## 3. 首次启动

```bash
./bin/zeokeel web
```

输出形如：

```
zeokeel web: http://127.0.0.1:3080/?token=<一次性令牌>
```

浏览器会自动打开（`--no-open` 关掉）。这个 URL 里的令牌是登录凭据，**不要贴到公开地方**；
服务器上跑时用 `--no-open`，再把打印出来的 URL 转发到自己的浏览器。

首次启动会在数据根下建 profile（`~/.zeokeel` 的主要条目，括号里是创建时机）：

```
~/.zeokeel/
├── profiles/web/          首次启动建：package.json、cordis.yml、空 patch 层 cordis.patch.yml、pnpm-workspace.yaml
├── .credentials.yaml      首次启动建（文件 0600、目录 0700）；登录凭据/API key 写在这里
├── storages/              插件与界面的持久状态（首次启动建）
├── sessions/              第一个会话建好后出现（DSH 会话 v4，按项目/会话分目录）
└── .env                   可选：给宿主的启动环境变量（见 §4）
```

`cache/`、`spill/`、`undo/`、`logs/`、`attachments/` 等目录由具体能力在用到时创建，不是首次启动就全有。

数据根可以用环境变量覆盖：

```bash
ZEOKEEL_HOME=/srv/zeokeel-home ./bin/zeokeel web --no-open    # 换一个完整的数据目录
```

常用参数：

```bash
./bin/zeokeel web --host 127.0.0.1 --port 3080   # 指定绑定地址与端口
./bin/zeokeel web --port 0                       # 让系统挑空闲端口
./bin/zeokeel web --dump-config                  # 打印这次启动的完整插件组合（排障用）
```

`--host` 只接受本机接口上的**具体**地址（`127.0.0.1`、`::1` 等）；通配地址（`0.0.0.0`）会被拒绝——
这是 DSH 的原样语义：绑定所有网卡等于把「执行任意代码」的接口暴露到网络上。

---

## 4. 配置模型 key

ZeoKeel 用的是 DSH 的账号/凭据语义，三条路任选：

1. **在界面里登录**：打开 Web 界面 → 账号菜单 → **设置 → 账号**，登录 DeepSeek 账号；
   凭据落在 `~/.zeokeel/.credentials.yaml`（由 credentials provider 管理，写入时收紧权限）。
2. **用官方 API key**：在启动环境里提供 `DEEPSEEK_API_KEY`。可以放在进程环境、工作目录的 `.env`，
   或 `$ZEOKEEL_HOME/.env`（`ZEOKEEL_HOME` 缺省时就是 `~/.zeokeel/.env`）：

   ```bash
   # ~/.zeokeel/.env
   DEEPSEEK_API_KEY=sk-...
   # 可选：换端点（自建网关/兼容服务）
   DEEPSEEK_BASE_URL=https://api.deepseek.com
   ```

   分层优先级（高到低）：**进程环境 > 工作目录 `.env` > Harness home 的 `.env`**。`DEEPSEEK_BASE_URL`
   只从这些受信任层读取，不会从会话/工作区数据里取。

3. **在「设置 → 模型」里加连接**：DSH 的模型服务与接入配置页，用于官方 API 之外的 provider / 端点。

> 配好之后在界面里新建一个会话，发一句话即可验证。没配任何凭据时界面不会崩，只是提示没有可用模型
> （`session/modelCatalog.routableProviders` 为空）——`make e2e-journey` 的第一段就是在空 home 上断言这一点。

---

## 5. 桌面版

```bash
make build-desktop     # 需要 GTK3 + WebKitGTK 4.1 开发包与 cgo；先装好 pkg-config
./bin/zeokeel-desktop
```

- 桌面壳在进程内起宿主（只监听回环地址、端口由系统分配），窗口打开同一个页面；
  协议、鉴权、前端都与 `zeokeel web` 相同，数据根也是 `~/.zeokeel`（同样受 `ZEOKEEL_HOME` 约束）。
- 没有桌面会话的服务器上想验证窗口：`xvfb-run -a dbus-run-session -- ./bin/zeokeel-desktop`。
- 桌面壳需要运行时的 GTK3/WebKitGTK 4.1 共享库（开发包已经带上）；deb 打包会声明该依赖。

---

## 6. 自查装对了没有

先看有哪些命令：`make help` 打印全部目标与一行说明（说明就在 `Makefile` 里，与实际目标同一份来源）。

```bash
go test ./apps/cli/                 # 最快：web profile 启动 + 首屏轨迹用例（不需要 GTK）
make verify                         # 提交前门禁：gofmt + vet(purego) + parity + wire-audit + capaudit（实测 50–80 秒）
make verify-full                    # 上面全部 + gtk3 vet + 交叉 vet + 全量 test + race 热点（10–15 分钟）
make TAGS=purego test               # 单独跑全量 go test ./...（纯 Go 口径，和 CI 一致；约 5 分钟）
make test                           # 同上，但 TAGS 默认 gtk3：需要 GTK3/WebKitGTK 开发包（顺手验桌面壳能编译）
make e2e-boot                       # 空 home 首屏响应体逐字段对齐 DSH 参考轨迹（需要 python3；约 30 秒）
PLAYWRIGHT=/path/to/playwright/node_modules/playwright \
PLAYWRIGHT_BROWSERS_PATH=/path/to/browsers \
  make e2e-journey                  # 两段真实浏览器旅程（首屏 + 一轮真实对话）
```

两档门禁的分工与每一步的单独命令：

- **`make verify`**（秒级，日常提交前跑）：`gofmt`（只扫 `apps cmd internal packages third_party tools`，
  与 CI 同一份清单）→ `go vet -tags purego` → `parity`（重生成 `docs/PARITY.md`）→ `wire-audit` →
  `capaudit`。全部只读/幂等，不写业务代码、不起浏览器、不触外网。需要 `make frontend` 装好的
  `frontend/node_modules`；`parity` / `capaudit` 还需要 DSH 源码（`DSH=<dir>`）。
- **`make verify-full`**（分钟级，发版或大改前跑）：`verify` 的全部，再加 `vet-gtk3`（桌面壳口径，
  需要 GTK3/WebKitGTK 开发包与 cgo）、`cross-vet`（darwin/windows 交叉 `vet`）、全量 `test`、
  `race-hot`（热点包 `-race`）。`gtk3` 与 `-race` 只在测试期开 cgo，产物仍然零 cgo。

耗时参考（本机 4 核，数字为实测；冷缓存首次会多出几分钟编译）：`gofmt` 5–15 s，`vet`（purego）15–45 s，
`parity` ≈ 5 s，`wire-audit` 3–10 s，`capaudit` ≈ 5 s，**`verify` 合计 50–80 s**；`test`（purego）≈ 5 min，
`race-hot` 数分钟，`vet-gtk3` ≈ 1 min，`cross-vet` 1 min 50 s，**`verify-full` 合计 10–15 min**。

端到端旅程（`make e2e-journey`、`make e2e-capabilities`）的模型往返由**进程内假 Messages 端点**承担
（假 key + 回环 baseURL），不触外网、不花钱。
各命令的完整清单与「校验什么」见 [../README.md](../README.md) 的「如何验证」表。

---

## 7. 常见问题

### 7.1 `make build` 成功了，但打开页面起不来 / 提示找不到 bundle

十有八九是没跑 `make frontend`。前端产物不入库，`make build` 不会自动收集；先 `make frontend` 再 `make build`。

### 7.2 机器上没有 `pwsh`（PowerShell）

不影响启动与对话，但模型调用 `pwsh` 工具时会得到启动失败的错误（`exec: "pwsh": executable file not
found in $PATH` 一类）。ZeoKeel 不随包附带 PowerShell：

- Linux/macOS：装 PowerShell 7 后把 `pwsh` 放进 PATH；
- Windows：装 PowerShell 7（`pwsh.exe`），或在配置里用 `pwshPath` 指定绝对路径。

bash 工具不受影响（Linux/macOS 走系统 bash；Windows 上的等价物本来就是 PowerShell 工具）。

### 7.3 没有 LibreOffice Kit，文档转换报错

文档类工具（render / convert / recalculate）需要一个 LibreOffice Kit。ZeoKeel 不内置它，也不做 FFI：
部署方用环境变量 `ZEOKEEL_OFFICE_KIT` 指定 Kit 的位置，三种写法任选：

```bash
# 1) PATH 上的命令名
ZEOKEEL_OFFICE_KIT=dsoffice ./bin/zeokeel web
# 2) Kit 包根目录（下面有 node_modules/.bin/dsoffice、dsoffice 或 lib/cli.js）
ZEOKEEL_OFFICE_KIT=$PWD/frontend/node_modules/@deepseek-ai/libreoffice-kit ./bin/zeokeel web
# 3) 入口脚本（.js 用 PATH 上的 node 执行）
ZEOKEEL_OFFICE_KIT=$PWD/frontend/node_modules/@deepseek-ai/libreoffice-kit/lib/cli.js ./bin/zeokeel web
```

不设置时，文档工具返回 DSH 原文的「未安装 Kit」错误
（`Cannot find package '@deepseek-ai/libreoffice-kit'` 加一句安装提示），其它能力照常。
注意 Kit 走 CLI 传输，**需要 `node` 在 PATH 上**（和 PTC 同一个前提）。

### 7.4 本机 Node 不是 24.22（例如 24.16）

普通对话、工具、会话、桌面壳都不受影响。**只有 PTC（模型写 TS 在宿主里执行）与 JS 工作流**需要宿主
Node 满足 DSH 的 `engines`：`^24.22.3 || >=26.13.1`。不满足（或 PATH 上没有 node）时走 DSH 的
「运行时不可用」错误路径（`PTC_RUNTIME_UNAVAILABLE`），不是崩溃。这是已定决策：生产保持 DSH 的严格
范围，**不随包附带 Node**（见 [HANDOFF.md](HANDOFF.md) D9）。

`make frontend` 与端到端目标只用 Node 跑工具链：npm 默认不会因 `engines` 不匹配而拒绝安装
（仓库没开 `engine-strict`，只会打 EBADENGINE 警告），所以 24.16 也能装出前端产物；
真正按 `engines` 拒绝运行的只有 PTC。

### 7.5 `make parity` / `make capaudit` 报缺少 DSH 源码

这两个目标要读 DSH 的 TypeScript 源码做静态抽取，必须给检出目录（只读，不会改它）：

```bash
export DSH=/root/.cache/zeokeel-scratch/src/dsh    # 必须是 dsh-v0.2.3-alpha.3
make parity      # 重新生成 docs/PARITY.md
make capaudit    # 重新生成 docs/CAPABILITY-AUDIT.md（Remote 面还需要 frontend/node_modules）
```

`make wire-audit` 不需要 DSH 源码，但需要 `make frontend` 装好的 `frontend/node_modules`
（它读 DSH 发布产物里的 Typert 描述符）。

### 7.6 端到端目标报找不到 playwright / 浏览器

```bash
PLAYWRIGHT=/path/to/playwright/node_modules/playwright \
PLAYWRIGHT_BROWSERS_PATH=/path/to/browsers \
  make e2e-journey
```

两个变量的缺省值写在 `Makefile` 的 `e2e-journey` 注释里（本机默认指向
`/root/.cache/zeokeel-scratch/pw`），都可以用环境变量覆盖。`make e2e-boot` 不用 playwright，但要 `python3`。

### 7.7 端口被占用 / 想换地址

```bash
./bin/zeokeel web --port 0                # 系统挑空闲端口，看打印出的 URL
./bin/zeokeel web --port 8080 --no-open
```

`--host` 不接受 `0.0.0.0` 之类的通配地址（见 §3）。反向代理/自定义域名用 `--public-url` 声明对外根地址，
它不是信任开关；额外可信 authority 用 `--trusted-host`。

### 7.8 想重置环境 / 想和 DSH 共用数据

- 重置：换个空目录即可 —— `ZEOKEEL_HOME=$(mktemp -d) ./bin/zeokeel web --no-open`；或清掉 `~/.zeokeel`
  （**会连凭据与会话一起删**）。
- 与 DSH 共用：盘面格式与 DSH 的 `~/.dsh` 逐字节一致，`DSH_HOME=~/.zeokeel dsh web` 能直接打开
  ZeoKeel 写的会话；反向也一样。文件锁与 DSH 互斥，两个进程可以同时打开同一个 home。

### 7.9 想看某个包到底移植到什么程度

`docs/PARITY.md` 是逐包台账（状态 + 偏差条数 + Go 行数），每个包目录下的 `PARITY.md` 写具体偏差的
原文与理由。能力面口径看 `docs/CAPABILITY-AUDIT.md`；「部分」包的缺口分类看
`PARTIAL-CAPABILITY-AUDIT.md`。想知道这个二进制里到底编译进了哪些行：
`./bin/zeokeel plugin --profile web list` 会列出全部 Loader 行及其启用状态。