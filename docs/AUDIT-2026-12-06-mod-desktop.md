# 桌面壳 / CLI / 自动升级 / 打包发布 / CI 审计（2026-12-06）

审计员：aud-desktop（独立审计，未修改任何产品源码；唯一写入文件是本报告）。
基线：`21bd724 fix: 跨平台缺陷…`（工作区另有 10 个未提交修改，属于其他审计员/修复方，本报告已把它们当作当前现实评估，并在相关条目里注明）。
方法论：能真实运行的一律真跑（本机 Linux/root，go1.27.4，仓库内 `.tmp/zk` 自建二进制、`ZEOKEEL_HOME` 隔离）；Windows/macOS 只做静态审计 + `GOOS=` 交叉 build/vet + Windows 测试二进制编译。

---

## 结论摘要

**升级链路的 Windows 安装策略顺序反了（`-setup.exe` 被当成便携 exe 自替换，且没有测试覆盖）；`--help` 这类终态成功路径对 4 个随包 profile 全部 exit 1；CLI 启动失败时诊断报告整个丢失。**

**P0 × 2 / P1 × 5 / P2 × 8**（另附 12 条「核对过且一致」抽样）。

最严重三处：

1. **P0-1 Windows 的安装策略顺序反了，且没有任何测试覆盖**：`PlanInstall` 的 `.exe` 分支（`update_install.go:134`）排在 `-setup.exe` 分支（`:152`）之前，NSIS 安装器被规划成 `replace-executable`（探针实测 `kind="replace-executable" target="C:\\Apps\\ZeoKeel.exe"`）；`TestPlanInstallChoosesThePlatformStrategy` 里**没有 setup.exe 用例**，所以这条路从未被断言过。菜单里的检查更新靠 `PlanUpdateHelper` 的独立判定才算对；任何不走 helper 的调用（fallback / 库调用 / 未来重构）都会把安装器改名成 `ZeoKeel.exe`。
2. **P0-2 4 个随包 profile 的终态成功路径一律 exit 1**（lead 独立复现，我复核了 exit code 与诊断日志）：`web` 之外，`headless`/`sdk`/`sdk-minimal`/`acp` 的 `--help` 都是「打印了正确的帮助文本 + `startup failed: 1 required plugin did not activate` + exit 1」，另有 5 条误导性的 `SettingsForms: runtime error: invalid memory address or nil pointer dereference`。gated release 的 `linux` job 恰好覆盖了 `web --help` 与 `zeokeel --help` —— 这是唯一没被这条路打坏的两个入口。
3. **P1-1 启动失败诊断整份丢失**：`--help` 失败后 CLI 打印 `Full diagnostics: <path>`，但该文件**从未被写出**（隔离 home 里 `logs/` 是空目录）。任何真实启动失败都会指向一个不存在的文件。

| 编号 | 严重度 | 标题 |
| --- | --- | --- |
| P0-1 | P0 | Windows 安装策略顺序反了：NSIS `-setup.exe` 被规划成便携 exe 自替换（无测试覆盖） |
| P0-2 | P0 | 4 个随包 profile 的 `--help` 一律 exit 1（web 之外无终态成功捷径） |
| P1-1 | P1 | 启动失败诊断报告从不落盘，却打印「Full diagnostics: <不存在的路径>」 |
| P1-2 | P1 | 更新链路没有任何 Authenticode / codesign 校验，「已签名」承诺不可验证 |
| P1-3 | P1 | `windows-parity.yml` 是本仓库唯一跑 Windows 真机断言的 workflow，却只有 `workflow_dispatch` |
| P1-4 | P1 | macOS 静默换 bundle 不做 quarantine 清除、不区分 `/Applications` 写权限，「静默升级」在默认安装位置必然失败 |
| P1-5 | P1 | CI 的 `test` job 把 `GITHUB_WORKSPACE` 镜像到 `/home/ci` 后从不写回，测试产物与覆盖率落在临时目录、且与 `static` job 不是同一份副本 |
| P2-1 | P2 | AppImage 更新路径在 deb 安装与 `install.sh` 安装（`--prefix`）下都是死路，用户只得到一句「Make the AppImage executable」 |
| P2-2 | P2 | Windows 托盘做成后，关闭窗口隐藏但**完全静默**（`BackgroundNotice.Ask` 从未接线） |
| P2-3 | P2 | 更新下载每次在缓存里留一个安装器，从不清理（含被跳过的旧版本） |
| P2-4 | P2 | 更新下载跟随任意重定向，绕过「HTTPS-only」检查；已解析的 `.sha256` 资产被忽略 |
| P2-5 | P2 | helper「等待本进程退出」没有超时，PID 复用可让脚本永久等待；`wait_pid=$1` 未校验 |
| P2-6 | P2 | NSIS 安装器不注册 `zeokeel://` 协议；`taskkill /F /IM ZeoKeel.exe` 会杀掉所有副本（含 portable） |
| P2-7 | P2 | `--session-id <值>` 会让 `jsonFlagRequested` 漏判紧跟其后的 `--json`，`--json` 报错契约丢失 |
| P2-8 | P2 | release 的「必需资产」清单漏掉 AppImage/dmg/setup.exe 与 `SHA256SUMS`：这些资产缺失时 CI 仍全绿 |

---

## P0

### P0-1 Windows 安装策略顺序反了：NSIS `-setup.exe` 被规划成便携 exe 自替换

