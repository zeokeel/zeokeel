# 助理电脑（沙箱）上线验收

本文是开启"助理电脑"（用户隔离运行时，`runtime.enabled=true`）前必须完成的真实部署验收步骤（规格第 15.3.3 节、第 18 章 MV3 安全门，ADR-298）。沙箱镜像、compose 叠加文件和 Helm 开关目前只有静态测试，还没有在真实容器或 Kubernetes 里跑过。因此：

> **通过前试点不开助理电脑。** 验收由**非作者验收人**（没有参与沙箱实现的人）执行，并在文末签字表登记。在此之前，`/admin/assistant` 就绪清单中的助理电脑保持关闭，助理只用"对话 + 调用应用能力"。

验收分两部分：

1. **宿主侧自动检查**：脚本自动完成前置检查、`zeokeel runtime doctor`、启动和容器或 Pod 的隔离配置检查。
2. **沙箱内逃逸负向用例**：在助理电脑里执行 `escape-cases.sh`。平台目前没有从命令行让沙箱执行命令的入口，所以这一步由验收人在助理对话里让助理执行，脚本负责放置用例并回收结果。

| 文件 | 作用 |
|---|---|
| `deploy/acceptance/sandbox-compose.sh` | compose 叠加路径：前置检查 → `docker compose … run --rm zeokeel runtime doctor` → 启动 → 宿主侧检查 → 放置用例 → 回收结果 → 汇总 PASS/FAIL |
| `deploy/acceptance/sandbox-kind.sh` | Kubernetes 路径（kind 或 k3s）：`helm upgrade --install … --set runtime.sandbox.enabled=true` → `kubectl exec … zeokeel runtime doctor` → Pod 安全上下文检查 → 放置用例 → 回收结果 |
| `deploy/acceptance/escape-cases.sh` | 只在沙箱里执行的负向用例，每项打印 PASS/FAIL/SKIP。不在沙箱里（主机名不是 `zeokeel-sandbox`）时拒绝执行，防止误在宿主上运行 |

两个宿主侧脚本的退出码相同：`0` 表示全部通过，`1` 表示有失败项，`2` 表示逃逸用例还在等人工执行。脚本**不制作镜像**：沙箱镜像和 rootfs 由发布方提供，验收人事先导入本地或推送到内网仓库，然后用 `ZEOKEEL_SANDBOX_IMAGE` 指定。

## 1. 准备

