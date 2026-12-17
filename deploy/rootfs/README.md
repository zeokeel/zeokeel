# deploy/rootfs —— 沙箱根文件系统（rootfs）发布物与 `zeokeel-call` 客户端

规格依据：`docs/spec/20-agent-platform.md` 20.2（用户隔离运行时）、20.3.11（zeokeel-call 桥）、20.9.1（交付物）、
`docs/spec/15-operations.md` 15.2 / 15.3.3；ADR-225（rootfs 无 docker 构建 + 离线导入）、ADR-226（HOME 在工作区）。

**运行时自研、不依赖 docker。** 沙箱只用 namespace / cgroup v2 / overlay 系统调用；rootfs 是平台**发布物**——
一个普通 tar（`zeokeel-rootfs-<YYYYMMDD>.tar` + `.sha256`）。发布方用本目录的 `build-rootfs.sh` 构建，客户把 tar 拷进内网，
`zeokeel runtime rootfs import` 离线导入即可：客户机不需要 docker，也不需要外网。

## 1. 构建（发布方）

```bash
# 需要 root、网络、curl/tar/xz/chroot/go；不需要 docker
sudo deploy/rootfs/build-rootfs.sh --out-dir dist/rootfs            # → dist/rootfs/zeokeel-rootfs-<日期>.tar(.sha256)
sudo ROOTFS_EXTRA_PACKAGES="build-essential iproute2" deploy/rootfs/build-rootfs.sh   # 追加 apt 包
sudo deploy/rootfs/build-rootfs.sh --cache-dir /srv/rootfs-cache     # 下载缓存（已校验的文件不重复下载；apt 包缓存在 apt-archives/）
# 默认国内源（ADR-418）；海外构建机或企业私有源可覆盖：
sudo ROOTFS_DEBIAN_MIRROR=http://deb.debian.org/debian \
     ROOTFS_NPM_REGISTRY=https://registry.npmjs.org ROOTFS_PYPI_INDEX=https://pypi.org/simple deploy/rootfs/build-rootfs.sh
```

| 源 | 默认 | 覆盖 | 镜像内位置 | 平台运行时注入（覆盖镜像默认） |
|---|---|---|---|---|
| apt | `http://mirrors.ustc.edu.cn/debian`（须 http） | `ROOTFS_DEBIAN_MIRROR` | `/etc/apt/sources.list.d/debian.sources` | 不注入 |
| npm（npm/npx/pnpm/yarn） | `https://registry.npmmirror.com` | `ROOTFS_NPM_REGISTRY` | `/usr/local/lib/node_modules/npm/npmrc` | `NPM_CONFIG_REGISTRY`、`COREPACK_NPM_REGISTRY` |
| PyPI（pip/uv/uvx） | `https://mirrors.aliyun.com/pypi/simple/` | `ROOTFS_PYPI_INDEX` | `/etc/pip.conf`、`/etc/uv/uv.toml` | `PIP_INDEX_URL`、`UV_DEFAULT_INDEX`、`UV_INDEX_URL` |

平台注入的值来自管理端"运行环境 → 软件源"（设置键 `runtime.mirror.npm_registry` / `runtime.mirror.pypi_index`），未设置时为上表默认值。

方法 `bootstrap`（默认且唯一；docker / debootstrap 方法已删除，`--method docker` 会报错并指向 ADR-225）：

1. 下载 debuerreotype 官方 Debian trixie slim 最小 rootfs；URL（固定到 `docker-debian-artifacts` 提交）与 sha256 锁定在
   [`sources.lock`](sources.lock)，校验不过即失败；