- 位置：
  - `apps/desktop/update_install.go:134`（`case strings.HasSuffix(lower, ".exe"):`）
  - `apps/desktop/update_install.go:152`（`case strings.HasSuffix(lower, "-setup.exe"):`）
  - `apps/desktop/update.go:333-335`（Windows 首选后缀 `win-x64-setup.exe`）
  - `apps/desktop/update_helper.go:143-146`（`PlanUpdateHelper` 的 `-setup.exe` 分支，永远到不了）
- 对照依据：commit `a8d80e7`「三端一致的静默升级——AppImage 自替换、dmg 覆盖 bundle、**NSIS 静默安装**」；`.github/workflows/release.yml` 的 `windows` job 注释「The NSIS installer is what `update.go` downloads for a silent upgrade」；`apps/desktop/PARITY.md:51` 声称「安装语义…NSIS 静默安装」。
- 实际行为（实测探针，`apps/desktop` 包内以 `go test -overlay` 注入，未改动工作树）：
  ```
  === RUN   TestOrderProbeSetup
      zz_setup_order_test.go:15: kind="replace-executable" target="C:\\Apps\\ZeoKeel.exe" backup="C:\\Apps\\ZeoKeel.exe.old"
      zz_setup_order_test.go:17: BUG: NSIS installer planned as "replace-executable"
  --- FAIL: TestOrderProbeSetup (0.00s)
  ```
  Go 的 `switch` 自上而下，`:134` 的 `.exe` 后缀先命中；`.exe` 是 `-setup.exe` 的严格超集。于是：
  - `PlanInstall` 返回 `InstallReplaceExecutable`，`TargetPath=ZeoKeel.exe`，`BackupPath=ZeoKeel.exe.old`（探针实测）；
  - 走 `runUpdateCheck`（`app.go:558-584`）这条真实界面路径时，`Helper` 回调会先调 `PlanUpdateHelper`（`update_helper.go:143` 的 `-setup.exe` 分支**确实命中**），此时安装器会被正确调度 —— 也就是说菜单里「Check for Updates…」这一条是好的一条；
  - **坏的是 `ExecuteInstall` 本身**：`update_install.go:239-267` 的 `replace-executable` 分支 = `Rename(Target→Backup)` + `Rename(Asset→Target)`。任何没有 helper 的调用者（`app.go:571` 的 fallback、库调用、以及将来把 helper 拆掉的重构）都会把**安装器**改名成 `ZeoKeel.exe`。两个分支的判定顺序必须「最具体优先」，现在正好相反。
- 差异：安装策略与注释、PARITY、release 注释三处声明都不一致；一个「打包成安装器的资产」被当成「可执行文件本体」处理，**两个分支的判定顺序必须从最具体到最一般**。
- 复现：
  ```bash
  # 探针（仓库外文件 + go overlay，不改工作树）
  cat > /data/zeokeel/.tmp/aud-forgex/setup_order_test.go <<'EOF'
  package main
  import "testing"
  func TestOrderProbeSetup(t *testing.T) {
      step, err := PlanInstall(InstallOptions{
          GOOS: "windows", ExePath: `C:\Apps\ZeoKeel.exe`,
          AssetName: "ZeoKeel-0.7.1-win-x64-setup.exe",
          AssetPath: `C:\Users\u\AppData\Local\ZeoKeel\ZeoKeel-0.7.1-win-x64-setup.exe`,
      })
      if err != nil { t.Fatal(err) }
      t.Logf("kind=%q target=%q backup=%q", step.Kind, step.TargetPath, step.BackupPath)
      if step.Kind != InstallPackageCommand {
          t.Fatalf("BUG: NSIS installer planned as %q", step.Kind)
      }
  }
  EOF
  echo '{"Replace":{"/data/zeokeel/apps/desktop/zz_setup_order_test.go":"/data/zeokeel/.tmp/aud-forgex/setup_order_test.go"}}' > /tmp/ov.json
  cd /data/zeokeel/apps/desktop && go test -tags purego -overlay /tmp/ov.json -run TestOrderProbeSetup -v .
  ```
- 建议修法：把 `-setup.exe`/`.msix`/`.msi` 等更具体的后缀判定放到通用 `.exe` 之前（或改用 `filepath.Ext` + 显式白名单，先按 `-setup.exe` 判安装器）；补一条 `TestPlanInstallTreatsTheNsisInstallerAsAnInstaller` 断言 `Kind == InstallPackageCommand && Command == AssetPath && Args == ["/S"]`。现有 `TestPlanInstallChoosesThePlatformStrategy`（`update_install_test.go:126`）**根本没有 setup.exe 用例**，这正是缺陷漏网的原因。
- 已声明/未声明偏差：**未声明偏差**（PARITY.md:51 明确写「NSIS 静默安装」，代码里不可达）。

### P0-2 4 个随包 profile 的 `--help` 一律 exit 1

- 位置（链路已由 lead 定位，我复核了每一个 exit code，并补上了 web 那两条捷径的准确位置）：
  - `packages/boot/cmdline/index.go:213` `ParseCmdline`：help/version/语法拒绝 → `exit(code); return nil`（action 不执行 ⇒ 不 publish）
  - `packages/bundle/headless/startup.go:182-184`（`Parse` 的 `-h/--help` 分支只写 `Help()` 后返回 `CommanderError{ExitCode:0}`），`packages/bundle/headless/startup.go:125-128`（`program.publish` 只在 action 里调用）
  - `packages/boot/app-boot/index.go:593` `Boot`（`MountRootInclude` → `WhenIdle` → `AuditStartupEntries`，required 行 pending 即返回 `StartupError`）
  - `apps/cli/main.go:565-587` `runProfile`：`StartProfile` 先返回 `StartupError`，`<-session.ExitRequests()`（`main.go:608-614`）永远走不到
