# 安装与部署

> 适用于 v1.1.0。其他版本请用页面顶部的版本切换查看对应文档；第一次部署可以先看 [快速开始](getting-started.md)。

ZeoKeel 只提供一种部署方式：**一个 `docker-compose.yaml`，启动三个容器**。Release 只发布这个 compose 文件，镜像从镜像仓库拉取：

| 服务 | 镜像 | 来源 |
|---|---|---|
| `zeokeel` | `ghcr.io/zeokeel/zeokeel:v1.1.0` | ZeoKeel 在 GHCR 的公开镜像（含本体与沙箱 `sandbox.img`） |
| `db` | `postgres:19.0` | Docker Hub 官方镜像 |
| `caddy` | `caddy:2.11.9-alpine` | Docker Hub 官方镜像（唯一对外入口，自动 HTTPS） |

发布物只有 compose 文件，不再提供其他交付形式（含离线镜像包）。用户机器需要能访问 GHCR 与 Docker Hub（或配置了等效的镜像仓库/镜像加速）。

> 完整的产品功能与限制见 [`docs/spec/`](../spec/00-README.md) 和 [管理员手册](admin.md)。

## 1. 环境要求

| 项目 | 要求 |
|---|---|
| 操作系统 | **Linux amd64（x86_64）**；不支持 macOS / Windows 容器运行沙箱 |
| Docker | Docker Engine ≥ 20.10、Docker Compose ≥ v2.23.1（`docker compose version` 可用；版本说明见下文 "版本要求"） |
| 端口 | 宿主机 `80`、`443` 可用（Caddy 对外）；`zeokeel` 的 8080 与 `db` 的 5432 不发布到宿主机 |
| 内核 | Linux ≥ 5.11（推荐 6.1 及以上）、cgroup v2（`stat -fc %T /sys/fs/cgroup` 输出 `cgroup2fs`）、user namespace 可用 |
| loop | 宿主机 loop 模块可用、容器有 loop 设备访问权限（compose 以 `device_cgroup_rules: ['b 7:* rmw', 'c 10:237 rmw']` 放行；`/dev/loop-control` 节点不存在时启动代码会按 10:237 自行 `mknod`，不需要 compose 映射设备节点）。沙箱的 `sandbox.img` 只读挂载与每用户磁盘限额都依赖 loop；宿主缺少 loop 模块/权限时平台仍可启动，但沙箱自动降级并打印原因 |
| 数据盘 | 运行 compose 的目录应在本地 ext4/xfs（至少 `./data/users` 所在文件系统）；不要放在 NFS/tmpfs，否则沙箱 overlay 与磁盘镜像可能不可用 |
| 资源 | 至少 4 核、4 GB 内存，按员工数选档位见下文 "推荐配置"；本体镜像下载约 0.8 GB、解压后约 1.7 GB（v1.1.0 起沙箱镜像为 SquashFS + zstd） |
| 数据盘规划 | `./data/users` 里每个员工一个工作区磁盘镜像（默认上限 2 GB），每个助理会话一个临时空间镜像（默认上限 2 GB，会话结束即删除）；都是稀疏文件，按实际写入占用。容量按下文 "推荐配置" 的硬盘一栏预留，上限可在管理界面调整（见第 4 节） |
| 网络 | 可拉取 `ghcr.io/zeokeel/zeokeel:v1.1.0`、`postgres:19.0`、`caddy:2.11.9-alpine`；离线环境需自行把三个镜像同步到内网 registry（Release 不提供镜像 tar） |

### 版本要求

