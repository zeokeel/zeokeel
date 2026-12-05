# 发布流程（阶段 4 / M6）

本文是 ZeoKeel 打包与发布的执行说明：本机能跑什么、CI 做什么、需要哪些密钥、版本怎么定、
出问题怎么回滚。产品决策见 [HANDOFF.md](HANDOFF.md) §7（D15 品牌、D16 更新源、D24 零 cgo 与
Linux-only CI），本文与它冲突时以 HANDOFF 为准并回来修正本文。

一句话：**所有构建、签名、公证、发版都在 Linux 上完成**，产品代码零 cgo。

---

## 1. 产物

| 文件 | 内容 | 谁用 |
| --- | --- | --- |
| `zeokeel-<v>-linux-amd64.tar.gz` | `zeokeel-desktop`（桌面壳）、`zeokeel`（服务器/浏览器版）、`install.sh`、桌面入口模板、hicolor 图标、man page、`COPYRIGHT.txt` | 无 root / 服务器 / 想自己选装路径的用户 |
| `zeokeel-<v>-linux-amd64.deb` | 同一份内容装到 `/usr`：`/usr/lib/zeokeel/zeokeel-desktop` + `/usr/bin/zeokeel{-desktop}`、`/usr/share/{applications,icons,man,doc}` | Debian/Ubuntu 用户 |
| `ZeoKeel-<v>-mac-arm64.tar.gz`、`ZeoKeel-<v>-mac-x64.tar.gz` | `ZeoKeel.app`（壳 + 内嵌前端；`Contents/MacOS/zeokeel` 是服务器版） | macOS 用户 |
| `ZeoKeel-<v>-win-x64.exe`、`ZeoKeel-<v>-win-arm64.exe` | 带图标/版本资源（`.syso`）的便携单文件 GUI exe（`-H windowsgui`） | Windows 用户 |
| `SHA256SUMS` | 以上每个文件的摘要（`sha256sum -c` 可校验） | 所有人 |

命名不是随手取的：`apps/desktop/update.go` 的 `assetSuffixes` 按后缀挑下载项
（`linux-amd64.deb`、`mac-arm64`/`mac-x64`、`win-x64.exe`），`update_install.go` 再按同一后缀
决定安装策略（deb → `dpkg`/`pkexec`，exe → 原地换镜像，dmg/tar.gz/msix → 交给用户桌面）。
改名前先看这两张表，否则自动更新会「看得到新版本、找不到可下载的文件」或「下载了装不上」。

`SHA256SUMS` 不是可选项：客户端下载后**必须**拿它校验资产，没有摘要文件或摘要不符就让
下载失败（`update_download.go` 的 `ErrNoChecksum` / `ErrChecksumMismatch`），不会安装。

**没有** AppImage、dmg、MSIX、NSIS 安装器（见 §8 待决策）。Linux arm64 暂不出包：
壳要用目标架构的 GTK/WebKit 头文件与 cgo 交叉工具链，本阶段不做。

## 2. 本机能做的（不联网、不上传）

前置：Go 1.27（见 `go.mod`）；`frontend/dist` 已由 `make frontend` 收集好（内嵌进二进制）；
打包与图标需要 `python3`、`librsvg2-bin`（`rsvg-convert`）；桌面壳需要 GTK3 + WebKitGTK 4.1 开发包
（`libgtk-3-dev libwebkit2gtk-4.1-dev`）与 `dpkg-dev`。

```bash
export HOME=/data/zeokeel/.local/home GOTMPDIR=/root/.cache/zeokeel-tmp \
       TMPDIR=$GOTMPDIR GOCACHE=/data/zeokeel/.gocache
mkdir -p "$GOTMPDIR"

make version          # VERSION / DEB_VERSION / VERSION4 / SOURCE_DATE_EPOCH
make build            # bin/zeokeel：纯 Go，CGO_ENABLED=0 + -tags purego（产品代码的唯一构建方式）
make icons            # build/icons：从 logo/*.svg 渲染整套图标 + manifest.json
make build-desktop    # bin/zeokeel-desktop：Wails + GTK3/WebKitGTK（D24 的 cgo 例外，仅打包用）
make release-notes    # dist/release-notes-<v>.md（CHANGELOG.md 优先，否则 git 提交）
make package-linux    # dist/*.tar.gz + dist/*.deb
make package-cross    # dist/cross/{darwin,windows}-<arch>/…（纯 Go 交叉编译的目录布局）

make -n package-linux   # 只看将执行的动作
make distclean          # 清 bin/、dist/ 与生成的图标
```

