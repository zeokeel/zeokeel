# internal/sandbox —— 用户隔离运行时（沙箱）核心

规格依据：`docs/spec/20-agent-platform.md` 20.2、20.3.11/20.3.12、16.7/16.8、20.11；`docs/spec/02-tech-baseline.md`（`x/sys` 登记）。
本包位于第 5 层（设施层），仅 import 标准库、`golang.org/x/sys/unix`、`internal/run`、`internal/contract`；**不访问数据库**，不 import 同层 `internal/outbound`（archcheck 同层禁止；拨号/落库均由调用方注入）。

## 1. 运行模型

每次 `Manager.Exec` 是一个**一次性隔离实例**：

1. 父进程（root）：
   - 校验配置/请求/Session；按 20.2.2 布局准备目录与属主（`Prepare` 逻辑内联）：`users/<user>/workspace` 用户级持久、`users/<user>/sessions/<runtime>/upper` 会话级；
   - 在 upper 中**预建与 lower 同名的目录骨架**（属主 `host_uid`，补 `0700` 写位），使沙箱 root 可在 `/etc`、`/root`、`/usr/local` 等原有目录内创建新文件；
   - 建执行级 cgroup（`cpu.max` / `memory.max` / `pids.max` / 可选 `io.max`），先建目录与限额；
   - 在父进程 mntns 中为本次执行暂存一份 `proc`、`sysfs` 挂载点（见 §4）；
   - `exec.Cmd` 重新执行自身（`UsersDir/.init/zeokeel-init`），`Cloneflags = NEWUSER|NEWNS|NEWPID|NEWUTS|NEWIPC|NEWNET`，`UidMappings 0→host_uid`、`GidMappings 0→host_gid`、`Credential{Uid:0,Gid:0}`、`Setpgid`、`GidMappingsEnableSetgroups=true`（清空继承的附加组）；
   - `Start` 后立刻把 init pid 写入 cgroup 的 `cgroup.procs`，再通过 fd 3 放行；同时卸载父进程的暂存挂载（clone 已完成，子进程 mntns 已有副本）。
2. init 子进程（即新 pidns 的 PID 1，userns 内 uid 0 = 宿主 `host_uid`，拥有 userns 内完整能力）：
   - 校验 `/proc/self/{uid,gid}_map` 恰为 `0 <host_uid/host_gid> 1`；启用 `lo`；设置 UTS 主机名；
   - `make-rprivate /` 后 `make-rslave /`（顺序要点：先阻断传播、再保证宿主后续挂载可见）；
   - overlay：`lower=rootfs/<sha>`（只读 SquashFS + zstd 单层镜像的 loop 挂载，ADR-558）、`upper=sessions/<runtime>/upper`（会话级可写）、`workdir=sessions/<runtime>/exec-<id>/work`（执行级），`nosuid,nodev`，必要时回退 `userxattr`；
   - 新根内挂载：`/proc`（新 pidns；`/proc/sys` bind+remount 为 `ro,nosuid,nodev,noexec`，失败则退化为只读 `/proc`）、`/sys`（`ro,nosuid,nodev,noexec`；`/sys/fs/cgroup` 随 `sysfs` 只读且未挂 cgroup2，不暴露 cgroup 控制文件）、`/dev`（tmpfs + 绑定 `/dev/null`,`zero`,`full`,`random`,`urandom` + 标准符号链接 + `/dev/shm` tmpfs + 可选 `devpts`）、`/tmp`（tmpfs，可执行、`nosuid,nodev`，大小按内存限额收敛）、`/run`（tmpfs `noexec` + `/run/zeokeel`）、`/mnt/workspace`（bind workspace，重挂 `nosuid,nodev`，保持可写可执行）；
   - `pivot_root(newroot, newroot/.old)` → `chdir("/")` → `umount2("/.old", MNT_DETACH)` → `rmdir("/.old")`（所有新根挂载完成之后才卸载旧根）；
   - `chdir(WorkDir)`；`PR_SET_NO_NEW_PRIVS` → `capset` 全空 → `setresgid(0)`/`setresuid(0)`（映射后的 0）→ `capget`/`PR_GET_NO_NEW_PRIVS`/身份校验；
   - 解析命令（绝对路径或按沙箱内 `PATH` 查裸命令名）；仅关闭继承的额外 fd（fd 3；fd 4 设 CLOEXEC），不手工关闭 Go runtime 自身的 epoll 等 CLOEXEC fd（否则与 sysmon/netpoll 竞争触发 `fatal error: netpoll failed`）；写 `OK` 状态后 `execve` 用户命令（`CLOEXEC` 使状态 fd 在 exec 成功时自动关闭）。
3. 父进程：读状态管道（`OK`/`WARN`/`ERR`/`UNSUPPORTED`）→ 启动执行计时 → 等 `cmd.Wait`；超时（`TimeoutError`，仅覆盖命令执行阶段；init 阶段另有 30s `SetupTimeout`）或 ctx 取消时：`cgroup.kill` → `kill(-pgid, SIGKILL)` → `kill(pid, SIGKILL)`（PID 1 退出时内核再杀整个 pidns）→ 回收 → 再次兜底杀进程组/cgroup。
4. 清理：读状态 goroutine 结束后关闭管道；卸载/删除暂存挂载；`cgroup.Kill` + `rmdir`（cgroup2 重试）；删除执行级 `exec-<id>` 目录（overlay 挂载点/workdir）；upper 保留。清理失败记入 `ExecResult.Warnings`。

`DestroySession` 删除 `users/<user>/sessions/<runtime>` 整目录（upper 随之删除，workspace 保留；幂等）。
`DestroyWorkspace` 删除用户级 workspace（gc 用；调用方保证无活跃会话）。

## 2. 能力矩阵

