# 协议注册（`zeokeel://`）

外形链接**不是**由壳自己注册的：`apps/desktop/deeplink.go` 只负责处理系统交给它的链接
（`zeokeel://open` → 聚焦窗口），让系统**把链接交给壳**的声明按平台分别是：

| 平台 | 声明内容（本目录文件） | 随包安装位置 | 生效方式 |
| --- | --- | --- | --- |
| Linux | `linux-scheme-handler.desktop.fragment`（桌面入口里的 `MimeType=x-scheme-handler/zeokeel;`） | deb：`/usr/share/applications/zeokeel.desktop`；tar.gz：`install.sh` 渲染的同名入口 | `update-desktop-database`（deb 的 `postinst` 已调用）发布该关联 |
| macOS | `macos-CFBundleURLTypes.plist.fragment`（Info.plist 的 `CFBundleURLTypes`） | `ZeoKeel.app/Contents/Info.plist` | LaunchServices 在首次打开签名 bundle 时读取 |
| Windows | `windows-zeokeel-protocol.reg`（`HKCU\Software\Classes\zeokeel` 模板） | 与 `ZeoKeel.exe` 并列放在交叉编译产物目录里 | 用户导入 .reg（或将来安装器写同样的键） |

三个片段由 `apps/desktop/protocol.go` 生成，`apps/desktop/protocol_test.go` 断言
**生成字节 == 本目录文件**，并且 `packaging/linux/zeokeel.desktop.in` 与
`packaging/macos/Info.plist.in` 含有同一段内容（不是两份会各自漂移的声明）。
改了 scheme、application id 或产品名之后重新生成：

```bash
ZEOKEEL_UPDATE_PROTOCOL_GOLDEN=1 CGO_ENABLED=0 \
  go test -tags purego -count=1 -run 'Fragment|Protocol' ./apps/desktop/
```

## 验证

```bash
# Linux（deb 装完后）
xdg-mime query default x-scheme-handler/zeokeel     # → zeokeel.desktop
gtk-launch zeokeel.desktop                          # 能起来
xdg-open 'zeokeel://open'                            # 聚焦已运行实例 / 起新实例

# macOS
open 'zeokeel://open'

# Windows（导入 .reg 之后）
reg query HKCU\Software\Classes\zeokeel
```

## 平台差异与已知缺口

- **Windows 便携 exe 不自我注册**：它会写注册表就必须提权，而 manifest 明确是 `asInvoker`
  （`packaging/windows/wails.exe.manifest`）。所以注册是**每用户**的可选步骤：`.reg` 里的
  `@EXEC@` 占位符要替换成实际 exe 绝对路径（反斜杠加倍），或者由将来的安装器
  （NSIS/MSIX，见 `docs/RELEASE.md` §8）在安装时写好同样的键。
- **Linux 默认处理程序**：deb 只保证关联被发布（桌面环境据此把 ZeoKeel 列为候选）；
  想设成默认处理程序是每用户动作：`xdg-mime default zeokeel.desktop x-scheme-handler/zeokeel`，
  deb 不替用户做这个决定。
- **root 与非图形会话**：两者都没有桌面入口数据库/LaunchServices/注册表可用，深链接在这类
  环境里没有意义（`zeokeel web` 版本不声明 scheme，也不接受深链接）。