| 项目 | 最低 | 推荐 | 说明 |
|---|---|---|---|
| CPU 架构 | x86_64（amd64） | — | 镜像只发布 linux/amd64 |
| Linux 内核 | 5.11 | 6.1 及以上 | 沙箱在 user namespace 里挂 overlay 需要 5.11 起的 `userxattr`；loop 磁盘镜像用的 `LOOP_CONFIGURE` 需要 5.8；5.14 起有 `cgroup.kill`（更早的内核逐个结束进程）。CentOS 7、RHEL 8 等 5.11 以下的内核不能运行沙箱 |
| cgroup | v2（统一层级） | — | `stat -fc %T /sys/fs/cgroup` 输出 `cgroup2fs` |
| Docker Engine | 20.10 | 最新稳定版 | 20.10 起支持容器私有 cgroup namespace（compose 的 `cgroup: private`） |
| Docker Compose | v2.23.1 | 最新 v2 | compose 文件用内联 `configs.content` 提供初始化脚本与 Caddyfile，v2.23.1 起支持 |
| 发行版 | — | Ubuntu 22.04 / 24.04 LTS、Debian 12 / 13 | 满足上面内核与 cgroup 要求的其他发行版也可以。已实测：Ubuntu 24.04（内核 6.8）、Debian 13（内核 6.12），Docker 29 |
| 硬盘 | 本地 ext4 / xfs | SSD 或 NVMe | 不能放在 NFS、tmpfs 上 |

### 推荐配置

| 档位 | CPU | 内存 | 硬盘 | 默认同时执行的助理任务 | 一般使用的员工数（高峰约 12% 同时在办） | 重度使用的员工数（高峰约 1/3 同时在办） |
|---|---|---|---|---|---|---|
| 体验 | 4 核 | 4 GB | 200 GB | 约 3 个 | 25 人以内 | 10 人以内 |
| 小团队 | 4 核 | 8 GB | 250 GB | 约 6 个 | 50 人以内 | 20 人以内 |
| 部门 | 8 核 | 16 GB | 500 GB | 约 12 个 | 100 人以内 | 35 人以内 |
| 小型企业 | 16 核 | 32 GB | 1 TB | 约 25 个 | 200 人以内 | 75 人以内 |
| 中型企业 | 32 核 | 64 GB | 2 TB | 约 50 个 | 400 人以内 | 150 人以内 |
| 大型企业 | 64 核 | 128 GB | 4 TB | 约 100 个 | 850 人以内 | 300 人以内 |

- **同时执行数**：默认取本机可用内存（GB）× 80%，即每个任务按单个助理电脑的内存上限 1 GB 计（管理员可在 "运行环境 → 资源限额" 调整）。超出的任务排队，对话优先，不会报错，只是要等。
- **员工数怎么估的**：按 "当天用助理的人数比例 × 每人每天的任务数 × 每个任务的执行时长 ÷ 8 小时 × 高峰系数" 估算高峰时同时在办的比例。一般使用取 60% × 12 个 × 4 分钟 ÷ 8 小时 × 2，约 12%；重度使用（助理是每个人的主要工作入口，或大量定时任务在上班时同时触发）取 85% × 20 个 × 8 分钟 ÷ 8 小时 × 1.2，约 1/3。只用业务应用、不用助理的员工占用的资源少得多。
- **1 GB 是上限，不是实际占用**：任务大部分时间在等模型回复，这时不运行沙箱，几乎不占内存；只有执行命令时才用到几十到几百 MB。所以表中按 1 GB 估的内存偏保守。上线后在 "系统状态" 观察实际内存，确有富余时可以把同时执行数调大，同样的机器能支持更多人。
- **CPU**：每个正在执行命令的助理电脑默认最多用 1 核；核数按同时执行数的一半左右配置，其余留给数据库与平台。
- **硬盘**：每位员工一个工作区（默认上限 2 GB），稀疏文件，按实际写入占用。按 "系统与数据库约 50 GB + 一般使用的员工数 × 工作区上限 × 2" 估算，留出增长与备份前复制的余量；调低工作区上限可以相应减少。
- **数据库内存**：16 GB 及以上的档位，在 compose 的 `db.command` 里加 `-c shared_buffers=<约内存的 1/8>`（例如 32 GB 机器设 `4GB`）与 `-c effective_cache_size=<约内存的 1/2>`；平台与数据库同机，不要按数据库独占时的 25% 设置。
- **模型接口**：同时执行的任务越多，对模型服务的并发请求也越多。按同时执行数确认模型服务的限流（每分钟请求数、每分钟 token 数）与费用预算，这一项常常比机器先到上限。
- **超过表中人数**：先按大型企业档部署，上线后按实测（见管理员手册 "评估同时执行数"）再决定。
- 这些档位是规划估算，还没有在每一档硬件上做压测。