| 能力 | 状态 | 说明 |
|---|---|---|
| userns uid/gid 映射（容器内 0 → host_uid/host_gid，单 id 映射并运行时校验） | ✅ 已实现 | 实测宿主侧文件属主 = host_uid；容器内 uid=0 |
| CLONE_NEWUSER/NEWNS/NEWPID/NEWUTS/NEWIPC/NEWNET | ✅ 已实现 | 子进程为新 pidns 的 PID 1（`NSpid=1`）；UTS 主机名 `zeokeel-sandbox`；lo up |
| overlay lower(只读)+upper(可写)、跨执行/session 持久 | ✅ 已实现 | 新文件/目录写 upper；upper 内文件后续执行可改写；upper 跨执行保留；会话销毁删 upper |
| workspace 用户级持久 + host_uid 属主切换 | ✅ 已实现 | 顶层属主不匹配时递归 `Lchown`（不跟随符号链接）；`users/<user>`、`sessions` 为 root 0711；另有元数据骨架目录属主 host_uid |
| pivot_root + 卸载旧根 + 清空 fd + NoNewPrivs + 清空 capabilities | ✅ 已实现 | 实测 `CapEff/CapPrm/CapInh=0`、`NoNewPrivs=1`、附加组为空、`/proc/1/root` 指向沙箱根、exec 后仅 0/1/2（读取 `/proc/self/fd` 临时占用 ≤3） |
| 伪文件系统收紧 | ✅ 已实现 | `/proc/sys` 只读、`/proc/sys` 写被拒；`/sys` 只读；`/sys/fs/cgroup` 随 sysfs 只读（无 cgroup 控制文件）；二次 mount/overlay 被拒（无 CAP_SYS_ADMIN） |
| 输出采集（head 8KB / tail 8KB / 字节计数 / 可选完整输出落盘） | ✅ 已实现 | 与 20.3.12 `stdout_head/stdout_tail/...` 对齐；`OutputDir` 写 `stdout`/`stderr`（0600，失败降级记 Warnings） |
| 超时/取消 + 杀整个进程组 + 无遗留进程/挂载 | ✅ 已实现 | 超时 `TimeoutError`（`errors.Is(err, ErrTimeout)`）、取消 `ErrCanceled`；`tree` 派生子进程被全部回收；`/proc` token 扫描为 0；父 mountinfo 无暂存挂载残留 |
| cgroup v2 限额文件（cpu.max/memory.max/pids.max/可选 io.max）与清理 | ✅ 已实现（fake-fs 单测） | `cgroup_test.go` 校验文件内容、`AddPID`、`Kill`（cgroup.kill 回退 procs）、`Remove`；控制器启用 `ensureCgroupControllers` |
| 真实 cgroup 限额强制（pids.max 等） | ⚠️ 已实现代码但本环境 Skip | 本容器 `/sys/fs/cgroup` 只读且未委派（`mkdir` 失败；嵌套 cgroupns 子 cgroup 为 `domain invalid` 无法迁入），`TestIntegrationCgroupPidsLimit` 能力探测后 Skip；具备可写 cgroup 委派的环境会自动运行 |
| 环境自检 `Probe`（doctor 数据源） | ✅ 已实现 | 检查 linux/root/userns/cgroup/rootfs/users/staging-mounts；`Supported` 与 `Failed()` 供显式禁用（20.2.5） |
| uid 池（内存分配/预留/释放/并发安全/校验纯函数） | ✅ 已实现 | 生产中 uid 归员工固定（平台表 `runtime_uid`，ADR-315；同员工多个运行时共用，工作区属主不再切换）；本包接受已分配 host_uid/gid 或使用 `UIDPool` |
| 出网代理：CONNECT 隧道 + HTTP 代理、按 (task,host,port) 聚合字节/请求数、周期/强制 flush、失败重试不丢记录 | ✅ 已实现（可运行的 HTTP 代理） | 不设白名单、不解密 TLS、不记录路径/body；`Flush` 失败合并回缓冲；`FlushNow` 用于任务终态强制 flush |
| 强制出网网络接入（默认 Exec，task-20）：veth 对、/30、默认路由、nftables REDIRECT/input drop/forward drop、每会话宿主端口对、`SO_ORIGINAL_DST`、透明 TCP 代理、guest netlink 配置 | ✅ 已接入默认 `ExecRuntime`（`runtime.egress.network=auto` 默认；失败回退+告警） | `netplan.go`：`NetworkAllocator`/`NetPlan`/`ListenFreebind`/`NetworkProbe`/`SetupHostNetwork`/`TeardownHostNetwork`/`OriginalDst`；`netlink_linux.go`：init 内纯 Go netlink 配 guest 地址/默认路由；`egress.go`：`ServeTask`（显式 HTTP 代理）+ `ServeTaskTransparent`；`runtime.go`：父进程在放行 init 前接线（同步字节 `N`/`F`）、执行结束 teardown；平台 `RuntimeNetwork`/`SandboxEngine.EnsureRuntimeNetwork/ReleaseRuntimeNetwork` 每会话分配 `/30`+双端口（`IP_FREEBIND` 绑定网关地址，veth 随每次 Exec 建立/销毁）、`ExecRuntime` 注入 `HTTP_PROXY=http://<网关>:<ProxyPort>`。**无 CAP_NET_ADMIN/缺 ip/nft/接线失败 → 自动回退环回代理模式并在执行结果+审计写告警（不声称强制）**。真实集成：`TestIntegrationNetVethNftRedirect`（unshare -n guest netns）、`TestIntegrationNetworkExecFallback`、平台 `TestRuntimeRealSandboxNetworkRedirect`（guest 非 HTTP TCP 绕过 HTTP_PROXY 仍被 REDIRECT 并计数 + 显式 HTTP 代理 + stop 释放/flush）、`TestSandboxEngineNetworkLifecycle`（本机 PASS；无前置/工具时 Skip） |
| 出网 `HTTP_PROXY/HTTPS_PROXY/NO_PROXY` 注入 | ✅ 已实现（B 项；网络可用时指向每会话网关，否则全局 `proxy_url`） | `platform.ExecRuntime`：网络接入成功 → `HTTP(S)_PROXY=http://<网关>:<ProxyPort>`（优先于全局配置）；回退/未启用 → 全局 `runtime.egress.proxy_url`（env `ZEOKEEL_RUNTIME_EGRESS_PROXY_URL` 兜底）；均不覆盖调用方显式同名变量；`NO_PROXY` 默认 `127.0.0.1,localhost,::1`；非法地址启动失败/doctor 报错；回退告警写入执行结果与审计 `args.warnings` |
| zeokeel-call 桥：unix socket 服务端、SO_PEERCRED uid + token（常量时间）+ 终态 + allowedCaps 校验、错误协议、token 文件助手 | ✅ 已实现 | 单行 JSON 协议；socket 目录 0711、socket `host_uid:host_uid` 0600；`WriteTokenFile`（宿主）与 `WriteTokenFileInUserNS`（init userns 内写 token，属主自动=host_uid）；`TestBridgeEndToEnd` 实测 |
| 桥注入沙箱：`ExecRequest.Bridge` → init pivot 后 bind `/run/zeokeel/<task>.sock` + 写 `/run/zeokeel/token` + `bridge.sock` 链接 | ✅ 已实现 | `BridgeMount{TaskID,SocketHostPath,Token}`；pivot 前暂存宿主 socket 挂载、pivot 后 bind 到最终路径并卸载暂存点，随后写 token/建链接（均在清 fd/降权前）；不注入桥时 `/run/zeokeel` 为空；对端无残留挂载；`TestIntegrationBridgeInjectionEndToEnd` 实测（含 ls/stat/read/token 权限与属主、无残留、socket 销毁后拒绝运行） |
| `zeokeel-call` 客户端（rootfs `/usr/local/bin/zeokeel-call`） | ✅ 已实现（独立 Go 静态二进制） | `internal/sandbox/zeokeel-call`：`<capability> [json]`；默认 `/run/zeokeel/token` + `/run/zeokeel/bridge.sock`（可 `ZEOKEEL_BRIDGE_DIR/SOCKET/TOKEN_FILE` 覆盖）；失败业务化 stderr + 退出码 2/3/4/5/6/7/1；无第三方依赖；客户端单测 + 真实沙箱内调用（成功/越权/错误 token/host_uid 不匹配/未注入桥）；rootfs 放置约定见 `deploy/rootfs/README.md` 与 `deploy/rootfs/build-call-client.sh` |
| 平台/CLI 接线：runtime bridge 生命周期、Handler→registry、HTTP_PROXY 注入 | ✅ 已实现 | `platform.RuntimeBridge`/`LoadBridgeTask`/`ReapRuntimeBridges`/`ExecRuntime` 注入；`cmd/zeokeel/runtime_bridge.go` 适配 `sandbox.Bridge`+`lateInvoker{w.registry}`（任务卡 `ChannelAgent` Principal：`agent:<task_id>`/`AllowedCaps`/`AgentOrigin`；Handler 二次校验非终态+allowedCaps）；每次执行结束 `ReleaseTask`，终态/stop/reset/expire 与 20s Reaper 兜底；`setupRuntime` 组装并注入 |
| 审计（`platform.audit`、`sandbox_exec_result`） | ❌ 不在本包（平台层） | 本包返回 `ExecResult` 与 `EgressRecord`，由平台落库/审计 |
| 真实 rootfs 发布物导入（`ImportRootfs`/`ListRootfs`/`InspectRootfs`，ADR-225） | ✅ 已实现 | `rootfs_import.go`：sha256 → `os.Root` 安全解压（拒绝穿越/符号链接写出、跳过设备）→ 权限归一 → `.imports/<sha>.json` → 原子改名；CLI `zeokeel runtime rootfs import/list`，doctor `base-image-tools`；构建见 `deploy/rootfs/build-rootfs.sh`（无 docker） |

