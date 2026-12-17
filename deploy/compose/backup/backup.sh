#!/usr/bin/env bash
# compose 开箱备份（ADR-298；规格 15.5）。在 docker-compose.backup.yaml 的 backup 服务（postgres 镜像）里运行。
#
# 用法：backup.sh --loop                每天 BACKUP_AT 备份一次（sidecar 默认）
#       backup.sh --once [--with-disks] 立即备份一次；--with-disks 同时复制磁盘镜像（先停 zeokeel，见下）
#
# 顺序（15.5：先数据库后文件）：
#   1. pg_dumpall --globals-only → globals.sql（角色：zeokeel_admin/migrator/runtime 与各应用角色，含口令摘要）
#   2. pg_dump -Fc zeokeel → zeokeel.dump（平台库与全部应用的业务数据同在数据库 zeokeel，第 4 章）
#   3. files 卷 → files.tar.gz（附件按内容哈希寻址，比数据库多出的文件无害）
#   4. db-credentials 卷 → db-credentials.tar.gz（init 生成的 runtime/migrator 口令，与 globals.sql 中的角色口令对应）
#   5. users 卷（助理工作区，runtime.users_dir）→ users.tar.gz，不含会话临时层 sessions/、.staging、.bridge、.disks
#   6. 磁盘镜像 users/.disks/*.img（runtime.disk.mode=image）：
#      镜像由 zeokeel 进程 loop 挂载、常驻并随时写入；在线直接复制得到的可能是不一致的 ext4（相当于断电时的盘）。
#      默认的定时备份**跳过**镜像并在 MANIFEST 记录；一致备份的做法（任选其一）：
#        a. 低峰期 docker compose stop zeokeel（容器停止即卸载、loop 自动释放）→ backup.sh --once --with-disks → start；
#        b. 对承载 docker 卷的文件系统做快照（LVM / ZFS / btrfs），从快照复制 .disks；
#        c. BACKUP_DISKS_LIVE=1 在线复制（崩溃一致，恢复后由平台首次挂载时 e2fsck；不推荐作为唯一手段）。
#      sidecar 与 zeokeel 不共享挂载命名空间，image 模式下 users/<user>/ 在这里看到的是空挂载点，工作区数据都在镜像里。
# 产物写到 /backups/<YYYYmmdd-HHMMSS>/（先写 .partial 目录，成功后改名），附 MANIFEST 与 SHA256SUMS；
# 成功后更新 /backups/LATEST，失败写 /backups/LAST_FAILED；按 BACKUP_RETENTION_DAYS 清理旧备份（0 = 不清理）。
# KEK 不在备份内（必须离线另存）。
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=deploy/compose/backup/common.sh
. "$here/common.sh"

# 备份策略默认值（目录/数据库默认值在 common.sh；.env.example 与 docker-compose.backup.yaml 保持一致）。
RETENTION="${BACKUP_RETENTION_DAYS:-14}"
BACKUP_AT="${BACKUP_AT:-02:30}"
DISKS_LIVE="${BACKUP_DISKS_LIVE:-0}"

has_disks() {
	compgen -G "$USERS_DIR/.disks/*.img" >/dev/null 2>&1
}

