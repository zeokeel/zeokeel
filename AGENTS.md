# AGENTS.md

本仓库给编码 agent 的约定统一写在 [CLAUDE.md](CLAUDE.md)（TDD、依赖、品牌单一来源、依赖方向、注释语言等），所有 agent 都按它执行。

其中特别强调（ADR-513、ADR-518）：**改动 DSL 引擎相关代码后，上线（推送 main、发版）前必须在本地运行 1 轮 DSL 模糊测试并全部通过**：

```
cmake --build build --target fuzz-dsl   # 即 test/fuzz/dsl.sh，默认 1 轮
```

范围以 `test/fuzz/dsl-changed.sh` 为准（`internal/schema/dsl/`、`dsl/`、`cmd/zeokeel/dsl_*`、`cmd/zeokeel/testdata/dslcorpus/`、`cmd/zeokeel/internal/adapt/`、`test/fuzz/dsl*`）。
