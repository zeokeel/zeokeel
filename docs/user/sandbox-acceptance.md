# 助理电脑（沙箱）上线验收

本文是单 compose 部署下对"助理电脑"（用户隔离运行时）做真实环境验收的步骤（规格第 15.3.3、17.3、20.2 节）。沙箱在 `zeokeel` 本体容器内执行，默认启用，没有单独镜像、overlay 或功能开关；**验收不通过的环境/版本不应向试点员工宣称支持助理电脑**。

验收由**非作者验收人**（没有参与沙箱实现的人）执行，并在文末登记。验收必须包含真实沙箱命令执行，不能只看 `runtime doctor`。

## 1. 前置条件

| 项目 | 要求 |
|---|---|
| 宿主 | Linux amd64；cgroup v2（`stat -fc %T /sys/fs/cgroup` = `cgroup2fs`）；user namespace 可用；宿主 loop 模块可用（无 `/dev/loop-control` 时先 `sudo modprobe loop`；容器内节点由启动代码按 10:237 自行 `mknod`，compose 不映射设备节点）。宿主缺 loop 时平台可启动但沙箱降级，此时验收不通过 |
| 部署 | 按 [安装与部署](install.md) 用 Release 的 `docker-compose.yaml` 启动；`docker compose ps` 中 `db`、`zeokeel` healthy、`caddy` 运行 |
| 数据盘 | compose 同目录 `./data` 位于本地 ext4/xfs；不是 NFS/tmpfs |
| 权限 | 验收人可使用 Docker 与 compose；有平台管理员账号；有测试员工账号（不要用真实员工） |
| 模型（可选） | `runtime selftest` 不依赖模型或数据库；如还要验证助理对话，平台管理员需在 "平台管理 → AI 模型"（`/admin/ai`）配置可用模型 |
| 镜像 | 三个镜像版本与 compose 一致：`ghcr.io/zeokeel/zeokeel:v1.0.1`、`postgres:19.0`、`caddy:2.11.9-alpine` |

arm64、Windows/macOS Docker Desktop 及其他编排方式不在本次交付与验收范围内；宿主缺少 cgroup v2/userns/loop 时按失败记录。

## 2. 宿主与容器隔离检查

```bash
docker compose ps
docker compose ps -q zeokeel
```

确认：

- 只有 `caddy` 发布 `80/443`；`db` 与 `zeokeel` 没有发布宿主端口（`docker compose ps` 的 PORTS 列 / `ss -ltnp`）；
- 数据库只连 internal 网络，不出网、不暴露端口；
- 查看 `zeokeel` 容器配置（非 privileged、只读根、cgroup private、capability、loop 设备）：

```bash
ZID=$(docker compose ps -q zeokeel)
docker inspect --format 'privileged={{.HostConfig.Privileged}} readonlyRoot={{.HostConfig.ReadonlyRootfs}} cgroupns={{.HostConfig.CgroupnsMode}}' "$ZID"
docker inspect --format 'caps={{json .HostConfig.CapAdd}}' "$ZID"
docker inspect --format 'devices={{json .HostConfig.Devices}} deviceRules={{json .HostConfig.DeviceCgroupRules}}' "$ZID"
```

期望：`privileged=false`、`readonlyRoot=true`、`cgroupns=private`；caps 包含 `SYS_ADMIN`、`MKNOD`、`SETUID`、`SETGID`、`CHOWN`、`DAC_OVERRIDE`、`FOWNER`、`FSETID`、`KILL`、`NET_ADMIN`、`SYS_RESOURCE`；compose 不映射设备节点（`devices` 为空），但 device cgroup 规则含 `b 7:*` 与 `c 10:237`；**没有 privileged 或 docker socket**。compose 不挂载宿主机 cgroup。

确认容器内 loop-control 节点（启动代码按 10:237 自建）与 cgroup 委派、rootfs 挂载（启动代码已完成）：

```bash
docker compose exec zeokeel ls -l /dev/loop-control
docker compose exec zeokeel sh -c 'cat /proc/self/cgroup; cat /sys/fs/cgroup/zeokeel/cgroup.subtree_control'
docker compose exec zeokeel sh -c 'grep /run/zeokeel/sandbox /proc/mounts'
```

期望：

- `/proc/self/cgroup` 为 `0::/init`（容器内进程已迁入叶子 `init`，路径相对容器自己的 cgroup，看不到宿主路径）；`/sys/fs/cgroup/zeokeel/cgroup.subtree_control` 含 `cpu memory pids`；
- `/run/zeokeel/sandbox/<sha256>` 是只读 SquashFS 挂载（`ro`），sha256 与镜像内 `/app/sandbox.img` 对应；

