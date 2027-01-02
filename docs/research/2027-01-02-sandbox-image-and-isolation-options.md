# 沙箱镜像与隔离方案调研：单二进制、分层叠加与是否放弃沙箱

> 日期：2027-01-02
> 范围：ZeoKeel（Go 后端）。本文只做技术调研，不修改代码或配置。
> 实施更新（2027-01-02）：本文建议的短期方案已落地（ADR-558）——只读 lower 采用 SquashFS + zstd 单层镜像，构建统一走 CMake 目标 `sandbox-image`；下文 §2–§3 的“现状 ext4”为调研时的历史状态。
> 方法：仓库事实 + 一手来源（官方文档、官方仓库/发行资产、内核文档、规范）+ 一次本机体积/启动实测。
> 数字标注约定：**【实测】** 本次在开发容器内测量；**【官方】** 官方文档/规范/官方发布物；**【仓记】** 仓库既有记录（ADR、README、构建脚本）；**【估计】** 无权威数字，仅为工程判断或未量化。

## 问题

用户问：“现在相当于 ai 助手其实是有一个 linux 沙盒系统，有没有办法优化或者抛弃这个沙盒，现在整个系统镜像太大了，或者有没有办法每个沙盒其实就一个单二进制，然后多个沙盒叠加？类似这种方式。你找找有没有技术实现和整体方案”

一句话：在 ZeoKeel 当前“单 compose、离线部署、每次 Exec 一个 userns+overlay Linux 沙箱”的前提下，能否缩小镜像、做成单二进制、分层叠加，或者干脆不再使用这个 Linux 沙箱。

## 0. 结论摘要（TL;DR）

1. **“每个沙箱 1.3GB”是误解，但镜像大确实是问题。** ZeoKeel 的 `sandbox.img` 是全局共享的只读 lower（容器启动时只读 loop 挂载一次），只有会话级 `upper/` 和用户级 `workspace/` 是按会话/用户增长的；每个沙箱不会复制一份基础镜像。真正付钱的是**每个部署一份镜像的解压后磁盘占用**、**发布/升级时的传输体积**，以及**首次访问文件时的 page cache/解压成本**，不是“沙箱数量 × 镜像大小”。见 §2。
2. **仓库里现存的 `rootfs-img/rootfs.img` 是旧产物：1,490,071,552 B（1.39 GiB），没有包含 ADR-458 后的 OfficeCLI/LibreOffice 等新增项；按当前 `deploy/rootfs/build-rootfs.sh` 默认清单重建后的真实大小必须重新测量，ADR-458 记录约 2.0GB。** 因此不要用 1.3GB/1.49GB 作为当前发行物的精确大小；本文的压缩实测都基于这份旧 1.49GB 产物，只能看相对量级。见 §2.2、§2.5。
3. **把 ext4 换成压缩只读文件系统，收益主要是“解压后磁盘/运行时按需加载”，不必然是“拉取体积更小”。** 本次实测：ext4 镜像 1.49GB；SquashFS zstd-15 为 437MB，SquashFS xz 为 405MB，EROFS zstd-15 为 559MB（128KiB cluster 时 495MB）。转成 OCI 层再压缩：ext4 用 gzip -6 是 484MB、zstd -19 是 353MB；SquashFS zstd 再 gzip 是 436MB。也就是说 **gzip 交付时 SquashFS 省约 10%，zstd 交付时反而是 ext4+zstd-19 更小**。先明确要优化的是“解压后磁盘/冷启动”还是“下载体积”，再选格式。见 §3.1。
4. **“每个沙箱一个单二进制”要拆成两层：运行时单文件 vs 用户态环境单文件。** 运行时可以是单文件（bwrap、nsjail、proot、Firecracker VMM、wasmtime；gVisor 自 2026-07 起发行方式已改为 `runsc`+shim+`gvisor-bin/` 多文件）；但 **bash+python3+node+pandoc+LibreOffice/OfficeCLI+中文字体+办公 Python 库，不可能放进一个有官方支持的单可执行文件**。BusyBox/Toybox/u-root 只覆盖 shell 工具；python-build-standalone 是 67MB 级的可移植目录；Node SEA 只是把单个脚本打进 Node 二进制；Nix bundle/Guix AppImage 是自解压/自挂载的 closure，仍然内含成百上千个文件。见 §4。
5. **“多个沙箱叠加”在 ZeoKeel 已经是现状：共享只读 lower + 每会话 upper 的 overlay；** 再进一步就是 `lowerdir=/base:/python:/node:/office:/fonts` 多只读层。overlayfs 原生支持多个 lower；按需挂载/可选层能减少**可选组件**和**增量更新**的成本，但如果每个沙箱都需要全部工具（当前只有一个运行时画像），分层不减少首次安装总大小。composefs/EROFS 多设备适合多镜像共享内容/多版本去重，不是短期首选。见 §5、§6。
6. **懒加载（eStargz/Nydus/SOCI）不是当前单 compose、离线交付的解法。** 它们依赖 containerd snapshotter、远程 registry 和（通常）常驻守护进程；eStargz 官方 README 明确 Docker 仍不支持 lazy pulling。EROFS 的 fscache 按需加载自 Linux 5.19 引入、6.12 起被废弃，由 file-backed mount 取代；不要把新方案建在 fscache 上。见 §3.3。
7. **换运行时不会让 rootfs 变小。** gVisor、Firecracker、Kata 仍要运行同一套 Debian rootfs；Firecracker/Kata 还需要 KVM、guest kernel、jailer/containerd 等；若采用，执行模型通常要从“每次 Exec 一次性 init”转向长期 microVM/快照；gVisor 当前正常模式需要 root、rootless 有明确限制。只有 WASI/平台能力调用才可能缩小用户态，但它们失去任意 Linux 命令和大量生态。见 §4、§7。
8. **建议路线：短期不改架构，先重建并测真实大小、再做“压缩只读 lower（SquashFS zstd 或 EROFS）+ 保留 ext4 upper/workspace”；中期把重组件拆层、按画像/按需挂载，并评估可选镜像/增量更新；长期只在安全模型或执行模型（长生命周期会话、快照/分支）真正需要时再评估 gVisor/Firecracker/Kata；“抛弃 rootfs”只在产品不再需要任意 Linux 命令或接受远程/VM 方案时成立。** 见 §8、§9。

---

## 1. 问题拆解

用户原话：

> “现在相当于 ai 助手其实是有一个 linux 沙盒系统，有没有办法优化或者抛弃这个沙盒，现在整个系统镜像太大了，或者有没有办法每个沙盒其实就一个单二进制，然后多个沙盒叠加？类似这种方式。你找找有没有技术实现和整体方案”

拆成四个问题：

1. **缩容/压缩**：当前 ext4 只读根镜像能不能换成更小的格式、按需加载、分层或去重？
2. **单二进制**：能否让“每个沙箱就是一个单二进制”？要分别回答：
   - 沙箱**运行时**本身能否单文件；
   - 沙箱里的**用户态环境**（完整性）能否也是一个单文件。
3. **多沙箱叠加**：多个沙箱/多层环境如何叠加（overlayfs 多 lower、composefs、EROFS 多设备、OCI layer、Nix store、快照/分支）？
4. **抛弃沙盒**：改为平台能力调用、远程沙箱、宿主执行+Landlock/seccomp、WASI，各自失去什么、边界如何变化、是否适合 ZeoKeel（离线、单 compose、已有 userns 沙箱）？

---

## 2. ZeoKeel 现状与真实成本

### 2.1 运行模型（已核实）

依据 [`internal/sandbox/README.md`](../../internal/sandbox/README.md) 和 [`docs/spec/19-decisions.md`](../spec/19-decisions.md) 的 ADR-455/ADR-461：

- 每次 `Manager.Exec` 创建一个一次性隔离实例：clone `NEWUSER|NEWNS|NEWPID|NEWUTS|NEWIPC|NEWNET`，init 作为新 pidns 的 PID 1；
- 根文件系统：`overlayfs lower=rootfs/<sha>`（只读）、`upper=sessions/<runtime>/upper`（会话级可写）、每执行 `workdir`；`lower` 是容器启动时只读 loop 挂载的 `/app/sandbox.img`，**整个部署/所有用户/所有会话共享同一份**；
- 用户文件：`workspace` 每用户持久（每用户 ext4 镜像配额，ADR-462）；
- 资源：执行级 cgroup v2（cpu/memory/pids/可选 io）；出网 veth+nftables 强制重定向；pivot_root、清空 capabilities、`NoNewPrivs`；
- 交付：单 compose、三镜像；本体镜像内置 `/app/sandbox.img`，启动代码 `runtime sandbox-mount` 挂载；离线可部署；无 Kubernetes；宿主需 cgroup v2、user namespace、loop（ADR-455/461）。

### 2.2 镜像大小：先厘清两个数字

| 项目 | 值 | 来源 |
|---|---|---|
| 工作区中的旧镜像产物 `rootfs-img/rootfs.img` | **1,490,071,552 B**（1.39 GiB） | 【实测】`stat`（2027-01-02） |
| 该镜像解出的文件树字节数 | 1,297,761,279 B | 【实测】`debugfs rdump` 后 `du -sb` |
| 该镜像的版本标记 | `ZEOKEEL_ROOTFS_VERSION=20261218`；Debian 13.8；Python 3.13.5；Node 26.15.0 | 【实测】读取镜像内 `/etc/zeokeel-rootfs-release` |
| 该镜像的包清单 | 不含 `libreoffice-*-nogui`、OfficeCLI、tesseract 等 | 【实测】同上 |
| 当前 `deploy/rootfs/build-rootfs.sh` 默认清单 | **已包含** `libreoffice-writer-nogui`/`calc`/`impress-nogui`、OfficeCLI、tesseract、额外字体/PDF 库等 | 【仓记】[`deploy/rootfs/build-rootfs.sh`](../../deploy/rootfs/build-rootfs.sh) |
| ADR-458 记录的体积变化 | 加入 OfficeCLI/LibreOffice 后 rootfs 约从 1.5GB 增至 **约 2.0GB**；LibreOffice 干净 trixie-slim 上约 470MB | 【仓记】[`docs/spec/19-decisions.md`](../spec/19-decisions.md) ADR-458 |

**重要结论：**

- 仓库里随手可测的 `rootfs-img/rootfs.img` **不是当前默认构建的完整产物**；它早于 ADR-458 的补齐项。`deploy/rootfs/README.md` 的“rootfs 内容”清单同样还没有同步 LibreOffice/OfficeCLI（以 `build-rootfs.sh` 和 ADR-458 为准）。
- 因此“现在镜像 1.3GB”与“按当前脚本构建后约 2.0GB”是不同时间点的事实。**任何优化决策前，先按当前清单重建一份 `sandbox.img` 并记录真实大小**（这应当作为后续工作的第一个验收项）。
- 下文的格式压缩实测全部针对这份 1.49GB 旧产物，只用于比较 ext4/SquashFS/EROFS 的相对压缩效果；当前 2GB 产物的绝对值需要重测。

### 2.3 旧产物里真正大的是什么

对旧产物解出的树做 `du`（只列大头，非严格可加总）：