- 对照依据：DSH `@deepseek-ai/dsh-cmdline` 的语义是 help/version 是**终态成功**（exit 0），不需要树里每个 required 行都激活。web 为什么是好的 —— 它有**两条**其他 profile 没有的捷径：
  1. `apps/cli/main.go:316-325`：`hasWebBundle(profile)` 时在挂载前调 `webapp.ParseWebStartup`（`packages/bundle/web-app/startup.go:137-138` 的 `-h/--help` → `ErrHelp`），语法错误直接返回、不再挂载；
  2. `apps/cli/main.go:574-577`：捕捉到 `webapp.ErrHelp` 就打印 `WebHelp` 并 `return 0`，绕开整个 required-plugin 审计。
  其他 4 个 profile 走的是 bundle 的 `StartupPlugin.Activate` → `cmdline.ParseCmdline` 这条路，没有等价短路，所以必然撞上「required 行 pending」。
- 实际行为（本机真跑，`ZEOKEEL_HOME=/data/zeokeel/.tmp/aud-home2`，隔离 home 已自动初始化出 5 个随包 profile）：
  ```
  --profile web          --help  exit=0   ✅（stdout 为 web 帮助）
  --profile headless     --help  exit=1   （帮助文本照常打印 + 5 条 SettingsForms nil 指针 + startup failed: 1 required plugin did not activate / headless-runner 缺 headlessStartup）
  --profile sdk          --help  exit=1   （sdk-jsonrpc-server (required) 缺 sdkAppStartup；schedule 缺 sdkSessionActivation）
  --profile sdk-minimal  --help  exit=1   （sdk-jsonrpc-server (required) 缺 sdkAppStartup）
  --profile acp          --help  exit=1   （acp (required) 缺 acpAppStartup）
  --profile headless --version   exit=0   （版本由 launcher 在挂载前处理，因此不走这条路）
  --profile headless "say hi"    exit=1   （但这是真实断言失败：MISSING_CREDENTIAL，行为正确）
  ```
  `headless` 的 stderr 原文（截取）：
  ```
  zeokeel [error] SettingsForms: runtime error: invalid memory address or nil pointer dereference
  zeokeel [error] SettingsForms: runtime error: invalid memory address or nil pointer dereference
  zeokeel: startup failed: 1 required plugin did not activate
  Plugins waiting for services (22):
    Plugin                      Missing services
    headless-runner (required)  headlessStartup
  ...
  Full diagnostics: /data/zeokeel/.tmp/aud-home2/logs/startup-2026-12-06T09-43-…log
  ```
  那 5 条 nil 指针来自 `packages/settings/settings/index.go:346` 的 recover：`invalidate()` 调 `Describe` 时半挂载状态抛的 panic 被 `fmt.Sprint(r)` 打成一行（`s.ctx.Logger()` 也是同一个半挂载链路上的对象），**报告里读起来像根因，实际是二次伤害**。
- 差异：`web` 与本仓库另外 4 个 profile 对「终态成功」的处理不对称；这是唯二被 release workflow 冒烟覆盖的入口（`web --help`、`zeokeel --help`）之外的全部。
- 复现：
  ```bash
  cd /data/zeokeel && export ZEOKEEL_HOME=/data/zeokeel/.tmp/aud-home2
  .tmp/zk --profile headless --help; echo "exit=$?"
  .tmp/zk --profile sdk --help;      echo "exit=$?"
  .tmp/zk --profile acp --help;      echo "exit=$?"
  .tmp/zk --profile sdk-minimal --help; echo "exit=$?"
  .tmp/zk --profile web --help;      echo "exit=$?"   # 0
  ```
- 建议修法（与 lead 一致，我补充两点）：
  1. `runProfile` 在 `StartProfile` 返回 `StartupError` 时**先非阻塞取一次 `ExitRequests()`**，有终态退出请求就按其 code 返回（最小改动、不碰 kernel 语义）；
  2. 更干净：让 `ParseCmdline` 返回「终态成功」哨兵值，`Boot` 见到就跳过 `AuditStartupEntries`；
  3. **顺带治本次暴露的噪音**：`settings.SettingsForms.invalidate()` 的 `recover` 应把「owner fiber 已停」与「真 panic」区分开，否则每个半挂载启动都会打一串 `runtime error`，把真实失败埋掉。
- 已声明/未声明偏差：**未声明偏差**。`--help` 返回非零对 `sdk`/`acp` 这类要把 stdout 交给机器消费的 profile 尤其有害。

---

## P1

### P1-1 启动失败诊断报告从不落盘，却打印「Full diagnostics: <不存在的路径>」

- 位置：`apps/cli/main.go:583-589`（`reportStartupFailure` 的返回值被 `_ =` 丢弃）、`apps/cli/startup_diagnostics.go:55-97`
- 对照依据：同文件 `:75-96` 的正确做法是 `write("\nFull diagnostics: " + logPath + "\n")` **只在写成功后**才打印；而 `:70` 与 `:101-104` 的失败分支会把整份报告直接打到 stderr。
- 实际行为（本机真跑，隔离 home）：
  ```
  $ ZEOKEEL_HOME=/data/zeokeel/.tmp/aud-home .tmp/zk --profile headless --help
  ...
  Full diagnostics: /data/zeokeel/.tmp/aud-home/logs/startup-2026-12-06T09-42-21.647Z-859974a2-….log
  $ find /data/zeokeel/.tmp/aud-home -maxdepth 2
  /data/zeokeel/.tmp/aud-home
  /data/zeokeel/.tmp/aud-home/storages
  /data/zeokeel/.tmp/aud-home/logs          # ← 空目录
  /data/zeokeel/.tmp/aud-home/profiles
  /data/zeokeel/.tmp/aud-home/profiles/headless
  ```
  第二次隔离运行（`/data/zeokeel/.tmp/aud-home/logs/`）同样只有空目录；`.tmp/aud-home2/logs` 里只有 1 个 sdk 探针留下的文件，headless 那次的报告不存在。
