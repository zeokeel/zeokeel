---
title: 部署
description: 一个 docker-compose.yaml，三个容器：caddy、本体、postgres:19.0。环境要求、首次启动、域名、升级、备份与自检。
lead: 唯一的部署方式：从 GitHub Releases 下载 docker-compose.yaml，执行 docker compose up -d。
toc: true
---

## 快速开始

```bash
mkdir {{< brand id >}} && cd {{< brand id >}}
curl -fsSLO {{< param repo >}}/releases/download/{{< version >}}/docker-compose.yaml
docker compose up -d
```

首次启动自动完成：

1. 初始化数据库（`postgres:19.0`）；
2. 生成主密钥（KEK）、数据库口令和随机的管理员初始密码；
3. 首次执行 `{{< brand id >}} init`，之后每次启动自动执行 `{{< brand id >}} upgrade`；
4. 挂载内置的沙箱镜像，启动 API、后台任务和沙箱运行时；
5. 健康检查通过后，Caddy 对外提供访问。

默认访问 `http://localhost`。管理员账号是 `admin`，初始密码在首次启动日志里打印一次，同时保存在 `./data/secrets/platform_admin_password`：

```bash
cat ./data/secrets/platform_admin_password
```

首次登录后请立即修改管理员密码。

## 三个容器

| 服务 | 镜像 | 作用 |
|---|---|---|
| `caddy` | `caddy:2.11.9-alpine` | 唯一对外入口，发布 80 / 443，自动 HTTPS |
| `{{< brand id >}}` | `ghcr.io/zeokeel/zeokeel:{{< version >}}` | 平台本体，内置前端与沙箱镜像 `sandbox.img` |
| `db` | `postgres:19.0` | 平台和全部应用的数据 |

本体和数据库的端口不发布到宿主机。Release 只附 `docker-compose.yaml` 一个文件，镜像从 GHCR 和 Docker Hub 拉取；完全离线的环境需要自己把三个镜像同步到内网镜像仓库。

## 环境要求

| 项目 | 要求 |
|---|---|
| 操作系统 | Linux amd64（x86_64）；macOS / Windows Docker Desktop 不能运行沙箱 |
| Docker | Docker Engine ≥ 20.10、Docker Compose ≥ v2.23.1 |
| 端口 | 宿主机 80、443 可用 |
| 内核 | Linux ≥ 5.11（推荐 6.1 及以上）、cgroup v2、user namespace 可用 |
| loop | 宿主机 loop 模块可用（推荐先 `sudo modprobe loop`）；不可用时平台仍能启动，沙箱自动降级并打印原因 |
| 数据盘 | compose 所在目录放在本地 ext4 / xfs 上，不要放在 NFS 或 tmpfs |
| 资源 | 至少 4 核、4 GB 内存；按员工数选档位见下文 "推荐配置" |
| 网络 | 能访问 GHCR 与 Docker Hub，或内网的等效镜像仓库 |

`./data/users` 里每位员工一个工作区磁盘镜像（默认上限 2 GB），每个助理会话一个临时空间（默认上限 2 GB，会话结束即删除），都是稀疏文件，按实际写入占用。

## 版本要求

| 项目 | 最低 | 推荐 | 说明 |
|---|---|---|---|
| CPU 架构 | x86_64（amd64） | — | 镜像只发布 linux/amd64 |
| Linux 内核 | 5.11 | 6.1 及以上 | 沙箱在 user namespace 里挂 overlay 需要 5.11 起的 `userxattr`；loop 磁盘镜像用的 `LOOP_CONFIGURE` 需要 5.8；5.14 起有 `cgroup.kill`（更早的内核逐个结束进程）。CentOS 7、RHEL 8 等 5.11 以下的内核不能运行沙箱 |
| cgroup | v2（统一层级） | — | `stat -fc %T /sys/fs/cgroup` 输出 `cgroup2fs` |
| Docker Engine | 20.10 | 最新稳定版 | 20.10 起支持容器私有 cgroup namespace（compose 的 `cgroup: private`） |
| Docker Compose | v2.23.1 | 最新 v2 | compose 文件用内联 `configs.content` 提供初始化脚本与 Caddyfile，v2.23.1 起支持 |
| 发行版 | — | Ubuntu 22.04 / 24.04 LTS、Debian 12 / 13 | 满足上面内核与 cgroup 要求的其他发行版也可以。已实测：Ubuntu 24.04（内核 6.8）、Debian 13（内核 6.12），Docker 29 |
| 硬盘 | 本地 ext4 / xfs | SSD 或 NVMe | 不能放在 NFS、tmpfs 上 |

## 推荐配置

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

## 正式环境

只改 compose 里的 `x-site-url` 一行，例如 `https://erp.example.com`，然后 `docker compose up -d`。域名需要解析到本机，80 / 443 可达，Caddy 自动申请证书。内网可以改用 Caddy 的内部证书。

修改对外端口时，`x-site-url` 和 caddy 的 `ports` 要改成同一个端口，否则登录会提示“请求来源不允许”。

## 首次使用

1. 在“平台管理 → AI 模型”配置模型渠道和模型。支持 OpenAI 兼容接口和 Anthropic 接口；不配置模型也能使用模板和分步向导。
2. 在“平台管理 → 应用”中从模板新建应用，或在工作台描述需求让 AI 搭建。
3. 让外部 Agent 接入：在 MCP 客户端中添加远程服务器 `https://<host>/mcp/apps/<应用 key>`，按提示完成 OAuth 授权。

## 自检

```bash
docker compose exec {{< brand id >}} {{< brand id >}} runtime doctor     # 沙箱能力探测
docker compose exec {{< brand id >}} {{< brand id >}} runtime selftest   # 在真实沙箱里执行 python3 / node
```

## 升级、备份与重置

```bash
# 升级（先备份）：使用新 Release 的 compose 文件，并重新填入改过的 x-site-url 等值
docker compose pull && docker compose up -d

# 备份：停服后复制整个 ./data；KEK 必须离线另存
docker compose down && cp -a ./data /备份目录/

# 重置：删除全部数据
docker compose down && rm -rf ./data
```

升级时启动代码自动执行 `{{< brand id >}} upgrade`，并挂载新镜像里的沙箱镜像。同一大版本内允许回退到旧版本，跨大版本不支持直接回退。

完整步骤、配置项与排障见 {{< doc "docs/user/install.md" >}}安装与部署{{< /doc >}} 和 {{< doc "docs/user/restore.md" >}}备份与恢复演练{{< /doc >}}。