约定：

- **不出现网络请求**：打包只读本地文件；签名/上传/公证只在 CI 的发布 workflow 里发生。
- **可复现**：`SOURCE_DATE_EPOCH` 取 tag 的提交时间。tar 用 `--sort=name --mtime=@… --owner=0
  --group=0 --numeric-owner` + `gzip -n`；deb 先把暂存树的时间戳钉到同一个 epoch 再交给
  `dpkg-deb`（并从环境传 `SOURCE_DATE_EPOCH`，否则 ar 头用当前时间）；`go build` 一律
  `-trimpath -buildvcs=false -buildid=`。两条路径都用「同一棵树打两次、比较 sha256」验过字节相同。
- **产物不入库**：`bin/`、`dist/`、`build/icons/` 都在 `.gitignore` 里。图标是 `logo/*.svg` 的
  衍生物，`build/icons/manifest.json` 记录渲染器、源文件 sha256 与每个输出的 sha256/尺寸，
  打包物可以回溯到它用了哪份素材。

## 3. 发布步骤

1. **定版本**：改 `apps/desktop/version.go` 的 `ProductVersion`（如 `0.2.0`）。它是版本的**单一
   事实来源**：工作流用 sed 从这一行读版本，tag 必须等于 `v<ProductVersion>`。
2. **写变更**：有 `CHANGELOG.md` 就在里面加 `## [<版本>]` 小节（`make release-notes` 优先取它）；
   没有就用提交信息生成。
3. **跑门槛**：HANDOFF §4 的 gofmt / vet / 测试 / `make wire-audit`，再加
   `make build && make package-linux` 本机自检。
4. **提交并打 tag**（tag 只能在 master 的提交上）：
   ```bash
   git commit -am "release: ZeoKeel <版本>"
   git tag -a "v<版本>" -m "ZeoKeel <版本>"
   git push origin master "v<版本>"
   ```
5. **workflow 自动跑** `.github/workflows/release.yml`（推 tag 触发）：
   - `tag`：校验 tag 与 `ProductVersion` 一致、提交已在 `origin/master` 上，导出
     `SOURCE_DATE_EPOCH`；
   - `linux`：`make frontend` → `make build` → 断言 `bin/zeokeel` 静态链接 → `make build-desktop`
     （GTK3/WebKit）→ `make package-linux` → 校验 deb 内容、解开 tar 用 `install.sh --prefix` 真装一遍；
   - `darwin`（arm64/x64）：`make package-cross` 用 Wails purego 后端交叉编译 `.app` →
     `rcodesign sign`（签名）→ `tools/release/apple_notary.py submit --wait`（公证：直接走 Apple
     notary 的 HTTP API，与 `notarytool submit --wait` 是同一组调用）→ `rcodesign staple` → 打 tar.gz；
   - `windows`（amd64/arm64）：`make package-cross` → `wails3 generate syso` 把图标/清单/版本
     资源嵌进 exe（CLI 用 `go install …@<go.mod 里的 wails 版本>` 装，不碰本仓库的 go.sum）→
     用 `-H windowsgui` 重链 → `osslsigncode sign`（Authenticode + 时间戳）；
   - `publish`：汇总全部产物 → `SHA256SUMS` → 建 draft release → 上传 → 补正文（下载说明 +
     签名状态）→ `--draft=false` 发布。**先传资产再发布**，中途失败不会留下「已发布但缺文件」的 release。
6. **人工验**：打开 draft（或 dry run 的 step summary），确认三个平台产物齐全、签名状态与实际
   相符；非 dry run 时 publish 已自动发布，需要撤回就按 §7 回滚。