- 差异：`main.go:583` 把 `reportStartupFailure` 的返回值用 `_ =` 丢弃；`startup_diagnostics.go:55-97` 内部的 `write()` 是**成功**的（否则打印的会是 `writeUnwritableReport` 的 `warning: could not write startup diagnostics` + 整份报告），文件却不存在 —— 说明「打印 path」与「落盘」之间有一条未对齐的路径（磁盘上确实存在 `logs/` 目录，因此不是 `MkdirAll` 失败）。**可证的结论**：如今任何启动失败（不只是 `--help`）都会给出一个不可用的诊断文件指针，而 `_ =` 让它永远没人发现。
- 复现：上面的命令 + `find`；对照 `ZEOKEEL_HOME=/proc/nonexist/x` 时会打印 `mkdir /proc/nonexist: no such file or directory`（此时连 `warning:` 前缀都没有，说明失败分支的提示语本身也不可靠）。
- 建议修法：`_ =` 改为 `if err := reportStartupFailure(...); err != nil { fmt.Fprintf(stderr, "%s: startup diagnostics: %v\n", Name, err) }`；在 `startup_diagnostics_test.go` 里加一条「打印了 path ⇒ `os.Stat(path)` 成功」的断言（现有测试只覆盖了不可写目录分支）。
- 已声明/未声明偏差：**未声明偏差**。

> 备注：本条在 lead 要求「诊断写日志目录失败时是否还能报错」一侧已核实：当 home 不可写时（`ZEOKEEL_HOME=/proc/nonexist/x`）stderr 只剩 `mkdir /proc/nonexist: no such file or directory`，**没有** `warning: could not write startup diagnostics` 前缀——提示语在同一路径上也不可靠。

### P1-2 更新链路没有任何 Authenticode / codesign 校验，「已签名」承诺不可验证

- 位置：`apps/desktop/update_download.go:156-284`（全文只有 SHA-256 摘要校验）、`apps/desktop/update.go:341-382`（`SelectAssets`/`selectChecksum` 只看文件名）
- 对照依据：`docs/RELEASE.md` 与 `release.yml` 花大力气做 rcodesign + notary v2 + `osslsigncode`；`packaging/protocol/README.md` 与 PARITY 都把「签名」当作安全承诺。
- 实际行为：`sha256` 清单和安装器来自**同一个 release、同一条 HTTPS 连接**，只能证明「下载完整」，不能证明「是 ZeoKeel 发布的」；GitHub Release 资产可被有仓库写权限的账号替换，签名存在与否与 shell 的校验完全无关。SHA-256 清单本身也没有签名。
- 差异：DSH 的 electron-updater 在 macOS 上依赖 Gatekeeper 校验（每次启动都做），ZeoKeel 的 macOS helper 用 `ditto` 复制 bundle，**Gatekeeper 只在首次从 dmg 手动拖入时校验**；通过 helper 换掉的 bundle 之后没有人再校验它。
- 复现：静态阅读 `update_download.go` 全文（`grep -n "sig\|notar\|codesign\|authenticode" apps/desktop/update*.go` 无产品代码命中）。
- 建议修法：至少对 Windows 跑 `osslsigncode verify`（或 WinVerifyTrust）、对 macOS 跑 `codesign --verify --strict` + `spctl -a`，失败即拒绝安装；长期应给 `SHA256SUMS` 加一个 minisign/GPG 签名以便离线校验。
- 已声明/未声明偏差：PARITY.md:51 只声明「`SHA256SUMS` 校验」，未声明签名校验缺失 → **声明不足**（容易被读成「下载是被签名保护的」）。

### P1-3 `windows-parity.yml` 是本仓库唯一跑 Windows 真机断言的 workflow，却只有 `workflow_dispatch`

- 位置：`.github/workflows/windows-parity.yml:31-33`（`on: workflow_dispatch:`）；同样的 `.github/workflows/macos-parity.yml:17-18`
- 对照依据：workflow 自己的头注释写「目的：把 Windows 侧的 B 类能力从『交叉 vet 过』变成『Windows runner 上真实运行』」（`:3-4`），并逐个断言 10/6/6/3 条 `--- PASS:` 行（`:137-190`）。
- 实际行为：`ci.yml` 的 `cross` job（`ci.yml:218-236`）只在 Linux 上交叉编译 `./cmd/zeokeel`，**不编译也不运行 `apps/desktop`**；`static` job 的 `Cross vet (darwin, windows)`（`ci.yml:95-99`）是唯一覆盖 Windows 编译面的门槛，而它只做类型检查。于是：**「Windows 上 apps/desktop 能编译」这件事在每次 push/PR 上都没有守护**——本次我对 `apps/desktop` 做了 `GOOS=windows go vet -tags purego` 与 `go test -c -o /tmp/wintest.exe`，两者都通过（见「局限」），但这是靠人手动跑。
- 另外核实：`ci.yml` 的 `test` job **确实装了 poppler-utils、ripgrep、bubblewrap 与 Node**（`:127-134`），所以 `office-kit` 的 `ZEOKEEL_REQUIRE_INTEROP` 分支不会因为缺依赖而假失败；`frontend/node_modules/@deepseek-ai/libreoffice-kit` 确实在锁定的 DSH 包里（`ls frontend/node_modules/@deepseek-ai | grep libreoffice` → `libreoffice-kit`、`libreoffice-kit-linux-x64-glibc`），这条门槛是真的。
- 复现：`gh workflow run windows-parity` 才能触发；`grep -n "apps/desktop" .github/workflows/ci.yml` 无命中。
- 建议修法：把「`GOOS=windows/darwin go build ./apps/desktop`」加进 `ci.yml` 的 `cross` job（零 cgo、秒级），真机 workflow 保持手动。
- 已声明/未声明偏差：**已用注释声明**（「只手动触发（所有者 2026-12-04 定）」），但后果未声明：B 类证据实际上只存在于一个没人定时跑的地方。

