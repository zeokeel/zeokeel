# packaging/

发布打包用的**模板与素材**（不是产物）。产物在 `dist/`，图标在 `build/icons/`，两者都不入库。
执行入口是 `Makefile`（`package-linux`、`package-cross`、`icons`）与
`.github/workflows/release.yml`；步骤说明见 [../docs/RELEASE.md](../docs/RELEASE.md)。

## 布局

| 路径 | 用途 | 谁用 |
| --- | --- | --- |
| `linux/zeokeel.desktop.in` | 桌面入口模板，`@EXEC@` 在打包时替换（deb 里是 `zeokeel-desktop`，tar 里由 `install.sh` 渲染成安装后的绝对路径）。声明 `x-scheme-handler/zeokeel` 深链接 | deb、tar.gz |
| `linux/install.sh` | tarball 的安装器：`--prefix`（默认 `/usr/local`）、`--uninstall`、`--dry-run` | tar.gz |
| `linux/zeokeel.1`、`linux/zeokeel-desktop.1` | man page（服务器版 `web` 子命令与桌面壳） | deb、tar.gz |
| `deb/control.in` | deb 控制文件模板（`@PKG_ID@ @DEB_VERSION@ @ARCH@ @INSTALLED_SIZE@`）；依赖 `libgtk-3-0`、`libwebkit2gtk-4.1-0`，推荐 `bubblewrap` | deb |
| `deb/postinst`、`deb/postrm` | 只做桌面库/图标缓存的尽力刷新，失败不影响安装；不碰 `~/.zeokeel` | deb |
| `deb/copyright` | 机器可读的版权/许可声明（MIT，含 DSH 前端产物归属）。仓库根目录还没有 `LICENSE`，见下方待办 | deb、tar.gz |
| `macos/Info.plist.in` | `.app` 的 Info.plist（`com.zeokeel.ZeoKeel`、`zeokeel://` scheme、图标名 `AppIcon`、版本占位符） | macOS bundle |
| `protocol/` | `zeokeel://` 系统级注册的三份片段（Linux 桌面入口行、macOS `CFBundleURLTypes`、Windows `HKCU` 注册表模板）+ 安装/验证说明。片段由 `apps/desktop/protocol.go` 生成、测试比对；Windows 便携 exe 不自注册 | deb/tar.gz、macOS bundle、Windows 产物目录 |
| `windows/wails.exe.manifest` | 应用清单：common-controls v6、per-monitor-v2 DPI、`asInvoker`（不请求管理员） | `wails3 generate syso` |
| `windows/info.json.in` | 版本资源模板（`@VERSION@`、`@VERSION4@`） | `wails3 generate syso` |
| `release-footer.md` | release 正文的「下载哪个 / 升级」段落 | 发布 workflow |

## 品牌与图标

素材只有两份，都在仓库根的 `logo/`：`logo.svg`（带底板的彩色标记）与 `logo-dark.svg`（无底板的标记）。
`make icons` 用 `tools/icons/gen_icons.py` 从它们渲染整套图标：

| 输出（`build/icons/`） | 尺寸 | 消费者 |
| --- | --- | --- |
| `hicolor/<N>x<N>/apps/zeokeel.png` | 16 24 32 48 64 128 256 512 | deb/tar.gz 的 `/usr/share/icons/hicolor` |
| `scalable/apps/zeokeel.svg` | 矢量 | 同上（矢量回退） |
| `app-icon-1024.png` | 1024 | Wails `application.Options.Icon`（PNG 字节）、各平台母版 |
| `zeokeel.ico` | 16 24 32 48 64 128 256（256 为 PNG 项） | Windows 资源（`wails3 generate syso -icon`） |
| `zeokeel.icns` | 16/32/128/256 的 1x+2x，512、1024 | macOS `Contents/Resources/AppIcon.icns` |
| `tray-32.png`、`tray-64.png` | 32、64 | Wails `SystemTray.SetIcon`（无底板的标记，能放在任意颜色的菜单栏上） |
| `manifest.json` | — | 源文件 sha256、渲染器与版本、每个输出的尺寸/sha256/消费者 |

`package-cross` 会把这些文件摆到 Wails 期望的位置（`<target>/build/windows/icon.ico`、
`Contents/Resources/AppIcon.icns`），Wails CLI 因此可以直接生成 `.syso`。

**渲染必须走 librsvg**：ImageMagick 的 MSVG 委派会把这套渐变画成纯色块，所以
`gen_icons.py` 只认 `rsvg-convert`（CI 装 `librsvg2-bin`）或 gdk-pixbuf 的 SVG loader，两者都找不到
就报错退出，不做「差不多能用」的降级。

## 需要所有者提供 / 决定

1. **签名证书**（没有也能出包，但会明确标注未签名）：
   - macOS：Developer ID Application 证书 + App Store Connect API key（issuer / key id / .p8）；
   - Windows：Authenticode 代码签名证书（.pfx）。名称与用途见 `docs/RELEASE.md` §4。
2. **根目录 `LICENSE`**：仓库没有 LICENSE 文件，现在只有 `deb/copyright` 里的 MIT 声明。正式发版前
   应补上并由所有者确认署名行。
3. **Wails 运行时图标**：窗口/托盘现在用内嵌的 SVG（`apps/desktop/brand.go`），GTK 侧只认 PNG。
   要显示图标，需要决定是否把 `app-icon-1024.png`、`tray-32.png` 入库并 `//go:embed`（这会打破
   「图标不入库」的原则），或维持现状（图标由 desktop entry / bundle 提供）。
4. **安装器形态**：Windows 是否要 NSIS/MSIX（开始菜单项、卸载项、协议注册），Linux 是否要
   AppImage（自动更新的首选资产）。当前是 deb/tar.gz + 绿色 exe。