7. **手动试跑（不发版）**：Actions → release → Run workflow，填已有 tag、`dry_run=true`。它会
   完整构建与签名（有密钥时），只不建/不发 release。

## 4. 需要的 secrets

全部在仓库 Settings → Secrets and variables → Actions 里；本文只写名称与用途，**不写值**。
任何一项缺失都不会让流程静默成功：对应步骤被跳过、打 `::warning::`、写进 job summary，并在
release 正文的「签名状态」里标明未签名。

| 名称 | 类型 | 用途 | 来源 |
| --- | --- | --- | --- |
| `MACOS_CERT_P12` | secret，base64 | Developer ID Application 证书（.p12 的 base64），`rcodesign sign` 用它签 `.app` | Apple Developer → Certificates → Developer ID Application，Keychain 导出 .p12 后 `base64 -w0` |
| `MACOS_CERT_PASSWORD` | secret | 上面 .p12 的导出密码 | 导出时自设 |
| `APPLE_API_KEY_P8` | secret，base64 | App Store Connect API 私钥（`AuthKey_XXXX.p8` 的 base64），公证提交用 | App Store Connect → Users and Access → Integrations → App Store Connect API |
| `APPLE_API_KEY_ID` | secret | 该 API key 的 Key ID（10 位） | 同上 |
| `APPLE_API_ISSUER` | secret | 该 API key 的 Issuer ID（UUID） | 同上 |
| `WINDOWS_CERT_PFX` | secret，base64 | Authenticode 代码签名证书（.pfx 的 base64），`osslsigncode` 用 | 商业 CA（如 DigiCert/Sectigo）的代码签名证书 |
| `WINDOWS_CERT_PASSWORD` | secret | .pfx 密码 | 导出时自设 |
| `WINDOWS_TIMESTAMP_URL` | **variable**（可选） | 时间戳服务，默认 `http://timestamp.digicert.com` | 证书 CA 提供 |
| `ZEOKEEL_REQUIRE_SIGNING` | **variable**（可选） | 设为 `1` 时，任一平台缺密钥即让 job 失败（想强制「无签名不发版」时用） | 自定 |
| `GITHUB_TOKEN` | 自动 | 建 release、传资产（`permissions: contents: write`） | GitHub 自动提供，无需配置 |

要求：Apple 证书必须是 **Developer ID Application**（不是 Mac App Distribution，也不是 Apple
Development）；公证必须给 **App Store Connect API key**（issuer + key id + .p8），不是 Apple ID
密码。Windows 证书必须支持 **Authenticode 代码签名**且带私钥。

## 5. 版本号规则

- 语义化版本 `MAJOR.MINOR.PATCH`，可带预发布后缀 `-rc.1`；tag 为 `v<版本>`。
- **单一来源**：`apps/desktop/version.go` 的 `ProductVersion`。别处只许派生：
  - deb：`0.1.0-dev` → `0.1.0~dev`（`~` 排在正式版之前，`dpkg --compare-versions` 正确排序）；
  - Windows 资源：四段纯数字 `X.Y.Z.0`（预发布后缀丢弃，`.syso` 只接受数字）；
  - macOS `CFBundleShortVersionString` 用原版本，`CFBundleVersion` 用 `X.Y.Z` 数字形式。
- 没有 tag 时（本地构建）版本是 `<ProductVersion>-dev`，产物名里也带 `-dev`。
- 预发布：tag 里带 `-`（如 `v0.2.0-rc.1`）会被发成 GitHub **prerelease**，自动更新只看稳定版
  （`CheckForUpdate` 对 `Prerelease` 直接报「不是稳定版本」）。
- **tag 不复用**：同一个版本号第二次发版要改版本号重打 tag；否则已下载的客户端会把两个不同的
  产物当成同一个版本。

## 6. 签名与公证（全部在 Linux 上）

- **macOS 签名**：`rcodesign`（apple-codesign，Rust 重写的 codesign + stapler），Linux 上跑：
  `sign --code-signature-flags runtime --timestamp-url http://timestamp.apple.com/ts01` → `verify`。
  版本固定在 workflow 里（0.29.0），升级要显式改并重跑一次 dry run。
