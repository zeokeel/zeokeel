#!/bin/sh
# AI 助手“新建应用”评测集在线入口（第 14.4 节、17.4 节夜间任务）。
# 通过运行中实例的公开 HTTP 接口驱动评测流程（tools/aieval）；模型由平台服务端配置，本脚本不读取、不输出模型密钥。
#
# 用法：
#   ZEOKEEL_EVAL_URL=https://paas.example.com \
#   ZEOKEEL_EVAL_PASSWORD_FILE=/path/to/admin_pw \
#   test/assistant-eval/run.sh [输出目录，默认 reports/assistant-eval]
#
# 环境变量：
#   ZEOKEEL_EVAL_URL            运行中的 zeokeel 实例地址（必填）
#   ZEOKEEL_EVAL_PASSWORD_FILE  管理员密码文件（只读；必填）
#   ZEOKEEL_EVAL_USER           登录用户名（默认 admin）
#   ZEOKEEL_EVAL_CASES          用例目录（默认 test/fixtures/assistant/create）
#   ZEOKEEL_EVAL_ONLY           只跑指定用例（逗号分隔，如 create_crm,create_oa）
#   ZEOKEEL_EVAL_INSECURE=1     跳过 TLS 证书校验（自签名实例）
#   ZEOKEEL_EVAL_RESOLVE        host:port:ip（同 curl --resolve，自签或内网域名时使用）
set -eu

OUT=${1:-reports/assistant-eval}

if [ -z "${ZEOKEEL_EVAL_URL:-}" ]; then
  echo "错误：需要设置 ZEOKEEL_EVAL_URL（运行中的 zeokeel 实例地址，如 https://paas.example.com）" >&2
  exit 2
fi
if [ -z "${ZEOKEEL_EVAL_PASSWORD_FILE:-}" ] || [ ! -r "${ZEOKEEL_EVAL_PASSWORD_FILE}" ]; then
  echo "错误：需要设置可读的 ZEOKEEL_EVAL_PASSWORD_FILE（管理员密码文件）" >&2
  exit 2
fi

set -- -url "$ZEOKEEL_EVAL_URL" \
  -user "${ZEOKEEL_EVAL_USER:-admin}" \
  -password-file "$ZEOKEEL_EVAL_PASSWORD_FILE" \
  -cases "${ZEOKEEL_EVAL_CASES:-test/fixtures/assistant/create}" \
  -out "$OUT"
if [ -n "${ZEOKEEL_EVAL_ONLY:-}" ]; then
  set -- "$@" -only "$ZEOKEEL_EVAL_ONLY"
fi
if [ "${ZEOKEEL_EVAL_INSECURE:-}" = "1" ]; then
  set -- "$@" -insecure
fi
if [ -n "${ZEOKEEL_EVAL_RESOLVE:-}" ]; then
  set -- "$@" -resolve "$ZEOKEEL_EVAL_RESOLVE"
fi

# 在仓库根目录执行（脚本可在任意 cwd 调用）
cd "$(dirname "$0")/../.."
echo "运行 AI 助手新建应用评测集：url=$ZEOKEEL_EVAL_URL cases=${ZEOKEEL_EVAL_CASES:-test/fixtures/assistant/create} out=$OUT"
exec go run -tags ne ./tools/aieval "$@"