### 安装前逐项检查

在要部署的机器上执行，每条都应得到注释里的结果：

```bash
uname -m                              # x86_64
uname -r                              # ≥ 5.11
docker version --format '{{.Server.Version}}'   # ≥ 20.10
docker compose version                # ≥ v2.23.1
stat -fc %T /sys/fs/cgroup            # cgroup2fs
sudo modprobe loop && ls /dev/loop-control   # 存在（没有也能启动，但沙箱会降级）
cat /proc/sys/user/max_user_namespaces       # 大于 0
sudo ss -ltnp | grep -E ':(80|443) ' # 没有输出，即 80、443 空闲
df -h .                               # 可用空间 ≥ 20 GB
df -T .                               # 类型为 ext4 或 xfs
nproc; free -g                        # ≥ 4 核，≥ 4 GB
```

能访问镜像仓库时可以先试拉一次：`docker pull postgres:19.0`。

**关于沙箱降级：** `assistant` 与 `runtime`（助理电脑/沙箱）在镜像里默认启用，不提供功能开关。compose 不再映射 `/dev/loop-control` 设备节点，因此宿主没有该节点不会阻止容器创建：启动代码会尝试 `mknod`（10:237）；如果宿主没有 loop 模块或容器没有设备访问权限，rootfs 挂载/磁盘镜像会失败，启动日志打印明确原因并自动降级沙箱，其余功能继续可用。推荐宿主先 `sudo modprobe loop`。

## 2. 下载 compose 并首次启动

Release 页面只提供一个 `docker-compose.yaml`：

```bash
mkdir zeokeel && cd zeokeel
curl -fsSLO https://github.com/zeokeel/zeokeel/releases/download/v1.1.0/docker-compose.yaml

# 可选：首次启动前按需编辑 docker-compose.yaml（见第 4 节）
docker compose up -d
```

首次启动会自动完成：

1. `db` 初始化（`postgres:19.0`，创建平台数据库与 `zeokeel_admin` 角色）；
2. `zeokeel` 启动代码委派 cgroup 子树，并只读挂载镜像内的 `/app/sandbox.img` 到 `/run/zeokeel/sandbox/<sha256>`；
3. 生成/加载 KEK、数据库口令、随机管理员初始密码，渲染容器内运行配置；
4. 首次自动执行 `zeokeel init`，每次启动自动执行 `zeokeel upgrade`；
5. 启动 API/worker/沙箱运行时；健康后 Caddy 对外提供访问。

如果需要先手动拉取镜像：

```bash
docker compose pull
docker compose up -d
```

`ghcr.io/zeokeel/zeokeel` 需要是 **public** 包才能让用户直接 `docker compose up -d` 拉取。当前仓库的自动化无法通过 API 修改包可见性：需要组织管理员在 GitHub 的 **Packages → zeokeel → Settings** 把可见性改为 Public；如果暂未公开或使用私有镜像/内网镜像，用户需先 `docker login ghcr.io`（具备读 packages 权限的 token），或把 compose 的镜像地址改为内网 registry 中的镜像。若拉取返回 `unauthorized`/`denied`，按此处理。

### 访问与初始管理员密码

- 本地默认访问：`http://localhost`
- 管理员账号：`admin`（compose 的 `ADMIN_USERNAME` 可改，修改后需重新初始化才生效）
- 初始密码：首次启动日志会打印一次，同时保存在 `./data/secrets/platform_admin_password`

```bash
docker compose logs zeokeel | grep -A5 "ZeoKeel 初始化完成"
# 或：
cat ./data/secrets/platform_admin_password
```

首次登录后请立即修改管理员密码。`ADMIN_PASSWORD` 只用于**首次初始化**时指定初始密码；初始化完成后修改 compose 里的 `ADMIN_PASSWORD` 不会修改数据库里的密码。