- **macOS 公证**：用仓库自带的 `tools/release/apple_notary.py`，**不依赖 Apple 工具链**。它就是
  `notarytool submit --wait` 的那三组 HTTP 调用：
  `POST {base}/notary/v2/submissions`（body 是 zip 字节）→ 轮询
  `GET {base}/notary/v2/submissions/{id}`（`In Progress` → `Accepted`/`Invalid`）→ 失败时
  `GET .../{id}/logs` 取 JSON-lines 日志。鉴权是 App Store Connect 的 .p8 签出的 ES256 JWT
  （`iss`=Issuer ID、`kid`=Key ID、`aud=appstoreconnect-v1`、有效期 20 分钟），签名用 `openssl`，
  其余只用 Python 标准库。通过后 `rcodesign staple` 把票据钉进 bundle。
  本地可验证：`--dry-run` 只签 JWT 不发请求；`--base-url` 可指向本地 stub 跑通
  「接收-轮询-拒绝-取日志」四条路径（本阶段就是这么验的，没有真实网络请求）。
- **Windows**：`osslsigncode sign -pkcs12 … -ts <时间戳> -h sha256` + `osslsigncode verify`。
  没有证书时跳过并明确标注；有证书时 `verify` 失败会直接让 job 失败（不发布坏签名）。
- **Linux**：deb/tar.gz 不签名。真要做 deb 仓库时由仓库的 `Release.gpg` 签名，不是这里的事。

## 7. 回滚

自动更新**会下载并安装**（`update_flow.go`：检查 → 征询 → 下载 + `SHA256SUMS` 校验 →
征询 → 安装），但回滚仍然是「改发布状态」，不是「回滚在线服务」；已安装的客户端保留旧版本
可运行（Windows 换镜像失败会回滚、Linux 包管理器失败不改动已装版本）：

1. **撤回一个有问题的版本**：GitHub → Releases → 该 release → Delete（或先 Edit 取消
   `latest`）。`CheckForUpdate` 请求 `/releases/latest`，404 时返回 `ErrNoUpdateSource`，
   客户端只会说「没有可用的更新源」，不会崩。
2. **保留可下载但不再推荐**：Edit → 勾 `Set as a pre-release`。自动更新只看稳定版，于是所有
   客户端不再被指向它，而直接下载链接仍然有效（用于排查/复现）。
3. **修好后发新补丁版**：改 `ProductVersion` 打下一个 patch tag。**不要**删了 tag 再用同一个
   版本号重发。
4. **本地安装包**：`dpkg -r zeokeel` 卸载 deb；tar.gz 用 `./install.sh --uninstall`。两者都不动
   `~/.zeokeel`（会话与设置保留），这也是「回滚到旧版本仍能打开数据」的保障——盘面格式向后兼容，
   由会话 v4 迁移测试守着。

## 8. 已知缺口与待决问题（需要所有者决定）

1. **自动更新的可安装资产**（下载与安装已实现，2026-12-03）：`assetSuffixes` 优先 AppImage
   （Linux）、dmg（macOS）、MSIX/NSIS（Windows）。当前只产 tar.gz/deb/裸 exe，所以真正能一键
   安装的是 Linux deb（`dpkg`，非 root 走 `pkexec`）与 Windows 便携 exe（原地换镜像）；macOS
   与 tar.gz 走「下载 + 打开文件/目录 + 提示用户完成」（`InstallManual`）。要么后续补
   AppImage/dmg/msix 构建，要么接受这个分层。**需要决定做哪一种。**
2. **Linux arm64**：壳需要 GTK/WebKit arm64 的 sysroot 才能 cgo 交叉编译；目前只出 amd64。
   需要决定是否引入交叉 sysroot（会显著加重发布流程）。
3. **LICENSE 文件**：仓库根目录没有 `LICENSE`。现在用 `packaging/deb/copyright` 承载 MIT 声明
   （含 DSH 前端产物归属），但正式发布应在根目录补 `LICENSE`（MIT），并由所有者确认署名行。