## 3. 配置与路径

`RuntimeConfig`（`config.go`）：

| 字段 | 默认 | 对应规格/说明 |
|---|---|---|
| `Enabled` | false | `runtime.enabled`（20.2.5；false 时 `Exec` 返回 `UnsupportedError`，应显式提示） |
| `RootfsDir` | `/var/lib/zeokeel/rootfs` | 只读基础镜像目录；其下 `rootfs/<base_image_sha256>` |
| `UsersDir` | `/var/lib/zeokeel/users` | `users/<user>/workspace`、`users/<user>/sessions/<runtime>/upper`、`users/.staging`、`users/.init` |
| `UIDRange` | `100000-165535` | `runtime.uid_range`；`ParseUIDBounds` 校验（禁止 0；上限 4294967294） |
| `CgroupRoot` | `/sys/fs/cgroup/zeokeel` | 执行级 cgroup 父目录（严格模式）；`DisableCgroup=true` 显式降级（仅测试/无委派环境） |
| `DisableCgroup` | false | **仅测试/降级**；生产不应开启；实际无 cgroup 委派时 `Exec` 返回 `ErrUnsupported`（doctor 应显式禁用） |
| `StagingDir` | `<UsersDir>/.staging` | 父进程暂存 proc/sysfs 挂载点；必须在 UsersDir 下且不在 RootfsDir 内 |
| `Egress` | `proxy` / `60s` / `180` 天 / 空 / 空 / `auto` | `runtime.egress.mode/flush_interval/retention_days`（保留天数由平台分区维护执行）；`proxy_url`/`no_proxy` 为全局 HTTP(S)_PROXY 注入/回退地址（task-19；空=回退模式下不注入；仅 http/https、无凭据/路径，配置优先、env 兜底）；`network`=auto/off（task-20；auto 默认接入 veth/nft 强制重定向，失败回退环回+告警；off 显式关闭网络重定向，仅 HTTP(S)_PROXY 注入） |
| `Limits` | CPU 1000m、内存 1024MB、pids 256、磁盘 2048MB | 请求中零值字段回填配置默认；`IODevice`+`IOMaxBytesPerSec` 同时给出才写 `io.max`；磁盘容量：`DiskMode=image` 时由每用户 ext4 镜像强制（`diskimage.go`，ADR-269），`measure`/空串时由平台测量（ADR-188） |