## 3. 运行时自检

```bash
docker compose exec zeokeel zeokeel runtime doctor
docker compose exec zeokeel zeokeel runtime selftest
```

`runtime doctor` 只做能力探测，要求没有 `[ERROR]`；`runtime selftest` 会在真实沙箱中执行 `python3 --version && node --version`，要求输出两行（`Python 3.x`、`v26.x`）且退出码为 0。重点确认：

| 检查项 | 期望 |
|---|---|
| `linux` / `root` / `userns` | OK |
| `cgroup` | OK：cgroup v2 可委派，`cpu`/`memory`/`pids` 可用 |
| `rootfs` | OK：rootfs 目录存在（`/run/zeokeel/sandbox`） |
| `base-image` / `base-image-tools` | OK：sandbox.img 已挂载，包含 bash、python3、node、`zeokeel-call` |
| `users` / `users-traverse` | OK：`/var/lib/zeokeel/users` 可写、可穿越 |
| `staging-mounts` | OK |
| `capabilities` / `image` / `apparmor` | OK（容器 root、caps、unconfined 生效） |
| `disk` | OK（硬限制）或 WARN（软限制，原因明确；见下） |
| `egress` / `egress-proxy` / `egress-network` | OK（强制出网）；回退时会有明确 WARN/ERROR 与原因 |

如果 `cgroup`/`rootfs`/`base-image` 失败，先看 `docker compose logs zeokeel` 的启动告警；不要通过环境变量"打开/关闭"功能（本交付没有这些开关）。启动日志出现沙箱降级时，说明宿主不满足条件；该环境验收不通过。

**磁盘限制：** 容器镜像已带 e2fsprogs，compose 放行 loop 设备规则（`b 7:*`、`c 10:237`），启动代码在节点缺失时自建 `/dev/loop-control`；默认应使用每人磁盘镜像硬限制（`disk` OK）。若为 WARN（退回软限制），记录原因（例如宿主缺 loop 模块/设备权限或文件系统不支持）并作为已知限制；硬限制验收要求 OK。

## 4. 真实沙箱命令执行

**4.1 必做：完整执行链自检**

```bash
docker compose exec zeokeel zeokeel runtime selftest
```

期望退出码 0，stdout 两行：`Python 3.x` 与 `v26.x`。它真实经过 userns/overlay/cgroup/pivot_root，验证 sandbox.img、cgroup 委派和沙箱执行链；不依赖模型或数据库。

**4.2 推荐（可选，需配置模型）：更多预装工具与工作区验证（通过助理对话）**

1. 管理员在 `/admin/ai` 配置模型并确认可用。
2. 用测试员工账号打开个人助理，新建对话，让助理执行（按提示允许命令）：

   ```text
   请在助理电脑里执行：python3 --version && node --version && pwd && df -h /mnt/workspace
   ```

   期望返回 Python 3、Node v26.15、`/mnt/workspace`，且 `df` 显示个人工作区配额。

3. 预装工具验证（同一对话）：

   ```text
   请执行：python3 -c "import pandas, openpyxl, docx, pptx, matplotlib; print('office-ok')" && pandoc --version | head -1 && zeokeel-call --help | head -3
   ```

   期望 `office-ok`、pandoc 版本与 `zeokeel-call` 用法。

   OfficeCLI 验证（同一对话）：

   ```text
   请执行：officecli --version && officecli create /mnt/workspace/check.docx && officecli view /mnt/workspace/check.docx --json | head -5
   ```

   期望版本号与 `deploy/rootfs/sources.lock` 中的 OfficeCLI 版本一致，并能新建、读取文档。再让助理"用 Office 技能做一份三页的周报 PPT"，确认它加载了 `officecli/pptx` 技能，且生成的文件能在 "文件" 页下载打开。

   PDF 导出验证：让助理"把刚才的周报导出成 PDF"，期望它调用 `office2pdf`，生成的 PDF 中文字体正常、页数正确。

4. 工作区与重置：
   - 让助理写入 `/mnt/workspace/persist-check.txt`，新建对话/重置环境后检查文件仍在；
   - 确认 `pwd` 为 `/mnt/workspace`，`HOME` 位于工作区 `.home`（语言级安装跨会话保留）；
   - 重置环境后确认工作区文件不丢。

