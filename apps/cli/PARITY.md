status: done

# PARITY — apps/cli

DSH: `apps/cli` (`@deepseek-ai/dsh`, the `dsh` bin) v0.2.3-alpha.3. Binary: `zeokeel`.

The launcher surface is the shape DSH's `bin.ts` dispatches: `zeokeel <profile>` (shorthand
for `--profile <name>`), the launcher's own flags, `zeokeel plugin`, and the config dumps. Help
texts, flag names, usage diagnostics, and exit codes are byte-identical to the ones the published
`commander` package renders for DSH's `args.ts`; `tools/dshgolden/cli-args.mjs` records them and
`testdata/cli-args.json` replays 115 argv cases in `args_test.go`. The three help texts printed to
stdout (`zeokeel --help`, `zeokeel plugin --help`, `zeokeel web --help`) are additionally pinned
against recorded published-CLI stdout in `testdata/dsh/` by `help_golden_test.go` (see deviation 12).

| DSH file | Go file | Status |
| --- | --- | --- |
| `src/bin.ts` (dispatch, `StartupError` → exit 1) | `main.go` (`Run`, `StartProfile`, `StartWeb`) | done |
| `src/args.ts` | `args.go` (`ParseArgs`, `Invocation`), `help.go` (help texts) | done: commander's texts, resolution order, and exit codes replayed from the golden |
| `src/profile-boot.ts` (`runProfile`, `prepareProfile`, `createAppReady`, `homePatchPath`, `PROFILE_ROOT_CONFIG`, `initializeProfileFromDefault`, `userAgentProfile`) | `main.go` (`StartProfile`), `profile_boot.go` (`InitializeProfileFromDefault`), `dump_config.go` (`prepareProfile`, `homePatchPath`) | done |
| `src/dump-config.ts` | `dump_config.go` (`runDumpConfig`, `collectConfigDumpLayers`); the renderer is `packages/boot/app-boot/config_dump.go` | done |
| `src/dump-config-schema.ts` | `dump_config_schema.go` (`runDumpConfigSchema`); the projector and document builder are `packages/boot/app-boot/configschema_*.go` | done: stdout document, stderr diagnostics, and the exit code are byte-identical to DSH's for the fixture profile (`config_schema_test.go`) |
| `src/startup-diagnostics.ts` | `startup_diagnostics.go` (`reportStartupFailure`) | done: DSH's warning line, envelope keys, `$HOME/logs/startup-<timestamp>-<uuid>.log` name, 0700 directory and 0600 file, and the save-failure fallback (see deviation 10) |
| `src/installed-bin.ts` | `RunWithOptions` (`apps/cli/main.go`), `appboot.ProfilePnpmInvocation` (`profile_context.go`) | done: the installed carrier's `packageManager` reaches `profileContext` and `plugin`; `manageDesktopProfile` stays accepted by `ParseArgs` with no caller (deviation 11) |
| `src/plugin.ts` (DSH forwards to pnpm) | `plugin.go` | replaced: this build is source plugins only (HANDOFF §7 D6) — `list`, `enable`, `disable`, `config`; every package-manager command answers D6's unsupported diagnostic |
| `src/process-shutdown.ts` | `main.go` (`runProfile`) | done: SIGINT → dispose, exit 130; SIGTERM → dispose, exit 0 |
| `packages/boot/app-boot` `loadEnv`/`loadLayeredEnv` | `packages/boot/app-boot/env.go` | done |
| `packages/boot/app-boot` `installFailLoud` | `packages/boot/app-boot/failloud.go` | done (Go shape, see that file's comment) |
| `installProxyFromEnvironment` (`profile-boot.ts`) | `main.go` (`StartProfile`) + `packages/util/http-proxy` | done |
| — | `plugins.go` | Go-only compile-time assembly (blank imports) |
| `src/bin.ts` | `cmd/zeokeel/main.go` | the executable entry; `apps/cli` is a library (`Run`, `StartProfile`, `StartWeb`) so `apps/desktop-host` can reuse it |

## 用户可见能力对照表（四类判定）

逐条对照 DSH `apps/cli/src` 里**用户能看到/用到**的面（命令、子命令、选项、帮助全文、退出码、
诊断文案、环境变量、TTY 行为）。判定只有四种：**已对齐** / **形态差异**（写清用户可见后果）/
**按决策不做**（HANDOFF 决定项） / **真实缺口**（要修）。证据列给出钉住该结论的测试或脚本名。

| 用户可见能力 | DSH（`apps/cli`） | 本包（`zeokeel`） | 判定 | 证据 |
| --- | --- | --- | --- | --- |
| `zeokeel <profile>` 简写 | `dsh <name>` → `--profile <name>`；第一个本解析器不认识的 token 起算 app 参数 | 同解析顺序 | 已对齐 | `args.go`；golden `apps/cli/testdata/cli-args.json` 115 例 |
| `--profile <name>` | 重复选择报 `select a profile only once`；空值报 `--profile needs a name` | 同文案、同退出码 1 | 已对齐 | `args_test.go`（golden 重放） |
| `--from-default-profile <name>` | 用 shipped 模板重建 profile；空值报错；shipped 名不可当目标 | 同语义（暂存目录 + 替换/回滚） | 已对齐 | `profile_boot_test.go`、`main_test.go` |
| `--patch <path>` | 可重复；空值报 `--patch needs a path`；按 argv 顺序叠加 | 同 | 已对齐 | golden 用例 `--patch=`/`--patch a.yml --patch b.yml` |
| `--dump-config` / `--dump-default-config` / `--dump-config-schema` | 三者互斥、不接受 app 参数、`--dump-default-config` 不收 `--patch`；stdout 文档 + stderr 诊断 + 退出码 | 同文案、同字节输出（fixture profile） | 已对齐 | `config_schema_test.go`、`dump_config_test.go` |
| `-V` / `--version` | `getDshRuntimeVersion()`（0.2.3-alpha.3）→ stdout + 退出码 0 | `appboot.DshRuntimeVersion` | 已对齐 | golden `-V`/`--version`/`custom -V` 三例 |
| `--help` / `-h` 全文 | commander 从 `args.ts` 渲染：Usage/Description/Arguments/Options/Examples 全段 | 逐字节同文本（产品名换成 zeokeel；换名后变长的两段按 commander 的 80 列规则重折行） | 已对齐 | `help.go`；`help_golden_test.go` 对 golden `testdata/dsh/root-help.txt` 逐字节比对（重折行由测试按贪心规则现算，不写死） |
| `plugin --help` 全文 | commander 的转发子命令帮助（"forwarding … to pnpm"） | D6 替换成 list/enable/disable/config 文案；Usage/Arguments/Options 骨架、空行、列位与选项文案同 DSH | 按决策不做 | 偏差 6；`help_golden_test.go` 对 golden `testdata/dsh/plugin-help.txt` 逐字节比对，替换段落以"DSH 原文 + 我们原文 + 原因"表登记 |
| `plugin` 子命令本体 | 把剩余参数原样交给 pnpm（add/remove/why…） | 只做编译期行的 list/enable/disable/config；`add` 收窄为行声明；npm 风格 spec 报 D6 诊断 | 按决策不做 | `plugin.go`、`plugin_add_test.go` |
| 未知子命令提示 | 不识别子命令：`dsh frob` 当 profile 名 → `dsh: profile "frob" does not exist; create it with 'dsh plugin --profile frob add <package>'` | 同文案（前缀 `zeokeel:`，建议里保留 DSH 的 `dsh plugin` 原文） | 已对齐 | 偏差 9；`app_boot_test.go`、实跑 `zeokeel nosuchprofile` → stderr 一行 + exit 1 |
| 该错误的输出形态 | 该错误不是 `StartupError`，`runCli` 重新抛出 → Node 打印**堆栈** | 打印一行干净文案 | 形态差异 | 用户可见后果：本包不显示 Node 堆栈（噪声更少，信息量相同） |
| 退出码 | help/version 0；用法错误 1；启动失败 1；SIGINT 130；SIGTERM 0 | 同 | 已对齐 | golden 的 `mode=exit` 用例；`main_test.go` 信号用例 |
| stdin 管道行为 | launcher 不读 stdin，也不因 `stdin` 不是 TTY 改变行为（无交互提示） | 同（不读 stdin） | 已对齐 | `args.go`/`main.go` 无 stdin 读取；实跑 `zeokeel --help < /dev/null` 正常 |
| 颜色 / TTY 检测 | launcher 无 ANSI 颜色、无 `isTTY` 分支（诊断一律纯文本） | 同 | 已对齐 | `help.go`、`startup_diagnostics.go` 均为纯文本 |
| 日志级别与 `--debug` | launcher 没有 `--debug`/级别开关；内核告警走 stderr + `startup-<ts>-<uuid>.log` | 同（`zeokeel [level] <logger>: <msg>` 到 stderr + 同一诊断文件） | 已对齐 | 偏差 3/10；`startup_diagnostics_test.go` |
| `--port` 冲突提示 | 监听失败原样带到启动诊断（`listen EADDRINUSE …`）；桌面恢复对话框换成"退出其它实例"专门说明 | 同诊断；桌面见 `apps/desktop` 的 `StartupAddressInUse` | 已对齐 | `app_boot_test.go`（EADDRINUSE 夹具）、`apps/desktop/fatal_recovery_test.go` |
| 启动诊断文件 | `$DSH_HOME/logs/startup-<ts>-<uuid>.log`，0700 目录/0600 文件，写失败则打印整份报告 | 同路径形状与权限 | 已对齐 | `startup_diagnostics_test.go`；偏差 10 说明 body 渲染差异 |
| 登录 URL 打印 + 自动开浏览器 | 打印 `dsh <profile>: <url>`；`--no-open` 抑制；SSH 会话抑制 | 同（`zeokeel <profile>: <url>`） | 已对齐 | `main.go`；web-app 包 `launchedThroughSsh` |
| `.env` 分层 / HTTP 代理 / fail-loud | inherited → cwd → home；从快照装代理；fatal 即退出 | 同 | 已对齐 | `packages/boot/app-boot`；`env_proxy_test.go` |
| `--profile desktop` | 拒绝：`profile "desktop" is managed exclusively by the … application` | 同文案（产品名换 ZeoKeel） | 已对齐 | golden `desktop`/`Desktop`/`DESKTOP`、`plugin --profile desktop` 用例 |
| 未知选项（`--bogus`） | launcher 不认即结束自己的参数，交给 app | 同 | 已对齐 | golden `['--bogus']`、`['web','--host','…','--future-web-flag']` |
| `zeokeel web --help` 全文 | web app 自己的帮助：Usage/Description/Options + **Examples 段**（7 条） | 逐字节同文本：Examples 段与 80 列折行/续行缩进都在，命令名按本 launcher 记作 `zeokeel web`（DSH 记作 `dsh --profile web`），`--patch` 已撤掉（它是 launcher 旗标，DSH 的 web 命令表也没有） | 已对齐 | `packages/bundle/web-app/startup.go` 的 `WebHelp`；`packages/bundle/web-app/help_golden_test.go` 对 golden `testdata/dsh/web-help.txt` 逐字节比对，并断言只有含命令名的 7 行不同；`help_golden_test.go` 再断言 `Run(['web','--help'])` 的 stdout 就是这个常量、`--patch` 仍被接受但不出现在帮助里 |

结论：22 行 = **已对齐 19 · 形态差异 1 · 按决策不做 2 · 真实缺口 0**。形态差异是「profile 不存在的
错误带不带 Node 堆栈」；本轮修掉唯一真实缺口 `web --help`（缺 Examples 段、多一行 `--patch`），三份
help 现在都由 `testdata/dsh/` 的已发布 CLI stdout 逐字节钉住，偏差只留"产品名 / 命令名"与 D6 的
`plugin` 文案两处，且写进偏差 6/12 与测试里的替换表。

## 未移植

无。宿主行为已全部移植；余下两项都是"本构建没有 Node 模块加载器、只有编译期源码插件"
（HANDOFF §7 D6）的派生面，不是能力缺口，见下节。

## 按产品决定不做（C 类）

1. **`--dump-config-schema` 的行解析。** DSH 用 Node `import()` 把每一行的模块读进来取 `Config`
   导出；本构建按行名查 `internal/registry` 再读 `ConfigSchema()`（`dump_config_schema.go`）。
   projector、文档构造与 collect 遍历都是 DSH 源码的逐行移植，字段级映射与"Config 声明仍有差
   别的行"记在 `packages/boot/app-boot/PARITY.md`。**用户可见后果**：stdout 文档、stderr 诊断与
   退出码对 fixture profile 逐字节相同（`config_schema_test.go`）；只有注册表里没有的行才会给出
   DSH 的 `Cannot find package '<name>' imported from <url>`，只有 `Config` 不是
   `*schemastery.Schema` 的行才会给出 `Config is not a native Schemastery schema` —— 今天没有这两种行。
2. **`desktop` profile 保留不用。** `--profile desktop` 与 `plugin --profile desktop` 按 DSH 原文案
   拒绝；`manageDesktopProfile` 仍被 `ParseArgs` 接受，但没有调用方传它。**用户可见后果**：桌面
   形态由 Wails 壳（`apps/desktop`）直接启动内建 `web` profile，命令行不再有第二个 profile 可选。

## Behaviour

`zeokeel <name>` resolves to `--profile <name>`; the launcher's own flags come first and end at
the first token it does not own (`zeokeel web --port 8080` passes `--port 8080` to the app,
`zeokeel web --dump-config` dumps). A boot then: loads the layered `.env` environment
(inherited → invoking directory → Harness home), installs the outbound proxy from that snapshot,
arms the fail-loud guard, prepares the profile (initialising it from a shipped template on first
use, or replacing it with `--from-default-profile`), composes bundle → profile
`cordis.patch.yml` → home `cordis.patch.yml` → `--patch` files → telemetry switch
(`ZEOKEEL_TELEMETRY_DISABLED`, HANDOFF D15), provides `profileContext`, the launch-environment
snapshot, `cmdlineArgs`, `appExit` and `appReady`, boots via `appboot.Boot`, launches the web
server when the composition mounts one, commits `appReady`, prints the unresolved-rows note and
`zeokeel <profile>: <login URL>`, opens the browser unless the app's `--no-open` said otherwise or
the run is over SSH, and runs until SIGINT/SIGTERM or the tree's own exit request.

`zeokeel plugin --profile <name> <command>` lists the composed rows
(`<state>\t<entry-id>\t<module>`), and writes `enable`/`disable`/`config` edits into the
profile's own `cordis.patch.yml` through `packages/boot/plugin-manager`'s patch writer — the same
layer the client edits through the plugin manager. `config <id>` prints the row's effective config
as JSON; `config <id> <json>` sets it; `config <id> null` clears the override.

## Deviations

1. **Row lookup.** `Lookup` is `internal/registry`; every row is answered by a ported package
   (the former `web-app` glue now lives in `packages/bundle/web-app`).
2. **App flags are validated before boot.** DSH's `web` flags are parsed by the `web-startup` row
   inside the mounted tree; this build parses the same family (`packages/bundle/web-app`
   `ParseWebStartup`) once the profile is loaded and before `appboot.Boot`, so `zeokeel web -h`
   prints the web help and `--port abc` fails without mounting anything. The texts, flag names,
   and exit statuses are DSH's.
3. **Logs.** Kernel warnings/errors print to stderr as `zeokeel [level] <logger>: <message>`; the
   Loader's per-row `Cannot find package` warnings are folded into the unresolved-rows note.
4. **Browser handoff** uses `xdg-open`/`open`/`rundll32` instead of the `open` npm package.
5. **Environment variable names** (HANDOFF D15): the telemetry switch is read as
   `$ZEOKEEL_TELEMETRY_DISABLED`; DSH's `$DSH_TELEMETRY_DISABLED` is no longer read. The same
   rename covers the telemetry *configuration* names the shipped composition spells
   (`DSH_TELEMETRY_OTLP_URL`, `DSH_TELEMETRY_MODE`, `DSH_PRODUCT_ANALYTICS_OTLP_URL`): its
   `!!js process.env.DSH_…` expressions resolve through `appboot.LoaderEnvLookup`, which reads
   the `ZEOKEEL_`-named variable and never the `DSH_`-named one, so a value left over from a DSH
   installation cannot turn uploads on. Home-class `DSH_` names stay as DSH spells them only where
   they are protocol (`DSH_USER_AGENT_SUFFIX` for model attribution, and the model-visible
   `DSH_HOME`/`DSH_SESSION_ID` shell facts in `packages/shell/shell-env`).
6. **`plugin` is not a package manager.** DSH's forwarder hands its arguments to pnpm; this build
   installs nothing (D6), so the same command name serves the compiled-in plugin surface and
   package operations return D6's unsupported diagnostic instead of a pnpm result.

9. **`plugin add` is narrowed to row declaration.** DSH's `dsh plugin --profile <name> add
   <package>` runs pnpm and the profile then composes the row that package's bundle inserts. This
   build has no installer (D6), so `add` accepts exactly a row name it compiles in: it creates a
   missing profile from its shipped template (`@deepseek-ai/dsh-base` for a name without one —
   DSH's `DEFAULT_PROFILE_BUNDLES`), then either enables the row a bundle already declares or
   appends `insert: [{ id, name }]` to the profile's own patch layer, so the profile declares the
   row. `add` therefore makes the profile-missing diagnostic's advice — `create it with 'dsh
   plugin --profile x add <package>'`, kept verbatim from DSH — executable without changing DSH's
   text. An npm-style spec (a version, range, path, URL, git spec, or an unknown name) still
   answers D6's unsupported diagnostic, and nothing is written. The derived entry id is the last
   name segment without the `dsh-` prefix (`@deepseek-ai/dsh-schedule` → `schedule`).
10. **Startup diagnostics report body.** DSH renders it with Node's `util.inspect`
    (depth: null, showHidden: true), which prints JavaScript object internals — including stack
    frames — that Go errors do not carry. The envelope is DSH's: the exact warning line, the
    inspected object's key names and order (`timestamp`, `dshVersion`, `nodeVersion`, `platform`,
    `arch`, `profile`, `error`), the `startup-<timestamp>-<uuid>.log` file name, 0700 directory,
    0600 `wx` file, the printed path, and the "could not write startup diagnostics" fallback that
    prints the whole report. `nodeVersion` carries `runtime.Version()` (`go1.2x.y`) and `arch`
    `process.arch`'s spelling (`x64`); the error renders as `StartupError { … }` with `message`,
    `entries`, `composition` and `configurationPath` (DSH also shows its non-enumerable `startup`
    log records, which this build does not capture).