2. 解压到临时目录，挂 `proc`、bind `/dev`，chroot 内 `apt-get install --no-install-recommends` 默认包：
   bash、python3、python-is-python3（`python` 命令，ADR-375）、python3-pip、python3-venv、ca-certificates、curl、wget、git、openssh-client、procps、less、unzip、zip、
   xz-utils、bzip2、file、jq、sqlite3、tzdata、libatomic1（Node 官方二进制的运行库），以及办公软件（ADR-363）：ripgrep、
   poppler-utils、pandoc、fonts-noto-cjk、fontconfig、python3-pandas、python3-openpyxl、python3-docx、python3-matplotlib、
   python3-pypdf、python3-xlsxwriter、python3-pil、python3-lxml、python3-typing-extensions；`ROOTFS_EXTRA_PACKAGES` 追加；
   apt 没有的 Python 包按 [`pip-requirements.txt`](pip-requirements.txt) 的哈希锁定 `pip --no-deps --require-hashes` 安装
   （当前只有 python-pptx；`ROOTFS_EXTRA_PIP_PACKAGES` 追加）；从 Noto CJK TTC 抽出 SC 字面给 matplotlib、写 `/etc/matplotlibrc` 与 `/etc/fonts/local.conf`（中文默认简体字形，ADR-375）；实际校验办公软件可导入/可运行，缺一项即失败；
3. nodejs.org 官方 Node 26.15.0 二进制解到 `/usr/local`（同时与官方 `SHASUMS256.txt` 和 `sources.lock` 比对；自带 npm/npx）；
   命令型 MCP 常用工具（ADR-417）：corepack 0.37.0（Node 25 起官方包不再自带；npm 官方 tgz，sha256 锁定）`npm install -g` 后
   `corepack enable pnpm yarn`；astral-sh 官方 uv/uvx 0.13.15 单文件二进制（sha256 锁定，并与官方 `.sha256` 比对）放 `/usr/local/bin`；
   pipx 不预装（uvx / `uv tool install` 覆盖同样用途）；
   默认国内源（ADR-418）：npm 内置配置 `/usr/local/lib/node_modules/npm/npmrc`、`/etc/pip.conf`、`/etc/uv/uv.toml`；
   构建末尾实际校验 `npm/npx/corepack/pnpm/yarn/uv/uvx --version` 与三处源配置（pnpm/yarn 首次下载、uv 解析顺带验证源可达）；
4. `build-call-client.sh` 静态编译 `/usr/local/bin/zeokeel-call`；写 `/etc/zeokeel-rootfs-release`（版本、Debian/Python/Node 版本、包列表、来源 sha）；
5. 清 apt 缓存与列表、日志、`policy-rc.d`、`resolv.conf`；卸载 proc/dev（异常退出由 trap 懒卸载，确认无挂载才删除临时目录）；
6. 归一属主权限（满足 `internal/sandbox/README.md` 的 lower 约束）：属主 root:root；目录 0755；文件去 setuid/setgid/sticky 与组/他人写、
   所有人可读，属主可执行则所有人可执行；删除设备/FIFO/socket；
7. 校验必需文件（bash、python3、node、zeokeel-call、curl、git），按名排序、`--numeric-owner`、统一 mtime（`SOURCE_DATE_EPOCH`，默认当日 0 点 UTC）
   打包，输出 sha256。

辅助子命令（不需要网络，测试用）：`--normalize DIR`（只做权限归一）、`--pack DIR OUT`（只做可复现打包）。
`deploy/rootfs_test.go` 校验语法、帮助、来源清单、包列表，并实际运行归一与"两次打包 sha256 相同"。本机无 shellcheck，未做 shellcheck 检查。

## 1.1 导入（客户机，离线）

```bash
sudo zeokeel runtime rootfs import zeokeel-rootfs-20261215.tar --config /etc/zeokeel/zeokeel.yaml
sudo zeokeel runtime rootfs list --config /etc/zeokeel/zeokeel.yaml
sudo zeokeel runtime doctor --config /etc/zeokeel/zeokeel.yaml       # base-image / base-image-tools 两项
```

- 导入：计算 sha256 → 在 `runtime.rootfs_dir/.import-*` 内用 `os.Root` 安全解压（拒绝 `..` 与经符号链接写出、跳过设备文件，
  再做一遍与构建脚本相同的权限归一）→ 写导入记录 `runtime.rootfs_dir/.imports/<sha>.json` → 原子改名为 `runtime.rootfs_dir/<sha>/`。
  同一 tar 重复导入提示"已导入过"。需要 root。
- 生效：`runtime.base_image` 留空且只有一个镜像 → 自动使用（重启 `zeokeel serve`）；有多个镜像 → 输出要写入的
  `runtime.base_image: <sha>`（或 `ZEOKEEL_RUNTIME__BASE_IMAGE`）。CLI 不改写配置文件。