4. **Wails 运行时图标**：`application.Options.Icon` 与 `SystemTray.SetIcon` 现在拿的是内嵌的
   `assets/zeokeel-favicon.svg`（`brand.go`），GTK 侧的 `pngToImage` 只认 PNG。生成的
   `build/icons/app-icon-1024.png` 与 `tray-32.png` 已备好，但没有入库（衍生物不入库的原则）。
   要真正显示窗口/托盘图标，需要决定：把 1024 PNG 入库并在 `app.go` 里 `//go:embed`，或者
   接受「图标来自 desktop entry / bundle 资源，运行时窗口图标为空」。
5. **NSIS/MSIX 安装器**（Windows 开始菜单项、卸载项）与 **AppImage** 都还没有；现在 Windows 是
   绿色单文件 exe。
6. **协议注册的系统级部分（2026-12-03 补齐片段）**：三平台片段由 `apps/desktop/protocol.go`
   生成、入库在 `packaging/protocol/`（测试断言生成字节 == 入库文件）：deb 的桌面入口带
   `MimeType=x-scheme-handler/zeokeel`（`package-linux` 还会把片段装进
   `share/doc/zeokeel/protocol/`）；macOS 的 `CFBundleURLTypes` 在 Info.plist 里，
   `package-cross` 会断言它存在；Windows 的 `HKCU` 注册表模板随交叉编译产物放在
   `ZeoKeel.exe` 旁边（`zeokeel-protocol.reg`，绿色版不自我注册，导入说明见
   `packaging/protocol/README.md`）。安装器（NSIS/MSIX）要做时写同样的键即可。

7. **运行期诊断与自动检查的参数（2026-12-03 新增，给部署方参考；不需要决策）**：
   - 崩溃报告落在壳数据目录的 `logs/crash-<ISO>-<source>.log`（Linux 是
     `$XDG_CONFIG_HOME/ZeoKeel/logs/`），每条致命失败一个文件、0600、只保留最新 10 份，
     启动时清理更早的；对话框里的「获取诊断报告」会打开该目录。
   - 自动更新检查默认 10 分钟一次（窗口获得焦点时也会走同一个期限），可用
     `ZEOKEEL_DESKTOP_UPDATE_CHECK_INTERVAL_MS`、`ZEOKEEL_DESKTOP_UPDATE_CHECK_MAX_BACKOFF_MS`、
     `ZEOKEEL_DESKTOP_UPDATE_CHECK_JITTER` 调整；自动检查是静默的（只写 stderr），
     下载/安装仍要用户从菜单发起。
   - 登录 shell 环境探针的单候选超时是 `ZEOKEEL_DESKTOP_LOGIN_SHELL_TIMEOUT_MS`（默认
     10000 ms）；某台机器的 rc 文件很慢时先用它定位，不要改成 0。
   - 旧的启动 token 路径与托盘探针开关不变（`ZEOKEEL_DESKTOP_TRAY=on|off`）。

## 9. 校验清单（本地可跑，不联网）

```bash
gofmt -l apps cmd internal packages third_party tools     # 无输出
python3 -c "import yaml;yaml.safe_load(open('.github/workflows/release.yml'))"   # YAML 合法
make -n package-linux >/dev/null && make -n package-cross >/dev/null             # 目标语义可打印
make build && file bin/zeokeel && ldd bin/zeokeel        # ELF + "not a dynamic executable"
make package-linux                                       # dist/*.tar.gz + *.deb
dpkg-deb --info dist/*.deb && dpkg-deb --contents dist/*.deb
tar -tzf dist/*.tar.gz | head
python3 tools/icons/gen_icons.py --verify build/icons/manifest.json              # 图标与 manifest 一致
CGO_ENABLED=0 go test -tags purego -run 'Fragment|Protocol' ./apps/desktop/     # 协议片段与 packaging/protocol 一致
python3 tools/release/apple_notary.py submit --file <zip> --api-key <p8> \
  --issuer <id> --dry-run                                                        # 只签 JWT，不发请求
```

CI 侧另有：`actionlint`（装了就跑）与上面的 YAML 解析；workflow 里没有 `pull_request` 触发，
只有 tag 与手动，避免误发版。