# zeokeel 开发约定

ZeoKeel 项目。**规格 `docs/spec/`（00–23 章）是唯一权威**；代码与规格冲突时以规格为准，发现规格本身有错时在 `docs/spec/19-decisions.md` 记录并修正规格。

## 必须遵守

- **TDD**：每个行为先写失败的测试（运行确认失败），再写最少的实现让它通过，然后重构。不写没有测试覆盖的生产代码。
- Go 1.27；本机工具链若无法下载 1.27.5，用 `GOTOOLCHAIN=local`。构建标签 `-tags ne`（gse 不内嵌词典）。
- 依赖只用 `go.mod` 中已有的模块（版本见规格第 2 章）；**不得**新增依赖，确有需要先在规格第 2 章登记。
- **品牌单一来源**：品牌名、技术标识、logo/图标、界面品牌文案、发件人/TOTP/WebAuthn 显示名等只以 `brands/` 目录为准（每个品牌一个目录，当前官方品牌 `brands/official/`；目录内只有 `brand.json`（含 `i18n` 文案）、`logo.svg`、`logo-dark.svg` 三个文件；见 `brands/README.md`、ADR-447、ADR-448、ADR-449）；新代码不要再硬编码品牌名/标识或手绘 logo 图形，后端用 `internal/brand` 包（`brand.ID/Role/SessionVar/Header/DSLKey/...`）、前端用 `@zeokeel/brand`（`brandIds`/`brandCopy`/`brandLogos`）与品牌插件；logo 图形只改 `brands/<brand>/logo.svg` 与 `logo-dark.svg`（浅/暗只允许方块底色不同），生成物 `internal/brand/branddata.gen.go`、`web/packages/brand/src/brand.gen.json`、`build/brand/<brand>/*` 与 `browser-extension/icons/` 不入库、不要手改；修改品牌 `id`/`name` 后运行 `cmake --build build --target brand-apply` 同步静态标识；`brands/` 后续可独立为私有仓库，通过 `-DZEOKEEL_BRANDS_DIR=...` 引入。
- 依赖方向按规格第 3.3 节，`go run ./tools/archcheck` 必须通过。跨层协作只能通过接口（定义在调用方包或 `internal/contract`），由 `cmd/zeokeel` 注入。
- 共享类型在 `internal/contract`（Principal、Call、Result、CapabilitySpec、Invoker、错误码）。修改它会影响所有模块，必须保持向后兼容。
- 禁止裸 `go func()`，用 `internal/run`。所有 I/O 函数第一个参数为 `context.Context`。错误用 `fmt.Errorf("…: %w", err)`；对外错误用 `contract.Error`。
- 平台库 SQL 放在 `internal/store/*.sql` 或包内 `.sql` 文件，用 `embed` 加载；业务表 SQL 只能由查询编译器和 DDL 生成器生成。
- 集成测试用 `test/pgtest`（testcontainers + `postgres:19.0`）；`testing.Short()` 时跳过。
- 代码注释、错误消息用中文；标识符用英文。

- **DSL 改动必须本地模糊测试**（ADR-513、ADR-518）：改动 DSL 引擎相关代码（范围以 `test/fuzz/dsl-changed.sh` 为准：`internal/schema/dsl/`、`dsl/`、`cmd/zeokeel/dsl_*`、`cmd/zeokeel/testdata/dslcorpus/`、`cmd/zeokeel/internal/adapt/`、`test/fuzz/dsl*`）后，上线（推送 main、发版）前必须在本地运行 `cmake --build build --target fuzz-dsl`（即 `test/fuzz/dsl.sh`，默认 1 轮），全部通过才能上线；发现的崩溃输入修复后连同 `testdata/fuzz/` 种子一起提交。CI 在推送、PR 与发布时只在改动了这些代码时跑 DSL 模糊测试；全部模糊目标的全量测试只在每天夜间定时任务中运行。

## 常用命令

```
cmake -S . -B build                         # 配置并生成品牌数据/资源
cmake --build build -j --target test-short  # 单元测试
cmake --build build -j --target test        # Go 测试分片 + 前端 + 扩展并发（含 PG 19 集成测试，需要 docker）
cmake --build build -j --target check-go    # gofmt + vet + archcheck + speccheck + staticcheck
cmake --build build -j --target zeokeel     # 前后端并行编译，输出 bin/zeokeel
cmake --build build --target fuzz-dsl       # DSL 改动后上线前：DSL 模糊测试 1 轮（ADR-518）
```

`Makefile` 仅保留为转发到 CMake 的兼容薄包装（`make test` 等仍可用）；所有编译/测试入口以 CMake 为准（规格第 17.4 节、ADR-449）。