- 目录：`/var/lib/zeokeel` 0755 root；`rootfs/` 与 `rootfs/<sha>/` 0755 root；`users/` 0711 root（沙箱首次执行时创建/校正）。

## 1.2 rootfs 必需内容

| 内容 | 来源 | 说明 |
|---|---|---|
| `bash`、`python3`（含 pip / venv）、`node` 26.15.0 | Debian 官方包 + Node 官方二进制 | Agent 常见脚本/工具链 |
| curl、git、jq 等常用工具 | Debian 官方包 | 见上方默认包列表 |
| 办公软件：python-docx / openpyxl / python-pptx / pandas / matplotlib / pypdf / xlsxwriter、pandoc、pdftotext、rg、中文字体 | Debian 官方包 + PyPI（哈希锁定） | 生成 Word/Excel/PPT/图表、读 PDF、转换格式（规格 21.9.3，ADR-363） |
| `/usr/local/bin/zeokeel-call` | `internal/sandbox/zeokeel-call`（独立 Go 静态二进制） | 沙箱内调用平台能力；`0755 root:root` |
| `/etc/zeokeel-rootfs-release` | 构建脚本 | `zeokeel runtime rootfs list` / doctor 展示版本 |
| `/bin/helper`（仅测试） | `internal/sandbox/testdata/helper` | 真实集成测试用；生产 rootfs 不需要 |

沙箱默认 `HOME=/mnt/workspace/.home`（工作区内，ADR-226）：`npm install -g`、`pip install`（`PIP_USER=1`、
`PIP_BREAK_SYSTEM_PACKAGES=1`）跨会话保留；`apt-get install` 写在会话改动层，随会话重置/过期还原——长期需要的系统包请用
`ROOTFS_EXTRA_PACKAGES` 放进发布物。

## 2. 沙箱内的桥注入约定（由 `internal/sandbox` init 与 `cmd/zeokeel` 自动完成）

每次 `ExecRuntime` 带 `TaskID` 执行时（见 `internal/sandbox/mount_linux.go`、`internal/platform/runtime_bridge.go`）：

- 平台在宿主侧创建本任务专属 unix socket：`<host bridge dir>/<task_id>.sock`
  （宿主默认 `<runtime.users_dir>/.bridge`，即 `/var/lib/zeokeel/users/.bridge`；目录 0711、socket 属主=会话 `host_uid` 0600；
  容器 `/run` 可能只读，故宿主 socket 不默认放 `/run/zeokeel`）。
- 沙箱 init 在 **pivot_root 之后、清 fd/降权之前**：bind 宿主 socket 到 `/run/zeokeel/<task_id>.sock`；建 `bridge.sock` 符号链接；
  写 `/run/zeokeel/token`（0600，属主=映射后的 `host_uid`，即沙箱内 uid 0；不进用户命令环境/审计）。
- 沙箱内执行 `/usr/local/bin/zeokeel-call <capability> '<json>'`：默认读 `/run/zeokeel/token` 与 `/run/zeokeel/bridge.sock`
  （`ZEOKEEL_BRIDGE_DIR`/`ZEOKEEL_BRIDGE_SOCKET`/`ZEOKEEL_BRIDGE_TOKEN_FILE` 可覆盖）；协议见 `internal/sandbox/bridge.go`；
  结果 JSON 打 stdout；错误 `zeokeel-call: <code>: <message>` 打 stderr；退出码 0 成功、2 参数/JSON 非法、3 forbidden、
  4 not_found、5 conflict、6 unavailable（桥未注入/未连接/缺 token）、7 unauthenticated、1 其它。
- 服务端校验：`SO_PEERCRED` uid == 会话 `host_uid`、token 常量时间、任务非终态、`capability ∈ allowedCaps`；Handler 再按 DB 快照
  二次校验并以任务卡 `ChannelAgent` Principal（`agent:<task_id>`、`AllowedCaps`、`AgentOrigin`）调 `registry.Invoke`。
- 生命周期：每次沙箱执行结束立即 `RemoveTask`；任务终态、stop/reset/expire 与后台 Reaper（20s）兜底；沙箱内 `/run/zeokeel` 为
  tmpfs，退出即销毁，宿主无挂载残留。

## 3. 默认 Exec 强制出网网络接入（task-20）与回退