11. **Installation-owned options are carried, not used.** `RunOptions.PackageManager`
    (`installed-bin`'s bundled pnpm invocation) reaches `profileContext.packageManager` with DSH's
    `ProfilePnpmInvocation` shape and is absent from the context's JSON when unset, so the wire
    shape and the desktop carrier's contract match. Nothing consumes it: this build runs no package
    operations (D6).
7. **`--from-default-profile` semantics** are DSH's, including the staging-directory replacement
   and the refusal of shipped names; unlike DSH, a restore failure reports `errors.Join` of both
   causes rather than an `AggregateError`.
8. **Version.** `-V` prints `appboot.DshRuntimeVersion` (`0.2.3-alpha.3`), the value DSH's
   `getDshRuntimeVersion()` reports from the app-boot package it reads.
12. **Help texts are pinned to recorded stdout.** `zeokeel --help`, `zeokeel plugin --help`, and
    `zeokeel web --help` are compared byte for byte against the published CLI's stdout in
    `testdata/dsh/` (`help_golden_test.go` here and in `packages/bundle/web-app`; that directory's
    README records the commands and the CLI version). Two kinds of deviation are allowed and listed
    in the tests, never assumed: the product/command name (DSH's `dsh`, and `dsh --profile web` for
    the profile this launcher spells `zeokeel web`), and D6's `plugin` wording. The rename makes
    `zeokeel`/`$ZEOKEEL_HOME` long enough that commander re-wraps the program description and the
    `--profile` help one word earlier; `help_golden_test.go` recomputes those breaks with the same
    greedy 80-column rule instead of trusting hand-typed ones. The capture came from the only
    published CLI on this machine (0.2.2-rc.5) while the source this port tracks is 0.2.3-alpha.3;
    the `web` flag table is unchanged between them — the option names, order, and descriptions
    transcribed from the alpha.3 source reproduce the rc.5 rendering exactly.
13. **Help width is fixed at 80 columns; DSH follows the terminal.** Commander reads
    `process.stdout.columns` when stdout is a TTY (`getOutHelpWidth`) and re-wraps the option help
    to it, and it skips wrapping entirely when the remaining width drops under its 40-column
    minimum. Measured on the published CLI with `script -qc "stty cols N; dsh web --help"`: `N=120`
    puts `--host`'s help on two lines of 120 and 82 columns, `N=60`/`N=40` print it on one
    unwrapped line, while `N=80` (and any pipe) matches the goldens. This build writes fixed text,
    so all three help texts are byte-identical to DSH for a pipe or an 80-column terminal and
    differ in line breaks on wider or narrower terminals. Closing it needs a real renderer (option
    table → `formatItem`/`wrap` at the probed width, with the 40-column floor) plus a terminal-width
    probe on every platform, so it is recorded here rather than hand-wrapped per width. The
    `Examples:` block is literal (`addHelpText('after', …)`) and never re-wraps, so it is identical
    at every width.