status: done

# PARITY — packages/experimental/voice-input-bundle

DSH: `packages/experimental/voice-input-bundle`（`@deepseek-ai/dsh-experimental-voice-input-bundle` v0.2.3-alpha.3）：可选 bundle，
实体就是 `cordis.patch.yml` 的插入行；`src/index.ts` 只有 `export {}`。

| DSH file | Go file |
| --- | --- |
| `cordis.patch.yml` | `rows.go`（`Rows`：id、name、config，声明顺序） |
| `src/index.ts`（空） | `package.go`（`PackageName`，不注册 Loader 行） |
| `docs/`、`icon.svg`、`locale/`、README | 不移植：插件管理器的 bundle 元数据与说明已在 `packages/util/official-bundles`（`ExtensionBundles`/`ExperimentalBundles`、`plugin_manager.go`）与前端产物 |

| 行 id | name | config |
| --- | --- | --- |
| `speech-to-text` | `@deepseek-ai/dsh-experimental-speech-to-text` | `defaultProvider: auto`、`autoOrder: [deepseek-asr, sensevoice-local]` |
| `speech-to-text-sensevoice` | `@deepseek-ai/dsh-experimental-speech-to-text-sensevoice` | `dataRoot: !!js dshHomePath('speech-to-text', 'sensevoice')` |
| `speech-to-text-deepseek` | `@deepseek-ai/dsh-speech-to-text-deepseek` | — |
| `api-speech-to-text` | `@deepseek-ai/dsh-experimental-api-speech-to-text` | — |
| `ui-voice-input` | `@deepseek-ai/dsh-experimental-client-ui-voice-input` | — |

`!!js` 的 Go 表示：`loader.JsExpr{Expr: "dshHomePath('speech-to-text', 'sensevoice')"}`（与 DSH 序列化后的
`{__jsExpr: string}` 同形）。Loader 在创建该行时把它对着行的上下文求值；`dshHomePath` 由 app-boot 的
`ProvideHomePaths`（`ctx.provide('dshHomePath', …)` 的 Go 端口）提供，值闭包在 boot 解析出的 home 上，因此
`dataRoot` 解析为 `~/.zeokeel/speech-to-text/sensevoice`（DSH 是 `~/.dsh/speech-to-text/sensevoice`），与其它已移植行
（`root: !!js dshHomePath('sessions')`）同一做法。

## 用例（Go 专有，DSH 无 spec）

`rows_test.go`：

- `TestRowsMatchThePublishedPatch`：用 `app-boot.LoadOverlayPatches` 解析已安装的发布包 `cordis.patch.yml`
  （与 profile 组合器同一条解析路径，`!!js` 标量解析成 `loader.JsExpr`），逐行校验 id、name、config 与顺序
  （未安装 npm 包时 `t.Skipf`）。发布包的 config 现在是 `*sf.Object`（有序，D12），比较时用 `normalized`
  把两侧渲染成同成员普通对象：键集合与取值仍逐项严格比较；该 config 按字段名取值、不是工具/预设表，
  键序不影响含义，键序保持本身由 `third_party/include`/`third_party/loader` 的有序配置用例钉住。
- `TestRowsHaveUniqueIDsAndNames`。
- `TestTheBundleRowsMountAndTranscribeThroughTheSpeechRemote`：组合测试。在真实 gateway 传输 + `deepseek-auth`
  （账号路由指向 httptest ASR 假服务端）+ `subprocess-local` + `ProvideHomePaths(home)` 之上，经 Loader 按补丁逐行
  `Create`（名字走 registry 解析），断言 5 行全部 active；断言 `speech-to-text-sensevoice` 的 `ActiveConfig().dataRoot`
  等于 `home/speech-to-text/sensevoice`（即 `!!js dshHomePath` 真的求值了）；等 `deepseek-asr` 变 ready 后
  经 `/api/remote.mux` 跑 `speech/follow`、HTTP 跑 `speech/catalog`（两个提供方、`selection {mode:auto,
  providerId:deepseek-asr, language:auto}`、默认上限 4 MiB/120 s）与 `speech/transcribe`（`zh` 提示对 cloud provider
  归一为 `auto`），并断言假服务端收到的路径 `/v1/tools/asr`、`x-dsh-auth-token` 头、multipart 单 `file` 字段
  （`recording.wav`、`audio/wav`、WAV 字节原样），以及 `duration_ms` 被用成 `audioSeconds`。

## 未移植

无。

## 未移植（非宿主行为）

- `docs/DETAIL*.md`、`preview*.svg`、`icon.svg`、`locale/*.json`、`README*`、`tsconfig.json`、`tsdown.config.ts`：
  bundle 的说明/图标/文案与构建脚本；插件管理器展示用的元数据在 `packages/util/official-bundles`。

## 偏差

1. **补丁即数据。** DSH 的 profile 组合器读安装包里的 YAML；Go 把同样的行写成表并用测试钉住发布文件
   （与 `packages/bundle/base`、`read-aloud-bundle` 相同做法）。用户可见后果：无——行 id/name/config/顺序逐行相同。
2. **`!!js` 的求值在创建行时进行。** DSH 由 Loader 的 `evaluate()` 求值；Go 由 `third_party/loader` 的白名单解释器
   对着行的上下文求值，`dshHomePath` 解析到 ZeoKeel 的 home（HANDOFF §0 第 6 条：数据根换成 `~/.zeokeel`）。
   用户可见后果：模型缓存目录是 `~/.zeokeel/speech-to-text/sensevoice` 而不是 `~/.dsh/...`；目录结构与 DSH 相同。