接线建议（`cmd/zeokeel`，不影响本包）：

1. 配置：`config.Runtime` 增加 `Enabled`、`UIDRange`、`Egress{Mode, FlushInterval, RetentionDays}`（与 15.1 一致）；映射到 `sandbox.RuntimeConfig`，`RootfsDir/UsersDir` 默认值；`DisableCgroup` 仅测试/显式降级。
2. 构造：`m, err := sandbox.New(cfg)`；`Probe` 用于 `zeokeel runtime doctor` 与 `/admin/runtime` 显式禁用提示；`Probe` 会做临时 staging mount 探测与 cgroup mkdir 探测（均清理），如 doctor 必须严格只读可仅保留 userns/rootfs/users 检查或加 `--probe`。
3. 执行：平台层从 `platform.user_runtime` 行构造 `sandbox.ExecRequest{Session{UserID, RuntimeID, BaseImage, HostUID, HostGID, Limits}, Command, Env, WorkDir, Timeout, OutputDir}`；`ExecResult.ExitCode/TimedOut/Canceled/StartedAt/EndedAt/StdoutHead/StdoutTail/StderrHead/StderrTail/StdoutBytes/StderrBytes/StdoutFile/StderrFile/Warnings` 映射到 `platform.sandbox_exec_result`；每次 exec 写 `platform.audit`（`platform.runtime.exec`）。`Timeout` 仅覆盖命令执行阶段；`TimeoutError`/`ErrCanceled`/`ErrUnsupported`/`SetupError` 可用 `errors.Is/As` 区分。
4. uid 池：`sandbox.NewUIDPool(bounds)` 可选；`Reserve` DB 活跃行、`Allocate`、`Release`；host_uid/gid 必须落在 `runtime.uid_range`；DB 部分唯一索引保证跨实例独占。
5. 生命周期：会话创建/重置调 `Prepare`（通常 `Exec` 自动完成）；会话销毁（TTL/重置/删除）调 `DestroySession`（删 `sessions/<runtime>`，保留 workspace）；`DestroyWorkspace` 供 gc。`Exec` 按 `(user,runtime)` 串行化（overlay upper 独占 + workspace 属主切换），不同 runtime 可并发；**同一用户多会话并写同一 workspace 会互相改属主**（见 §6）。
6. 出网（默认接入，task-20）：`SandboxEngine` 含 `EgressProxy`（`Flush` → `Service.EgressFlush` 写 `platform.sandbox_egress`；`Run` 周期 flush；每任务环回 `ServeTask` 用于 `StartTaskEgress` 显式路径）+ 会话级 `RuntimeNetwork`：
   - `NetworkAvailable()`：`runtime.egress.network=off` → 不可用；否则 `sandbox.NetworkProbe()`（root、CAP_NET_ADMIN、`ip`、`nft`；`nsenter`/`unshare` 仅测试/诊断可选）。
   - `EnsureRuntimeNetwork(runtimeID, taskLabel)`：`NetworkAllocator` 分配 `/30`+`ProxyPort`/`TransparentPort`（默认 10.200.0.0/16、20000-29999、容量 5000）；以 `ListenFreebind`（`IP_FREEBIND`+`SO_REUSEADDR`）在网关地址上绑定双监听并启动 `ServeTask`（显式 HTTP 代理）与 `ServeTaskTransparent`（透明重定向，`SO_ORIGINAL_DST`）；taskLabel=TaskID（无 TaskID 用运行时 ID 占位，聚合因任务不存在被忽略）；任务切换保留规划/端口、以新标签重启监听；幂等。
   - `ExecRuntime`：网络可用时取 `RuntimeNetworkEndpoint` → `ExecRequest.Network=NetPlan`、`HTTP(S)_PROXY=http://<网关>:<ProxyPort>`（优先于全局 `proxy_url`）；调用方显式 Env 仍优先。
   - `Manager.Exec`：父进程在 cgroup 迁入后、写 fd3 放行字节前调用 `SetupHostNetwork`（veth→宿主 `/30`→移 guest 对端入沙箱 netns→`nft -f -`）；成功写 `N`；失败/无权限写 `F` 并回退（`ExecResult.Warnings` 告警，不阻断命令）；成功后写 `N`，init 用 `netlink` 配置 guest 地址/默认路由；执行结束 `TeardownHostNetwork`（忽略已不存在错误）幂等清理。
   - 释放：`stopRuntimeTaskResourcesTx`（stop/reset/expire）→ `ReleaseRuntimeNetwork`（停监听 → **对已知规划 best-effort `TeardownHostNetwork`** → 按当前任务标签 `FlushTask`（不全局 drain 其它任务）→ 释放规划）；`stopNetworkLocked`（任务标签切换/监听停止）同样 teardown 已知规划并 `FlushTask(旧标签)`；GC 终态清理 + cmd 后台 `runtime-network-reaper`（20s）`ReapRuntimeNetworks` 兜底；引擎 `Close` 释放全部（teardown 各规划 + 全局 `FlushNow`，仅关停语义）。
   - 孤儿网络清理（task-20 安全复核）：`sandbox.CleanupOrphanNetworks(ctx, runner, nameTag, keep...)` 扫描 `ip -o link show type veth` / `nft list tables`，按**锚定前缀**只删本实例命名空间对象——默认 `zeokeel-hXXXX`/`zeokeel-gXXXX`/`inet zeokeel_XXXX`，标签 `nt` → `zeokeel-hntXXXX`/`zeokeel_nt_XXXX`；不匹配对象（其它标签/`zeokeel-hzzzz`/`zeokeel_keep`/非 inet 表）不删；`keep`（活动规划 host/guest veth + 表，自动含配对端）保护执行中的网络；先删 nft 表再删 veth，not-found 忽略（幂等），其它错误合并上报。**调用点**：`SandboxEngine.CleanupOrphanNetworks`（持 `netMu`，keep=当前持有规划，tag=引擎 `NetworkNameTag`）→ `ReapRuntimeNetworks` 每次调用（无论是否持有网络）与 **`setupRuntime` 启动时**；无权限/缺 ip/nft 时错误只告警（Reap 返回错误供 cmd 下轮重试），不阻断启动/释放。
   - doctor：`egress-network` 从告警升级为实际校验（`off`→warn；`auto` 校验 root/CAP_NET_ADMIN/ip/nft：通过=ok，缺失=error 并提示"运行期回退环回模式、不能声称强制"）；`egress` 展示 `network=auto/off` 与全局代理来源；"仅当配置与实际接入均成功时强制经代理"。
   - 注意：生产主镜像 `deploy/Dockerfile` 仍为 distroless（无 `ip/nft`）——默认 Exec 网络接入要求**宿主容器**具备 `ip`/`nft` 与 `CAP_NET_ADMIN`（compose/helm 需增加 cap 与工具；未改部署清单）；rootfs 内不需要 `ip`（init 用 netlink），但需 bash/python3/node 与 `/usr/local/bin/zeokeel-call`（`deploy/rootfs/build-rootfs.sh`）。
