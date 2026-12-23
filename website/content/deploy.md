---
title: 部署
description: 一个 docker-compose.yaml，三个容器：caddy、本体、postgres:19.0。环境要求、首次启动、域名、升级、备份与自检。
lead: 唯一的部署方式：从 GitHub Releases 下载 docker-compose.yaml，执行 docker compose up -d。
toc: true
---

## 快速开始

```bash
mkdir {{< brand id >}} && cd {{< brand id >}}
curl -fsSLO https://github.com/zeokeel/zeokeel/releases/download/{{< version >}}/docker-compose.yaml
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
| Docker | Docker Engine + Docker Compose v2 |
| 端口 | 宿主机 80、443 可用 |
| 内核 | cgroup v2、user namespace 可用 |
| loop | 宿主机 loop 模块可用（推荐先 `sudo modprobe loop`）；不可用时平台仍能启动，沙箱自动降级并打印原因 |
| 数据盘 | compose 所在目录放在本地 ext4 / xfs 上，不要放在 NFS 或 tmpfs |
| 资源 | 至少 4 核、4 GB 内存，建议 8 GB 以上；每个正在执行命令的助理电脑默认最多用 1 核、1 GB 内存，按同时使用的人数增加；Docker 所在磁盘至少留 20 GB |
| 网络 | 能访问 GHCR 与 Docker Hub，或内网的等效镜像仓库 |

`./data/users` 里每位员工一个工作区磁盘镜像（默认上限 2 GB），每个助理会话一个临时空间（默认上限 2 GB，会话结束即删除），都是稀疏文件，按实际写入占用。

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