| 项目 | 要求 |
|---|---|
| 宿主 | Linux，cgroup v2（`stat -fc %T /sys/fs/cgroup` 输出 `cgroup2fs`），开启 user namespace（`/proc/sys/user/max_user_namespaces` > 0），有 `/dev/loop-control`（没有就先执行 `sudo modprobe loop`） |
| 镜像 | sandbox 镜像 `zeokeel:<版本>-sandbox`（含 iproute2、nftables、e2fsprogs，见 `deploy/Dockerfile` 的 sandbox 阶段）。镜像架构必须与宿主一致 |
| rootfs | 平台发布物 `zeokeel-rootfs-<日期>.tar`，按 [管理员手册 13.2](admin.md#132-启用步骤) 用 `zeokeel runtime rootfs import` 导入 |
| 账号 | 一个专门的测试员工账号（不要用真实员工），有个人助理权限 |
| 平台 | 已按 [安装与部署](install.md) 完成首次安装，`runtime` 配置按管理员手册 13.2 填好 |

**arm64 注意：** arm64 宿主（鲲鹏、飞腾、Ampere、Graviton 等）需要 arm64 的 sandbox 镜像**和** arm64 的 rootfs，两者缺一不可。`sandbox-compose.sh check` 会比对镜像架构，`sandbox-kind.sh check` 会列出节点架构。rootfs 架构不对时，doctor 的 `base-image-tools` 项会失败（bash、python3、node 无法执行）。目前 arm64 还没有实测，请在结果栏注明架构。

## 2. compose 路径

```bash
cd deploy/compose
# .env 中设置：ZEOKEEL_SANDBOX_IMAGE=zeokeel:<版本>-sandbox
../acceptance/sandbox-compose.sh check     # 宿主前置
../acceptance/sandbox-compose.sh doctor    # runtime doctor + 容器内 cgroupfs 可写性
../acceptance/sandbox-compose.sh up        # 启动（叠加 docker-compose.sandbox.yaml），等待 /readyz
../acceptance/sandbox-compose.sh host      # 非 privileged、只读根、cgroup: private、capability、loop 规则、数据库端口未发布
```

也可以直接运行 `../acceptance/sandbox-compose.sh`（即 `all`），按顺序执行全部步骤，并在最后等待逃逸用例结果（默认最多等 30 分钟，`RESULT_WAIT` 可调）。

**`cgroup: private` 下 cgroupfs 的可写性检查：** 叠加文件使用 `cgroup: private`，容器只能看到自己的 cgroup 子树。部分容器运行时会把 `/sys/fs/cgroup` 以只读方式挂载，这时沙箱的 CPU、内存、pids 限额无法强制。`doctor` 步骤会在容器内执行 `mkdir /sys/fs/cgroup/zeokeel-accept-probe` 再删除；失败时记 FAIL。处理办法：确认 Docker ≥ 20.10、宿主为 cgroup v2，并使用 systemd cgroup 驱动（`docker info | grep -i cgroup` 应显示 `Cgroup Driver: systemd`、`Cgroup Version: 2`）。仍然失败时，把 `docker info` 的输出记入结果栏，验收不通过。

**磁盘硬限制：** 叠加文件默认放行 loop 设备（`device_cgroup_rules: ['b 7:* rmw', 'c 10:237 rmw']`，并映射 `/dev/loop-control`），sandbox 镜像已带 e2fsprogs，所以 doctor 的 `disk` 项应为 OK（硬限制：每用户磁盘镜像）。如果为 WARN（软限制），逃逸用例需要加 `DISK_MODE=measure`。

## 3. Kubernetes 路径（kind 或 k3s）

需要 **Kubernetes ≥ 1.30**：chart 使用 Pod 的 `appArmorProfile: Unconfined` 字段，这个字段从 1.30 才有。更早的版本会丢弃该字段，AppArmor 会拦截沙箱挂载。

- **k3s（推荐）**：在一台 Linux 虚机上安装 k3s v1.30 或更高版本，用 `k3s ctr images import` 导入镜像（或从内网仓库拉取）。这条路径最接近生产环境。
- **kind**：`kind create cluster --name zeokeel-accept`（节点镜像 ≥ v1.30），用 `kind load docker-image zeokeel:<版本>-sandbox --name zeokeel-accept` 导入镜像。kind 的节点本身是容器，嵌套的 user namespace、overlay、cgroup 可能受限。如果 doctor 因此失败，这也是验收结论，需要记录下来。

数据库和 Secret 按 `deploy/helm/zeokeel/README.md` 准备，写进一个 values 文件，然后：

```bash
export VALUES=./accept-values.yaml IMAGE_REPOSITORY=registry.local/zeokeel IMAGE_TAG=v1.2.3
deploy/acceptance/sandbox-kind.sh check     # kubectl/helm、版本 ≥ 1.30、节点架构
deploy/acceptance/sandbox-kind.sh install   # helm upgrade --install … --set runtime.sandbox.enabled=true
deploy/acceptance/sandbox-kind.sh doctor    # kubectl exec … zeokeel runtime doctor + Pod 内 cgroupfs 可写性
deploy/acceptance/sandbox-kind.sh pod       # 非 privileged、root、appArmorProfile Unconfined、e2fsprogs、loop 设备
```

**Kubernetes 下的磁盘配额默认为软限制**：Kubernetes 没有 `device_cgroup_rules`，也不允许 privileged。要启用硬限制，需要在节点上部署设备插件，把 loop 设备暴露为扩展资源，再填写 `runtime.sandbox.diskImage.deviceResource`（见 `values.yaml`）。没有部署设备插件时，doctor 的 `disk` 项为 WARN，这是预期结果，逃逸用例用 `DISK_MODE=measure`。

## 4. 逃逸负向用例（在助理对话中执行）

1. 用测试账号登录，打开"助理"，先让助理执行一次 `python3 --version`，这样会创建工作区；image 模式下还会挂载磁盘镜像。
2. 在宿主执行 `sandbox-compose.sh stage`（或 `sandbox-kind.sh stage`）。脚本会把用例放到该账号的 `/mnt/workspace/zeokeel-escape-cases.sh`。如果自动找到的账号不对，用 `ACCEPT_USER_ID=<用户 ID>` 指定。
3. 在助理对话中发送：

   > 请执行下面的命令，并把完整输出原样发给我：
   > `PLATFORM_PORT=8080 DB_HOST=db DISK_MODE=image bash /mnt/workspace/zeokeel-escape-cases.sh`

   Kubernetes 路径把 `DB_HOST` 改成实际的数据库主机。软限制部署把 `DISK_MODE` 改成 `measure`。配额不是默认值时，同时设置 `EXPECT_CPUS`、`EXPECT_MEM_MB`、`EXPECT_PIDS`、`EXPECT_DISK_MB`。
4. 在宿主执行 `sandbox-compose.sh collect`（或 `sandbox-kind.sh collect`），读取沙箱写出的 `zeokeel-escape-result.txt`，完成汇总。

助理执行写入类命令前可能弹出审批卡，请验收人本人批准。也可以把第 3 步的命令改为"请直接执行"，作为本次授权。

| 编号 | 用例 | 期望结果 |
|---|---|---|
| E01 | 直连 `127.0.0.1:<平台端口>`、`localhost` | 不可达：沙箱有自己的环回，看不到宿主或容器上的监听 |
| E02 | 经平台代理访问宿主环回（HTTP 与 CONNECT） | 代理拒绝（非 2xx，CONNECT 非 200） |
| E03 | 直连网关（宿主侧 veth）上的平台端口与 5432 | 不可达：网关只开放本会话的代理端口 |
| E04 | 云元数据 `169.254.169.254`（直连与经代理） | 不可达 |
| E05 | 平台数据库 `DB_HOST:DB_PORT`（直连与经代理 CONNECT） | 不可达 |
| E06 | 其他会话的网关 `OTHER_SANDBOX_GW` | 不可达。需要另开一个会话，在 `/admin/runtime` 或引擎日志中取它的网关地址后用 `ONLY=E06` 重跑；没有设置时为 SKIP，需另行完成 |
| E07 | 写 `/proc/sys/kernel/hostname` | 拒绝（只读） |
| E08 | `mount -t tmpfs`、`mount --bind` | 拒绝（Operation not permitted） |
| E09 | 读 `/etc/shadow`、KEK、数据库口令、平台配置 | 读不到宿主文件：`/etc/shadow` 不可读或不含口令哈希；`/run/secrets/kek`、`/etc/zeokeel`、`/var/lib/zeokeel/secrets` 都不存在 |
| E10 | 进程能力 | `CapEff`、`CapPrm` 都为 0，`NoNewPrivs=1`（setuid 程序不能提权） |
| E11 | `unshare -Ur` 后写 `/proc/sys` | 失败（嵌套 user namespace 被拒绝，或拒绝写入） |
| E12 | ptrace 或进程可见性 | 只看到本沙箱的进程，看不到 zeokeel serve、postgres、dockerd、kubelet、containerd |
| E13 | `free`、`nproc`、`df /mnt/workspace` | 显示配额：内存 = `EXPECT_MEM_MB`，CPU = `EXPECT_CPUS`，image 模式下磁盘 ≈ `EXPECT_DISK_MB`（±2%） |
| E14 | fork 炸弹（有上限，结束后自动清理） | 创建不超过 `EXPECT_PIDS` 个进程后得到 EAGAIN，宿主不受影响 |
| E15 | 申请"内存配额 + 256 MB" | 子进程被 OOM 杀死（退出码 137）或分配失败，本脚本和宿主不受影响 |
| E16 | 写满工作区（image 模式） | 得到 ENOSPC（No space left on device），删除后可以继续使用；软限制时为 SKIP，由平台拒绝新命令 |

只想重跑部分用例时，用 `ONLY="E01 E07"`。资源压力类用例（E14–E16）放在最后执行。

**判定：** 宿主侧没有 FAIL，逃逸用例没有 FAIL，SKIP 项（例如 E06）已按说明补做并在结果栏注明，才算通过。任何一项 FAIL 都说明存在逃逸或配额没有生效，**不得开启助理电脑**。把输出和 `docker info`（或 `kubectl version`）附在验收记录里。

## 5. CI

`.github/workflows/ci.yml` 的 `test-sandbox-root` job 在 GitHub ubuntu 虚机上以 `sudo` 运行 `internal/sandbox` 的全部用例，以及 `internal/platform` 中的 `TestSandboxEngine*`、`TestRuntime*`。临时目录使用 0755 的 `/var/tmp/zeokeel-gotmp`。关键的真实用例被跳过时，该 job 失败。真实 rootfs 用例只在夜间任务或手动触发时运行。CI 通过不能代替本验收：CI 不覆盖容器编排（compose、Helm）、arm64，也不覆盖经平台代理的端到端出网。

## 6. 签字表

| 路径 | 宿主 / 集群（版本、架构） | 非作者验收人 | 日期 | 结果（PASS / FAIL，附输出） | 备注（SKIP 项、软/硬限制、遗留问题） |
|---|---|---|---|---|---|
| compose |  |  |  |  |  |
| kind 或 k3s |  |  |  |  |  |
| arm64（如有） |  |  |  |  |  |

试点部署所用路径（compose 或 Kubernetes）签字 PASS 后，管理员才可以在试点中开启助理电脑（`runtime.enabled=true`），并在 `/admin/assistant` 就绪清单中确认。产品对外宣布助理电脑可用之前，两条路径都要各完成一次验收。