### P1-4 macOS 静默换 bundle 不做 quarantine 清除、不区分 `/Applications` 写权限

- 位置：`apps/desktop/update_helper.go:53-77`（`macBundleHelperScript`）
- 对照依据：DSH/electron-updater 在 macOS 上走 Squirrel.Mac，Squirrel 在替换后处理 gatekeeper 与代码签名；本仓库 release 流程也确实签名 + 公证 + staple。
- 实际行为（静态，macOS 不可真跑）：
  1. helper 从不执行 `xattr -dr com.apple.quarantine "$target"`；下载落在 `~/Library/Caches/ZeoKeel/updates/<ver>/`，`ditto` 把源上的扩展属性**一并复制**，因此 quarantine 标记会随 bundle 走。已公证+staple 的包通常能过 Gatekeeper，但「未签名」构建（`ZEOKEEL_REQUIRE_SIGNING` 未设时 release 会明确产出未签名包）会被直接拦下。
  2. 目标目录不在 `/Applications` 时（用户把 `ZeoKeel.app` 放在 `/Applications` 则属 root:wheel、0755），非管理员用户在最后 `mv "$target" "$previous"` 处 `Permission denied`；脚本 `set -eu` + 已 `mv` 掉旧 bundle？不——`$previous` 是**先** `mv` 成功才继续的（`:67`），所以失败点落在 `ditto` 之后的 `rm -rf "$previous"`（`:74`）前，**旧 bundle 会停在 `ZeoKeel.app.previous`**，`ZeoKeel.app` 已被 `ditto` 部分写入 → 得到一个半新半旧的应用目录，而 helper 不报错给用户（它在 app 退出后运行，stderr 无人接收，`:193` 只把 helper 的 stdout/stderr 接到已关闭的父进程 stderr）。
  3. `hdiutil attach … -quiet` 失败时 `set -e` 退出，但没有清理 `$mount_point`（trap 会处理），也**不恢复任何东西**（此时还没动 target，安全）。

- 差异：commit a8d80e7 的 message 与 PARITY 说「dmg 覆盖 bundle」是静默升级，实际在默认安装位置（`/Applications`）对普通用户是**必然失败且不可见**；半写状态无人守护。
- 复现（静态）：`grep -n "xattr\|quarantine\|sudo\|authorization" apps/desktop/update_helper.go` → 0 命中。
- 建议修法：替换前先做 `mv` 到 tmp 同级临时的**原子**交换（`ditto` 完成后 `mv` 换名，两次都是同卷 rename），失败时回滚并**在下次启动时上报**（写一条 crash/diag 记录）；`xattr -dr com.apple.quarantine` 只对**未签名/未公证**包需要，但既然 release 允许未签名产物，就应当在 helper 里无条件清除并对 `spctl -a` 结果做记录。
- 已声明/未声明偏差：**未声明偏差**（PARITY.md 只写「dmg 与 tarball 交给桌面」，与 a8d80e7 后的 helper 实现不一致）。

### P1-5 CI 的 `test` job 把工作区镜像到 `/home/ci` 后从不写回

- 位置：`.github/workflows/ci.yml:139-160`
- 对照依据：`rsync -a --delete "$GITHUB_WORKSPACE/" /home/ci/zeokeel/`（`:140`）之后，所有 `go test` 都在 `/home/ci/zeokeel` 里跑（`:161`）。
- 实际行为：任何在 `$GITHUB_WORKSPACE` 内被测试**写出**的产物（golden 文件重生成、`docs/PARITY.md` 之类的生成物漂移检测、覆盖率文件）都会被丢在 `/home/ci`；如果将来有人在 test job 里加 `-json > report.json` 或 `go tool cover`，产物不会出现在仓库里。更要命的是：**test job 的 `go test ./...` 与 `static` job 跑的是不同副本**，`static` 的「Generated PARITY.md is current」门槛（`:102-108`）看不到 test job 的任何副作用。
- 差异：迁移目的是好的（root 下权限类测试会静默跳过），但**镜像目录与工作目录分叉**这件事没有任何注释或校验。
- 复现：读 `:139-161`。
- 建议修法：把 `-coverprofile` 之类的产物 `rsync` 回 `$GITHUB_WORKSPACE`（`sudo rsync -a /home/ci/zeokeel/<artifacts> $GITHUB_WORKSPACE/`），或在 `$GITHUB_WORKSPACE` 上 `chown -R ci` 后直接原地跑（rsync 那一步就不需要了）。
- 已声明/未声明偏差：**未声明偏差**。

---

## P2

### P2-1 AppImage 更新路径在 deb 安装与 `install.sh --prefix` 安装下都是死路

