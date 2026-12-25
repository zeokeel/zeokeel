#!/bin/sh
# 夜间性能测试环境初始化（规格第 17.4 节夜间流水线、第 15.3.2 节第 1 步）：
#   1. 启动本机 PostgreSQL 19 容器（postgres:19.0，scram-sha-256，max_connections=300；与 compose 一致）；
#   2. 生成随机数据库/平台管理员密码与 KEK（$PERF_DIR/{admin_db_password,platform_admin_password,kek}，目录 0700）；
#   3. 复用 deploy/compose/docker-compose.yaml 里 configs.initdb 的脚本创建 zeokeel_admin 角色与 zeokeel 数据库（不复制 SQL）；
#   4. 用 test/perf/zeokeel.yaml 模板渲染 $PERF_DIR/zeokeel.yaml（@PERF_DIR@ / @PG_PORT@ 替换为实际值）；
#   5. 执行 zeokeel init（管理员 admin）。
# 后续 nightly.yml 步骤（datagen、startup.sh、make perf）共用该容器与 $PERF_DIR/zeokeel.yaml。
# 用法：test/perf/init.sh
# 环境变量：PERF_DIR（默认 ${TMPDIR:-/tmp}/zeokeel-perf）、RESULT_DIR（默认 test/perf/results/nightly）、
#   PG_SUPERUSER_PASSWORD（默认 perf-superuser）、PG_CONTAINER（默认 zeokeel-perf-pg，需不存在或手工清理）、
#   PG_PORT（默认 5432）、BIN（默认 bin/zeokeel）。清理：docker rm -f "$PG_CONTAINER"。
# 需要：docker、openssl、已构建的 zeokeel 二进制（bin/zeokeel）。
set -eu
here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=test/lib/common.sh
. "$here/../lib/common.sh"
repo="$(repo_root)"
cd "$repo"

PERF_DIR="${PERF_DIR:-${TMPDIR:-/tmp}/zeokeel-perf}"
RESULT_DIR="${RESULT_DIR:-test/perf/results/nightly}"
PG_SUPERUSER_PASSWORD="${PG_SUPERUSER_PASSWORD:-perf-superuser}"
PG_CONTAINER="${PG_CONTAINER:-zeokeel-perf-pg}"
PG_PORT="${PG_PORT:-5432}"
BIN="${BIN:-bin/zeokeel}"
COMPOSE="$repo/deploy/compose/docker-compose.yaml"
INITDB="$(mktemp)"
trap 'rm -f "$INITDB"' EXIT
# 从单 compose 取出 configs.initdb.content（去掉缩进，compose 的 $$ 转义还原为 $）
awk '
	/^configs:/ { c = 1; next }
	c && /^  initdb:/ { i = 1; next }
	i && /^    content: \|/ { b = 1; next }
	b && /^      / { sub(/^      /, ""); gsub(/\$\$/, "$"); print; next }
	b && /^ *$/ { print ""; next }
	b { exit }
' "$COMPOSE" >"$INITDB"

[ -x "$BIN" ] || {
	echo "错误：找不到可执行的 $BIN（先在仓库根执行 make build）" >&2
	exit 1
}
grep -q 'CREATE ROLE zeokeel_admin' "$INITDB" || {
	echo "错误：没能从 $COMPOSE 取出 configs.initdb 脚本" >&2
	exit 1
}

mkdir -p "$PERF_DIR" "$RESULT_DIR"
chmod 700 "$PERF_DIR"
openssl rand -hex 16 >"$PERF_DIR/admin_db_password"
openssl rand -hex 16 >"$PERF_DIR/platform_admin_password"
openssl rand -base64 32 >"$PERF_DIR/kek"

echo "== 启动 PostgreSQL 19（容器 $PG_CONTAINER，端口 $PG_PORT）"
docker run -d --name "$PG_CONTAINER" -p "$PG_PORT:5432" \
	-e POSTGRES_PASSWORD="$PG_SUPERUSER_PASSWORD" \
	postgres:19.0 -c password_encryption=scram-sha-256 -c max_connections=300 \
	-c jit=off -c random_page_cost=1.1 -c shared_preload_libraries=pg_stat_statements >/dev/null # 第 15.3.4 节（ADR-538）

# initdb 期间的临时服务器只监听 unix socket，等 TCP 127.0.0.1:5432 就绪才是最终服务器；
# pg_isready 不校验密码，因此无需把超级用户密码写进容器。
i=0
while ! docker exec "$PG_CONTAINER" pg_isready -h 127.0.0.1 -p 5432 -U postgres >/dev/null 2>&1; do
	i=$((i + 1))
	if [ "$i" -ge 60 ]; then
		echo "错误：PostgreSQL 60 秒内未在 TCP 端口就绪" >&2
		exit 1
	fi
	sleep 1
done

# 建角色与数据库（第 15.3.2 节第 1 步）：复用 compose 的 initdb 脚本，不复制 SQL。
# 脚本读取环境变量 DB_ADMIN_PASSWORD（与 compose 一致），脚本本身经 stdin 交给 sh。
docker exec -i -e POSTGRES_USER=postgres -e DB_ADMIN_PASSWORD="$(cat "$PERF_DIR/admin_db_password")" \
	-e PGPASSWORD="$PG_SUPERUSER_PASSWORD" "$PG_CONTAINER" sh -s <"$INITDB"

echo "== 渲染配置 $PERF_DIR/zeokeel.yaml"
sed -e "s|@PERF_DIR@|$PERF_DIR|g" -e "s|@PG_PORT@|$PG_PORT|g" "$here/zeokeel.yaml" >"$PERF_DIR/zeokeel.yaml"
chmod 600 "$PERF_DIR/zeokeel.yaml"

echo "== zeokeel init"
"$BIN" init --config "$PERF_DIR/zeokeel.yaml" \
	--admin-url "postgres://zeokeel_admin@127.0.0.1:$PG_PORT/zeokeel?sslmode=disable" \
	--admin-db-password-file "$PERF_DIR/admin_db_password" \
	--admin-username admin --admin-password-file "$PERF_DIR/platform_admin_password" \
	--migrator-password-file "$PERF_DIR/migrator_pw" --runtime-password-file "$PERF_DIR/runtime_pw"

echo "环境就绪：$PERF_DIR/zeokeel.yaml（PostgreSQL 容器 $PG_CONTAINER，端口 $PG_PORT）"