7. 桥（已接线）：`cmd/zeokeel/runtime_bridge.go` 的 `runtimeBridgeAdapter` 包装 `sandbox.Bridge` + `lateInvoker{w.registry}` + `platform.LoadBridgeTask` 二次校验；`setupRuntime` 调 `platform.SetRuntimeBridge`；`ExecRuntime(TaskID)` 执行前 `EnsureTask`（`Bridge.AddTask` + token）→ `sandbox.ExecRequest.Bridge` → init 注入 `/run/zeokeel/<task_id>.sock` + `/run/zeokeel/token`；每次执行结束 `ReleaseTask`（`RemoveTask`）；终态/stop/reset/expire 与 Reaper 兜底。宿主 socket 默认目录 `<UsersDir>/.bridge`（`ZEOKEEL_RUNTIME_BRIDGE_DIR` 可覆盖）；沙箱内固定 `/run/zeokeel`。
8. re-exec：**零 CLI 参数变化**。`internal/sandbox` 包 `init()` 识别 `ZEOKEEL_SANDBOX_INIT_SPEC`（base64(JSON(initSpec))）并进入 init 流程（`os.Exit`）；`cmd/zeokeel` 只要导入本包（接线后自然满足，或 `wire.go` 直接 import）即生效；也可在 `main` 顶部显式调用 `sandbox.MaybeRunInit()`（届时可移除包 init 钩子）。init 二进制由父进程首次 `Exec` 时复制到 `UsersDir/.init/zeokeel-init`（root:root 0755；目录 0711），避免平台二进制所在路径（如只读镜像 `/app`、root-only `/tmp/go-build`）对宿主 `host_uid` 不可执行。
9. `runtime.rootfs.tar` 解压：解压到 `RootfsDir/<sha256>/`（sha256 为内容摘要，64 位小写十六进制；`base_image` 列存该摘要）；目录/文件需对 `host_uid` 可读可执行（常规 root:root 0755/0644 即可）。

## 4. 环境前提与验证事实（本机）

- 内核 6.12.118（Debian 13）；Go 1.27.5；容器 root，`unshare` 可用。
- **proc/sysfs 可见性**：本容器 `/proc` 存在锁定子挂载（Docker 默认 mask/readonly 路径），内核 `mount_too_revealing` 会以 `EPERM` 拒绝在 userns 中挂载新的 proc/sysfs（dmesg: `VFS: Mount too revealing`）。本包在父进程 mntns 先挂一份 proc/sysfs 暂存点，子进程 clone 复制挂载表后再在 userns 内挂自己的实例，实测可行；父进程随后立即卸载并删除暂存目录，父 mountinfo 无残留。生产容器若沿用 Docker 默认 proc mask 也可以此方式通过；若容器 mntns 本身属于非 init userns 导致父进程也无法暂存，则 `Probe`/`Exec` 返回 `ErrUnsupported`（显式禁用并提示）。
- **cgroup**：本容器 `/sys/fs/cgroup` 只读挂载且当前 cgroup 未委派（`mkdir` 报 `read-only file system`；嵌套 cgroupns 探测中子 cgroup 为 `domain invalid`，写 `cgroup.procs` 返回 EIO），因此真实限额用例 Skip。生产需容器运行时委派 cgroup v2 子树（可写 `/sys/fs/cgroup`，父 cgroup 的 `subtree_control` 启用 `cpu memory pids`）。
- **rootfs lower 属主限制（重要）**：userns 仅映射 `0→host_uid`，lower 中宿主 root 属主的已有文件在沙箱内为 overflow 属主且无 capability；overlayfs 在 userns 中对其 copy-up 失败（0644 → `EACCES`；0666 → `EOVERFLOW`，均已实测）。因此：
  - ✅ 新文件/新目录写入 upper（含 `/`、`/etc`、`/root` 等目录内——upper 预建目录骨架属主 host_uid）；改写 upper 内已有文件；workspace/tmp/shm 可写；
  - ❌ 不能就地修改 lower 中已有的宿主 root 属主文件（如 `/etc/passwd`、`/usr/bin/*`）；`/root` 因 upper 骨架变为可写但随会话删除；默认 `HOME=/mnt/workspace/.home`（工作区内持久，init 在 pivot 后自动创建；`NPM_CONFIG_PREFIX`/`PYTHONUSERBASE` 在其下，`PIP_USER=1`、`PIP_BREAK_SYSTEM_PACKAGES=1`，ADR-226），语言级安装跨会话保留。
  - 规格层需决策：接受该只读语义（本批默认，安全优先）；或部署时对 rootfs 执行 `chmod -R a+rwX` 并为沙箱 userns 增加 `1 0 1` 映射（允许 root 属主文件 copy-up；但会使 userns 映射宿主 root，需安全评审）；或改为每会话 rootfs 副本/idmapped lower（当前内核 userns overlay 对 idmapped lower 支持未验证）。