- 配置 `runtime.egress.network`：`auto`（默认）| `off`。`auto` 时每会话（`user_runtime`）分配 `/30` 网关 + 双端口
  （`ProxyPort` 显式 HTTP 代理 / `TransparentPort` nft REDIRECT 透明代理），父进程在放行 init 前创建 veth/宿主侧/nft 表，
  init 用纯 Go netlink 配 guest 地址/默认路由（**rootfs 内不需要 `ip`/`nsenter`**）；`HTTP(S)_PROXY` 指向
  `http://<网关>:<ProxyPort>`（优先于全局 `runtime.egress.proxy_url`；调用方显式 Env 仍优先）。
- 强制能力：guest 任意 TCP（绕过 `HTTP_PROXY` 的非 HTTP 协议/任意地址）经 veth → nft REDIRECT → `ServeTaskTransparent`
  （`SO_ORIGINAL_DST` 恢复目标）→ 隧道 + 聚合计数；访问宿主网关非代理端口被 nft input drop；forward drop。透明代理拒绝
  环回/链路本地/组播与云元数据黑名单（169.254.169.254、169.254.170.2、100.100.100.200、192.0.0.192、fd00:ec2::254 等）。
- 回退：无 root/CAP_NET_ADMIN/`ip`/`nft`、`network=off`、或接线/监听失败 → 不阻断命令，回退环回代理模式；`HTTP(S)_PROXY`
  改用全局 `proxy_url`（或为空）；执行结果 `Warnings` 与审计 `args.warnings` 记录回退原因；**此时不得声称强制出网**。
- 运维前置：
  - 容器需 `cap_add: [NET_ADMIN]`（勿 `--privileged`）且**宿主容器镜像**含 `iproute2`（`ip`）与 `nftables`（`nft`）——
    当前 `deploy/Dockerfile` 为 distroless（无这些工具），启用默认网络接入前需调整镜像/部署清单（未改；`off` 可显式回退）。
  - `zeokeel runtime doctor` 的 `egress-network` 已从告警升级为实际校验：`off`→warn；`auto` 校验 root/CAP_NET_ADMIN/ip/nft
    （通过=ok；缺失=error 并提示运行期回退环回模式、不能声称强制）；`egress` 展示 `network=auto/off` 与全局代理来源。
  - 仅当 `egress-network=ok` 且执行结果无回退告警时，才可声称该次执行强制经代理。
- `zeokeel-call` 客户端构建（`build-call-client.sh` 单独使用）：

```bash
deploy/rootfs/build-call-client.sh /path/to/rootfs-staging linux amd64
```

## 4. 真实网络测试、Skip 条件与 CI

**真实运行（本机 CAP_NET_ADMIN + ip/nft/nsenter/unshare 可用）**：

- `internal/sandbox`：`TestIntegrationNetVethNftRedirect`（unshare -n guest netns + veth/nft REDIRECT/SO_ORIGINAL_DST/透明隧道/聚合/input drop/清理）、
  `TestIntegrationNetworkExecFallback`（PATH 置空模拟缺 ip/nft → 回退环回+告警、无残留）；
- `internal/platform`：`TestRuntimeRealSandboxNetworkRedirect`（ExecRuntime 默认接入：guest 非 HTTP TCP 绕过 HTTP_PROXY 仍被 REDIRECT 并计数 +
  显式 HTTP 代理 + `HTTP_PROXY` 指向网关 + StopRuntime 释放/flush → DB 聚合）、`TestSandboxEngineNetworkLifecycle`（freebind 双监听/复用/释放/Close）；
- 其余平台 fake（`fakeNetworkEngine`）覆盖：网关 URL 优先/调用方优先/任务标签切换/回退告警入审计/stop·reset·expire·Reap 释放。

**Skip 条件**（自动跳过并说明，不静默）：

- `testing.Short()`；
- 非 root（`os.Geteuid()!=0`）或 `sandbox.NetworkProbe()` 不可用（缺 `CAP_NET_ADMIN`、`ip`、`nft`）；
- `unshare -n`/veth/nft 被容器策略拒绝（permission/read-only 等）；
- `Probe` 不支持（userns/overlay/pivot_root/staging 挂载）、helper 构建失败（无 go 工具链/只读 GOCACHE）；
- 真实**沙箱**用例（含桥/默认网络）另需 root+userns/overlay/pivot_root；`/sys/fs/cgroup` 受限时用 `DisableCgroup: true` 测试夹具，cgroup 真实限额用例 Skip。