once() {
	local with_disks="$1" ts tmp dir
	umask 077
	ts=$(date +%Y%m%d-%H%M%S)
	dir="$BACKUP_ROOT/$ts"
	tmp="$BACKUP_ROOT/.$ts.partial"
	mkdir -p "$tmp"
	trap 'rm -rf "$tmp"; date "+%F %T %z" > "$BACKUP_ROOT/LAST_FAILED"' EXIT
	log "开始备份 → $dir"

	log "1/6 角色（pg_dumpall --globals-only）"
	pg_dumpall --globals-only -f "$tmp/globals.sql"
	log "2/6 数据库 $DB（pg_dump -Fc）"
	pg_dump -Fc -Z 6 -d "$DB" -f "$tmp/zeokeel.dump"

	log "3/6 附件 files"
	if [ -d "$FILES_DIR" ]; then
		tar_live -C "$FILES_DIR" --numeric-owner -czf "$tmp/files.tar.gz" .
	fi
	log "4/6 数据库口令 db-credentials"
	if [ -d "$SECRETS_DIR" ]; then
		tar -C "$SECRETS_DIR" --numeric-owner -czf "$tmp/db-credentials.tar.gz" .
	fi

	log "5/6 助理工作区 users（不含会话临时层与磁盘镜像）"
	if [ -d "$USERS_DIR" ]; then
		tar_live -C "$USERS_DIR" --numeric-owner --sparse \
			--exclude=./.disks --exclude=./.staging --exclude=./.bridge --exclude='./*/sessions' \
			-czf "$tmp/users.tar.gz" .
	fi

	local disks="none"
	if has_disks; then
		if [ "$with_disks" = 1 ] || [ "$DISKS_LIVE" = 1 ]; then
			log "6/6 磁盘镜像 .disks（$([ "$with_disks" = 1 ] && echo '停服复制' || echo '在线复制，可能不一致')）"
			tar_live -C "$USERS_DIR" --numeric-owner --sparse --exclude='./.disks/.probe*' -czf "$tmp/disks.tar.gz" ./.disks
			if [ "$with_disks" = 1 ]; then disks="offline"; else disks="live"; fi
		else
			log "6/6 警告：存在磁盘镜像 .disks/*.img，定时备份已跳过（在线复制可能不一致）。请低峰期停 zeokeel 后运行 --once --with-disks，或用 LVM/ZFS/btrfs 快照"
			disks="skipped"
		fi
	else
		log "6/6 没有磁盘镜像（measure 模式或未启用助理电脑），工作区已包含在 users.tar.gz"
	fi

	{
		echo "created=$(date '+%F %T %z')"
		echo "database=$DB"
		echo "pg_server=$(psql -d "$DB" -Atc 'SHOW server_version' 2>/dev/null || echo unknown)"
		echo "disks=$disks   # none | offline（停服一致）| live（在线，可能不一致）| skipped（未包含）"
		echo "kek=not-included   # KEK 必须离线另存"
	} >"$tmp/MANIFEST"
	(cd "$tmp" && sha256sum -- * >SHA256SUMS)
	mv "$tmp" "$dir"
	trap - EXIT
	echo "$ts" >"$BACKUP_ROOT/LATEST"
	rm -f "$BACKUP_ROOT/LAST_FAILED"
	log "备份完成：$dir（$(du -sh "$dir" | cut -f1)）"

	if [ "$RETENTION" -gt 0 ]; then
		find "$BACKUP_ROOT" -mindepth 1 -maxdepth 1 -type d -name '20[0-9][0-9][0-1][0-9][0-3][0-9]-*' \
			-mtime +"$RETENTION" ! -name "$ts" -print -exec rm -rf {} + | sed 's/^/已清理过期备份：/'
	fi
}

# 距下一次 BACKUP_AT 的秒数。
seconds_until_next() {
	local now target
	now=$(date +%s)
	target=$(date -d "today $BACKUP_AT" +%s)
	if [ "$target" -le "$now" ]; then target=$(date -d "tomorrow $BACKUP_AT" +%s); fi
	echo $((target - now))
}

mode="${1:---loop}"
with_disks=0
for a in "$@"; do
	case "$a" in
	--with-disks) with_disks=1 ;;
	--once | --loop) ;;
	*)
		echo "未知参数：$a（用法：backup.sh --loop | --once [--with-disks]）" >&2
		exit 64
		;;
	esac
done

mkdir -p "$BACKUP_ROOT"
case "$mode" in
--once | --with-disks) once "$with_disks" ;;
--loop)
	date -d "today $BACKUP_AT" +%s >/dev/null || {
		echo "BACKUP_AT 格式应为 HH:MM：$BACKUP_AT" >&2
		exit 64
	}
	log "定时备份已启动：每天 $BACKUP_AT（TZ=${TZ:-UTC}），保留 $RETENTION 天，目录 $BACKUP_ROOT"
	while true; do
		s=$(seconds_until_next)
		log "下次备份在 $s 秒后"
		sleep "$s"
		# 每次备份在子进程中执行：失败不影响下一次（错误已写日志与 LAST_FAILED）
		bash "${BASH_SOURCE[0]}" --once || log "备份失败（见上方错误），下次照常执行"
	done
	;;
esac
