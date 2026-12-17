#!/usr/bin/env bash
# compose 恢复（ADR-298；规格 15.5；演练步骤见 docs/user/restore.md）。在 docker-compose.backup.yaml 的 restore 服务里运行：
#
#   docker compose … stop zeokeel
#   docker compose … -f docker-compose.backup.yaml run --rm restore <备份目录名> --yes [选项]
#   docker compose … run --rm zeokeel doctor --config /etc/zeokeel/zeokeel.yaml --after-restore
#   docker compose … up -d zeokeel
#
# 选项：--yes                必填，确认覆盖（数据库 zeokeel 会被删除重建，files/users/db-credentials 卷会被清空后写入）
#       --disks-from <目录>  磁盘镜像取自另一份备份（例如最近一次停服 --with-disks 的备份）
#       --skip-db / --skip-files / --skip-users / --skip-credentials   只恢复部分对象
#       --force              即使检测到 zeokeel 仍连着数据库也继续（不推荐）
# 顺序：校验 SHA256SUMS → 角色 → 数据库 → files → db-credentials → users → users/.disks。
# KEK 不在备份内：恢复后的实例必须使用备份时的同一个 KEK（secrets/kek），否则加密字段无法解密。
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=deploy/compose/backup/common.sh
. "$here/common.sh"

src=""
disks_from=""
yes=0 force=0 skip_db=0 skip_files=0 skip_users=0 skip_cred=0
while [ $# -gt 0 ]; do
	case "$1" in
	--yes) yes=1 ;;
	--force) force=1 ;;
	--skip-db) skip_db=1 ;;
	--skip-files) skip_files=1 ;;
	--skip-users) skip_users=1 ;;
	--skip-credentials) skip_cred=1 ;;
	--disks-from)
		[ $# -ge 2 ] || die "--disks-from 需要参数"
		disks_from="$2"
		shift
		;;
	-*) die "未知参数 $1" ;;
	*) src="$1" ;;
	esac
	shift
done

resolve() { # 备份目录名或绝对路径；LATEST 表示最近一次
	local d="$1"
	[ "$d" = "LATEST" ] && d="$(cat "$BACKUP_ROOT/LATEST")"
	case "$d" in /*) echo "$d" ;; *) echo "$BACKUP_ROOT/$d" ;; esac
}

[ -n "$src" ] || {
	echo "可用备份（$BACKUP_ROOT）："
	ls -1 "$BACKUP_ROOT" 2>/dev/null | grep -E '^20[0-9]{6}-' || echo "（无）"
	die "请指定备份目录名（或 LATEST）"
}
src="$(resolve "$src")"
[ -d "$src" ] || die "备份目录不存在：$src"
[ "$yes" = 1 ] || die "恢复会覆盖数据库与卷，确认后加 --yes"

log "校验 $src/SHA256SUMS"
(cd "$src" && sha256sum -c --quiet SHA256SUMS) || die "备份文件校验失败（损坏或不完整）"
cat "$src/MANIFEST" 2>/dev/null || true

# 清空目录内容后从 tar 恢复（保留属主与权限）。
restore_tar() { # restore_tar <tar.gz> <目标目录>
	local archive="$1" target="$2"
	mkdir -p "$target"
	find "$target" -mindepth 1 -maxdepth 1 -exec rm -rf {} +
	tar -C "$target" --numeric-owner -xpzf "$archive"
}

if [ "$skip_db" = 0 ]; then
	others=$(psql -d postgres -Atc "SELECT count(*) FROM pg_stat_activity WHERE datname = '$DB' AND pid <> pg_backend_pid()")
	if [ "$others" != "0" ] && [ "$force" = 0 ]; then
		die "仍有 $others 个连接在使用数据库 $DB：先 docker compose stop zeokeel（或加 --force）"
	fi
	log "1/2 角色（globals.sql；跳过超级用户 postgres，已存在的角色报错可忽略）"
	grep -v -E '^(CREATE|ALTER) ROLE postgres( |;)' "$src/globals.sql" | psql -d postgres -q -v ON_ERROR_STOP=0 2>&1 | grep -v 'already exists' || true
	log "2/2 数据库 $DB（删除重建后 pg_restore --create）"
	psql -d postgres -v ON_ERROR_STOP=1 -qc "DROP DATABASE IF EXISTS \"$DB\" WITH (FORCE)"
	if ! pg_restore --create -d postgres "$src/zeokeel.dump"; then
		die "pg_restore 报告错误（见上）；数据库可能不完整，排查后重新执行恢复"
	fi
fi

if [ "$skip_files" = 0 ] && [ -f "$src/files.tar.gz" ]; then
	log "恢复附件 files"
	restore_tar "$src/files.tar.gz" "$FILES_DIR"
fi
if [ "$skip_cred" = 0 ] && [ -f "$src/db-credentials.tar.gz" ]; then
	log "恢复数据库口令 db-credentials"
	restore_tar "$src/db-credentials.tar.gz" "$SECRETS_DIR"
fi

if [ "$skip_users" = 0 ] && [ -f "$src/users.tar.gz" ]; then
	log "恢复助理工作区 users"
	restore_tar "$src/users.tar.gz" "$USERS_DIR"
	dsrc="$src"
	[ -n "$disks_from" ] && dsrc="$(resolve "$disks_from")"
	if [ -f "$dsrc/disks.tar.gz" ]; then
		log "恢复磁盘镜像 .disks（来自 $dsrc）"
		if [ "$dsrc" != "$src" ]; then (cd "$dsrc" && sha256sum -c --quiet --ignore-missing SHA256SUMS) || die "$dsrc 校验失败"; fi
		tar -C "$USERS_DIR" --numeric-owner -xpzf "$dsrc/disks.tar.gz"
		grep -h '^disks=' "$dsrc/MANIFEST" 2>/dev/null || true
	elif grep -q '^disks=skipped' "$src/MANIFEST" 2>/dev/null; then
		log "警告：本备份未包含磁盘镜像（.disks）。image 模式的员工工作区在镜像里：用 --disks-from <停服备份> 指定，或从文件系统快照复制 .disks 到 users 卷"
	fi
fi

log "恢复完成。下一步："
log "  docker compose … run --rm zeokeel doctor --config /etc/zeokeel/zeokeel.yaml --after-restore"
log "  （检查附件完整性 files_after_restore 与助理工作区/磁盘镜像 workspaces；无 [ERROR] 后再 up -d zeokeel）"
