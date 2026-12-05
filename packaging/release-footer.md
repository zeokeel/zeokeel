## 下载哪个

| 平台 | 文件 | 怎么用 |
| --- | --- | --- |
| Linux x64 | `zeokeel-<版本>-linux-amd64.deb` | `sudo dpkg -i` 安装：桌面壳、`zeokeel web`、桌面入口（含 `zeokeel://` 深链接）、图标与 man page。依赖 `libwebkit2gtk-4.1-0` 与 `libgtk-3-0`。 |
| Linux x64 | `zeokeel-<版本>-linux-amd64.tar.gz` | 解压后 `sudo ./install.sh`（默认装到 `/usr/local`），或 `./install.sh --prefix ~/.local`。适合服务器与无 root 环境。 |
| macOS（Apple Silicon / Intel） | `ZeoKeel-<版本>-mac-arm64.tar.gz` / `ZeoKeel-<版本>-mac-x64.tar.gz` | 解开把 `ZeoKeel.app` 拖进「应用程序」。已签名并公证的版本可直接打开；未签名版本需要「右键 → 打开」。 |
| Windows x64 | `ZeoKeel-<版本>-win-x64-setup.exe` | **安装包**：装到 `%LOCALAPPDATA%\Programs\ZeoKeel`，建桌面与开始菜单快捷方式、登记「添加或删除程序」、带卸载器。无需管理员权限。需要 WebView2（Windows 11 自带，Windows 10 装一次 Evergreen Runtime）。 |
| Windows x64 / ARM64 | `ZeoKeel-<版本>-win-x64.exe` / `ZeoKeel-<版本>-win-arm64.exe` | 单文件绿色版：放到任意目录运行。需要 WebView2（Windows 11 自带，Windows 10 装一次 Evergreen Runtime）。 |

`SHA256SUMS` 里有每个文件的摘要；用 `sha256sum -c SHA256SUMS` 校验。

## 说明

- 数据目录是 `~/.zeokeel`（可用 `ZEOKEEL_HOME` 覆盖），格式与 DeepSeek Harness 的 `~/.dsh` 相同：
  卸载或升级都不会删除里面的会话、设置与凭据。
- 不发送遥测；自动更新只检查 GitHub Releases（`zeokeel/zeokeel`），不访问 DeepSeek 的任何服务。
- 沙箱化的工具调用在 Linux 上需要 `bubblewrap`（deb 里列为推荐项）。
- 图标全部在构建期从 `logo/*.svg` 渲染（`make icons` → `.ico`），再生成 exe 的 Windows 资源
  （`tools/zksyso` → `.syso`，链接时进 `.rsrc`）与安装包里的快捷方式图标；仓库里不存图标二进制。