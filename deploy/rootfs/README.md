# 沙箱 rootfs 构建（开发者文档）

该目录构建沙箱的用户态根文件系统。**产物是 `sandbox.img`（SquashFS + zstd 单层只读镜像），只作为 ZeoKeel 本体镜像的构建输入**，不单独发布，也不面向用户手工导入（ADR-558）。

- 运行方式：本体镜像内置 `/app/sandbox.img`；容器启动代码只读 loop 挂载到 `/run/zeokeel/sandbox/<sha256>`，作为沙箱 overlay 的 `lowerdir`；不落宿主机、不解压碎文件。
- 用户侧：`docker compose up -d` 时镜像自动携带；没有手工导入/列出 rootfs 的步骤，rootfs 也不落宿主机目录。
- 升级：rootfs 变化随本体镜像版本发布；修改包清单后需重建 sandbox.img、重建并推送本体镜像。

## 环境要求

- 构建机：Linux，root（chroot 安装软件包）、网络、`curl`、`tar`、`xz`、`chroot`、`go`、`squashfs-tools`（`mksquashfs`）。
- 不需要 Docker；客户机不需要网络（镜像从仓库拉取即可）。
- 目标架构：v1.0.0 只发布 `amd64`；`--arch amd64` 为默认值。

## 构建（统一通过 CMake）

```bash
cmake -S . -B build
# 生成 SquashFS + zstd 单层只读镜像（本体镜像构建输入）
sudo cmake --build build --target sandbox-image

# 输出：sandbox-img/sandbox.img 与 sandbox-img/sandbox.img.sha256
# 等价于 deploy/rootfs/build-rootfs.sh --format img --out sandbox-img/sandbox.img（由 CMake 目标调用）
# 也可用 -DZEOKEEL_SANDBOX_IMAGE=<路径> 指定输出文件
```

然后构建本体镜像，把 sandbox.img 作为 named build context 注入（见 `deploy/Dockerfile`）：

```bash
docker buildx build \
  --build-context sandbox-img=sandbox-img \
  -f deploy/Dockerfile \
  --platform linux/amd64 \
  --build-arg VERSION=v1.0.0 --build-arg COMMIT=$(git rev-parse --short HEAD) \
  --build-arg SOURCE_DATE_EPOCH=$(git log -1 --format=%ct) \
  -t ghcr.io/zeokeel/zeokeel:v1.0.1 .
```

`deploy/Dockerfile` 的 `COPY --from=sandbox-img sandbox.img /app/sandbox.img` 要求 named context 目录下的文件名是 `sandbox.img`。`sandbox-image` 目标直接输出该文件；若单独用脚本的 `--out-dir` 调试，记得按需改名为 `sandbox.img`。

`--format tar` 仅用于本地调试/兼容，通过 CMake 目标 `sudo cmake --build build --target sandbox-rootfs-tar` 构建（输出到 `build/rootfs/zeokeel-rootfs.tar`，可用 `-DZEOKEEL_ROOTFS_TAR=<路径>` 覆盖），不是本版的交付与镜像构建路径。镜像**不会**在构建期解压 rootfs，也不会把它写到宿主机。

## rootfs 内容

`DEFAULT_PACKAGES`（见 `build-rootfs.sh`）包含：

- 基础：bash、python3/python-is-python3、python3-pip/venv、ca-certificates、curl、wget、git、openssh-client、procps、less、unzip/zip/xz/bzip2、file、jq、sqlite3、tzdata、ripgrep、poppler-utils、pandoc、fonts-noto-cjk、fontconfig；
- 办公：python3-pandas、python3-openpyxl、python3-docx、python3-matplotlib、python3-pypdf、python3-xlsxwriter、python3-pil、python3-lxml、python3-typing-extensions；`python-pptx` 按 `pip-requirements.txt` 哈希锁定安装；
- 运行时：Node 26.15（npm/npx）、corepack（pnpm、yarn）、uv/uvx（按 `sources.lock` 校验）；
- 沙箱桥：`zeokeel-call`（`build-call-client.sh`）；
- 版本标记：`/etc/zeokeel-rootfs-release`（doctor 的 `base-image`/`base-image-tools` 检查读取）。