## 3. 检查启动状态

```bash
docker compose ps
docker compose logs --tail=100 zeokeel
```

- `db`、`zeokeel` 应为 `healthy`；`caddy` 启动依赖 `zeokeel` 健康。
- 健康检查：`curl -fsS http://localhost/readyz`（经过 Caddy）；或 `docker compose exec zeokeel curl -fsS http://127.0.0.1:8080/readyz`。
- 沙箱自检（容器运行中；`zeokeel` 在容器 PATH 中，默认配置 `/etc/zeokeel/zeokeel.yaml` 指向 `/run/zeokeel/zeokeel.yaml`）：

```bash
docker compose exec zeokeel zeokeel runtime doctor
docker compose exec zeokeel zeokeel runtime selftest
```

`runtime doctor` 只做能力探测；`runtime selftest` 会在真实沙箱中执行 `python3 --version && node --version`，输出两行（`Python 3.x` 与 `v26.x`），不依赖模型或数据库。

- 检查 cgroup 委派与 rootfs 挂载：

```bash
docker compose exec zeokeel ls /sys/fs/cgroup
docker compose exec zeokeel sh -c 'grep /run/zeokeel/sandbox /proc/mounts'
```

确认 `/sys/fs/cgroup` 是委派后的 cgroup2 视图、`/run/zeokeel/sandbox/<sha256>` 是只读 SquashFS 挂载；`runtime doctor` 最后一行应为「必需检查全部通过」，其中 `cgroup`、`rootfs`、`sandbox-traverse`、`base-image`、`base-image-tools`（含 bash、python3、node、zeokeel-call、officecli、soffice、tesseract）、`disk`、`capabilities` 为 OK，`runtime selftest` 应输出 Python 3 与 v26 两行。宿主不支持时启动日志会给出降级原因。

**助理对话验证（可选）：** 配置模型后，用测试账号让助理执行 `python3 --version && node --version && pwd && df -h /mnt/workspace`，确认工作目录 `/mnt/workspace`、配额与预装办公软件；完整验收步骤见 [助理电脑上线验收](sandbox-acceptance.md)。

## 4. 修改配置

单 compose 交付不使用 `.env`、不挂载外部配置文件、不提供功能开关。**只编辑 `docker-compose.yaml` 中的值**，然后 `docker compose up -d` 使改动生效：

| compose 项 | 默认值 | 说明 |
|---|---|---|
| `x-site-url` | `http://localhost` | 主地址：通知与邮件里的链接、OAuth、浏览器插件、通行密钥都用它。改 `https://你的域名` 后 Caddy 自动申请/使用 HTTPS，域名须解析到本机且 80/443 可达。**访问不限于这个地址**，见下方 "访问地址" |
| `x-db-admin-password` | 占位值 | `zeokeel_admin` 的口令，db initdb 与 zeokeel 共用；**首次部署前建议修改** |
| `db.environment.POSTGRES_PASSWORD` | 占位值 | PostgreSQL 超级用户口令；**首次部署前建议修改** |
| `ADMIN_USERNAME` | `admin` | 首个平台管理员用户名（首次初始化前有效） |
| `ADMIN_PASSWORD` | 未设置 | 不设置则首次启动随机生成；仅首次初始化前有效 |
| `TZ` | `Asia/Shanghai` | 平台时区 |

注意：

