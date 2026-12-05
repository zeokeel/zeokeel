status: done

# @deepseek-ai/dsh-web-app 对照

DSH: `packages/bundle/web-app` (`@deepseek-ai/dsh-web-app` v0.2.3-alpha.3)。两个 Loader 行：
`@deepseek-ai/dsh-web-app/startup`（`web-startup`，提供 `webStartup` 服务）与
`@deepseek-ai/dsh-web-app`（`web-runtime`，提供 `webApp`、挂载 frontend-static、注册 bash 运行时变量）。

| DSH | Go | 说明 |
| --- | --- | --- |
| `src/public-url.ts` | `startup.go` `ParsePublicURL` | 逐条拒绝原因与 DSH 原文一致，路径补尾斜杠 |
| `src/startup.ts` | `startup.go` `ParseWebStartup`/`StartupPlugin`/`WebHelp` | `--host/--port/--public-url/--trusted-host/--no-open/--tls-*`、通配地址拒绝、成对 TLS、`--help` 不提供服务；`WebHelp` 是 `dsh web --help` 的逐字节文本（golden `testdata/dsh/web-help.txt`，见偏离 7） |
| `src/index.ts` | `index.go` `RuntimePlugin`/`WebApp`/`ConfigSchema` | 校验对外 URL、zone-id 拒绝、明文 HTTP 警告、`webApp`、frontend-static、`shellEnv` `web-runtime` 变量 |
| `cordis.patch.yml`、`presets/*.patch.yml` | — | 原样内嵌，由 app-boot 组合 |
| `tests/public-url.spec.ts` | `startup_test.go` | 全部用例（5 条接受 + 8 条拒绝） |
| `tests/startup.spec.ts` | `startup_test.go` | 全部用例（旗标发布、通配拒绝、缺省、`--help`、非数字端口、`--public-url` 仅公告、未配对 TLS、坏 URL） |
| `tests/web-app.spec.ts` | `index_test.go` | 除去"打印/开浏览器"两例（见偏离 1）与 dist 锚点一例（见偏离 4） |
| — | `index_test.go` | Go 补充：`ConfigSchema` 缺省值、explicit `null` 的 `publicUrl`、frontend-static 实际服务断言 |

未移植的 spec 见"未移植（非宿主行为）"。

## 偏离

1. **打印 URL 与打开浏览器在 apps/cli。** DSH 由本插件在 Loader settle + `auditStartupEntries` 之后
   emit `webserver/entry-url`、逐行 `console.log`、再把首个 `open` entry 交给默认浏览器。
   Go 把这一步放在 `apps/cli.Run`（`webserver.Launch` 收集 → 打印 → `xdg-open`/`open`/`rundll32`），
   因为 Go 的 `webServer` 在 Boot 返回后才可读且 CLI 需要入口 URL 做登录提示。
   影响：`printUrl`/`openBrowser` 两个配置仍被 schema 校验但不再改变行为；`ANNOUNCED_ROOTS` 的
   "每进程只公告一次"由 CLI 的单次调用保证。`tests/web-app.spec.ts` 的
   "publishes and opens entries…" 与 "keeps startup dormant…" 两例因此不适用（对应行为由
   `apps/cli` 的启动测试覆盖）。
2. **`webApp.getAdvertisedUrl()` 返回 `(string, error)`**：Go 的 `webServer.GetOrigin()` 可能因未绑定
   端口或 zone-id 失败，DSH 的 `getOrigin()` 会抛异常。
3. **`shellEnv` 是可选依赖**：DSH 用 `ctx.inject(['shellEnv'], …)`；Go 用 `ctx.Inject` 挂子 fiber，
   没有 `shellEnv` 的组合仍能挂载本行（与 DSH 行为相同）。变量名保持 DSH 的 `DSH_WEB_URL`
   （HANDOFF §7 D15 在 M6 统一改名）。
4. **dist 锚点**：DSH 用 `createRequire(...).resolve('@deepseek-ai/dsh-web-frontend/package.json')`
   推导 `dist/index.html`；Go 挂载 frontend-static 时传 `distIndex: dist/web/index.html`
   （内嵌 `frontend.FS`，见该包 PARITY）。`tests/web-app.spec.ts` 的锚点断言因此不适用。
5. **`publicUrl` 的 transform 只声明不执行。** DSH 的 `publicUrl` 是
   `z.transform(z.string(), value => parsePublicUrl(value).href)`（抛错并归一化）。Go 的 schema 声明同一个
   transform 节点（`--dump-config-schema` 因此带 DSH 的 `transform` 标记与 limitation），但回调是直通：
   本内核会把 schema 拒绝统一变成裸 `invalid config`（HANDOFF §5 内核待办），会丢掉 DSH 的错误文案。
   校验与归一化在 `Activate` 里由 `ParsePublicURL` 完成，文案与 DSH 一致。
6. **`internals` 测试钩子不移植**：DSH 通过 `internals.resolveDistIndex`/`openBrowser` 注入替身；
   Go 的等价物是 `frontendstatic.Plugin{FS: …}` 与 CLI 的 `openBrowser`（包内可直接替换）。
7. **`WebHelp` 的命令名与 `--patch`**：`WebHelp` 是 `dsh web --help` 的逐字节文本，唯一差异是命令名
   —— DSH 的 `webCommand().name()` 写 `dsh --profile web`，本构建的 launcher 把同一个 profile 记作
   `zeokeel web`（`zeokeel --profile web` 等价，见 `apps/cli` 的根帮助），因此 Usage 行与 7 条
   Examples 只换了名字、并按 DSH 的第 45 列重排了名字后的空格；选项顺序、措辞、80 列折行与续行缩进、
   空行、结尾空行都是 DSH 的（`help_golden_test.go` 逐字节钉住，并断言"只有这 7 行不同"）。
   `--patch <path>` **不再出现在本包里**：它是 launcher 自己的覆盖层旗标（`zeokeel --help` 的 Options
   段、`splitLauncherArgs` 在 app 解析前剥掉），DSH 的 web 命令选项表也没有它 —— 之前那行是从
   launcher 面误抄进 app 帮助的。

## 未移植（非宿主行为）

- `tests/browser-launcher.host.spec.ts`、`tests/browser-open.host.spec.ts`：浏览器启动器的 spawn/错误
  文案；Go 的启动器在 `apps/cli`（`xdg-open`/`open`/`rundll32`），由该包的启动测试覆盖。
- `tests/browser-defaults.spec.ts`、`tests/event-isolation.host.spec.ts`：分别断言 bundle patch 的
  `ui-sidebar-browser` 缺省与 `connection` 的 source 策略——属 loader patch 组合与 `client/connection`
  的行为，Go 由 `third_party/loader`/`packages/boot/app-boot`/`packages/client/connection` 的测试覆盖。
- `tests/desktop-office.spec.ts`、`tests/document-preview.spec.ts`、`tests/document-conversion.e2e.ts`、
  `tests/office-composition.spec.ts`、`tests/product-analytics.spec.ts`：桌面/office/遥测插件在
  bundle 组合下的端到端断言，属阶段 4（apps/desktop）与各插件包。
- `tests/*.client.spec.ts`（浏览器半边）：由已发布的 DSH 前端产物提供，按 CONVENTIONS §3 不移植。

## 测试

`go test -tags purego -count=1 -p 1 ./packages/bundle/web-app/` → ok（22 个用例，含真实
127.0.0.1 监听、自签 TLS 监听、frontend-static 真实 GET，以及 `help_golden_test.go` 对
`testdata/dsh/web-help.txt` 的逐字节比对）；`-race`（CGO_ENABLED=1）→ ok。
