#!/bin/sh
# ZeoKeel 单一容器入口（固定 ENTRYPOINT/CMD；用户只需 docker compose up -d）：
#   zeokeel-entrypoint [serve]   容器启动代码：cgroup 委派 → rootfs.img 只读 loop 挂载 → 密钥/配置 →
#                                首次 init → 每次 upgrade → serve
#   zeokeel-entrypoint <其他参数> 透传给 /app/zeokeel（如 version、runtime doctor、user ...）
#
# 本地测试可以给内部命令传路径参数（runtime cgroup-setup / rootfs-mount 的 --host-cgroup / --image 等）；
# 容器镜像默认启动路径全部固定，不依赖部署者拼装。
set -eu

BIN=/app/zeokeel

if [ "${1:-}" != "serve" ] && [ -n "${1:-}" ]; then
  exec "$BIN" "$@"
fi

if [ "$(id -u)" != "0" ]; then
  echo "错误：zeokeel serve 需要 root（cgroup 委派、rootfs loop 挂载与沙箱）。请通过 docker compose 部署；只读命令可用 zeokeel version 等子命令。" >&2
  exit 1
fi

S=/var/lib/zeokeel/secrets
CFG=/run/zeokeel/zeokeel.yaml
ROOTFS_IMG=/app/rootfs.img
ROOTFS_DIR=/run/zeokeel/rootfs

mkdir -p "$S" /var/lib/zeokeel/files /var/lib/zeokeel/users /var/lib/zeokeel/connectors /run/zeokeel
umask 027
log() { echo "[zeokeel] $*"; }

# 1) cgroup 委派（compose 使用 cgroup: host，否则私有 cgroupns 下无法写委派子树的 cgroup.procs）：
#    compose 将宿主 /sys/fs/cgroup 挂到 /host-cgroup；代码创建 /host-cgroup/zeokeel、
#    启用 cpu/memory/pids、bind 到 /sys/fs/cgroup，然后卸载 /host-cgroup 隐藏宿主 cgroup 根。
#    不再是独立 cgroup-init 服务；每次容器启动幂等执行。
if "$BIN" runtime cgroup-setup --host-cgroup /host-cgroup --target /sys/fs/cgroup; then
  log "cgroup 委派初始化完成"
else
  log "警告：cgroup 委派初始化失败（宿主不支持 cgroup v2 或无权限）；沙箱将不可用，其他功能继续"
fi

# 2) rootfs.img 只读 loop 挂载到容器内 /run/zeokeel/rootfs/<sha>；不落宿主机、不解压碎文件。
ROOTFS_SHA=""
if [ -f "$ROOTFS_IMG" ]; then
  if ROOTFS_SHA=$("$BIN" runtime rootfs-mount --image "$ROOTFS_IMG" --rootfs-dir "$ROOTFS_DIR" 2>/tmp/rootfs-mount.err); then
    log "rootfs.img 已只读挂载：$ROOTFS_DIR/$ROOTFS_SHA"
  else
    log "警告：rootfs.img 挂载失败（需要宿主 /dev/loop-control 与 loop 模块）；沙箱将不可用"
    sed -n '1,20p' /tmp/rootfs-mount.err >&2 || true
    ROOTFS_SHA=""
  fi
else
  log "警告：镜像内缺少 $ROOTFS_IMG；沙箱将不可用"
fi

# 3) 密钥（幂等；重启/升级不重建）。DB 管理员口令由 compose 传入并与 db 的 initdb 使用同一个值；
#    平台管理员初始密码默认随机生成；KEK 必须离线另存。
[ -s "$S/kek" ] || { openssl rand -base64 32 > "$S/kek"; chmod 600 "$S/kek"; }
: "${DB_ADMIN_PASSWORD:?compose 必须提供 DB_ADMIN_PASSWORD（db 与 zeokeel 共用）}"
printf '%s' "$DB_ADMIN_PASSWORD" > "$S/db_admin_password"
chmod 600 "$S/db_admin_password"
if [ -n "${ADMIN_PASSWORD:-}" ]; then
  printf '%s' "$ADMIN_PASSWORD" > "$S/platform_admin_password"