- 数据库口令只影响**首次初始化**。初始化后只改 compose 而不改数据库，会导致 `zeokeel` 连不上数据库；需要同时执行对应的 `ALTER ROLE`（或备份后重置 `./data` 重新初始化）。
- 修改 `x-site-url` 只改 compose 这一行；若需内网自签证书，在 compose 末尾 `caddyfile` 的主地址块（`{$$SITE_URL} {`）里加一行 `tls internal`，并让客户端信任 Caddy 内部 CA。
- **访问地址**（v1.0.12 起）：除 `x-site-url` 外，用服务器 IP、内网主机名、Tailscale / Nginx 等前置代理的地址都能打开和登录。说明：
  - `x-site-url` 是 `http://…`（默认）时，经其他地址的纯 HTTP 访问可以登录，会话 Cookie 在网络上明文传输，只适合可信内网；
  - `x-site-url` 是 `https://…` 时，经其他地址只能用 HTTPS 登录（例如前面放 Tailscale serve 或 Nginx 做 HTTPS），纯 HTTP 访问登录会失败；
  - 前置代理在本机或内网（私有地址、Tailscale 的 100.64.0.0/10）时，平台信任它传来的协议与主机；
  - 通行密钥（WebAuthn）只在 `x-site-url` 的域名下可用。
- **改对外端口**（例如宿主 80 已被占用）：只改 caddy 的 `ports`，例如 `"8080:80"`，然后用 `http://服务器地址:8080` 访问；希望通知里的链接也带这个端口时，把 `x-site-url` 改成同一个地址。
- 其他业务设置（用户、权限、模型地址/Key、搜索、计费、浏览器插件等）在管理界面中配置，不在 compose 里增加开关。
- **助理电脑资源限额**：平台管理员在 `/admin/runtime` 的「资源限额」设全员默认（CPU、内存、工作区空间、会话临时空间），在「用户」页员工那一行的操作菜单里点「资源限额」可以单独调整某个员工；不能按部门设置，分级管理员不能修改。详见 [管理员手册](admin.md)。

## 5. 升级

可以从任何 1.0.x 版本直接升级到最新版，不需要逐个版本升级：数据库迁移按顺序累积执行，同一大版本内只增不改。

### 升级步骤

1. **读发布说明**：在 Release 页面或本站 "更新日志" 查看目标版本及跨过的各版本的 "升级说明"，留意配置变化和已知问题。
2. **备份**（见第 6 节）：

   ```bash
   docker compose down
   cp -a ./data ./data-backup-$(date +%Y%m%d-%H%M%S)
   cp docker-compose.yaml docker-compose.yaml.bak
   ```

3. **换新的 compose 文件**，把你改过的值带过去：

   ```bash
   curl -fsSL -o docker-compose.yaml.new https://github.com/zeokeel/zeokeel/releases/download/<目标版本>/docker-compose.yaml
   diff docker-compose.yaml.bak docker-compose.yaml.new
   ```

   在新文件里重新填写 `x-site-url`、`x-db-admin-password`、`POSTGRES_PASSWORD`、`ADMIN_USERNAME`、`TZ`，以及改过的 `ports`、caddy 的配置（v1.0.11 及之前是 `command` 里的 `--internal-certs`，v1.0.12 起改为 `caddyfile` 里的 `tls internal`），确认无误后 `mv docker-compose.yaml.new docker-compose.yaml`。

4. **启动**：

   ```bash
   docker compose pull
   docker compose up -d
   ```

   启动代码自动执行 `zeokeel upgrade`；迁移失败时容器不会进入服务状态，见第 9 节排障。

5. **验证**：

   ```bash
   docker compose ps                                  # db、zeokeel 为 healthy
   docker compose exec zeokeel zeokeel version        # 显示目标版本
   curl -fsS http://localhost/readyz                  # 地址换成你的 x-site-url
   docker compose exec zeokeel zeokeel runtime doctor # 必需检查全部通过
   ```

   再用一个普通员工账号登录，打开一个应用、问助理一句话。

其他说明：