**CI 建议**：特权 runner（或允许 `CAP_NET_ADMIN`、`unshare -n`、veth/nft 的容器）运行上述真实用例；普通 runner 自动 Skip，仅保留
规划/命令/解析/透明代理/首包/fake 平台/配置/doctor 单测。不启用网络接入的环境显式设 `runtime.egress.network=off`，doctor 输出
`egress-network=warn`（仅 HTTP(S)_PROXY 注入，不声称强制）。

## 5. 未完成 / 限制

- `deploy/Dockerfile`/compose/helm 未改：默认网络接入要求宿主容器具备 `CAP_NET_ADMIN` + `ip`/`nft`（否则自动回退环回+告警，doctor 报错）。
- 透明代理仅 TCP；UDP/QUIC/非 TCP 被 nft drop；IPv4 `/30` + 端口对 20000-29999（容量 5000 会话；耗尽回退+告警）；多实例共享 netns 需自行划分网段/端口。
- 显式 HTTP 代理仍为开放代理（不设主机白名单，按 20.2.6 由网络边界/nft 约束）；透明代理拒绝环回/元数据目标。
- 崩溃残留与孤儿清理：正常/错误返回路径、`ReleaseRuntimeNetwork`/`stopNetworkLocked`/`Close` 均对已知规划 teardown veth/nft；崩溃遗留的宿主
  `zeokeel-hXXXX`/`zeokeel-gXXXX`/`inet zeokeel_XXXX` 由**启动时**与 **Reap（20s）** 的 `CleanupOrphanNetworks` 按本实例 `NameTag` 锚定前缀清理
  （保留活动规划；不误删其它标签/无关对象；无权限/缺 ip/nft 时告警不阻断）。**多实例共享同一宿主 netns 且默认标签时清理无法区分实例归属**
  （可能误删其它实例活动网络）→ 多实例需独立 netns 或按实例配置 `NameTag`（当前仅测试/引擎选项，未做配置键；生产多实例同 netns 不支持）。
- 孤儿清理真实测试：`internal/sandbox` `TestIntegrationCleanupOrphanNetworks`（ox/xy 标签隔离）、`internal/platform` `TestRuntimeRealSandboxNetworkRedirect`
  （pt 标签 Reap 清理 pt 孤儿、保留 nt 对象）；无 CAP_NET_ADMIN/ip/nft 时 Skip；单元 fake 覆盖默认/标签/keep/幂等/失败/not-found/不支持 runner。
- `stopNetworkLocked`/`ReleaseRuntimeNetwork` 只 `FlushTask` 当前任务标签（不全局 drain 其它任务）；`Close` 才全局 `FlushNow`（关停语义）。
- 备选 Python3 版 `zeokeel-call` 未提供（使用独立 Go 静态二进制；协议/退出码见 `internal/sandbox/bridge.go` 与上文）。


## 实际构建验证（2026-12-15，本机，无 docker）

- 构建：`sudo deploy/rootfs/build-rootfs.sh --out-dir /var/tmp/zeokeel-r2/rootfs --cache-dir /var/tmp/zeokeel-r2/rootfs/dl`，约 3 分 40 秒
  （apt 下载为主）。产物 `zeokeel-rootfs-20261215.tar` 405MB（424,273,920 字节），sha256
  `c29e6ffab834ec32ec04148af116b5b33f69db65cc5538ce6d7a5c2e69747468`；内容 Debian 13.8 trixie slim + Python 3.13.5 + Node 26.15.0 + zeokeel-call。
  首次构建发现 Node 官方二进制依赖 `libatomic1`（slim 中没有），已加入默认包；去掉 Node C 头文件后从 466MB 降到 405MB。
  体积主要是 node 可执行文件（约 120MB+）、系统库 84MB、Python 标准库、git 与 perl。