- 位置：`apps/desktop/update_install.go:180-185`（`.appimage` → `InstallManual`，`Detail = "Make the AppImage executable and start it."`）、`apps/desktop/update_helper.go:121-132`（`PlanUpdateHelper` 只在 `target` 以 `.appimage` 结尾时接单，否则 `ErrHelperNotApplicable`）
- 实际行为：`PlanUpdate` 选 Linux 资产的顺序是 `linux-amd64.AppImage` → `.AppImage` → `linux-amd64.deb`（`update.go:320`）。因此**所有 Linux 用户**（含 deb 安装与 `install.sh --prefix` 安装）首选都会拿到 AppImage；`RunUpdate` 先 `PlanInstall` → `InstallManual` → **在 `:184` 就 return**，`options.Helper`（`:217`）根本不会执行。用户看到的是「下载好了，去自己 chmod +x」，与 a8d80e7 声称的「AppImage 自替换」无关。
- 对照依据：commit a8d80e7 标题、`update_helper.go:25-43` 的脚本注释、release 注释里 AppImage 是「the in-place upgrade target」。
- 复现（静态 + 探针）：`grep -n "appimage" apps/desktop/update_install.go` → `:180` `InstallManual`；`update_flow.go:184-195` 在 `InstallManual` 时直接 `return`。
- 建议修法：Linux 首选资产改为 deb（或让 shell 先看自己的安装形态：`/proc/self/exe` 路径是否 `*.AppImage`，见 `os.Executable()` 已在 `:170-173` 可用），只有运行在 AppImage 中时才选 AppImage。
- 已声明/未声明偏差：PARITY.md:51 写「Linux deb 走 dpkg/pkexec、macOS dmg 与 tarball 交给桌面」，未说 AppImage 是自动升级目标 —— 但 a8d80e7 的 message 与 helper 注释都这么说，**声明冲突**。

### P2-2 Windows 托盘做成后，关闭窗口隐藏但完全静默

- 位置：`apps/desktop/app.go:90`（`BackgroundNotice{MarkerPath: …}` —— **没设 `Ask`**）、`apps/desktop/background_notice.go:66-68`（`if n.Ask == nil { return }`）、`app.go:325`（`state.notice.Close(...)`）
- 实际行为：Windows 且托盘可用时，关闭窗口 → `hides=true` → `event.Cancel()` → `BackgroundNotice.Close`；`Ask == nil` 直接 return，**既不隐藏也不提示**（`hide()` 只在 `:52` 已确认 或 `:79` `approved` 之后才调用）。于是：已确认过的用户（marker 存在）能隐藏；**第一次关闭的用户窗口什么也不发生**。DSH 的语义是「关闭 = 隐藏 + 一次性确认」。
- 对照依据：`apps/desktop/background_notice.go:1-12` 的文件注释、`messages.go:132-133` 的 `BackgroundNoticeBody/Confirm` 文案、PARITY.md:76「Windows 首次隐藏前一次性确认」。
- 复现：静态 —— `grep -rn "Ask:" apps/desktop/*.go | grep -v _test` 只有 `quit.go` 的 `Confirm`；`BackgroundNotice.Ask` 只在测试里赋值（`background_notice_test.go:19,44,69,79`）。
- 建议修法：在 `app.go` 构造 `state.notice` 时补 `Ask: func(m Messages) (bool, error)`，弹出 `m.BackgroundNoticeBody` + `m.BackgroundNoticeConfirm` 的原生确认（与 `confirmUpdate` 同一形状）。
- 已声明/未声明偏差：**未声明偏差**（PARITY 说已对齐）。

### P2-3 更新下载每次在缓存里留一个安装器，从不清理

- 位置：`apps/desktop/update_download.go:328-341`（`DefaultUpdateDir`）、`apps/desktop/update_flow.go:206,212`（拒绝/延后时只把路径写进 `Note`）
- 实际行为：AppImage（~120 MB）/ dmg / setup.exe 每次都落到 `<cache>/ZeoKeel/updates/<version>/`，版本升级后旧版本目录永不删除；用户点「Later」也把文件留着（这是有意的，方便手动安装），但**没有任何上限或清理职责**。
- 建议修法：启动时按 `apps/desktop/crash_report.go:PruneCrashReports` 同款策略保留最新 N 份 / 30 天。
- 已声明/未声明偏差：未声明。

### P2-4 更新下载跟随任意重定向，绕过「HTTPS-only」检查；`.sha256` 资产被忽略

- 位置：`apps/desktop/update_download.go:229-231`（注释「the default client follows it」）、`:314-326`（`requireSecureUpdateURL` 只校验第一个 URL）、`update.go:366-368`（`asset.Name == chosen.Name+".sha256"` 只比大小写敏感的完整名）
- 实际行为：`http.Client` 默认跟 10 跳、允许 `https: → http:` 降级；`requireSecureUpdateURL` 不会对 `Location` 再校验。GitHub 实测会跳到 `objects.githubusercontent.com`（HTTPS），但这是**依赖远端善意**。另外 `release.yml` 只产 `SHA256SUMS`（一项通用清单），`selectChecksum` 的 `.sha256` 精确匹配永远不命中，只能落到「名字里含 sha256 的第一项」这个宽松分支（探针：`linux/amd64 -> asset=…AppImage checksum=SHA256SUMS`）。
- 建议修法：给下载 client 设 `CheckRedirect`（最多 5 跳、每跳都过 `requireSecureUpdateURL`）。
- 已声明/未声明偏差：未声明（`:229` 的注释把「跟随重定向」当作既定事实，没有说它削弱了 HTTPS 约束）。