额外系统包：

```bash
sudo ROOTFS_EXTRA_PACKAGES="build-essential" \
  cmake --build build --target sandbox-image
```

额外 pip 包（apt 没有时才用）：`ROOTFS_EXTRA_PIP_PACKAGES`。

镜像内默认软件源：npm → `registry.npmmirror.com`，pip/uv → 阿里云 PyPI，apt → 中科大 Debian 镜像；构建时可用 `ROOTFS_NPM_REGISTRY`、`ROOTFS_PYPI_INDEX`、`ROOTFS_DEBIAN_MIRROR` 覆盖。来源与校验和锁定在 `sources.lock`、`pip-requirements.txt`。

## 构建过程

`build-rootfs.sh` 采用 bootstrap 方法（不使用 Docker）：

1. 下载并校验 debuerreotype 官方 Debian trixie slim rootfs；
2. 解压到临时目录，chroot 内 apt 安装 `DEFAULT_PACKAGES`/扩展包并执行构建内校验；
3. 放入 Node、corepack、uv/uvx 与 `zeokeel-call`，写默认软件源与 `/etc/zeokeel-rootfs-release`；
4. 清理 apt 缓存/日志、卸载挂载、归一属主权限与 mtime；
5. `--format img` 用 `mksquashfs <rootfs 目录> ... -comp zstd -Xcompression-level 15 -mkfs-time <SOURCE_DATE_EPOCH> -all-time <SOURCE_DATE_EPOCH>` 生成 SquashFS + zstd 单层只读镜像，并写 `.sha256`。

固定 `SOURCE_DATE_EPOCH` 与 `--cache-dir` 可复用下载缓存；`-mkfs-time`/`-all-time` 固定镜像与全部文件时间戳（兼容 Ubuntu 24.04 的 squashfs-tools 4.6），构建结果应可复现（镜像层时间由 BuildKit 的 `SOURCE_DATE_EPOCH` 固定）。构建后可在有 root 和 loop 的宿主机上只读挂载并检查：

```bash
sudo mount -t squashfs -o loop,ro sandbox-img/sandbox.img /mnt/rootfs
cat /mnt/rootfs/etc/zeokeel-rootfs-release
sudo umount /mnt/rootfs
```

## 运行与验收

容器启动时（`deploy/entrypoint.sh`）执行内部隐藏命令：

```bash
/app/zeokeel runtime cgroup-setup --target /sys/fs/cgroup
/app/zeokeel runtime sandbox-mount --image /app/sandbox.img --mount-dir /run/zeokeel/sandbox
```

然后 `runtime doctor` 检查 `rootfs`、`base-image`、`base-image-tools`、`disk` 等；`zeokeel runtime selftest` 在真实沙箱执行 `python3 --version && node --version` 并输出两行（不依赖模型/数据库）；完整验收按 `docs/user/sandbox-acceptance.md`（`selftest`、办公软件、`zeokeel-call`、重启/升级/备份）。

## 限制

- `sandbox.img` 只读挂载依赖宿主的 loop 模块与容器对 loop 设备的访问权限（compose 以 `device_cgroup_rules: ['b 7:* rmw', 'c 10:237 rmw']` 放行，不映射设备节点；启动代码在 `/dev/loop-control` 节点不存在时会 `mknod c 10:237` 自建）。宿主缺少 loop 模块/权限时不会阻止容器创建，但 rootfs 挂载会失败、启动日志告警、沙箱自动降级；需在宿主加载 loop 模块（`sudo modprobe loop`）后重启容器。
- 修改 rootfs 必须重建并发布新的本体镜像；没有在线替换 rootfs 的路径。
- 许可证/第三方声明随仓库与镜像的 `THIRD_PARTY_NOTICES` 维护；rootfs 中的 Debian 包与独立程序来源见 `sources.lock`、`pip-requirements.txt` 与规格第 2 章。