- 新本体镜像自带新的 `sandbox.img`；启动代码只读挂载新的 `<sha256>`，不需要手工解压、导入或清理 rootfs。
- 浏览器插件的新版本如果新增了权限（例如 0.4.0 的 `tabGroups`），员工更新插件时浏览器会请他确认。
- 旧镜像可用 `docker image prune` 清理。
- **升级耗时**：从 v1.0.11 及以前升级到 v1.0.12 时把计费明细、资金流水，以及通知、连接器调用、沙箱命令执行结果、运行环境事件、规则命中记录改为按月分区（原表直接挂成历史分区，不复制数据），把助理消息、任务事件与回合记录、检查点、后台命令、待办、知识页版本，助理任务与对话、机器人会话与消息，以及每个应用的流程步骤、审批任务、过账台账复制到 32 个哈希分区（复制完删掉原表），并给会随时间增长的表补索引。这一步与表的大小成正比：挂历史分区大约每千万行 1 分钟，复制到哈希分区大约每千万行数分钟。这些表数据很多时，请预留相应的停机时间，**升级前务必备份数据库**；迁移在一个事务里执行，完成后 `docker compose logs zeokeel` 会列出执行过的迁移；进行中请不要重启容器。
- **运行记录清理**：v1.0.12 起通知、已结束的待办、连接器调用、沙箱命令执行结果等运行记录默认保留 180 天，升级后第一次每日维护（04:50）会删除更早的记录；需要保留更久的，升级后立即在 "站点设置" 调整保留天数（0 为永久保留）。助理对话与任务不会自动删除。

### 各版本的结构版本与回滚

| 版本 | 日期 | 平台库结构版本 | 能否直接回到上一版 |
|---|---|---|---|
| v1.1.0 | 2027-01-02 | 82 | 能 |
| v1.0.14 | 2026-12-31 | 82 | 能 |
| v1.0.13 | 2026-12-28 | 82 | 能 |
| v1.0.12 | 2026-12-27 | 82 | **不能**，需恢复升级前的备份 |
| v1.0.11 | 2026-12-23 | 72 | 能 |
| v1.0.10 | 2026-12-22 | 71 | 能 |
| v1.0.9 | 2026-12-21 | 71 | 能 |
| v1.0.8 | 2026-12-21 | 71 | 能 |
| v1.0.7 | 2026-12-20 | 71 | 能 |
| v1.0.6 | 2026-12-20 | 71 | **不能**，需恢复升级前的备份 |
| v1.0.5 | 2026-12-20 | 70 | 能 |
| v1.0.4 | 2026-12-20 | 70 | **不能**，需恢复升级前的备份 |
| v1.0.3 | 2026-12-19 | 69 | 能 |
| v1.0.2 | 2026-12-19 | 69 | 能 |
| v1.0.1 | 2026-12-18 | 62 | 首个正式发布版本 |

v1.0.0 没有生成 Release。依据是各版本发布说明的 "回滚" 一条（`docs/releases/<版本>.md`）。

回退跨过多个版本时，路径上只要有一个 "不能"，就必须恢复那个版本升级前的备份。例如从 v1.0.11 回到 v1.0.7 可以直接换旧 compose；回到 v1.0.5 则跨过了 v1.0.6，需要恢复升级到 v1.0.6 之前的备份。

### 回滚步骤

```bash
docker compose down
cp docker-compose.yaml.bak docker-compose.yaml   # 旧版本的 compose
# 只在需要恢复备份时：
#   mv ./data ./data-failed-$(date +%Y%m%d-%H%M%S) && cp -a ./data-backup-<时间> ./data
docker compose up -d
```

不同大版本之间（例如 2.x 回到 1.x）不支持回退，旧程序会拒绝更高大版本的库。

## 6. 备份、恢复与重置

### 备份什么

| 宿主路径 | 内容 | 是否必须备份 |
|---|---|---|
| `./data/pgdata` | PostgreSQL 数据（平台库与全部应用数据） | 是 |
| `./data/files` | 附件 | 是 |
| `./data/users` | 员工工作区、会话 upper、`.disks/*.img` 磁盘镜像 | 是（员工数据） |
| `./data/connectors` | 已导入的连接器包 | 是（如有） |
| `./data/secrets` | KEK、数据库口令、管理员初始密码、初始化标记 | 是（KEK 另需离线保管） |
| `./data/caddy` | Caddy 证书与状态 | 建议 |

rootfs 不备份：它在 `zeokeel` 镜像内，由镜像版本决定。

### 备份