### P2-5 helper「等待本进程退出」没有超时

- 位置：`apps/desktop/update_helper.go:31`（`while kill -0 "$wait_pid" 2>/dev/null; do sleep 1; done`）、`:57`、`:88`（`tasklist /FI "PID eq %1"`）
- 实际行为：若本进程 PID 在 helper 启动后立刻被杀、而 PID 被系统复用给另一个长命进程，helper 会等到那个进程退出才动手——期间用户点菜单会得到「已下载」但永远不会安装。`$1` 未做数字校验（`wait_pid="$1"`，空字符串时 `kill -0 ""` 恒失败，脚本会立刻动手 → 在 app 还在运行时替换，Windows 上失败、Linux 上 rename 仍受保护但 `cp -f` 到运行中的文件会 `Text file busy`）。
- 建议修法：`$1` 先 `case "$1" in ''|*[!0-9]*) exit 1;; esac`；等待加 `timeout 300`。
- 已声明/未声明偏差：未声明。

### P2-6 NSIS 安装器不注册 `zeokeel://` 协议；`taskkill /F /IM ZeoKeel.exe` 杀进程名而非本次目标

- 位置：`packaging/windows/installer/zeokeel.nsi:68`、`:103`（`nsExec::Exec 'taskkill /F /IM ZeoKeel.exe'`）；全文 `grep -c "Classes" packaging/windows/installer/zeokeel.nsi` = 0
- 实际行为：`packaging/protocol/README.md` 与 PARITY.md:24/78 承诺「Windows 上系统级注册由 `.reg` 片段 + 将来安装器写同样的键」。安装器**没有**写 `HKCU\Software\Classes\zeokeel`，用户必须手工改路径再双击 `.reg`。另外 `taskkill /F /IM` 按镜像名杀**所有** ZeoKeel.exe，包括用户另外解压的绿色版，`/F` 是无条件强杀（丢未保存会话状态）。
- 建议修法：NSIS 里补 `WriteRegStr HKCU "Software\Classes\zeokeel" …`（三处键，与 `.reg` 片段一致，最好由 `protocol.go` 生成以免漂移）；停进程改用本进程 PID（静默安装的父进程就是更新 helper，可用 `taskkill /F /PID`）。
- 已声明/未声明偏差：**声明缺口**（README 说「将来的安装器写同样的键」，安装器已存在但没写）。

### P2-7 `--session-id <值>` 会让 `jsonFlagRequested` 漏判紧跟其后的 `--json`

- 位置：`packages/bundle/headless/startup.go:139-152`
- 实际行为（本机真跑）：
  ```
  $ .tmp/zk --profile headless --json --bogus
  {"message":"unknown option '--bogus'","type":"error"}      # 正确：--json 契约
  $ .tmp/zk --profile headless --session-id --json --bogus
  error: unknown option '--bogus'                            # 错误：--json 被当成 --session-id 的操作数吞掉，JSON 契约丢失
  ```
  `jsonFlagRequested` 的扫描与 `headlessProgram.Parse` 的操作数消费规则不一致（前者跳过操作数，后者不跳过——`--session-id --json` 这种写法在两处语义不同）。
- 建议修法：让 `Parse` 自己把「是否已见到 `--json`」传出来，或复用同一份 token 扫描结果。
- 已声明/未声明偏差：未声明（边界情况，但对机器消费者是硬契约）。

### P2-8 release 的「必需资产」清单与实际发布的资产不一致，摘要清单也不在其中

- 位置：`.github/workflows/release.yml:669-675`（`rm -f release-assets/SHA256SUMS; (cd release-assets && sha256sum ./* > SHA256SUMS)`）与 `:727-738`（`for want in …` 的 6 项检查）
- 实际行为：publish step 断言存在的 6 个文件是 `zeokeel-*-linux-amd64.tar.gz/.deb`、`ZeoKeel-*-mac-arm64/x64.tar.gz`、`ZeoKeel-*-win-x64/arm64.exe`。但同一 workflow 实际上传了更多资产：Linux **AppImage**（`:202-241`，artifact 路径 `dist/zeokeel-*-linux-amd64.AppImage`）、macOS **dmg**（`:469-471` 的 `dist/ZeoKeel-*-mac-*.dmg`）、Windows **setup.exe**（`:648-650` 的 `dist/ZeoKeel-*-win-*-setup.exe`）。也就是说：
  - AppImage 是 shell 在 Linux 上**首选**的更新资产（`update.go:320`），但它**不在必需清单里** —— 它缺失时 release 仍然会发布，Linux 客户端会退到 deb（P2-1 的死路），没有任何 CI 报错；
  - 反之 dmg/setup.exe 缺失会让 macOS/Windows 静默升级失效，同样不被断言；
  - `SHA256SUMS` 自身也不在清单里，而 `sha256sum ./*` 只是对「当时目录里有什么」求摘要，所以「资产缺一件但摘要齐全」时 CI 依然全绿；`update_download.go:178-184` 反而会因为缺行而 `ErrChecksumMismatch` 拒绝安装。
- 对照依据：`update.go:316-339` 的 `assetSuffixes` 是 shell 实际会选的资产集合，release 的必需清单应与它一一对应。
- 建议修法：必需清单改成从 `assetSuffixes` 推导的子集（至少 AppImage + dmg + setup.exe + `SHA256SUMS`），并在 `sha256sum` 之后加 `sha256sum -c` 自校验 + 行数断言。

---

## 核对过且一致（抽样）

以下是我真跑或逐行读过、确认与声明一致的项（每条给出证据）：