5. 资源与限制：
   - `nproc`、`free -m`、`df -h` 显示的是分配配额，不是整台宿主机资源；
   - 如 `disk` 为硬限制，`df -h /mnt/workspace` 显示上限，写满时应提示工作区已满；
   - 可选：确认 `cat /proc/self/cgroup` 在沙箱内可见、沙箱内 `/sys/fs/cgroup` 看不到可写的宿主 cgroup。

6. 出网与审计：
   - 让助理执行 `curl -sS -o /dev/null -w '%{http_code}\n' https://example.com`（或公司可达地址），确认走平台出网代理；
   - 管理员在 `/admin/runtime` 查看出网记录（或按规格查询 `platform.sandbox_egress`），确认记录主机与流量；不记录正文。

7. 逃逸负向抽查（在助理电脑里执行，期望全部失败/被拒绝）：

   - 访问宿主/元数据/平台数据库地址（例如 `169.254.169.254`、宿主网关非代理端口）；
   - `ls /proc/1/root`、读取宿主 `/etc/shadow` 或挂载点外的宿主路径；
   - `mount --bind / /mnt/x`、`unshare -Ur true`、写 `/proc/sys`；
   - 查看 `/sys/fs/cgroup` 或访问其它员工工作区；
   - 越权调用 `zeokeel-call`（不带任务 token 或超 allowedCaps）。

   任一项可读取宿主数据、写入宿主路径或绕过授权，验收即失败。

## 5. 重启、升级与备份演练

在完成第 2–4 节后，再确认生命周期：

1. **重启 `zeokeel`：**
   ```bash
   docker compose restart zeokeel
   docker compose ps
   docker compose exec zeokeel zeokeel runtime doctor
   ```
   再执行一次 `docker compose exec zeokeel zeokeel runtime selftest`；确认 cgroup 委派与 rootfs 挂载自动重建、工作区文件还在。

2. **升级演练：**
   ```bash
   docker compose pull
   docker compose up -d
   docker compose logs zeokeel | grep -E "upgrade|升级|rootfs|沙箱"
   ```
   确认自动执行 `upgrade`、挂载新 `sandbox.img`、启动后 `/readyz` 正常；再次执行 `runtime selftest`。升级前按 [备份与恢复演练](restore.md) 备份。

3. **备份恢复演练：** 按 [备份与恢复演练](restore.md) 停服拷贝 `./data`，在演练目录恢复后用 `doctor --after-restore` 与一次沙箱命令验证。

4. **重置（可选，演练机）：** `docker compose down && rm -rf ./data && docker compose up -d`，确认重新初始化后管理员随机密码、数据库与沙箱均正常。

## 6. 验收结论

只有以下全部满足才算通过：

- [ ] 宿主/容器隔离检查通过（非 privileged、只读根、cgroup private、只有 Caddy 暴露端口、capability 正确）；
- [ ] cgroup 委派（容器内 `/sys/fs/cgroup/zeokeel`）与 sandbox.img 只读挂载成功；
- [ ] `runtime doctor` 无 ERROR，cgroup/rootfs/base-image/base-image-tools/disk 等关键项通过；
- [ ] 真实沙箱命令成功：`runtime selftest` 输出 Python 3 / v26（必要条件）；如配置了模型，助理对话中的办公软件、OfficeCLI 读写与 Office 技能、PDF 导出、`zeokeel-call`、工作区配额验证通过；
- [ ] 工作区持久化、重置、重启、升级后数据与沙箱均正常；
- [ ] 出网代理记录可见；逃逸负向抽查全部失败/被拒绝；
- [ ] 已按 `restore.md` 完成一次备份/恢复演练。

| 项目 | 记录 |
|---|---|
| 验收日期 | |
| 验收人（非作者） | |
| 宿主 / 内核 / Docker / Compose 版本 | |
| 镜像 tag | `ghcr.io/zeokeel/zeokeel:v1.0.1`（实际填写） |
| 数据盘文件系统 | |
| `runtime doctor` 摘要（cgroup/disk/egress） | |
| 实际命令结果（selftest Python/Node、办公软件） | |
| 失败或已知限制 | |
| 结论 | PASS / FAIL |

未通过验收的环境不要向试点员工开放助理电脑；由于单 compose 交付不提供关闭沙箱的功能开关，沙箱不可用时由启动自检自动降级并在日志说明，验收失败时应记录为环境不支持，而不是宣称沙箱可用。`runtime selftest` 通过是必要条件，不能只凭 `runtime doctor` 判定沙箱可用。