elif [ ! -s "$S/platform_admin_password" ]; then
  openssl rand -hex 12 > "$S/platform_admin_password"
fi
chmod 644 "$S/platform_admin_password"

# 4) 渲染运行配置（公共配置内置在镜像里；只把部署地址/口令等入口变量代入）。
PUBLIC_URL="${PUBLIC_URL:-http://localhost}"
API_GROUP="${API_GROUP:-paas.example.com}"
ADMIN_USERNAME="${ADMIN_USERNAME:-admin}"
BASE_IMAGE_LINE=""
[ -n "$ROOTFS_SHA" ] && BASE_IMAGE_LINE="  base_image: \"$ROOTFS_SHA\""

cat > "$CFG" <<YAML
server:
  listen: ":8080"
  public_url: "${PUBLIC_URL}"
  roles: [api, worker]
  trusted_proxies: ["127.0.0.1/32", "172.16.0.0/12"]
  timezone: "${TZ:-Asia/Shanghai}"
database:
  url: "postgres://zeokeel_runtime@db:5432/zeokeel?sslmode=disable"
  runtime_password_file: /var/lib/zeokeel/secrets/runtime_pw
  migrator_url: "postgres://zeokeel_migrator@db:5432/zeokeel?sslmode=disable"
  migrator_password_file: /var/lib/zeokeel/secrets/migrator_pw
security:
  kek_file: /var/lib/zeokeel/secrets/kek
files:
  backend: local
  local:
    dir: /var/lib/zeokeel/files
connectors:
  dir: /var/lib/zeokeel/connectors
observability:
  log_level: info
  log_format: json
  metrics_listen: "0.0.0.0:9090"
assistant:
  enabled: true
runtime:
  enabled: true
  rootfs_dir: /run/zeokeel/rootfs
${BASE_IMAGE_LINE}
  users_dir: /var/lib/zeokeel/users
  cgroup_root: /sys/fs/cgroup/zeokeel
  egress:
    network: auto
YAML

# 5) 沙箱自检只打印诊断，不改变功能模块加载（runtime 启用；不可用时 serve 自动降级并记录原因）。
if "$BIN" runtime doctor --config "$CFG" > /tmp/runtime-doctor.log 2>&1; then
  log "助理电脑（沙箱）运行环境自检通过"
else
  log "警告：助理电脑（沙箱）当前环境自检未通过；继续启动，其他功能不受影响；详情："
  sed -n '1,120p' /tmp/runtime-doctor.log >&2 || true
fi

ADMIN_URL="postgres://zeokeel_admin@db:5432/zeokeel?sslmode=disable"

# 6) 首次启动：自动初始化（幂等标记在 secrets 卷）。
if [ ! -f "$S/.initialized" ]; then
  log "首次启动：初始化平台库（API 组 ${API_GROUP}）…"
  "$BIN" init --config "$CFG" --api-group "$API_GROUP" --admin-url "$ADMIN_URL" \
    --admin-db-password-file "$S/db_admin_password" \
    --admin-username "$ADMIN_USERNAME" \
    --admin-password-file "$S/platform_admin_password" \
    --migrator-password-file "$S/migrator_pw" \
    --runtime-password-file "$S/runtime_pw"
  touch "$S/.initialized"
  echo ""
  echo "========================================================================"
  echo " ZeoKeel 初始化完成"
  echo " 访问地址：${PUBLIC_URL}"
  echo " 管理员账号：${ADMIN_USERNAME}"
  echo " 初始密码：$(cat "$S/platform_admin_password")"
  echo " （请首次登录后修改密码；该密码也保存在 ./data/secrets/platform_admin_password）"
  echo "========================================================================"
  echo ""
else
  log "已初始化（跳过 init）"
fi

# 7) 每次启动先做平台库升级检查（升级镜像后 docker compose up -d 即自动迁移）。
log "检查平台库升级（zeokeel upgrade）…"
"$BIN" upgrade --config "$CFG" --admin-url "$ADMIN_URL" --admin-db-password-file "$S/db_admin_password"

# 8) 启动服务（API + worker + runtime 同进程）。
log "启动 zeokeel serve…"
exec "$BIN" serve --config "$CFG"
