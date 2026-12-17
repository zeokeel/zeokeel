#!/usr/bin/env bash
# 备份 / 恢复脚本共用部分（backup.sh 与 restore.sh 同目录，容器内挂载到 /opt/zeokeel-backup）。
# 目录默认值与日志/退出函数只维护这一份；可用环境变量覆盖（BACKUP_ROOT、FILES_DIR、USERS_DIR、SECRETS_DIR、PGDATABASE）。

BACKUP_ROOT="${BACKUP_ROOT:-/backups}"
FILES_DIR="${FILES_DIR:-/var/lib/zeokeel/files}"
USERS_DIR="${USERS_DIR:-/var/lib/zeokeel/users}"
SECRETS_DIR="${SECRETS_DIR:-/var/lib/zeokeel/secrets}"
DB="${PGDATABASE:-zeokeel}"

log() { printf '%s %s\n' "$(date '+%F %T %z')" "$*"; }

die() {
	log "错误：$*" >&2
	exit 1
}