| 组件 | 大小 | 备注 |
|---|---:|---|
| `usr/lib` | 613 MB | Python 库 414MB（含大量 site/dist-packages）、glibc/其他库 132MB |
| `usr/bin` | 247 MB | 其中 `pandoc` 单文件 **198,162,312 B**、Python 3.13 解释器约 6.8MB、bash 约 1.3MB |
| `usr/local` | 207 MB | 其中 `node` **152,966,624 B**（Node 26.15.0 官方二进制） |
| `usr/share` | 217 MB | 其中 `fonts` 93MB、`unicode` 39MB、`matplotlib` 41MB、perl 22MB |
| 合计（文件树） | 1,297,761,279 B | 镜像本身 1.49GB（含 ext4 元数据/空闲块） |

结论：**沙箱镜像里的大头是应用工具和运行时/数据（pandoc、Node、Python 库、字体、LibreOffice），不是沙箱机制本身。** 这也解释了为什么“把运行时换成单二进制 bwrap/nsjail/Firecracker”不会解决体积问题。

### 2.4 还要保留哪些行为（替换任何实现的约束）

当前自研 `init` 不只是 namespace 包装，还承担：

- userns 单 id 映射、lower 只读语义（已有 root 属主文件不可 copy-up 的已知限制）；
- overlay + pivot_root + `/proc`/`/sys`/`/dev`/`/tmp`/`/run` 收敛；
- cgroup v2 限额、CPU 亲和/资源视图（`/proc/meminfo` 等覆盖）；
- 强制出网：veth、`/30`、nftables 重定向、透明代理/显式代理；
- `zeokeel-call` 桥 socket/token 注入、任务平台调用；
- workspace/upper 的属主、配额、清理，以及外层平台审计；
- doctor/selftest、启动降级逻辑。

因此任何“换运行时”的方案要么重写这些能力，要么保留自研 init 只替换其中一小部分；不会因为引入 bwrap/nsjail 就自动获得等价能力。

### 2.5 本机体积/启动实测（旧 1.49GB 产物）

**测试方法**：在开发容器中读取 `rootfs-img/rootfs.img`，用 `debugfs rdump` 解出目录树到 `/tmp`，再分别用 `mksquashfs`、`mkfs.erofs` 生成只读镜像；用 `gzip`/`zstd` 流式压缩 ext4 镜像（近似模拟 OCI 层再压缩）。环境：Linux 7.0.0-48-generic、48 CPU；`erofs-utils 1.9`（Debian 1.9.1-1）；bubblewrap 0.11.1。**不是**生产构建，也未做挂载/启动/权限语义验收；用于数量级对比。

| 处理 | 输出字节数 | 相对 1.49GB ext4 | 说明 |
|---|---:|---:|---|
| ext4 原始镜像 | 1,490,071,552 | 100% | 当前形态 |
| ext4 + `gzip -6` | 483,756,613 | 32.5% | 近似默认 gzip OCI 层 |
| ext4 + `zstd -6 -T8` | 418,399,540 | 28.1% | 较快 zstd |
| ext4 + `zstd -19 -T8` | 352,540,286 | 23.7% | 慢（127s），但交付体积最小 |
| SquashFS（`-comp zstd -Xcompression-level 15`，默认 128K block） | 437,092,352 | 29.3% | build 25s（8 进程） |
| SquashFS（`-comp xz`） | 405,090,304 | 27.2% | build 56s；解压 CPU 更高（未测） |
| EROFS（`-z zstd,level=15`，默认 4K cluster） | 558,632,960 | 37.5% | build 74s |
| EROFS（`-z zstd,level=15 -C 131072`） | 494,960,640 | 33.2% | build 48s；大 cluster 改善压缩率 |
| EROFS（`-z lz4hc,level=12`） | 716,197,888 | 48.1% | build 6s；快但大 |
| SquashFS-zstd 镜像再 gzip -6 | 436,332,346 | 29.3% | 与 SquashFS 本体几乎一样（已压缩，难再压） |
| SquashFS-zstd 镜像再 zstd -6 | 434,572,919 | 29.2% | 同上 |
| `bwrap --ro-bind ... --unshare-pid /bin/true` ×50 | 总 763,318,272 ns | — | 【实测】平均 **约 15.3ms/次**（仅 bwrap 启动，不含 rootfs 挂载/init/命令） |

**解读：**

- 对“容器内解压后的磁盘/镜像文件”而言，压缩只读镜像能把 1.49GB 降到 0.40–0.56GB；SquashFS zstd-15（437MB）是 zstd 方案里最小的，SquashFS xz（405MB）更小但解压 CPU 更高（未测）。
- EROFS 在这个工作负载上默认 4K cluster 不如 SquashFS 默认 128K block 省；开了 128K cluster 仍比 SquashFS 大 13% 左右。但 EROFS 的卖点在**无 loop 的 file-backed mount、multi-device、去重、metadata compression（内核 6.17+）**，不是单纯压缩率。
- **不要把“换格式”当作下载体积的确定收益**：如果目标 OCI 层压缩能选 zstd -19，ext4 本体压得比 SquashFS 更小（353MB vs 435MB）；如果只能 gzip，SquashFS 才有约 10% 优势（436MB vs 484MB）。见 §3.1、§8.1。
- 表中 `bwrap` 15ms 只是“进程被 bwrap 包起来”的开销，不能与 Firecracker 的 125ms（含 guest 内核启动到 init）直接类比；但说明纯 namespace 方案的运行时启动开销很小。

---

## 3. 方向 A：压缩/缩小当前镜像

### 3.1 只读根文件系统格式：ext4 vs SquashFS vs EROFS

一手能力与限制：

