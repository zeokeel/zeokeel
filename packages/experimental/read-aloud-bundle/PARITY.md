status: done

# PARITY — packages/experimental/read-aloud-bundle

DSH: `packages/experimental/read-aloud-bundle`（`@deepseek-ai/dsh-read-aloud-bundle` v0.2.3-alpha.3）：可选 bundle，
实体就是 `cordis.patch.yml` 的插入行；`src/index.ts` 只有 `export {}`。

| DSH file | Go file |
| --- | --- |
| `cordis.patch.yml` | `rows.go`（`Rows`：id、name、config，声明顺序） |
| `src/index.ts`（空） | `package.go`（`PackageName`，不注册 Loader 行） |
| `docs/`、`icon.svg`、`locale/`、README | 不移植：插件管理器的 bundle 元数据已在 `packages/util/official-bundles`（`ExtensionBundles`/`ExperimentalBundles`） |

| 行 id | name | config |
| --- | --- | --- |
| `text-to-speech` | `@deepseek-ai/dsh-text-to-speech` | `defaultProvider: deepseek-tts` |
| `text-to-speech-deepseek` | `@deepseek-ai/dsh-text-to-speech-deepseek` | — |
| `read-aloud` | `@deepseek-ai/dsh-read-aloud` | — |
| `ui-read-aloud` | `@deepseek-ai/dsh-client-ui-read-aloud` | — |

## 用例（Go 专有，DSH 无 spec）

`rows_test.go`：
- `TestRowsMatchThePublishedPatch`：对照已安装的发布包 `cordis.patch.yml` 校验 id、name、config 与顺序（未安装 npm 包时跳过）。
- `TestRowsHaveUniqueIDsAndNames`。
- `TestTheBundleRowsMountAndReadAReplyAloud`：组合测试。在真实 gateway 传输 + `deepseek-auth`（账号路由指向 httptest TTS 假服务端）
  + `session` + 存储日志桩之上，经 Loader 按补丁逐行 `Create`（名字走 registry 解析），断言四行全部 active、提供方变 ready，
  再通过 `/api/remote.mux` 跑 `readAloud/follow`、HTTP 跑 `readAloud/plan`、mux 跑 `readAloud/synthesize`，
  并断言假服务端收到的请求路径、`x-dsh-auth-token` 头与请求体，以及回传帧切分（9600 字节/帧）与音频逐字节一致。

## Deviations

1. **补丁即数据。** DSH 的 profile 组合器读安装包里的 YAML；Go 把同样的行写成表并用测试钉住发布文件（与 `packages/bundle/base` 相同做法）。