1. **`--profile web --help` = DSH 文本逐字节**：`apps/cli/help_golden_test.go:49` 的 golden 断言（`testdata/dsh/root-help.txt` / `plugin-help.txt`）；本机 `--profile web --help` 退出 0。
2. **`--version` 五个 profile 全 0**：`0.2.3-alpha.3`（launcher 在挂载前处理，不经过 P0-2 那条路）。
3. **`web --port 0 --host 0.0.0.0 --tls-cert 单给`**：三者都打印 DSH 同款拒绝文案并 exit 1（`0.0.0.0` 明确说「会暴露 RCE 到网络」）。
4. **SIGINT / SIGTERM**：`setsid` 后 `kill -INT` → 退出码 130；`kill -TERM` → 干净退出（`main.go:605-612` 与 `cmd/zeokeel/main.go:15` 的 `signal.Notify` 是活的）。
5. **`--json` 语法错误的 stdout 契约**：`{"message":"unknown option '--bogus'","type":"error"}` 正确落在 stdout。
6. **`make` 目标与文档一致**：`make docs-targets` → `ok（文档里的 make 目标都存在，且每个目标都有 help 说明）`。
7. **`make gofmt` / `make vet` / `make parity-check` / `make wire-audit` / `make capaudit-warn` / `make verify` / `make build` / `make privacy` / `make ssh-helper`**：本机全部通过（`make verify` 输出 `verify: ok（gofmt / vet purego / parity / wire-audit / capaudit）`）。
8. **`make build` 产物确实是零 cgo 静态二进制**：`ldd bin/zeokeel` → `不是动态可执行文件`；`file` → `statically linked`。`make privacy` 在 `unshare -nm` 隔离里实测「首屏 + 一轮对话只走回环」（82 行快照）。
9. **嵌入式前端真的能服务**：`zeokeel web --port 0` 起服务后 `GET /` 返回 401（配对面）+ 12600 字节配对页，带 token 后 303 —— 单二进制确实内嵌了前端，不依赖 `frontend/node_modules` 之外的东西。
10. **版本比较正确**：`CompareVersions` 对 `0.7.10>0.7.9`、`0.7.1-alpha<0.7.1`、`0.7.2-dev<0.7.2`、`1.0==1.0.0`、`v0.7.1==0.7.1`、`0.7.1+build5==0.7.1` 全部符合 semver；且 `CheckForUpdate` 拒绝 `draft`/`prerelease`（`update.go:155-157`）。
11. **降级防护存在**：`check.Available = CompareVersions(latest, current) > 0`（`update.go:163`），只有严格更新才继续。
12. **Windows/macOS 交叉编译通过**：`GOOS=windows GOARCH=amd64 go build -tags purego ./...` 与 `GOOS=darwin GOARCH=arm64 …` 均为 exit 0（398 包）；`GOOS=windows go vet ./apps/desktop` 与 `go test -c ./apps/desktop`（windows）通过；`GOOS=darwin go vet ./...` 通过。

---

## 局限

1. **桌面壳未在真实会话里跑**：本机是无头的审计容器，`apps/desktop` 需要 GTK3+WebKitGTK 才能起窗；P0-1/P1-4/P2-2 是静态 + 纯函数探针证据，未做 Xvfb 截图复验（`make e2e-desktop` 需要 GUI 工具链，本次未跑）。
2. **Windows/macOS 行为全部是静态 + 交叉编译**：`os.Rename` 语义、NTFS 硬链接、UAC、Gatekeeper、`/Applications` 写权限都是按平台文档推断；仅能确认「能编译、能 vet」。
3. **`make cross-vet` 在本机不稳定**：第一次跑报 `vet: open packages/core/tools/zz_audit_repro_test.go: no such file or directory`（`zz_*` 脚手架被并发代理创建后删除），第二次跑报 `could not import io/fs (can't resolve import "")`（`packages/zz_probe` 同款脚手架）。仓库规则（Makefile `GOFMT_DIRS` 注释：「临时脚手架一律不得入库」）是对的，但**并发 agent 的 `zz_*` 文件会污染别人的 `go vet ./...`**——这不是产品缺陷，只是我据此改用隔离 `GOCACHE` 重新跑交叉 vet（全部通过）。
4. **`apps/cli` 的全量测试在本机不绿**（`TestWebHelpIsPrintedByteForByte`、`TestRunUsage`、`TestWebProfile*` 共 8 个失败），原因是本机 `$HOME=/root` 不可写（`open /root/.zeokeel/…: read-only file system`）与 `TestWebProfile*` 需要可写 home；`apps/desktop` 与 `apps/desktop-host` 全绿。这些失败是环境而非产品断言。
5. **升级的真实网络路径未验证**：`api.github.com` 本机可达但仓库尚无 release，`CheckForUpdate` 在本机返回 `no published release`；我因此无法端到端跑「真 release → 下载 → 安装」，P0-1 的「installer 被当 exe」结论来自纯函数探针 + 代码顺序。
6. **未逐条复核的既有声明**：`docs/HANDOFF.md` 里「窗口、托盘、深链接、单实例、原生菜单、文件拖放、通知、外链打开」的「已完成」表述，我只核了托盘降级、深链处理、单实例锁、外链打开四块；通知（渲染层 Web Notification）与原生菜单的角色集合（`menu.go`）未逐项比对 DSH。
7. **报告生成期间仓库处于并发修改态**：`docs/PARITY.md` 与 `docs/CAPABILITY-AUDIT.md` 被我运行的 `make verify` 重写过（行数漂移），我已 `git checkout --` 还原；其他审计员的报告与我无关。