- 测试 rootfs 来源假设：集成测试用 `testdata/helper` 编译出的静态 Go 程序放入最小 rootfs `/bin/helper`（含 `lower.txt`、`etc/hostname`），不依赖宿主 busybox/glibc；生产 rootfs 为发布物 `zeokeel-rootfs-<日期>.tar`（Debian trixie slim + bash/python3/node 等，`zeokeel runtime rootfs import` 导入）。
- 依赖登记：`golang.org/x/sys v0.51.0`（BSD-3-Clause）已在第 2 章（ADR-148）登记为直接依赖；工作区 `go.mod` 已将其从 indirect 提升为直接 require（非本任务修改）。未新增其他依赖。

## 5. 未完成 / 后续

1. **默认接入已完成，剩余为生产环境落地项（task-20）**：veth/nft 强制重定向已接入默认 `ExecRuntime`（`runtime.egress.network=auto`），本机真实链路测试 PASS
   （`TestIntegrationNetVethNftRedirect`、`TestRuntimeRealSandboxNetworkRedirect`、`TestSandboxEngineNetworkLifecycle`、`TestIntegrationNetworkExecFallback`）。
   尚未完成/需运维配合：
   - **部署清单未改**：`deploy/Dockerfile` 仍 distroless（无 `ip`/`nft`）且 `USER nonroot`；生产启用默认网络接入需宿主容器具备 `CAP_NET_ADMIN` 与 `iproute2`/`nftables`（compose/helm 增 `cap_add: [NET_ADMIN]` 与工具，或主镜像换 base 安装 iproute2/nftables；`runtime.egress.network=off` 可显式回退环回模式）。该项属部署/发布任务（task-20 约束不改 Dockerfile）。
   - **rootfs 发布物**（ADR-225）：`deploy/rootfs/build-rootfs.sh` 改为无 docker 的 bootstrap 方法（官方 Debian rootfs + chroot apt + Node 官方二进制，来源锁定 `deploy/rootfs/sources.lock`），产出 `zeokeel-rootfs-<日期>.tar`；客户 `zeokeel runtime rootfs import` 离线导入到 `runtime.rootfs_dir/<sha>/`。2026-12-15 本机实测见 `deploy/rootfs/README.md`。
   - **网络资源范围**：IPv4 `/30`（10.200.0.0/16，16384 块）与宿主端口 20000-29999（成对 → 容量 5000 会话）；exhaustion 返回 unavailable→回退环回+告警；多实例共享同一宿主网络命名空间时端口/网段会冲突（每实例内存分配器不协调；多实例部署需按实例划分网段/端口或使用独立 netns；未做）。
   - **UDP/QUIC/非 TCP 被 nft input/forward drop**；透明代理仅 TCP；IPv6 未分配（`ParseOriginalDstSockaddr` 支持 IPv6，但 plan 仅 IPv4）。
   - **生产级网络实现备选**：当前宿主侧通过 `ip`/`nft` 外部命令（`ExecNetRunner`）建 veth/nft；若主镜像不安装工具，可改用 netlink/nftables 库直接实现（未做；`ExecNetRunner` 可在未来替换）。
   - 崩溃残留与孤儿清理（安全复核已补）：正常执行结束/错误路径 teardown；`ReleaseRuntimeNetwork`/`stopNetworkLocked`/`Close` 对已知规划 best-effort teardown；进程崩溃遗留的宿主 `zeokeel-hXXXX`/`zeokeel-gXXXX`/`inet zeokeel_XXXX` 由**启动时**与 **Reap（20s）** 的 `CleanupOrphanNetworks` 按本实例 `NameTag` 锚定前缀清理（keep=活动规划，避免误删执行中网络；not-found 忽略、幂等；其它标签/无关对象不删）。**多实例共享同一宿主 netns 且都使用默认（空）标签时，前缀无法区分实例归属**：一个实例的 Reap/启动清理可能删除另一个实例的活动 veth/nft（导致其执行失败/回退）——多实例必须使用独立 netns 或为每实例配置不同 `NameTag`（`NameTag` 目前仅 `SandboxEngineOptions`/测试选项，未做配置键；生产多实例当前不支持同 netns 并存）。
2. **沙箱真实 rootfs 打包**：见上；`deploy/Dockerfile` 仍为 distroless nonroot（与沙箱需 root 的 20.9.2 待改项一致，本批未改）。
3. **跨实例/多会话边界**：桥 socket/端口分配均为单实例内存态（`owner_instance` 仅记录）；跨实例 stop/reset 与端口清理仍依赖
   TTL/GC/Reaper 兜底；同一用户多会话共享 workspace 的属主竞争（见 §6）。
4. **完整输出附件**（`sandbox_exec_result.stdout_file/app_key` 恒空）、真实 cgroup 强制限额（本环境只读）、
   严格只读 doctor（复用 `Probe` 有短暂临时副作用）、`ack` 之外的出网协议（UDP/QUIC 被 nft drop；透明代理仅 TCP）。
