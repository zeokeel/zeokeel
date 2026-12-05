// Command zeokeel-desktop 是 DSH apps/desktop（Electron 壳）的 Wails 3.1.0 对应物。
//
// 与 DSH 桌面端同构：壳本身不实现产品能力，只在进程内启动宿主（等价于 `zeokeel web`
// 仅监听回环地址、由系统分配端口），再由壳自己的文档源把带品牌覆盖的页面交给窗口；
// 浏览器协议、鉴权与前端都与 `zeokeel web` 逐字相同（PLAN.md §2.1）。
//
// 用户可见能力的实现见 PARITY.md 的"能力↔实现"表：窗口（app.go）、原生菜单
// （menu.go）、托盘、单实例与深链接（deeplink.go）、文件拖放（filedrop.go）、
// 外链（external.go）、退出确认（quit.go）、后台驻留提示（background_notice.go）、
// 品牌覆盖层（brand.go、shell.go）、自动更新（update.go，GitHub Releases）。
package main

import "os"

func main() {
	// The sandbox launchers re-execute the running binary with a reserved
	// argv[1] (packages/sandbox/sandbox-local HiddenCommand); serve them before
	// any window or host starts.
	os.Exit(run(os.Args[1:]))
}
