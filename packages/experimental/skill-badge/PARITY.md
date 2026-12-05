status: done

# PARITY — packages/experimental/skill-badge

DSH: `packages/experimental/skill-badge` (`@deepseek-ai/dsh-skill-badge` v0.2.3-alpha.3)，
由可选 bundle `@deepseek-ai/dsh-experimental-badge-skill-bundle` 插入（行 id `skill-badge`）。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`（`Plugin`、provider `dsh-badge`、`Description`）、`package.go`（Loader 行注册） |
| `assets/dsh-badge.md`、`assets/dsh-badge.png` | `assets/`（逐字节相同，`go:embed`；`TestPackagedAssetsMatchThePublishedPackage` 对发布产物校验） |

Loader 行 `@deepseek-ai/dsh-skill-badge` → `Plugin{}`（name `skill-badge`，inject `skills`，无 Config）。

DSH 发布包不含 spec；Go 用例 `skill_badge_test.go` 断言：目录完整且只有 `dsh-badge` 一项（名称、描述、
provider、`bundled`、双向可调用）、`Get` 返回资产正文、`resourceBase` 是以分隔符结尾的真实目录且能读到
`dsh-badge.png`、卸载后资产目录被删除。

## Deviations

1. **资产落盘。** DSH 从 npm 包目录读 `assets/`；Go 二进制内嵌资产，激活时写到私有临时目录（卸载即删），
   `resourceBase` 仍是以路径分隔符结尾的真实目录（对应 `fileURLToPath(new URL('../assets/'))`）。