5. **观测/管理面**：`/admin/runtime` 流量排行、桥调用审计汇总（目前桥调用经 `registry.Invoke` 记 `platform.audit` 常规能力审计；
   无独立"桥调用"指标）与告警规则未加。

## 6. 风险与已知限制

1. **lower 只读语义**（见 §4）：已有 root 属主文件不可就地改写；需规格/部署决策。
2. **workspace 并发**：同一用户多个并发会话共享 workspace，`Prepare` 会把 workspace 递归改属主为当前会话 host_uid（20.2.2 允许不同会话不同 uid）；后启动会话会使先启动会话失去写权限。当前按 `(user,runtime)` 串行、不跨 runtime 加锁；建议平台对同一用户的会话启动串行化，或将 workspace 属主稳定化（idmapped mount，待验证）。
3. **root 进程的默认运行要求**：`Exec` 要求 euid=0；生产镜像需按 15.3.3/20.9.2 改为 root 启动 + 最小 cap 集合 + `seccomp=unconfined`；与现有 `deploy/Dockerfile` 的 `USER nonroot` 冲突（规格 20.9.2 已列为待改项），本任务未改部署文件。
4. **Pdeathsig 与 Go 线程**：`SysProcAttr.Pdeathsig=SIGKILL` 在 Go 中由“创建子进程的线程退出”触发，存在 Go 线程退出误杀 init 的理论风险（Go 已知问题）；正常常驻 serve 进程线程稳定。若发生误杀，可去掉 `Pdeathsig` 并依赖 cgroup/pidns 回收 + `zeokeel runtime gc` 补偿。
5. **cgroup 严格模式**：`DisableCgroup=false` 时若无委派，`Exec` 返回 `ErrUnsupported`；部署前需 `doctor` 验证。`io.max` 仅限带宽（非磁盘容量）；`disk_mb` 见 `DiskMode`（ADR-269）。
6. **资源视图**（`resview.go`，ADR-268）：init 覆盖 `/proc/meminfo`、`/proc/cpuinfo`、`/proc/stat`、`/sys/devices/system/cpu/{online,possible,present}` 并设置 CPU 亲和性，沙箱内 `free`/`nproc`/`df` 等于配额；内容为启动时快照。overlay 以相对路径挂载，`/proc/mounts` 不含宿主路径。
6. **代理不透明与协议范围**：显式 HTTP 代理 + CONNECT + 透明 TCP 隧道；不解密 TLS（无路径/正文）；UDP/QUIC 与非 TCP 被 nft input/forward drop；`bytes_out/bytes_in` 对 CONNECT/透明隧道为双向字节，对 HTTP 为请求/响应字节（含头）；与真实流量误差口径见 20.2.6。透明代理拒绝环回/未指定/链路本地/组播/云元数据地址（`isLocalOnlyTarget`；含 169.254.169.254、169.254.170.2、100.100.100.200、192.0.0.192、fd00:ec2::254 等黑名单）；显式 HTTP 代理仍为开放代理（不设主机白名单，按 20.2.6 设计由 nft/网络边界控制）。
7. **init 二进制复制**：首次 `Exec` 复制自身到 `UsersDir/.init/zeokeel-init`（约二进制大小；每进程一次）；升级后新进程覆盖旧文件（rename 原子替换）；`zeokeel runtime gc` 可清理 `.init`（保留正在运行进程的旧 inode 不受影响）。
8. **rootfs 解压与 rootfs 目录权限**：`RootfsDir` 及 `rootfs/<sha>` 必须对 host_uid 可读/可执行；`UsersDir` 及其父目录需可穿越（`/var/lib/zeokeel` 0755，`users` 0711 由本包设置）。
9. **测试依赖**：集成测试需 root + Linux + userns/overlay/pivot_root + go 工具链（构建 helper）；不满足时 `requireRoot`/`helperBinary` 跳过；`/proc` 锁定子挂载场景需父进程暂存能力（本机已具备）。cgroup 真实限额在只读/未委派环境跳过并在测试输出说明条件。
10. **桥 token 的传递面**：token 仅存在宿主进程内存、桥 socket 对应绑定、init 规格（`ZEOKEEL_SANDBOX_INIT_SPEC` 环境变量，父进程 root 传子进程 init，用户命令 env 不继承）与沙箱 `/run/zeokeel/token`（0600、宿主属主 `host_uid`）；不写入 `sandbox_exec_result`/审计/命令输出。`/run/zeokeel` 在沙箱内为 tmpfs、无执行位；桥 socket 目录 0711、socket 属主 `host_uid` 0600，其他宿主用户/其他沙箱 uid 无法连接（另有 SO_PEERCRED 兜底）。每次执行单独 AddTask/RemoveTask（token 轮换）；残留由终态/stop/Reaper 清理。
11. **默认网络接入（task-20）的运行语义/风险**：
    - 每会话（`user_runtime`）在宿主容器 netns 内：`ip link add zeokeel-hXXXX type veth peer name zeokeel-gXXXX`、宿主侧 `/30` 地址、`ip link set zeokeel-gXXXX netns <init pid>`、`nft -f -` 安装独立 `inet zeokeel_XXXX` 表（仅匹配本沙箱宿主 veth：prerouting 排除网关后 TCP REDIRECT 到 TransparentPort；input 仅允许 TransparentPort/ProxyPort 来源 veth 流量，其余 drop；forward drop）；执行结束删除 nft 表与 veth（忽略已不存在）。veth 随每次 Exec 建立/销毁（沙箱 netns 销毁时对端被内核删除）；会话双端口监听以 `IP_FREEBIND` 常驻（网关地址由 veth 在执行期间提供）。若进程崩溃/被 SIGKILL，可能残留 `zeokeel-hXXXX`/`zeokeel-gXXXX`/`inet zeokeel_XXXX`；`ReleaseRuntimeNetwork`/`stopNetworkLocked`/`Close` 对已知规划 best-effort teardown，启动与 Reap 的 `CleanupOrphanNetworks` 按本实例 `NameTag` 锚定前缀清理孤儿对象（保留活动规划；不误删其它标签/无关对象）；多实例默认标签同 netns 的归属歧义见 §5/§6 多实例条目。
    - 回退语义：`NetworkAvailable=false`（`off`、非 root、无 CAP_NET_ADMIN、缺 ip/nft）或 `EnsureRuntimeNetwork` 失败 → 不阻断命令，回退环回代理模式（`HTTP_PROXY` 用全局 `proxy_url` 或为空），执行结果 `Warnings` 与审计 `args.warnings` 记录回退原因；运行期 `SetupHostNetwork` 失败（竞态/权限变化）→ 父进程写 `F` 同步字节，init 不配置 guest 网络，回退告警同样写入结果/审计；此时**不得声称强制重定向**。
    - 安全边界：nft input/forward drop 阻止 guest 访问宿主网关非代理端口与经宿主转发；透明代理拒绝环回/元数据目标；监听绑定网关地址（非 0.0.0.0）避免暴露到宿主其它接口；`ProxyPort`/`TransparentPort` 仅来自 nft 允许列表；未认证的显式代理端口在容器网络内可被其它进程访问（与既有环回代理同信任域；容器 netns 为信任边界）；`/proc/sys/net/ipv4/ip_forward` 未被本实现修改（forward drop 仅作用于本沙箱 veth 入向；容器若已开启转发，其它来源流量不受本表约束）。
    - 多实例：分配器为进程内存态（每实例 10.200.0.0/16 + 20000-29999），同宿主/同 netns 多实例会端口/网段冲突；且 Reap/启动孤儿清理按 `NameTag` 锚定前缀，默认标签下无法区分实例 → 可能误删其它实例活动网络；需独立 netns 或按实例配置不同 `NameTag`（未做配置键/生产多实例同 netns 不支持，见 §5）。
    - 真实网络测试：在具备 CAP_NET_ADMIN 与 ip/nft/nsenter/unshare 的环境真实运行；否则 Skip（`NetworkProbe` 不可用 → 平台真实 E2E 跳过，回退路径由 fake/真实 bridge 测试覆盖）；CI 需特权 runner（或 `runtime.egress.network=off` 环境不跑该用例）。