- 导入：`zeokeel runtime rootfs import zeokeel-rootfs-20261215.tar` 约 2.4 秒，解出 11,630 个条目到
  `/var/lib/zeokeel/rootfs/c29e6ffa…7468/`；与 GNU tar 解出的树逐项比对（类型、路径、链接目标、权限）完全一致；无 setuid/组写/他人写、全部 root 属主。
- 真实沙箱执行（`SandboxEngine` + 会话网络接入 veth/nft + 出网代理，临时测试，未入库）：
  `python3 -c "print(1)"` → `1`；`node -v` → `v26.15.0`；`zeokeel-call --help` → 用法说明；
  `curl -sI https://deb.debian.org | head -1` → `HTTP/1.1 200 Connection Established`（经平台代理 CONNECT），`curl -w %{http_code}` → `200`；
  `HOME=/mnt/workspace/.home`。`npm install -g cowsay` + `pip install six` → `DestroySession`（模拟重置/过期）→ 新会话（新 host_uid）中
  `cowsay` 与 `import six`（`/mnt/workspace/.home/.local/lib/python3.13/site-packages/six.py`）仍可用。

## 实际构建验证（2026-12-16，本机，无 docker，含办公软件，ADR-363）

- 构建：`sudo SOURCE_DATE_EPOCH=$(date -u -d 2026-12-16 +%s) deploy/rootfs/build-rootfs.sh --out-dir /var/tmp/zeokeel-r2/rootfs-r6 --cache-dir …`，约 4 分钟。
  产物 `zeokeel-rootfs-20261216.tar` 1.2GB（1,254,236,160 字节），sha256 `0cd108dfc84b8cabfb218a2b5eaca0cf59e6764fe78cadeddacabc10c805e492`，31,694 个条目。
  体积增量主要是 pandoc 189MB、python3-fonttools 依赖带入的 scipy（约 100MB）与 sympy（约 73MB）、pandas 79MB、Noto CJK 字体 91MB。
- `ImportRootfs` 导入约 15 秒；真实沙箱（SandboxEngine + cgroup + veth/nft + 出网代理，临时测试，未入库）中：
  `import docx, openpyxl, pandas, matplotlib, pptx, pypdf, xlsxwriter` 通过；生成中文 docx / xlsx / pptx / 图表 PNG（无缺字告警）、
  `pandoc a.md -o a.docx` 正常；`pip install xlrd` 1.8 秒。
- pip 3 分钟超时（走查 B1）的根因不是出网代理：`cgroup.writeLimits` 把毫核原样写成 `cpu.max` 微秒配额，1 核实际只有 1%；修复后同一复现从 2 分 53 秒降到 3.4 秒。

## 实际构建验证（2026-12-16，本机，无 docker，含 npx/uv/uvx/pnpm/yarn 与默认国内源，ADR-417、ADR-418）

- 产物 `/var/tmp/zeokeel-r2/rootfs-r7/zeokeel-rootfs-20261216.tar`，1.32 GB，sha256 `1622dea2ec8db0d26e3a95b674a65fed198ee04200cbe0e3c2cb38325fa02ab7`；
  apt 走 `http://mirrors.ustc.edu.cn/debian`，下载缓存留在 `--cache-dir/apt-archives`，下次构建复用。
- 构建内校验：node v26.15.0、npm/npx 11.21.3、corepack 0.37.0、uv/uvx 0.13.15、pnpm 12.29.0、yarn 1.22.22；
  `npm config get registry` = npmmirror（模拟沙箱的 `NPM_CONFIG_PREFIX`）；`pip config list` 与 `uv pip compile` 实际请求的源都是阿里云 PyPI。
- 真实沙箱（cgroup + veth + 出网代理）：平台注入的 5 个源变量齐全；去掉注入变量后 npm 仍读到镜像内默认 npmmirror；
  `npm view is-number version`、pnpm/yarn 首次下载、`uv pip install --target`（uv 没有 `pip download` 子命令）、`pip download six`、
  `uvx --from cowsay==6.1 cowsay`、`npx -y cowsay@1.6.0` 全部成功；把平台设置改为官方源后下一条命令即改走 registry.npmjs.org / pypi.org。
- 发现并修复：corepack 用 Node 自带 fetch，默认不读代理变量，沙箱无 DNS 时 `pnpm` 报 `EAI_AGAIN`；平台注入代理时同时注入 `NODE_USE_ENV_PROXY=1`。