```bash
docker compose down            # 停止全部服务；数据库与磁盘镜像处于一致状态
cp -a ./data ./data-backup-$(date +%Y%m%d-%H%M%S)
# KEK 必须另外离线保存，不要只和备份放在同一台机器
cp ./data/secrets/kek /离线存储/kek
docker compose up -d
```

KEK 丢失后，数据库中的加密字段（第三方凭据、通知密钥等）无法解密；即使数据库备份完好也无法恢复。

### 恢复

在目标目录放好**同版本**的 `docker-compose.yaml` 与 `./data` 备份，然后：

```bash
docker compose up -d
docker compose exec zeokeel zeokeel doctor --after-restore
```

`--after-restore` 检查附件引用完整性、员工工作区与磁盘镜像是否齐全。恢复前确认 KEK 与备份时一致；恢复期间不要写入旧数据。详细步骤与演练见 [备份与恢复演练](restore.md)。

### 重置

```bash
docker compose down
rm -rf ./data
docker compose up -d
```

下次启动重新初始化：生成新的 KEK、数据库口令和随机管理员初始密码。旧数据、旧 KEK 不可恢复（除非已备份），旧初始化标记也会消失。

## 7. KEK 管理

- KEK 在首次启动时随机生成，保存在 `./data/secrets/kek`（权限 `0600`）；不要提交到版本库，不要只放在同一块备份盘上。
- 丢失 KEK 会导致加密数据不可解密；迁移/恢复部署时必须一并带上原 KEK。
- KEK 轮换属于高级运维操作，需按规格第 15 章和 CLI 说明执行；普通升级不需要轮换 KEK。

## 8. 常用运维命令

```bash
docker compose ps
docker compose logs -f zeokeel
docker compose restart zeokeel
docker compose exec zeokeel zeokeel runtime doctor
docker compose exec zeokeel zeokeel version
```

- 容器内只读根文件系统，配置由启动代码渲染到 `/run/zeokeel/zeokeel.yaml`；不要手工编辑容器内文件，重启会重新生成。
- 数据只在 `./data`；不要删除或替换正在运行的 `./data/pgdata`、`./data/users`。
- 应用配置与日常管理在平台界面完成，见 [管理员手册](admin.md)。

## 9. 排障

| 现象 | 排查 |
|---|---|
| 日志提示 rootfs 挂载失败 / 沙箱降级，或 `runtime doctor` 的 `rootfs`/`disk` 失败或 WARN | 这是宿主 loop 不可用：确认宿主可 `sudo modprobe loop`，容器有 `MKNOD` 与 `c 10:237`/`b 7:*` device 规则；平台仍可启动，修复宿主后重启容器即可恢复沙箱；另确认 `./data` 在本地 ext4/xfs |
| 拉取 `ghcr.io/zeokeel/zeokeel` 报 `unauthorized` / `denied` | 确认镜像为公开包；私有镜像或内网 registry 需 `docker login` 并修改 compose 的镜像地址 |
| 拉取 postgres/caddy 失败 | 检查 Docker Hub 访问或镜像加速；三个镜像版本固定在 compose 中 |
| 80/443 被占用 | 停止占用进程，或换端口：`x-site-url` 与 caddy 的 `ports` 一起改成同一个端口（见第 4 节）；Caddy 是唯一对外入口 |
| 页面能打开，登录提示「请求来源不允许」 | 前置代理改写了 `Host` 却没传 `X-Forwarded-Host`，或代理不在私有网段导致转发头不被信任；让代理保留原始 `Host`（Nginx：`proxy_set_header Host $host;`），或把 `x-site-url` 改成实际访问地址后 `docker compose up -d` |
| 经内网 IP 打开后登录没有反应、刷新又回到登录页 | `x-site-url` 是 `https://…` 时纯 HTTP 地址不能登录（会话只走 HTTPS）；改用 https 地址 |
| `zeokeel` 启动后 unhealthy | `docker compose logs zeokeel`；常见为数据库口令不一致（只改了 compose 未改库）、`./data` 权限或磁盘满 |
| 沙箱自检失败/日志提示降级 | 查看启动日志与 `runtime doctor` 输出：确认 Linux amd64、cgroup v2、user namespace、`/dev/loop-control`、`./data` 所在文件系统（必须本地 ext4/xfs），不要用 Docker Desktop |
| 管理员初始密码找不到 | `cat ./data/secrets/platform_admin_password`；首次启动日志中也有；若数据已重置则生成新的随机密码 |
| Caddy HTTPS 失败 | 确认 `x-site-url` 是实际域名、DNS 解析到本机、80/443 可从公网/客户端访问；内网自签在 `caddyfile` 主地址块加 `tls internal` 并信任内部 CA |
| 升级后数据库迁移失败 | 保留日志与 `./data` 备份；不要删除 `pgdata`；按日志修复后再 `docker compose up -d`，必要时按第 5 节回滚 |
| 日志提示 "平台库结构属于更高的大版本" | 用旧大版本的程序打开了新大版本的库；换回新版本 compose，或恢复升级前的备份 |
| 员工说助理不回复、提示助理不可用 | 管理员到 `/admin/assistant` 看就绪清单；最常见是没有配置模型或模型 Key 失效（`/admin/models`），其次是预算拦截或该员工被暂停 |
| 助理执行命令提示助理电脑不可用 | 看启动日志中的降级原因，执行 `zeokeel runtime doctor`；常见为宿主 loop、cgroup v2 或 `./data` 文件系统不满足第 1 节 |
| 浏览器插件连不上平台 | 插件需要 HTTPS（`wss://`）；`http://` 访问时只有插件不可用 |
| 通知、定时任务的时间差几个小时 | compose 的 `TZ` 不是公司所在时区；改后 `docker compose up -d` |
| 磁盘越来越满 | `du -sh ./data/*` 看是哪个目录；员工工作区上限在 `/admin/runtime` 调整，审计保留天数在平台设置 |

