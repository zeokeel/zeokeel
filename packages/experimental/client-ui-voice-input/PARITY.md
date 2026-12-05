status: done

# PARITY — packages/experimental/client-ui-voice-input

DSH: `packages/experimental/client-ui-voice-input`（`@deepseek-ai/dsh-experimental-client-ui-voice-input` v0.2.3-alpha.3），
由可选 bundle `@deepseek-ai/dsh-experimental-voice-input-bundle` 插入（行 id `ui-voice-input`）。

| DSH file | Go file |
| --- | --- |
| `src/index.ts`（宿主入口：`export function apply(): void {}`） | `index.go`（`Plugin`：无 Config、无 `inject`、无服务，`Activate` 不动任何东西）+ `package.go`（`PackageName`、`registry.Register`，行名即 npm name） |
| `src/client/**`（输入框旁的麦克风控件、波形、设置页准备卡片/安装提示、录音与 PCM 采集、就绪镜像、本地化） | 不移植：浏览器半边原样随内嵌 DSH 前端构建发布（`frontend/dist` 已含本包），由 client/modules 对已启动且带 `dsh.client` 清单的行组合 |
| `src/css-modules.d.ts`、`tests/*.client.spec.*` | 不移植：TypeScript 类型声明与 jsdom/React 用例，测的是 client 半边 |

宿主面：DSH 的 `apply()` 是空函数，所以这里唯一的宿主职责是"让 Loader 行以 active fiber 存在"，从而让 client/modules
把 `./client` 的 `dsh.client` 清单并进浏览器启动图。行名与 npm 包名一致（`@deepseek-ai/dsh-experimental-client-ui-voice-input`）。

浏览器半边调用的 Remote 面由 Go 包 `packages/experimental/api-speech-to-text` 提供（`speech/catalog|follow|configure|
prepare|cancelPreparation|transcribe`，线名与 `lib/typert.remote-client.js` 一致，见该包 PARITY）；
`mountVoiceInput` 里的 `ctx.remote.$mount(...)` 与 `ctx.slots.register(...)` 都是 client 侧机制，宿主无对应物。

## 用例

DSH 的 9 个 `tests/*.client.spec.*` 全是浏览器端（jsdom + React Testing Library），不移植。
Go 侧 `package_test.go`：

- `TestTheHostRowMountsAsAnActiveNoOp`：行名可解析、挂载后 fiber 为 active，且插件不声明 `Inject`/`ConfigSchema`
  （对应 DSH 空 `apply()` 的契约）。
- `TestTheLoaderRowResolvesByPackageName`：Loader 按 `ui-voice-input` + npm 包名创建行并激活。

## 未移植

无。

## 未移植（非宿主行为）

- `src/client/**`、`src/css-modules.d.ts`、`tests/*.client.spec.*`：浏览器代码与前端用例（原样来自 npm 发布产物）。
- `locale/*.json`、`README*`、`tsconfig.json`、`tsdown.config.ts`：前端文案与构建脚本。

## 偏差

1. **宿主入口是显式 `Plugin` 而不是 `registry.RegisterBrowserOnly`。** 二者在内核里等价（都是一个没有 inject/Config/
   service 的空 fiber）；这里写成 `index.go` 的 `Plugin` 以便与 `src/index.ts` 逐文件对应，也便于 `package_test.go`
   直接断言"无 inject、无 config schema"。用户可见后果：无。
2. **不注册任何服务。** DSH 的宿主 `apply()` 也不注册；前端所需的全部状态来自 `speech` Remote 命名空间与 client 侧
   store/slots。用户可见后果：无——语音按钮在 bundle 启用后与 DSH 相同地出现在输入区。