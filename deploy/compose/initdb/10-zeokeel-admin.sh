#!/bin/sh
# 规格第 15.3.2 节第 1 步：由超级用户创建登录角色 zeokeel_admin 与数据库 zeokeel。
# 只在数据目录为空（首次启动）时由 postgres 镜像执行。
set -eu
: "${DB_ADMIN_PASSWORD_FILE:?需要 DB_ADMIN_PASSWORD_FILE}"
DB_ADMIN_PASSWORD=$(cat "$DB_ADMIN_PASSWORD_FILE")
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname postgres -v admin_pw="$DB_ADMIN_PASSWORD" <<'SQL'
SET password_encryption = 'scram-sha-256';
CREATE ROLE zeokeel_admin LOGIN CREATEROLE BYPASSRLS PASSWORD :'admin_pw';
CREATE DATABASE zeokeel OWNER zeokeel_admin;
GRANT pg_read_all_stats TO zeokeel_admin WITH ADMIN OPTION;   -- 供 init 转授 zeokeel_migrator（第 6.6.4 节）
SQL