12. **Exec 后 `Wait` 依赖 stdout/stderr 管道关闭**：因 PID 1 退出时内核杀整个 pidns，且 init 直接 `exec` 用户命令，不存在继承管道存活的逃逸进程；若未来改为 init 常驻/fork 模式需重新审视。

## 7. 测试

```bash
# 单测（含 fake cgroup、uid 池、路径逃逸、配置校验、桥、出网代理、请求校验、Prepare/Destroy）
GOFLAGS=-mod=mod go test -short -count=1 ./internal/sandbox/

# 全部测试（真实沙箱集成 + 桥 + 出网代理 + 默认网络接入真实集成；cgroup 真实限额在本机 Skip）
GOFLAGS=-mod=mod go test -count=1 -timeout 300s ./internal/sandbox/

# 竞态检测
GOFLAGS=-mod=mod go test -race -count=1 -timeout 300s ./internal/sandbox/

# 静态检查
GOFLAGS=-mod=mod go vet -tags ne ./internal/sandbox/
gofmt -l internal/sandbox/ internal/sandbox/testdata/helper/
GOFLAGS=-mod=mod go run ./tools/archcheck
```

测试隔离说明：`internal/sandbox` 真实网络测试使用独立分配器（`testNetAllocator`：10.201.0.0/16、端口 21000-21015、`NameTag:"nt"` →
`zeokeel-hnt0000`/`zeokeel_nt_0000`）；平台真实引擎用例使用 `NetworkNameTag:"pt"`（`zeokeel-hpt0000`/`inet zeokeel_pt_0000`）；孤儿清理真实测试用
`ox`/`xy` 标签；三者与生产默认（空标签 → `zeokeel-h0000`/`inet zeokeel_0000`）及彼此互不匹配，确保 `go test ./...` 并行、启动/Reap 孤儿清理
不会误删其它测试包/其它标签的活动对象；生产默认命名不变。

最近一次结果（本机 2026-12-15，task-20 安全复核后）：新增孤儿清理 `TestCleanupOrphanNetworks`（fake：默认/标签/keep/幂等/列表与删除失败/not-found/不支持 runner）、`TestIntegrationCleanupOrphanNetworks`（真实：ox 标签清理、keep、xy/无关对象保留、幂等、默认前缀不命中）；平台 `ReapRuntimeNetworks` 孤儿清理断言（fake+真实 pt/nt 隔离）与 `ReleaseRuntimeNetwork`/`stopNetworkLocked` teardown + `FlushTask`。`go test -tags ne -count=1 ./internal/sandbox/...` PASS（含桥注入真实端到端、`zeokeel-call` 客户端单测、租户网络真实集成 `TestIntegrationNetVethNftRedirect`、`TestIntegrationNetworkExecFallback`、透明代理首包/单测、`NetworkProbe`/`ListenFreebind`/元数据黑名单/容量耗尽/孤儿清理）；`go vet -tags ne` 干净；`gofmt -l` 无输出；`archcheck` 包依赖方向正确。`TestIntegrationCgroupPidsLimit` 与 `TestCgroupPrepareRealCapability` 仍 SKIP（本环境 `/sys/fs/cgroup` 只读未委派）；网络真实集成在本机真实运行（CAP_NET_ADMIN + ip/nft/nsenter/unshare 可用），无特权/缺工具环境自动 Skip 并仅保留规划/命令/解析/透明代理单测。**未验证项不得声称强制出网**：只有 `NetworkProbe` 通过、`doctor egress-network=ok` 且执行结果无回退告警时，才可声称该次执行强制经代理。