## 10. 部署须知

- 这是唯一支持的部署方式；不要混用其他编排方式、额外 overlay 文件或手工 rootfs 导入。
- 平台默认开启个人助理、助理电脑（沙箱）与浏览器插件；模型 API 地址与 Key 需要管理员在界面配置，未配置模型时助理不可用，其余功能正常。
- 沙箱在 `zeokeel` 容器内执行：root + 最小 capabilities、`seccomp=unconfined`、`apparmor=unconfined`、`cgroup: private`、只读根；**不使用 privileged**，也不挂载宿主机 cgroup。compose 里的 capabilities 都是必需的，不要删减：`SYS_ADMIN`（挂载与创建 namespace）、`MKNOD`（缺少 `/dev/loop-control` 时自建）、`SETUID`/`SETGID`（uid 映射与降权）、`CHOWN`/`DAC_OVERRIDE`/`FOWNER`/`FSETID`（工作区属主与磁盘镜像）、`KILL`（超时杀进程组）、`NET_ADMIN`（每会话强制出网）、`SYS_RESOURCE`（调大磁盘上限时在线扩容）。各项用途见规格第 20.2.3 节。启动代码在容器自己的 cgroup 内创建沙箱的委派子树，沙箱占用的资源计入 `zeokeel` 容器；loop-control 节点缺失时用 `mknod`（10:237）自建，配合 compose 的 `device_cgroup_rules`。
- Caddy 是唯一对外入口；数据库和 `zeokeel` 不暴露宿主机端口。
- 数据库口令在 compose 内以占位值提供，仅 compose internal 网络可访问；**正式部署前请修改**。管理员初始密码随机生成并落盘/打印日志。
- 需要 HTTPS 才能使用浏览器插件（`wss://`）；本地 `http://localhost` 下除插件外其余功能可用。

## 11. 卸载

```bash
docker compose down                       # 停止并删除容器与网络，数据保留在 ./data
docker image rm ghcr.io/zeokeel/zeokeel:v1.1.0 postgres:19.0 caddy:2.11.9-alpine
```

确认不再需要数据（或已另行备份，含 KEK）后，再删除整个部署目录。删除 `./data` 后数据无法恢复。
