# AI 助手“新建应用”评测集（在线）

- 用例：`test/fixtures/assistant/create/*.yaml`（至少 20 个，覆盖 12 个内置模板与模板外需求；第 14.4 节）。
- 离线检查（不调用模型，每次 CI 都跑）：`go test -tags ne -count=1 -run Eval ./internal/assistant`。
- 在线评测（真实模型，夜间/手动）：本目录 `run.sh` → `tools/aieval`，通过公开 HTTP 接口驱动运行中的实例；
  模型与密钥只配置在平台服务端，脚本不接触模型密钥。

## 使用

```bash
ZEOKEEL_EVAL_URL=https://paas.example.com \
ZEOKEEL_EVAL_PASSWORD_FILE=/path/to/admin_pw \
test/assistant-eval/run.sh reports/assistant-eval
```

可选环境变量：`ZEOKEEL_EVAL_USER`（默认 `admin`）、`ZEOKEEL_EVAL_CASES`、`ZEOKEEL_EVAL_ONLY`（逗号分隔用例名）、
`ZEOKEEL_EVAL_INSECURE=1`（自签证书）、`ZEOKEEL_EVAL_RESOLVE`（`host:port:ip`，同 curl `--resolve`）。

输出目录包含 `report.md`、`results.json`、每个用例的 JSON 与候选 DSL（见 `tools/aieval` 注释）。

## 夜间 CI

`.github/workflows/nightly.yml` 的 `nightly-assistant-eval` 任务：

1. 始终运行离线检查；
2. 仅当仓库配置了变量 `ZEOKEEL_EVAL_URL` 与 secret `ZEOKEEL_EVAL_PASSWORD`（管理员密码）时，写入临时密码文件并调用
   `test/assistant-eval/run.sh reports/assistant-eval`，结果作为 `nightly-assistant-eval` artifact 上传。

未配置时打印提示并跳过在线评测（离线检查仍然有效）；不再使用占位的 `ZEOKEEL_ASSISTANT_EVAL_API_KEY`。