- **EROFS**：官方定位就是 immutable system images / container images / application sandbox images；支持按 inode 选择 LZ4、MicroLZMA、DEFLATE、**Zstandard**，支持块设备与 file-backed 两种分发，多设备外部数据 blob（5.16 起），chunk/压缩数据去重，page cache sharing，ACL/xattr/DAX/direct I/O 等。参见 [Linux 内核 EROFS 文档](https://docs.kernel.org/filesystems/erofs.html) 与 [EROFS Features and Comparison](https://erofs.docs.kernel.org/en/latest/features.html)。
- **EROFS 版本门槛（官方特性表）**：Zstandard 压缩自 Linux **6.10**；file-backed mount 自 **6.12**（不再强制 loop）；EROFS over fscache 自 **5.19** 引入、**6.12 起 deprecated**；metadata compression 自 **6.17**；multi-device 自 **5.16**。参见 [EROFS Features and Comparison](https://erofs.docs.kernel.org/en/latest/features.html)、[Native sub-filesystem merging](https://erofs.docs.kernel.org/en/latest/merging.html)。
- **SquashFS**：压缩只读文件系统，支持 zlib/lz4/lzo/xz/zstd，最大 1MiB block（默认 128K），压缩 inode/目录/数据，并对重复文件数据做去重；不支持 file-backed mount、多设备、ACL（EROFS 对比表）。参见 [Linux 内核 SquashFS 文档](https://docs.kernel.org/filesystems/squashfs.html)。
- **overlayfs 的 lower 可以是任意只读文件系统目录**（包括只读挂载的完整文件系统）；多个 lower 用 `lowerdir=/lower1:/lower2:...`，左边的层在更上面；只给 lower 时是只读 overlay。参见 [Overlay Filesystem 文档](https://docs.kernel.org/filesystems/overlayfs.html)。

**对 ZeoKeel 的关键判断：**

1. **SquashFS + loop**：改动最小，保留现有 loop 基础设施（`attachReadOnlyExt4` 泛化为按镜像类型挂载），`overlayfs` 的 lower 仍是一个挂载目录；SquashFS zstd-15 实测最小（437MB），build 也更快。风险：随机读压缩块、首次访问解压、loop 依赖仍在；需验证 xattr/权限/特殊文件/`sandbox.img` 升级流程。
2. **EROFS + loop 或 file-backed**：EROFS 是更“面向容器/镜像”的格式，未来可做 multi-device、去重、metadata compression、page-cache sharing；在目标宿主内核 ≥6.12 且 `CONFIG_EROFS_FS_BACKED_BY_FILE` 可用时，可以**直接挂载镜像文件而不再需要 loop**，从而去掉宿主 loop 要求（需在目标 compose 环境实测；这意味着部署前置要显式声明内核 ≥6.12）。代价：4K cluster 下体积比 SquashFS 大；file-backed mount 属于新内核能力，旧宿主需要回退 loop 或降级。
3. **ext4 保持原样**：如果主要目标是“OCI 拉取体积”，在可用的 zstd OCI 层压缩下，ext4 的压缩数字反而最好；如果目标是“解压后磁盘占用/容器层大小”，ext4 最差。
4. **不要忽略 loop→file-backed 的部署收益**：ADR-455 要求宿主 loop 模块与设备权限，compose 还要 `device_cgroup_rules`；EROFS file-backed 在 6.12+ 可移除这一依赖。但需确认宿主内核/配置，且容器内仍需 `CAP_SYS_ADMIN` 做 mount。

> 未核实：SquashFS zstd 与 EROFS zstd 的**运行时冷读/解压吞吐**本机未测；上表只是体积与构建时间。压缩只读 lower 会让 overlay 的 copy-up 第一次读文件时触发解压，且新文件仍写入 ext4 upper/workspace；需要用真实 `selftest`、Office 转换、Python/Node 负载做验收。

### 3.2 分层与按需挂载（base + python + node + office + fonts）

**overlayfs 多 lower 是现成能力。** 当前 `init` 里 `lower=rootfs/<sha>` 可扩展为 `lowerdir=office:fonts:node:python:base`（具体顺序按“最上层在左”的规则定义；建议把最通用、最少变化的 base 放在最右边，工具层从左覆盖）。多个 lower 共享 page cache（同一底层文件的页缓存可被所有 overlay/沙箱复用）；每个沙箱仍然只有自己的 upper/workdir，不会复制各层。overlayfs 还支持 data-only lower layers / metacopy（`::` 语法）和元数据与数据分离，但它对“层构建”的正确性要求更高，需谨慎使用 [Overlay Filesystem 文档](https://docs.kernel.org/filesystems/overlayfs.html)。

**但“按需挂载”是否省空间取决于运行时画像：**

- 如果每个助理沙箱都要 bash/python/node/pandoc/Office 全部能力，那么**首次安装时仍要下载所有层**；分层只带来：
  - **可选组件**（例如只对部分租户开放 LibreOffice、重型字体/OCR）不进默认镜像/不挂载；
  - **增量升级**：把每个层文件分别作为 OCI/Docker 层，改一个层只重新拉该层；把 rootfs 做成一个 1.5GB 文件则任何改动都重新拉整个文件层；
  - **冷启动局部性**：按需挂载少读无关文件（但当前每次 Exec 都要能运行任意命令，仍可能触发所有层）。
- **分层不是零成本**：需要决定每个 Debian 包/文件属于哪层；文件冲突、移动、删除（whiteouts/opaque）需要规则；必须保证所有层合并后的文件树与单层完全一致；跨层硬链接/符号链接、xattr、权限要验证；`/etc` 等配置冲突需要明确的覆盖顺序。
- 实际使用 5–8 层没有问题；层数不是当前的限制因素（具体内核实现仍有自己的上限）。

**建议的层划分（中期方案草案，不是本次修改）：**

| 层 | 内容（举例） | 备注 |
|---|---|---|
| `base` | Debian trixie slim + bash/coreutils/curl/git/jq/sqlite/procps 等 | 所有沙箱共用，最稳定 |
| `python` | Python 解释器 + 科学计算/办公 Python 库（pandas、openpyxl、docx、matplotlib、pypdf、xlsxwriter、PIL、lxml、pptx 等） | 体积大，更新较频繁 |
| `node` | Node 26 + npm/corepack/pnpm/yarn + uv/uvx | Node 二进制本身约 153MB（旧产物实测） |
| `office` | LibreOffice headless、OfficeCLI、pandoc、poppler、tesseract、中文字体、PDF/OCR 库 | 体积最大、可选性最高；与 ADR-458 的关系需产品确认 |
| `optional` | 例如 build-essential、ffmpeg、ImageMagick 等 | 明确不默认安装（ADR-458 已列） |

> 各层实际大小需要按当前 2GB 清单拆包后重新测量；旧产物里已看到 `pandoc` 198MB、`node` 153MB、Python libs 414MB、fonts 93MB 是主要块。

**已有实现对比：**

| 方案 | 做法 | 约束/适用性 |
|---|---|---|
| overlayfs 多 lowerdir | 多个只读目录/挂载点合并 | 内核原生；最贴合 ZeoKeel 现有实现；只读 lower 共享 page cache；需层构建正确性 |
| EROFS multi-device | 一个 EROFS metadata 树 + 外部数据 blob（5.16+） | 单次 mount 呈现合并结果，利于 VM/virtio-blk；需 `device=`/设备表和构建工具；不直接替代 overlay upper |
| composefs | EROFS **元数据**树 + 内容寻址 backing store；overlayfs 为内核接口；可选 fs-verity | 不是持久存储；要求底层有真实文件存储；跨镜像内容去重、page cache 共享、完整性验证强；需要 mount helper、构建/存储改造；对单镜像收益有限 |
| systemd-sysext/confext | overlayfs over `/usr`、`/opt`（或 `/etc`），支持 erofs/squashfs/ext4 镜像 | 面向 immutable host 的 additive extension；**没有依赖求解**，只合并这两个/一个目录；ZeoKeel 沙箱内没有 systemd，仅可借鉴概念 [systemd-sysext 文档](https://www.freedesktop.org/software/systemd/man/latest/systemd-sysext.html) |
| Nix store | 不可变 store 对象 + 闭包（closure），store 内共享依赖 | 需要采用 Nix 构建体系；`nix bundle` 可打成自解压单文件（仅 Linux，实验性）；不是给“在现有 Debian 镜像里省空间”用的 [Nix store object](https://nix.dev/manual/nix/development/store/store-object) / [nix bundle](https://nix.dev/manual/nix/latest/command-ref/new-cli/nix3-bundle.html) |

**是否需要 composefs？** 只有当 ZeoKeel 未来同时发布多个 rootfs 变体（如基础版/办公版/开发版）并希望它们共享大量文件时，composefs 的内容寻址 + fs-verity 才明显有价值；当前只有一个全量镜像，短期不值得引入 backing store、fs-verity 和挂载链的运维复杂度。

### 3.3 OCI 层/分发与懒加载：eStargz、Nydus、SOCI

| 技术 | 机制 | 运行时要求 | 对 ZeoKeel 的适配 |
|---|---|---|---|
| **eStargz / Stargz Snapshotter** | 把 OCI 层转成带 TOC 的可随机读 tar.gz；containerd snapshotter 在容器启动时只取必要 chunk | containerd 插件/snapshotter；需 registry；官方 README 明确 **Docker 仍不支持 lazy pulling** | 当前单 compose（Docker）不适用；离线环境也无远程 registry 可懒加载 [stargz README](https://github.com/containerd/stargz-snapshotter) |
| **Nydus** | EROFS-native 容器镜像格式（RAFS/EROFS），chunk 级按需加载、跨层去重；nydusd/nydus-snapshotter；in-kernel EROFS + fscache（5.19+） | containerd/nerdctl + nydus snapshotter +（通常）registry 或本地 blob；常驻守护进程 | 多主机/K8s 或 containerd 场景有价值；当前单 compose 不引入 [Nydus README](https://github.com/dragonflyoss/nydus) |
| **SOCI** | 不改原始 OCI 镜像，在 registry 旁附 SOCI index；containerd snapshotter 按需拉取；Manifest v2 需构建期索引 | containerd snapshotter；registry；索引 artifact | 同样不适用于离线单 compose；对“镜像签名不被转换破坏”有优势 [SOCI README](https://github.com/awslabs/soci-snapshotter) |
| **composefs** | 内容寻址 backing store + EROFS 元数据 + overlayfs，不是网络懒加载 | 本地文件存储 + mount helper；fs-verity 可选 | 跨变体去重/完整性，不是解决首次下载 [composefs README](https://github.com/composefs/composefs) |

**结论：**

- 当前交付是“单 compose、本体镜像内置 `sandbox.img`、离线可部署”。懒加载技术需要的是“远程 registry + 支持按需加载的 containerd snapshotter”；**不是同一条交付链路**。引入它们会改变部署拓扑（引入 containerd/registry/daemon），违反当前单 compose 约束。
- 即使有远程 registry，懒加载也不减少**最终被用到的数据**；它减少的是“容器先跑起来之前等待的时间”。离线场景下所有数据必须在本地（或本地缓存）。
- EROFS fscache 已 deprecated，新的本地按需能力应优先看 **file-backed mount**（6.12+）或直接压缩挂载，而不是 fscache。

### 3.4 镜像去重与可复现构建

- **EROFS**：支持 chunk-based dedup、压缩数据去重（自 6.1 起一个 pcluster 可供多个 extent 共享）、内容指纹相同 inode 的 page cache 共享；见 [EROFS 文档](https://docs.kernel.org/filesystems/erofs.html)。
- **SquashFS**：创建镜像时对重复文件数据做检查/去重（“checked for duplicates”），详见 [SquashFS 文档](https://docs.kernel.org/filesystems/squashfs.html)。
- **composefs**：内容寻址存储使相同内容的文件跨镜像只存一次，fs-verity 可验证内容/元数据；详见 [composefs README](https://github.com/composefs/composefs)。
- **可复现构建**：定义与做法见 [Reproducible Builds](https://reproducible-builds.org/)。ZeoKeel 当前构建已固定 Debian/Node/uv/OfficeCLI 版本与校验和、归一 mtime，并声明可复现（[`deploy/rootfs/README.md`](../../deploy/rootfs/README.md)）。换成 SquashFS/EROFS 时也应保持排序、`SOURCE_DATE_EPOCH`/固定 mtime，否则每次构建的层哈希都变化，既破坏缓存也破坏增量更新的意义。
- 对当前单 rootfs 镜像，去重收益有限；它的价值主要在多个变体/多次构建之间。

---

## 4. 方向 B：“每个沙箱就是一个单二进制”

### 4.1 先拆分两个不同的问题

| 问题 | 可能的答案 | 对体积的意义 |
|---|---|---|
| 沙箱**运行时**（创建 namespace/挂载/隔离并执行命令的那个程序）能否是单文件？ | bwrap、nsjail、proot、Firecracker VMM、wasmtime 等可以；gVisor 当前已不是单文件；Kata 是多组件 | 运行时通常只有 KB–几十 MB；**不影响 1.3–2GB 的 rootfs** |
| 沙箱里的**用户态环境**（bash、python3、node、pandoc、LibreOffice、字体、办公库）能否是单文件？ | 没有官方通用方案；仅 BusyBox/Toybox/u-root 小工具集、固定应用 SEA、或自解压/自挂载 closure | 这才是“镜像大”的主体；合并成单文件**不会变小** |

下面分别看。

### 4.2 运行时单文件候选

| 方案 | “单文件”指什么 | 还需要什么 | 隔离强度 | 所需权限 | Debian 全量用户态 | 启动 | 结论 |
|---|---|---|---|---|---|---|---|
| **bubblewrap (bwrap)** | `/usr/bin/bwrap`（本机 Ubuntu 包 80,424 B【实测】） | user namespace、要 bind 的 rootfs 目录；**不提供现成安全策略** | 中：namespaces + 可选 seccomp；策略完全由调用方决定 | 非特权 user namespace（官方已移除 setuid 模式） | 是（bind/chroot 到 Debian rootfs） | 【实测】约 15.3ms/次（仅 bwrap+true） | 只能简化挂载/命名空间部分；没有 cgroup、nft 出网、桥、资源视图；不值得替换现有 init |
| **nsjail** | 编译产物 `nsjail` | Kafel seccomp 策略、protobuf 配置、chroot/rootfs、userns（或 root） | 中–高：namespace + seccomp + cgroup + rlimit | userns 模式；`--disable_clone_newuser` 需要 root | 是 | 未核实 | 功能与自研 init 有重叠，但迁移需重写网络/桥/资源视图；仍不缩小 rootfs |
| **proot** | 单文件 `proot`（Debian 包 92,720 B / 安装 232KB【包元数据】） | 任意 rootfs 目录；依赖 `ptrace` | **低，不是安全边界**：man page 说 guest kernel 不参与、guest 程序可按宿主程序方式访问设备/网络 | 不需要特权 | 是，但只是路径翻译/仿真 | 未核实；ptrace 拦截系统调用有额外开销（估计） | 仅适合用户态兼容/开发调试；不可用于运行 LLM 生成的不可信代码 [proot(1)](https://manpages.debian.org/testing/proot/proot.1.en.html) |
| **gVisor (runsc)** | 当前官方发行包为多文件：`runsc` + `containerd-shim-runsc-v1` + `gvisor-bin/` sidecar（2026-07 起）【官方】 | OCI bundle/rootfs、Linux 5.9+、通常 root、cgroup；rootless 有限制 | 高：用户态内核拦截系统调用（KVM/systrap 平台） | 正常模式需 root；`--rootless` 不支持 `create`、save/restore，网络需 passt，cgroup 可忽略等 | 是（Linux ABI，需兼容性测试） | 未核实 | 安全增强候选；**不缩小 rootfs**；当前单 compose 改造大，短期不换 [安装文档](https://gvisor.dev/docs/user_guide/install/)、[rootless](https://gvisor.dev/docs/user_guide/rootless/)、[平台](https://gvisor.dev/docs/architecture_guide/platforms/) |
| **Firecracker** | 单个 VMM 进程/二进制（官方 v1.19.0 x86_64 发布包 7,848,623 B【官方】） | KVM、guest kernel、rootfs、jailer（生产）；microVM API | 高：硬件虚拟化，独立 guest kernel | `/dev/kvm` + jailer 需 root/权限 | 是（需 guest kernel，而不是当前宿主 init） | 【官方】≤125ms 从 InstanceStart 到 guest `/sbin/init`（M5D/M6G、tuned kernel） | 隔离最强之一，但改变部署前提（KVM）和执行模型（long-lived VM）；与当前 per-Exec 模式不匹配；不是体积方案 [README](https://github.com/firecracker-microvm/firecracker)、[SPECIFICATION](https://github.com/firecracker-microvm/firecracker/blob/main/SPECIFICATION.md) |
| **Cloud Hypervisor** | 单个 VMM 二进制 | KVM/MSHV、guest kernel/rootfs；官方最低 host kernel 6.8 | 高 | KVM + 权限 | 是 | 未核实 | 通用 VMM，部署更重；不考虑 [README](https://github.com/cloud-hypervisor/cloud-hypervisor) |
| **QEMU microVM** | `qemu-system-*` 二进制 | KVM、kernel/rootfs；无 PCI/ACPI，面向短生命周期 guest；不支持热插拔/跨版本 live migration | 高 | KVM | 是 | 未核实 | 通用但重；不考虑 [QEMU microvm](https://www.qemu.org/docs/master/system/i386/microvm.html) |
| **Kata Containers** | 不是单文件：runtime、agent、kernel、rootfs、hypervisor 等组件 | KVM/硬件虚拟化、containerd shimv2/CRI 生态、网络 | 高（VM 隔离） | KVM + 容器管理器 | 是 | 未核实 | 需要 containerd/K8s 体系；不符合“单 compose 三镜像”的现状 [README](https://github.com/kata-containers/kata-containers) |
| **Wasmtime / WASI** | `wasmtime` CLI 单二进制（v52.0.1 x86_64 CLI tar.xz 11,911,452 B【官方】） | 编译成 wasm32-wasi/component 的程序；不是 Debian rootfs | 高（在 WASI 能力沙箱语义内），但不是 Linux 环境 | 不需要 root（宿主可按需授权资源） | **否**：需要重写/重新编译全部工具 | 未核实（模块实例化预计 ms 级，估计） | 只能做窄工具沙箱，不能替代当前环境 [Wasmtime](https://docs.wasmtime.dev/)、[WASI](https://wasi.dev/) |
| **Landlock + seccomp** | 无“运行时二进制”，内核 LSM/BPF 接口 | 宿主上已有程序 + 自写策略代码 | 中/低：per-command 访问控制；seccomp 官方文档明确“syscall filtering isn't a sandbox” | 非特权（Landlock、NoNewPrivs） | 只能是宿主用户态，不是隔离的 Debian 环境 | 未核实 | 不能替代当前 rootfs 沙箱；仅作纵深防御 [Landlock](https://docs.kernel.org/security/landlock.html)、[seccomp](https://docs.kernel.org/userspace-api/seccomp_filter.html) |

**能否在现有 ZeoKeel 容器内运行（初步判断，除注明外都未在目标 compose 环境实测）：**

- **bwrap**：本机容器内实测可用（userns；50 次 `/bin/true` 均成功）；仍需验证目标 compose 的 AppArmor/userns 限制和 rootfs bind。
- **nsjail**：README 以 userns 为默认，并支持 cgroup/network 等；本机未安装、未测；需验证 chroot/pivot_root 与 cgroup 委派。
- **proot**：man page 说明不需要特权；本机未安装、未测；即便能跑也只是路径翻译，不能作为安全边界。
- **gVisor**：正常模式需 root；当前容器以 root 启动，但仍需 cgroup 委派、OCI bundle/rootfs 和嵌套运行支持；本机未测；rootless 路径限制多。
- **Firecracker / Cloud Hypervisor / QEMU microVM / Kata**：需要 KVM（`/dev/kvm`）；当前 compose 前置条件没有 KVM，Kata 还需要 containerd/CRI shim，因此默认不能在现有单 compose 容器内直接跑。
- **Wasmtime**：不需要特权，可运行；但只能运行 wasm 模块，不能运行 Debian 用户态。
- **Landlock + seccomp**：取决于目标宿主的 LSM/内核配置（本机内核 7.0 支持 Landlock，但目标 compose 宿主需验证）；它本身不是隔离环境。

**运行时单文件候选的共同点：**

- bwrap/nsjail/proot/Firecracker/Wasmtime 的“单文件”只是**运行时**；用户态仍是外部 rootfs 或 wasm 模块。
- gVisor 2026 年已经从“bundled 进 runsc 的单二进制”改成多文件安装；依赖其“单文件”叙事的方案要更新认知。
- Firecracker/Kata 的隔离靠虚拟化，但**仍要一份 rootfs 和 kernel**；切换到它们不会减少镜像体积，只会改变隔离/生命周期/部署要求。
- bwrap/nsjail 无法直接覆盖 ZeoKeel 自研 init 的全部能力（尤其 cgroup 限额、veth/nft 强制出网、桥注入、资源视图、workspace 配额）；要保留这些能力，最终仍然是在 Go 里实现或额外维护一组策略。

### 4.3 用户态环境能否单文件？

**逐个核实（一手来源）：**

- **BusyBox**：“combines tiny versions of many common UNIX utilities into a single small executable”，但工具是精简版，只构成小型 shell 环境；[BusyBox About](https://busybox.net/about.html)。本机 Ubuntu 的 `/usr/bin/busybox` 为 2,190,672 B【实测】。
- **Toybox**：“combines many common Linux command line utilities together into a single … executable”，同样只覆盖命令行工具；[Toybox About](https://landley.net/toybox/about.html)。
- **u-root**：可以把多个 Go 工具编译为一个 busybox 风格二进制（`gbb` 模式），也可以生成 initramfs；[u-root README](https://github.com/u-root/u-root)。它适合 Go 实现的系统工具，不包含 Python/Node/LibreOffice。
- **python-build-standalone**：Astral 的“self-contained, portable Python distributions”，包含扩展模块和依赖，可安装到任意路径；官方发行资产 CPython 3.13.18 x86_64 `install_only.tar.gz` 为 67,613,864 B、3.14.11 为 68,364,258 B【官方】。它是 **tar.gz 目录树**，不是单个可执行文件；[Python Build Standalone](https://docs.astral.sh/python-build-standalone/)。
- **Node SEA**：把一个 preparation blob 注入 Node 二进制，使其运行单个内嵌 CommonJS 脚本；仍需 Node 二进制作为底座，且不支持 file-based `require`（除非自行 bundle）；[Node.js SEA 文档](https://nodejs.org/docs/latest-v26.x/api/single-executable-applications.html)。官方 Node v26.15.0 linux-x64 发行包（含 npm 等）`tar.xz` 为 34,798,980 B【官方】；旧 rootfs 中 `node` 实际占 152,966,624 B【实测】。
- **pandoc** 本身就是单个二进制，但在旧 rootfs 中为 198,162,312 B【实测】；OfficeCLI 是 .NET 自包含二进制，仍需 `libicu76`（ADR-458）。单二进制不等于小。
- **Nix `nix bundle`**：默认把 closure 打包成“single self-extracting executable”，仅 Linux，且是实验性功能；[nix bundle](https://nix.dev/manual/nix/latest/command-ref/new-cli/nix3-bundle.html)。
- **GNU Guix `guix pack`**：可生成包含二进制及全部依赖的 tarball，也可生成 Docker 镜像或 SquashFS+运行时组成的 AppImage；[Guix pack](https://guix.gnu.org/manual/devel/en/html_node/Invoking-guix-pack.html)。这仍是一个压缩归档/镜像，只是方便分发，不会把 1–2GB 压缩成几十 MB，也不改变运行时是“解压/挂载后的一组文件”。

**结论：**没有找到官方方案能把 **bash + python3 + node + pandoc + LibreOffice/OfficeCLI + 中文字体 + 办公 Python 库** 收进单一可执行文件并保持同等功能。能做到的“单文件用户态”要么只覆盖小工具集（BusyBox/Toybox/u-root），要么绑定单一语言/应用（python-build-standalone、Node SEA），要么是自解压/自挂载的完整文件系统（Nix bundle/Guix AppImage）——“本质仍是镜像，只是包装方式不同”。**最合理的“单文件”形态是：一个运行时二进制 + 一份共享只读 rootfs 镜像；ZeoKeel 目前已经接近这个形态（Go 二进制 re-exec 成 init + `sandbox.img`）。**

### 4.4 对 ZeoKeel 需求矩阵的结论

| ZeoKeel 能力 | bwrap/nsjail | Firecracker/Kata | gVisor | WASI | 单文件用户态 |
|---|---|---|---|---|---|
| bash 与任意 Linux 命令 | 可以（给 rootfs） | 可以（guest rootfs） | 可以（兼容性测试） | 不可以（无 bash/子进程） | 仅 BusyBox 类 |
| apt/pip/npm 安装 | 可以（写 upper/workspace） | 可以（写 guest disk） | 取决于兼容性 | 不可以 | 不可通用 |
| python3 + 科学/办公库 | 可以 | 可以 | 可以 | 极有限（需移植到 WASI） | python-build-standalone 单独可 |
| node + npm | 可以 | 可以 | 可以 | 无官方 Node WASI 用户态 | Node SEA 仅固定脚本 |
| pandoc/OfficeCLI/LibreOffice | 可以 | 可以 | 可以（需验证） | 不可以 | 各自是文件/二进制 |
| 任意脚本/服务 | 可以 | 可以 | 可以 | 不可以 | 不可通用 |
| 镜像体积变小 | 不变 | 不会（仍要 rootfs） | 不变 | 显著变小但能力大减 | 不一定变小 |

---

## 5. 方向 C：“多个沙箱叠加”与已有实现

“叠加”至少有四种含义，需要分开看：

### 5.1 类型一：把多个“层”合成一个沙箱的文件系统

- **overlayfs 多 lowerdir**：最直接。当前 `lower=rootfs/<sha>` 变成一个 lower 列表；每个层可以是 ext4/SquashFS/EROFS 挂载出来的目录。见 §3.2。
- **EROFS multi-device**：一个 metadata 树引用多个外部数据 blob（5.16+）；适合用一个设备/挂载展示合并后的文件系统，可用于 VM 的 virtio-blk/virtio-pmem；[EROFS merging](https://erofs.docs.kernel.org/en/latest/merging.html)。
- **composefs**：元数据与数据分离，内容寻址文件只存一次；通过 overlayfs 呈现；fs-verity 可选；[composefs](https://github.com/composefs/composefs)。
- **systemd-sysext/confext**：面向 immutable host 的 `/usr`、`/opt`（confext `/etc`）扩展；只 additive，无依赖求解；**不是通用软件打包框架**；[systemd-sysext](https://www.freedesktop.org/software/systemd/man/latest/systemd-sysext.html)。
- **OCI layer**：镜像分发层面的层；`overlayfs` 运行时拼接。当前 `sandbox.img` 是本体镜像中的一个文件；若要利用 OCI 增量层，需要拆成多个 Dockerfile COPY 层（或多个镜像）；见 §3.2。
- **Nix store**：构建/运行时的不可变 closure；[Nix store object](https://nix.dev/manual/nix/development/store/store-object)。

### 5.2 类型二：多个沙箱共享同一层

- 当前已经实现：所有沙箱共享只读 lower（以及其 page cache）；每个会话只有 upper，每用户只有 workspace。**这是“多个沙箱叠加/共享”的核心，且不需要额外技术。**
- composefs 在此之上能跨**不同镜像**共享内容（文件内容哈希相同只存一次），并共享 page cache；但需要 backing store、fs-verity、构建改造；对只有一个全量镜像的当前状态收益很小。

### 5.3 类型三：沙箱快照/分叉（snapshot/fork）

| 实现 | 能力 | 限制/备注 |
|---|---|---|
| **CRIU** | checkpoint/restore 进程树、内存映射、fd、IPC 等 | 依赖 `/proc`、ptrace、注入 parasite code；对内核/命名空间/设备有约束；不是面向不可信代码的隔离方案 [CRIU](https://criu.org/Checkpoint/Restore) |
| **gVisor checkpoint/restore** | `runsc checkpoint/restore` 保存进程状态到目录，可恢复；支持压缩、zero page、background restore 等 | 当前通过 raw `runsc` 命令；`--rootless` 不支持 save/restore；Docker 只能恢复到同一容器；[gVisor checkpoint](https://gvisor.dev/docs/user_guide/checkpoint_restore/) |
| **Firecracker snapshot** | 保存 guest memory + VMM 状态；可恢复/克隆；磁盘文件由用户管理 | 需要 KVM；快照文件是受信任的（未认证/加密）；网络连接不保证保持；同一 CPU/硬件兼容性约束；克隆恢复可能带来随机数/唯一性安全问题 [Firecracker snapshot](https://github.com/firecracker-microvm/firecracker/blob/main/docs/snapshotting/snapshot-support.md) |
| **Modal** | Filesystem/Directory/Memory 三种 Sandbox Snapshots；Filesystem 可 fork 多个；Memory snapshots 支持 gVisor/VM（推荐 VM），实验性 | 文件系统快照增量存储、可做 fork；Memory 快照 7 天过期、会终止沙箱、GPU 不支持、同实例类型等限制 [Modal snapshots](https://modal.com/docs/guide/sandbox-snapshots) |
| **E2B** | Pause/resume（默认 full：内存+文件系统）；可配置 filesystem-only；自动恢复 | 托管 Firecracker microVM；[E2B auto-resume 文档](https://docs.e2b.dev/sandbox/auto-resume) |
| **Vercel Sandbox** | 默认持久化：会话停止时保存文件系统，恢复时重建会话；支持 snapshot | 每次沙箱是 Firecracker microVM；进程不随会话保留；[Vercel Sandbox concepts](https://vercel.com/docs/sandbox/concepts) |
| **Cloudflare Sandbox SDK** | 容器快照：保存可写根文件系统，下一次实例从快照启动 | **只包含文件系统**，不含内存/进程/挂载；在 0.x 文档中未找到内存快照或 fork 支持；[Cloudflare snapshots](https://developers.cloudflare.com/sandbox/files/save-and-restore-a-workspace/) |
| **Daytona** | 容器或 Linux VM；VM 支持 pause/resume（保留内存）、fork（复制文件系统+内存）、memory snapshot；容器默认只共享宿主内核、不支持 pause/fork | [Daytona Linux sandboxes](https://www.daytona.io/docs/en/linux-sandboxes) |

**对 ZeoKeel：** 当前模型是“短生命周期 Exec（每次一个 init）”，没有长期运行进程，因此 CRIU/Firecracker memory snapshot/VM fork 的收益有限；它们改变的是**沙箱生命周期**（长期 VM、可暂停/分叉），属于产品模型决策，不是镜像压缩方案。若未来要做“员工常驻电脑/长任务”，再考虑；当前不要为了“叠加”引入。

### 5.4 类型四：沙箱套沙箱（nested）

理论上可行（在沙箱内再跑 bwrap/runsc），但会叠加 namespace/性能/安全策略复杂度，且当前每次 Exec 一个一次性沙箱没有必要。**不推荐。** 若本地代理工具本身需要沙箱，参考 Claude Code 的“在容器内再开 bwrap 需要 enableWeakerNestedSandbox”经验（其文档提到非特权容器内 bwrap 的限制，见 [sandbox environments](https://code.claude.com/docs/en/sandbox-environments)）；这意味着嵌套会引入额外兼容性坑。

### 5.5 AI coding agent 的业界实现（一手来源）

| 产品/组件 | 隔离实现 | 关键事实（官方） |
|---|---|---|
| **Claude Code 本地 Bash sandbox** | macOS Seatbelt；Linux/WSL2 bubblewrap + socat | 官方明确：“Bash sandboxing isn't a security boundary”；MCP server/command hooks 等仍在沙箱外；要更强边界需 container/VM/sandbox runtime [sandboxing](https://code.claude.com/docs/en/sandboxing)、[比较](https://code.claude.com/docs/en/sandbox-environments) |
| **Claude Code cloud sessions** | Anthropic 管理的隔离 VM | shell 命令与文件编辑在 VM；网络代理默认 allowlist；GitHub token 由沙箱外代理保管 [sandbox environments](https://code.claude.com/docs/en/sandbox-environments) |
| **OpenAI Codex CLI / 桌面端本地** | macOS Seatbelt；Linux/WSL2 bubblewrap；Windows native sandbox | Linux/WSL2 安装 `bubblewrap`；bwrap 缺失时回退到 bundled helper（要求 userns）；官方文档同样区分 sandbox 与 approval 策略 [Codex sandbox](https://learn.chatgpt.com/docs/sandboxing) |
| **OpenAI Codex Cloud** | OpenAI 托管的 VM + 已发布环境 | 每个 task 独立 workspace；默认环境 VM 2 vCPU/8GiB/8GiB 或 4 vCPU/16GiB/32GiB；文档未披露 hypervisor；环境发布时捕获 filesystem [Cloud environments](https://learn.chatgpt.com/docs/environments/cloud-environments) |
| **Gemini CLI** | Docker/Podman 容器；macOS Seatbelt；gVisor/runsc；LXC/LXD（实验） | `runsc` 需要 Docker + 配置；默认沙箱镜像为 `ghcr.io/google/gemini-cli:latest`；工作区目录同路径挂载；官方称 runsc 为最强隔离 [Gemini CLI sandbox](https://geminicli.com/docs/cli/sandbox/) |
| **GitHub Codespaces** | 专用 VM 上运行 dev container（Docker） | VM 为每个 codespace 独占；dev container 是开发环境，默认也不是针对不可信代码的强隔离边界 [Codespaces deep dive](https://docs.github.com/en/codespaces/about-codespaces/deep-dive) |
| **Modal Sandboxes** | gVisor 容器 或 KVM microVM（runtime 可选） | VM runtime 适合需要完整 Linux、Docker、FUSE、nested cgroup、最强隔离的负载 [Modal runtime](https://modal.com/docs/guide/runtime-and-platform)、[sandboxes](https://modal.com/docs/guide/sandboxes) |
| **Fly.io** | Firecracker microVM | 应用代码运行在 Firecracker microVMs；[Fly architecture](https://docs.fly.io/reference/architecture) |
| **E2B** | Firecracker microVM | 每个沙箱有独立 guest kernel；[E2B FAQ](https://docs.e2b.dev/faq/security-and-compliance) |
| **Vercel Sandbox** | Firecracker microVM | 每个沙箱独立 kernel/fs/network namespace；默认持久化文件系统；[Vercel concepts](https://vercel.com/docs/sandbox/concepts) |
| **Cloudflare Sandbox SDK 0.x** | 隔离的 Linux 容器（Durable Object） | 每个沙箱一个容器；文件系统、内存、网络隔离；快照只保存文件系统 [containers](https://developers.cloudflare.com/sandbox/sdk/concepts/containers/)、[snapshots](https://developers.cloudflare.com/sandbox/files/save-and-restore-a-workspace/) |
| **Daytona** | 默认容器（共享宿主内核）；可选 Linux VM（独立内核） | VM 支持 pause/resume、fork、memory snapshot；容器不支持 [Daytona](https://www.daytona.io/docs/en/linux-sandboxes) |

**业界观察：**

- 本地 coding agent 普遍采用**轻量 OS 沙箱**（bubblewrap/Seatbelt/Landlock 类）控制文件/网络访问，并明确它不是完整安全边界；对无人值守/不可信代码，推荐容器/VM。
- 云端 coding agent（Claude Code cloud、Codex Cloud、E2B、Vercel、Fly、Modal）几乎都用**托管 VM/microVM 或 gVisor**；这些方案仍然运行容器/镜像文件系统，**没有厂家把“每个沙箱做成一个单二进制用户态”作为通用方案**。
- 主流做法是“隔离运行时 + 镜像/层 + 快照/分支”，与“镜像文件变小”是正交问题。ZeoKeel 目前的 namespace+overlay 沙箱在自托管本地场景中已比 bwrap/Seatbelt 更严格（独立 userns、清空 caps、强制出网、cgroup），方向并不落后；需要优化的是用户态镜像本身。

---

## 6. 方向 D：抛弃沙盒的替代方案

### 6.1 选项与代价

| 替代方案 | 主要能力 | 会失去什么 | 安全边界怎么变 | 是否符合 ZeoKeel 约束 |
|---|---|---|---|---|
| **平台能力调用**（保留 `zeokeel-call` 桥，不执行任意 Linux 命令） | 通过受控工具生成文件、查数据、调用平台 API；离线、单 compose 都友好 | 任意 bash/apt/pip/npm、编译、任意脚本、任意 CLI、复杂格式转换；工具覆盖不到的需求要逐个开发 | 从“OS 隔离”转为“平台鉴权/参数校验”；需覆盖全部工具的注入/越权/资源限制 | 仅在产品愿意收敛到固定能力集时可行；与当前“AI 助理自由使用 Linux 环境”的定位冲突 |
| **远程沙箱服务**（E2B/Vercel/Modal/Cloudflare/Daytona 等） | 完整的隔离 Linux（Firecracker/gVisor/VM），有快照/暂停/分支 | 离线/单 compose、数据不出内网、无外部账号/网络、延迟/成本、合规审查 | 强（provider 的 VM/用户态内核边界），但信任转移到 provider 和网络链路 | 只适合作为**可选云模式**；不能作为当前离线交付的默认 |
| **宿主执行 + Landlock/seccomp** | 直接在宿主用户态运行工具，使用 Landlock 限制文件/网络、seccomp 限制 syscall | 文件系统虚拟化、rootfs 隔离、apt/npm 安装隔离；一旦策略不完整就能访问宿主文件/网络；不能安全开放 rootfs 写入 | 弱到中：只是 per-command 访问控制；seccomp 官方称“不是 sandbox”；Claude Code 也明确 Bash sandbox 不是安全边界 | 不适合运行不可信 LLM 代码；只能作为额外纵深防御 |
| **WASI 工具沙箱** | 以 Wasm/WASI 能力模型运行编译后的工具，启动快、无 ambient authority | bash/node/pandoc/LibreOffice/OfficeCLI/原生 pip 包；CPython 的 WASI 构建缺子进程/线程/网络限制；需要重写工具链 | 在 WASI 能力边界内强；但无法承载当前完整环境 | 只适合窄的 Python/Wasm 计算工具，不能替代完整助理环境 |
| **全 VM 隔离（Firecracker/Kata/Cloud Hypervisor）** | 独立内核、硬件虚拟化、snapshot/fork | 当前“单 compose + cgroup/userns/loop 宿主”的简洁交付；需要 KVM、guest kernel、镜像、运维 | 高（硬件虚拟化） | 属于“替换隔离运行时”而非“抛弃沙盒”；需要产品/客户安全合规驱动 |

### 6.2 详细分析

#### 6.2.1 平台能力调用

- ZeoKeel 已经有 `zeokeel-call` 桥和平台能力注册/鉴权（`internal/sandbox/README.md` §2：桥 socket、token、allowedCaps、审计）。
- 如果助理只需要“结构化办公/数据/流程”能力，可以把这些能力做成平台工具（例如文档生成、表格处理、查询），从而**不再需要通用 Linux 命令执行**，也就可以把 rootfs 缩成很小的运行时甚至无 rootfs。
- 但会失去：任意 `bash` 脚本、`git`/`npm`/`pip` 安装、任意 CLI、编译、通过组合工具解决长尾问题的能力；需要为每个场景开发并审计 capability。对“AI 助理能自己写脚本处理任意文件”的现状来说，这是重大产品降级。
- 安全边界：从“操作系统隔离”转为“平台 API 隔离”；需要保证每个 capability 的输入校验、权限、审计和资源限制都正确，不能再假设“沙箱内随便折腾”。

#### 6.2.2 远程沙箱

- 官方来源显示 E2B、Vercel 使用 Firecracker microVM，Modal 使用 gVisor/VM，Fly 使用 Firecracker，Cloudflare 使用容器；隔离质量普遍高于本地 namespace。
- 但当前约束是**离线、单 compose、镜像随本体发布、无 K8s**；远程服务需要网络、云账号、数据出境/合规和持续费用，也带来第三方 trust boundary。
- 如果要支持“云上高隔离模式”，可作为可选模块；但不建议改默认离线路径。

#### 6.2.3 宿主执行 + Landlock/seccomp

- 内核文档：Landlock 面向 unprivileged process，是“scoped access-control”，与 DAC/LSM 叠加；可限制文件系统、网络端口、IPC、能力/命名空间等（取决于内核版本）；[Landlock 文档](https://docs.kernel.org/security/landlock.html)。
- seccomp 文档明确：“System call filtering isn't a sandbox. It provides a clearly defined mechanism for minimizing the exposed kernel surface. It is meant to be a tool for sandbox developers to use.” [seccomp 文档](https://docs.kernel.org/userspace-api/seccomp_filter.html)。
- Claude Code 的实践也是把 bubblewrap/Seatbelt 作为降低风险的手段，并声明不是安全边界；对无人值守的 `--dangerously-skip-permissions` 会要求容器/VM/sandbox runtime（[Claude Code](https://code.claude.com/docs/en/sandbox-environments)）。
- 对 ZeoKeel：当前 AI 代码会 `apt-get`、`pip install`、写 `/tmp`/`/etc` 等；宿主执行+Landlock 需要给这些写权限，实际上就回到“需要 rootfs 隔离”；给不了就会**大量破坏现有能力**。不推荐。

#### 6.2.4 WASI

- WASI 是 capability-based sandbox：模块/组件默认没有 ambient authority，只能访问 host 显式授予的资源；[WASI](https://wasi.dev/)。
- CPython 官方文档：WASM 平台只提供 POSIX 子集；使用进程、线程、网络、信号或 IPC 的标准库模块要么不可用，要么行为不同；文件 I/O/权限/链接受限；WASI snapshot preview 1 只允许使用已有 fd 的 socket；[Python 3.16 文档](https://docs.python.org/3.16/library/intro.html)。
- PEP 816：CPython 自 3.11 支持 WASI（tier 3，3.13 起 tier 2）；当前各版本支持 WASI **0.1**；WASI 0.2 支持被跳过（直接面向 0.3）；0.2 才增加 socket 支持，0.3.1 才计划某种线程支持；[PEP 816](https://peps.python.org/pep-0816/)。
- Pyodide 是 CPython 到 WebAssembly/Emscripten 的移植，面向浏览器和 Node.js，带 JavaScript FFI 与 micropip；不是通用 Linux 用户态，也不提供 bash/node/pandoc/LibreOffice；[Pyodide](https://pyodide.org/en/stable/)。
- 因此 WASI 只适合“把明确允许的工具（例如纯 Python 数据分析）编译成 Wasm”的窄场景；无法作为 ZeoKeel 助理的通用执行环境。

#### 6.2.5 全 VM 隔离（Firecracker/Kata）

- Firecracker 官方规范给出的是 host 启动 microVM 的最优情况：在 M5D.metal/M6G.metal、guest OS 为 Firecracker-tuned kernel、最小 rootfs 的前提下，从 InstanceStart 到 guest init ≤125ms，VMM 内存开销 ≤5MiB（1 vCPU/128MiB）。这**不是**“每条 AI 命令启动一次”的端到端时延；实际还包括 rootfs、网络、工具启动和命令本身。
- 需要 KVM、guest kernel、rootfs、jailer；与当前宿主前置条件（cgroup v2 + userns + loop）不同。若采用，属于交付形态的大改（单 compose 之外增加 VM 管理、镜像/内核版本、快照存储），应作为独立产品决策。
- gVisor/VM 都是把“隔离”变强，不是把 rootfs 变小；如果老板/客户的驱动力是“镜像大”，不应先动运行时。

### 6.3 什么情况下才值得“抛弃”当前 rootfs 方案

满足以下之一（越靠前越成立）：

1. **产品不再需要任意 Linux 命令**：助理只做固定能力（平台数据库、文档生成、受控计算），可以改为 capability 调用/WASI；此时 rootfs 可以大幅缩小甚至消失，但这是产品重构。
2. **可以接受远程沙箱**：放弃离线/单 compose/数据不出内网，换取托管 VM 隔离；仅作为可选云模式。
3. **安全/合规要求迫使内核级隔离**：客户明确要求 gVisor/VM（如不可信多租户），且宿主可提供 KVM；此时更换运行时，但 rootfs 依旧存在。
4. **重工具可以外移**：Office/PDF/字体等由平台服务或远程服务提供，沙箱只剩小运行时；但会失去离线自包含和用户安装能力。

否则：**保留当前 namespace+overlay 沙箱，优化 rootfs 格式/分层/包集合**。在当前需求下，“抛弃沙箱”不是合理默认。

---

## 7. 对比总表

### 7.1 只读镜像形态

| 方案 | 本次体积（旧 1.49GB 产物） | 解压后/运行时磁盘 | 再到 OCI 层 | 是否需要 loop | 内核要求 | 主要优点 | 主要风险/成本 |
|---|---:|---|---|---|---|---|---|
| ext4（现状） | 1.49GB【实测】 | 1.49GB 文件 | gzip -6 484MB；zstd -6 418MB；zstd -19 353MB【实测估算】 | 是 | 现有 | 成熟；可 resize；upper/workspace 已是 ext4 | 解压后磁盘最大；宿主 loop 前置 |
| SquashFS zstd-15 | 437MB【实测】 | 437MB 镜像 + 解压读 | gzip 436MB；zstd -6 435MB【实测估算】 | 是 | 任意支持 SquashFS 的 Linux | 目前 zstd 方案最小、构建快、实现简单 | 仍依赖 loop；随机读解压；无 multi-device/file-backed |
| SquashFS xz | 405MB【实测】 | 405MB 镜像 | 未测（已高度压缩） | 是 | 同上 | 最小 | 解压 CPU 更高；xz 可调参数 |
| EROFS zstd-15（4K cluster） | 559MB【实测】 | 559MB 镜像 + 按需解压 | 未测 | 可不用（6.12+ file-backed）；否则 loop | Zstd 6.10+；file-backed 6.12+；metadata comp. 6.17+ | 容器/镜像原生设计；未来 multi-device/dedup/页共享 | 当前压缩率不如 SquashFS；file-backed 需新内核/配置 |
| EROFS zstd-15（128K cluster） | 495MB【实测】 | 495MB | 未测 | 同上 | 同上 | 体积改善；适合作为长期 EROFS 路线 | 读放大/解压块更大；仍需验证 |
| 多只读层（base+python+node+office+fonts） | 总量≈单层；增量更新更小 | 各层共享 page cache | 每层可单独成为 Docker 层 | 取决于层格式 | overlayfs 多 lower | 可选组件、增量升级、冷启动局部性 | 层构建/文件归属/whiteout 复杂；首装总量不减（全部需要时） |
| composefs | 取决于 backing store 去重；不单文件 | 文件存储 + EROFS metadata | 不直接是 OCI 层 | 可用 loop/EROFS；需要 mount helper | overlayfs + EROFS + 可选 fs-verity | 跨镜像内容去重、page cache 共享、完整性校验 | 需要重构存储/构建；单镜像收益小；fs-verity/运维复杂 |

### 7.2 运行时/隔离方案（含用户要求的所有维度）

> 体积列：运行时二进制/发布物 + 是否仍需 rootfs。启动列：标注官方/实测/未核实。隔离强度为定性判断（基于官方文档）；运维复杂度为工程判断（估计）。

| 方案 | 体积（运行时 + 用户态） | 启动时间 | 隔离强度 | 所需权限 | Debian 全量用户态 | 成熟度 | 运维复杂度 | 对 ZeoKeel 的适用性 |
|---|---|---|---|---|---|---|---|---|
| **现状：userns+overlay+ext4** | 运行时=ZeoKeel 自带；rootfs 1.49GB 旧产物 / 约 2GB 当前估计【仓记/估计】 | 未核实 | 中（共享宿主内核；userns、caps 清空、强制出网） | 容器 root + SYS_ADMIN/NET_ADMIN/SYS_RESOURCE 等；宿主 cgroup v2/userns/loop | 是 | 仓库已实现；内核特性成熟 | 低–中（单 compose） | 当前基线；继续优化 rootfs |
| **压缩只读 lower（SquashFS/EROFS）+ 现有 init** | 运行时不变；rootfs 437MB/495MB/559MB【实测】 | 未核实（挂载一次，冷读解压） | 同现状 | 同现状；EROFS file-backed 可去掉 loop 要求（6.12+） | 是 | SquashFS 成熟；EROFS 文件系统成熟，file-backed 较新 | 低（mount helper + 构建改动） | **短期首选**；见 §8 |
| **bubblewrap** | 80KB 运行时【实测】；rootfs 仍需 1.3–2GB | 约 15ms/次（仅 bwrap+true）【实测】 | 中（策略由调用方定义；不是完整 sandbox policy） | 非特权 userns；无 setuid | 是（需 bind/chroot rootfs） | 成熟（Flatpak 等） | 低运行时/中策略（cgroup、出网、桥需另做） | 不值得替换自研 init |
| **nsjail** | 运行时单产物（大小未核实）；rootfs 仍需 | 未核实 | 中–高（namespaces + seccomp + cgroup） | userns 或 root | 是 | 成熟（开源，Google 启动的项目；非官方 Google 产品） | 中–高（Kafel 策略/配置/网络） | 功能重叠，不解决体积；不换 |
| **proot** | 92,720 B 包 / 232KB 安装【包元数据】；rootfs 仍需 | 未核实；ptrace 开销（估计） | **低（非安全边界；无 guest kernel）** | 无 | 是（路径翻译，host 资源可见） | 成熟但 niche | 低 | 不可用于不可信代码 |
| **gVisor runsc** | 发行包 65,967,251 B【官方】；需 rootfs + gvisor-bin 等 | 未核实 | 高（用户态内核；KVM/systrap） | 正常需 root；rootless 有 create/save/restore/网络/cgroup 限制 | 是（Linux ABI，兼容性测试） | CNCF sandbox project；生产使用 | 高（shim/OCI/cgroup/兼容性） | 安全增强选项；不解决体积 |
| **Firecracker** | VMM 发布包 7,848,623 B【官方】；另需 kernel+rootfs | ≤125ms 到 guest init（官方规范，最优环境） | 高（硬件虚拟化） | KVM + jailer（root）；需 /dev/kvm | 是（guest Debian + 内核） | AWS 生产；活跃 | 很高（VM 生命周期/网络/快照/内核） | 改变执行模型与交付；不做短期 |
| **Cloud Hypervisor** | 单 VMM 二进制；另需 kernel+rootfs | 未核实 | 高 | KVM/MSHV；host kernel ≥6.8（官方） | 是 | 活跃 | 很高 | 同 Firecracker，不考虑 |
| **QEMU microvm** | qemu-system 二进制；另需 kernel+rootfs | 未核实 | 高 | KVM | 是 | QEMU 成熟；microvm 是机器类型 | 很高 | 通用但重 |
| **Kata Containers** | runtime/agent/kernel/rootfs 多组件；大小未核实 | 未核实 | 高（VM） | KVM；containerd/CRI 生态 | 是 | 成熟（活跃开源社区） | 很高（K8s/containerd 生态） | 不符合单 compose |
| **Wasmtime/WASI** | CLI tar.xz 11,911,452 B【官方】；应用为 wasm；无 Debian 用户态 | 未核实（估计 ms 级） | 高（WASI 能力模型内） | 无需 root | **否**（需重写/编译） | Wasmtime 活跃；WASI 规范演进中 | 中（工具链/移植） | 仅窄工具 |
| **Landlock + seccomp** | 无运行时/无镜像；宿主程序 | 不适用 | 中/低（per-command 访问控制；seccomp 不是 sandbox） | 非特权 | 否（不是隔离的 Debian 环境） | 内核特性；策略 DIY | 低–中 | 仅纵深防御，不替代 |
| **远程沙箱**（E2B/Vercel/Fly/Modal/Cloudflare/Daytona） | 本地几乎无体积；服务在云端 | 网络 + provider 启动（未核实） | 高（Firecracker/gVisor/VM/容器，按 provider） | 云账号/网络/数据合规 | 是（按镜像） | 商业服务，成熟度不一 | 依赖外部；本地低、整体高 | 仅可选云模式；违背当前离线单 compose 默认 |

**数字属性说明：**

- “1,490,071,552 B / 437,092,352 B / …”=【实测】旧 1.49GB 产物；
- 125ms、65,967,251 B、7,848,623 B、11,911,452 B、67,613,864 B、34,798,980 B =【官方】；
- 约 2.0GB、470MB LibreOffice =【仓记/ADR-458 及构建记录】；
- “启动未核实”= 没有查到官方统一数据，也没有本机测量；“估计”字段不能当作承诺。

---

## 8. 针对 ZeoKeel 的分阶段建议

### 8.1 短期（不改沙箱架构，0–1 个发布周期）

**目标：先把体积量化，再以最小改动换掉 ext4 只读 lower。**

1. **重建并记录真实大小（P0）**
   - 按当前 `deploy/rootfs/build-rootfs.sh` 默认清单（含 ADR-458 项）生成新的 `sandbox.img`，记录文件大小、`/etc/zeokeel-rootfs-release`、包清单、构建耗时。
   - 注意当前工作区 `rootfs-img/rootfs.img` 是旧产物；不要让 1.3GB/1.49GB 继续作为决策依据。
2. **只读 lower 换压缩文件系统（P1）**
   - 推荐顺序：
     - 若想**改动最小、体积最小、保留 loop**：`SquashFS zstd-15`（437MB 实测；现有 `attachReadOnlyExt4` 泛化为按镜像类型挂载；`sandbox-mount` 仍只读挂载到 `/run/zeokeel/sandbox/<sha>`）。
     - 若更看重**去掉 loop 前置、未来 multi-device/去重**：`EROFS zstd`（先按 128KiB cluster 构建；目标宿主内核 ≥6.12 时尝试 file-backed mount，旧内核回退 loop）。
   - 关键实现点：
     - `deploy/rootfs/build-rootfs.sh` 新增 `--format sqfs` / `--format erofs`（在现有第 5 步用 `mksquashfs`/`mkfs.erofs` 替代 `mkfs.ext4`，保留版本/校验/reproducible 处理）；
     - [`internal/sandbox/host_init.go`](../../internal/sandbox/host_init.go) 的 `attachReadOnlyExt4`/`MountSandboxImage` 按文件魔数或显式类型挂载；`sandbox-mount` 的帮助/doctor 检查同步；
     - [`deploy/Dockerfile`](../../deploy/Dockerfile) 仍复制 `/app/sandbox.img`，只需保证格式匹配；
     - init 里的 overlay `lower`、upper/workspace/cgroup/egress/bridge 不动。
   - 验收：`runtime doctor`、`runtime selftest`（python/node）、ADR-458 的 officecli/soffice/OCR 验收、真实沙箱集成测试、安装/升级/回滚；特别验证 xattr、权限、硬链接/符号链接、`sandbox-traverse`。
   - 风险：压缩只读层的冷读/解压开销未测；lower 中已有 root 属主文件的只读语义和 copy-up 限制仍然存在（与格式无关）；SquashFS/EROFS 工具在构建机需要安装，客户机不需要。
3. **保持 ext4 upper/workspace 不变**：不要把 upper/workspace 迁到只读镜像里；每次 Exec 的会话 upper、每用户 quota、cgroup 逻辑保持不变。
4. **短期不要做的**：eStargz/Nydus/SOCI、composefs、Nix、WASI、Firecracker/Kata、gVisor、把 rootfs 拆成多个镜像。这些要么需要不同交付架构（containerd/registry/KVM），要么不解决当前问题。
5. **包体优化（需产品确认，不夹带）**：
   - 先量化每个默认包的 `.deb` 大小和运行时使用率；可考虑拆分/可选 LibreOffice、OfficeCLI、重型字体等，而不是默认全量。但 ADR-458 已把 OfficeCLI/LibreOffice 设为默认（用户决策），任何默认包改动必须显式确认。
   - 不建议以“去掉办公能力”作为纯技术优化。

**迁移成本估计：** 低–中。仅构建脚本、挂载 helper、Docker/验收/文档与测试；不需要改 `Exec`/clone/cgroup/egress/bridge 语义。主要工作是确保镜像格式不丢元数据、所有工具能用。

### 8.2 中期（分层、按需、增量，约 1–2 个版本）

**触发条件：** 出现多个 runtime 画像/可选组件；或升级频繁、每次重建都要重拉巨大单层；或希望去掉 loop；或镜像数量/变体增多需要去重。

1. **只读层拆分**：`base`、`python`、`node`、`office`、`fonts`（可选层），每层一个 SquashFS/EROFS 文件；`sandbox-mount` 逐个只读挂载；init 的 overlay lower 改为层列表；每个沙箱仍只有一个 upper。
2. **按画像选择层**：例如 `minimal`（base）、`coding`（base+python+node）、`office`（base+python+office+fonts）、`full`。**如果所有 runtime 都是 full，拆分不减少首次卷大小**，收益只在可选层和增量层缓存。
3. **可选镜像/层如何交付（待决策）**：当前约束是“单 compose、三镜像”。可选重层/镜像会增加 compose 服务或发布资产；是否允许改变“三镜像”约束需要用户/运维决策。
4. **增量更新**：Dockerfile 把每个层文件作为独立 `COPY` 层（各自一个 OCI layer），修改单层只需重拉该层；层内文件保持确定性。首装仍会拉全部层。
5. **去掉 loop（可选）**：目标宿主内核 ≥6.12 且 `CONFIG_EROFS_FS_BACKED_BY_FILE=y` 时，EROFS file-backed mount；否则回退 loop。需要更新 `doctor` 和部署前置说明。
6. **composefs 评估**：仅当出现多个 rootfs 变体并需要跨镜像内容去重/完整性校验时做原型；它要求真实文件 backing store、fs-verity、mount helper，短期不引入。
7. **OCI 压缩算法**：在目标 Docker/registry 上验证 zstd OCI 层；如果只能用 gzip，SquashFS 单层的 gzip 约 436MB（旧产物），ext4+gzip 484MB；如果能用 zstd，ext4+zstd-19 在旧产物上更小。不要假设“换 SquashFS 一定减小下载”。

**迁移成本估计：** 中。需要重构 rootfs 构建（按包组/文件归属分层）、层清单/版本、`sandbox-mount` 多镜像、overlay lower 列表、测试矩阵；主要风险是层冲突/whiteout、升级回滚、可选镜像交付拓扑。建议先做小规模原型（两层：base+office）并测冷读/启动。

### 8.3 长期（是否换运行时/单二进制/WASI）

1. **gVisor**：只有在需要比“共享内核 namespace”更强的隔离（尤其不可信多租户/内核攻击防护）时考虑；保留同一 rootfs（不缩小），需验证 runsc 多文件安装、rootless 限制、Docker/OCI、网络/资源视图兼容；迁移成本高。
2. **Firecracker/Kata**：只有在客户合规要求硬件虚拟化、产品转向长生命周期 VM/快照/分支、且宿主可提供 KVM 时考虑；当前 per-Exec 模式不适合直接照搬；需要重新设计镜像/网络/存储/生命周期；迁移成本很高。
3. **WASI**：只有在产品把执行面缩小到“可编译为 Wasm 的固定工具/纯 Python 分析”时考虑；当前 CPython WASI 缺子进程/线程/网络限制，无法承载 bash/node/pandoc/LibreOffice；不要作为完整助理的迁移路径。
4. **单二进制**：接受“运行时单文件 + 共享镜像”作为最合理形态；不要追求把 Debian 用户态塞进单个可执行文件。若未来某个固定工具（如 OfficeCLI/pandoc/Python-only）需要单独分发，可用 python-build-standalone、Node SEA 或 Nix bundle/Guix AppImage 做工具级打包，但不是整个沙箱。
5. **何时“抛弃”rootfs**：见 §6.3；核心判据是产品是否还需要任意 Linux 命令/生态，而不是镜像大小。

**迁移成本/风险总览：**

| 路线 | 迁移成本 | 主要风险 | 何时做 |
|---|---|---|---|
| 压缩只读 lower | 低–中 | 冷读性能、元数据/权限兼容、旧内核无 file-backed | 短期，立即 |
| 多只读层 + 按需 | 中 | 层构建/whiteout/版本/可选项交付 | 出现可选组件或升级压力时 |
| composefs | 高 | backing store、fs-verity、挂载链、运维 | 多镜像变体共享内容时 |
| gVisor | 高 | 兼容性、rootless 限制、性能、多文件安装 | 安全模型升级时 |
| Firecracker/Kata | 很高 | KVM/内核/生命周期/快照/网络；改变交付 | 合规/长会话/VM 模型需求时 |
| WASI/能力化 | 高（产品重构） | 能力缺失、生态/库移植、体验降级 | 产品确定不跑任意命令时 |

---

## 9. 仍需用户决策 / 未决问题

1. **当前真实镜像大小**：是否接受先按当前默认清单重建并测量？是否需要把 1.3GB/1.49GB 的旧产物从讨论中排除？（建议：是。）
2. **优化目标排序**：更关心“首次拉取/下载体积”、“容器解压后磁盘占用”、“升级时的增量下载”、还是“每个命令的冷启动/内存”？不同目标对应不同方案（见 §8.1 的压缩数字）。
3. **是否保留默认全量办公能力**：LibreOffice/OfficeCLI/中文字体/OCR 是否仍是默认（ADR-458 已定）？若允许部分能力按租户/按需开启，分层与可选镜像的价值显著上升。
4. **只读 lower 格式选择**：SquashFS zstd（改动小、当前实测最小）vs EROFS（面向无 loop/multi-device/长期，当前体积略大）；是否接受把宿主前置升级到内核 ≥6.12 以换取 file-backed EROFS？
5. **是否允许可选镜像/额外 compose 服务**：当前“单 compose、三镜像”约束是否可放宽，以便把 office/OCR 等重层做成可选镜像？如果不可，分层只能在同一镜像内通过 Docker 层/按需挂载实现。
6. **安全模型**：是否需要防御“内核级/容器逃逸级”不可信代码？若是，评估 gVisor/VM 的优先级会高于体积优化；当前 userns + caps 清空是否已满足合规？
7. **是否允许远程/云沙箱作为可选模式**：会改变离线、数据边界和成本；若永远不允许，可排除 E2B/Vercel/Modal 等整条路线。
8. **“任意 Linux 命令”是否是产品承诺**：若必须保留，则“抛弃沙箱/纯 WASI/能力化”不成立；若可收敛，需列出必须保留的工具清单（bash? Python? Node? Office 转换?）再评估。

---

## 10. 本机实测方法与环境（可复现性说明）

- 被测镜像：`/data/zeokeel/rootfs-img/rootfs.img`（工作区旧产物，sha256 见同目录 `.sha256`，2026-12-18 10:59；1,490,071,552 B）。
- 环境：Linux 7.0.0-48-generic，48 CPU（本次容器）；bubblewrap 0.11.1；`erofs-utils 1.9`（Debian 包 1.9.1-1）；`squashfs-tools` 的 `mksquashfs`；`gzip`/`zstd` 系统包。
- 文件树提取：`debugfs -R "rdump / /tmp/.../root" rootfs.img`（未挂载镜像；仅用于目录树体积/压缩对比，未验证设备节点、xattr、ACL、硬链接等完整语义）。
- 体积命令：
  - `mksquashfs root root.sqfs.zstd15 -comp zstd -Xcompression-level 15 -noappend -quiet -processors 8`
  - `mksquashfs root root.sqfs.xz -comp xz -noappend -quiet -processors 8`
  - `mkfs.erofs -z zstd,level=15 root.erofs.zstd15 root`
  - `mkfs.erofs -z zstd,level=15 -C 131072 root.erofs.zstd15c128k root`
  - `mkfs.erofs -z lz4hc,level=12 root.erofs.lz4hc root`
  - `gzip -6 -c rootfs.img | wc -c`；`zstd -6 -T8 -c rootfs.img | wc -c`；`zstd -19 -T8 -c rootfs.img | wc -c`
  - 对 SquashFS 镜像再次 `gzip -6`/`zstd -6` 模拟 OCI 层再压缩。
- 启动命令：循环 50 次 `bwrap --ro-bind /usr /usr --ro-bind /bin /bin --ro-bind /lib /lib --ro-bind /lib64 /lib64 --proc /proc --dev /dev --unshare-pid /bin/true`，总计 763,318,272 ns；未包含 rootfs 挂载、init 逻辑、命令自身耗时。
- 重要限制：以上**不是**当前 2GB 产物的测量，也不是生产挂载/性能/安全验收；SquashFS/EROFS 的运行时冷读、解压吞吐、overlay copy-up、xattr 语义均需在真实 compose 环境中用 `runtime selftest`、办公验收与集成测试另行验证。

---

## 11. 一手来源索引

**内核/文件系统/镜像格式**

- [Linux 内核 EROFS 文档](https://docs.kernel.org/filesystems/erofs.html)
- [EROFS Features and Comparison（含版本门槛、压缩/去重/file-backed/fscache）](https://erofs.docs.kernel.org/en/latest/features.html)
- [EROFS Native sub-filesystem merging（multi-device/fscache）](https://erofs.docs.kernel.org/en/latest/merging.html)
- [Linux 内核 SquashFS 文档](https://docs.kernel.org/filesystems/squashfs.html)
- [Linux 内核 Overlay Filesystem 文档（多 lower、data-only lower、嵌套等）](https://docs.kernel.org/filesystems/overlayfs.html)
- [composefs 官方仓库](https://github.com/composefs/composefs)
- [systemd-sysext / confext 官方手册](https://www.freedesktop.org/software/systemd/man/latest/systemd-sysext.html)
- [eStargz / Stargz Snapshotter 官方仓库](https://github.com/containerd/stargz-snapshotter)
- [Nydus 官方仓库](https://github.com/dragonflyoss/nydus)
- [SOCI Snapshotter 官方仓库](https://github.com/awslabs/soci-snapshotter)
- [Nix store object（不可变闭包）](https://nix.dev/manual/nix/development/store/store-object)
- [nix bundle 官方手册](https://nix.dev/manual/nix/latest/command-ref/new-cli/nix3-bundle.html)
- [GNU Guix pack 官方手册](https://guix.gnu.org/manual/devel/en/html_node/Invoking-guix-pack.html)
- [Reproducible Builds](https://reproducible-builds.org/)

**运行时/隔离**

- [bubblewrap 官方 README](https://github.com/containers/bubblewrap)
- [nsjail 官方 README](https://github.com/google/nsjail)
- [proot(1) Debian man page](https://manpages.debian.org/testing/proot/proot.1.en.html)
- [gVisor 平台指南](https://gvisor.dev/docs/architecture_guide/platforms/)
- [gVisor Rootless](https://gvisor.dev/docs/user_guide/rootless/)
- [gVisor 安装（多文件发行说明）](https://gvisor.dev/docs/user_guide/install/)
- [gVisor Checkpoint/Restore](https://gvisor.dev/docs/user_guide/checkpoint_restore/)
- [Firecracker 官方仓库](https://github.com/firecracker-microvm/firecracker)
- [Firecracker 官方规格（启动/开销）](https://github.com/firecracker-microvm/firecracker/blob/main/SPECIFICATION.md)
- [Firecracker Snapshotting](https://github.com/firecracker-microvm/firecracker/blob/main/docs/snapshotting/snapshot-support.md)
- [Cloud Hypervisor 官方仓库](https://github.com/cloud-hypervisor/cloud-hypervisor)
- [QEMU microvm 机器类型](https://www.qemu.org/docs/master/system/i386/microvm.html)
- [Kata Containers 官方仓库](https://github.com/kata-containers/kata-containers)
- [Wasmtime 官方文档](https://docs.wasmtime.dev/)
- [WASI 官网](https://wasi.dev/)
- [CPython WebAssembly 平台说明](https://docs.python.org/3.16/library/intro.html)
- [PEP 816 – WASI Support](https://peps.python.org/pep-0816/)
- [Pyodide 官网](https://pyodide.org/en/stable/)
- [Node.js Single Executable Applications](https://nodejs.org/docs/latest-v26.x/api/single-executable-applications.html)
- [Python Build Standalone](https://docs.astral.sh/python-build-standalone/)
- [BusyBox About](https://busybox.net/about.html)
- [Toybox About](https://landley.net/toybox/about.html)
- [u-root 官方 README](https://github.com/u-root/u-root)
- [Landlock 内核文档](https://docs.kernel.org/security/landlock.html)
- [seccomp BPF 内核文档](https://docs.kernel.org/userspace-api/seccomp_filter.html)
- [CRIU Checkpoint/Restore](https://criu.org/Checkpoint/Restore)

**业界 AI agent 沙箱实现**

- [Claude Code Bash sandboxing](https://code.claude.com/docs/en/sandboxing)
- [Claude Code 沙箱环境比较](https://code.claude.com/docs/en/sandbox-environments)
- [OpenAI Codex sandboxing](https://learn.chatgpt.com/docs/sandboxing)
- [OpenAI Codex Cloud environments](https://learn.chatgpt.com/docs/environments/cloud-environments)
- [OpenAI Codex Cloud](https://learn.chatgpt.com/docs/cloud)
- [Gemini CLI Sandboxing](https://geminicli.com/docs/cli/sandbox/)
- [GitHub Codespaces Deep dive](https://docs.github.com/en/codespaces/about-codespaces/deep-dive)
- [Modal Sandboxes](https://modal.com/docs/guide/sandboxes)
- [Modal Runtime & Platform](https://modal.com/docs/guide/runtime-and-platform)
- [Modal Sandbox Snapshots](https://modal.com/docs/guide/sandbox-snapshots)
- [Fly.io Architecture](https://docs.fly.io/reference/architecture)
- [E2B 安全与合规 FAQ（Firecracker）](https://docs.e2b.dev/faq/security-and-compliance)
- [Vercel Sandbox Concepts](https://vercel.com/docs/sandbox/concepts)
- [Cloudflare Sandbox SDK Container runtime](https://developers.cloudflare.com/sandbox/sdk/concepts/containers/)
- [Cloudflare Sandbox 文件系统快照](https://developers.cloudflare.com/sandbox/files/save-and-restore-a-workspace/)
- [Daytona Linux Sandboxes](https://www.daytona.io/docs/en/linux-sandboxes)

**官方发布资产（用于体积数字；截至 2027-01-02）**

- [gVisor 最新 x86_64 发行包](https://storage.googleapis.com/gvisor/releases/release/latest/x86_64/gvisor.tar.zstd)（65,967,251 B）
- [Firecracker Releases](https://github.com/firecracker-microvm/firecracker/releases)（v1.19.0 x86_64 tgz 7,848,623 B）
- [Wasmtime Releases](https://github.com/bytecodealliance/wasmtime/releases)（v52.0.1 CLI tar.xz 11,911,452 B）
- [python-build-standalone Releases](https://github.com/astral-sh/python-build-standalone/releases)（20261215；CPython 3.13.18 install_only x86_64 tar.gz 67,613,864 B）
- [Node.js v26.15.0 Linux x64 发行包](https://nodejs.org/dist/v26.15.0/node-v26.15.0-linux-x64.tar.xz)（34,798,980 B）

**仓库内依据**

- [`internal/sandbox/README.md`](../../internal/sandbox/README.md)（运行模型、lower/upper/workspace、网络、桥、已知限制）
- [`deploy/rootfs/README.md`](../../deploy/rootfs/README.md)（构建、rootfs 内容、loop 限制）
- [`deploy/rootfs/build-rootfs.sh`](../../deploy/rootfs/build-rootfs.sh)（当前默认包清单与构建步骤）
- [`docs/spec/19-decisions.md`](../spec/19-decisions.md)（ADR-225/455/458/461/462）
- [`deploy/Dockerfile`](../../deploy/Dockerfile)（镜像内置 `/app/sandbox.img`）
- [`cmd/zeokeel/runtime_host.go`](../../cmd/zeokeel/runtime_host.go)、[`internal/sandbox/host_init.go`](../../internal/sandbox/host_init.go)（`sandbox-mount` 与 loop 挂载实现）
