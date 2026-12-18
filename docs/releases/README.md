# 发布说明（Release Notes）

每个 `vMAJOR.MINOR.PATCH` 标签必须有一份同名的 `docs/releases/<标签>.md`（例如 `v1.0.0.md`），
由 `.github/workflows/release.yml` 的 `verify-tag` 任务校验：文件不存在或为空时阻止发布（规格第 17.5 节）。

## 命名与内容

- 文件名：`vX.Y.Z.md`，与 git 标签完全一致。
- 必须包含：
  1. **摘要**：这一版是什么、给谁用、最重要的变化（几行即可）。
  2. **主要变更**：按模块列出新功能、行为变更、修复；破坏性变更单独加粗标注。
  3. **升级说明**：
     - **DSL 兼容性**：支持的 DSL 版本（当前 `v1alpha1`、`v1`）；是否有 DSL 存储版本转换或旧版本不再支持；
     - **平台库迁移**：本版 `migrations/platform` 的编号范围（例如 `0061` 到 `0062`）；`zeokeel upgrade`（compose 一键部署在每次启动时自动执行）会做什么；
     - **配置/部署变化**：新增/更名的配置项、镜像标签、部署产物、已废弃项；
     - 从上一个版本升级的步骤与回滚限制（同大版本内允许旧二进制连新库；跨大版本不支持）。
  4. **已知问题与限制**：未完成/需验收/实验性功能与宿主前提（单 compose、loop/cgroup、镜像仓库可达性等）。
  5. **发布资产**：Release 只附一个 `docker-compose.yaml`（ADR-454）；镜像从 GHCR 与 Docker Hub 拉取，不附离线包、镜像 tar、二进制、SBOM 或 `SHA256SUMS`；release.yml 会把本文件内容并入 Release 正文。
- 语言：中文为主（可附英文摘要）。技术细节引用规格章节或 ADR 编号。

## 模板

```markdown
# vX.Y.Z（YYYY-MM-DD）

## 摘要
…

## 主要变更
- …

## 升级说明
- DSL 兼容性：…
- 平台库迁移：…
- 配置/部署变化：…

## 已知问题与限制
- …

## 发布资产
- Release 附件：`docker-compose.yaml`（唯一）
- 镜像：`ghcr.io/zeokeel/zeokeel:vX.Y.Z`、`postgres:19.0`、`caddy:2.11.9-alpine`（从镜像仓库拉取，不随 Release 附件分发）
```
