import type { Widen } from './widen.ts'

// 可安装应用（PWA，第 12.14 节，ADR-433）：安装入口、手工安装步骤与新版本提示。
// 不并入 resources.ts（那会进入桌面端首屏）：桌面端菜单项文案随入口（features/pwa/i18n.ts），说明与提示按需加入
// （features/pwa/i18n.lazy.ts）；移动端在入口一并加入。
export const pwaMenuZhCN = {
  pwa: {
    install: '安装到桌面',
    installMobile: '添加到主屏幕',
  },
}

export const pwaMenuEnUS: Widen<typeof pwaMenuZhCN> = {
  pwa: {
    install: 'Install app',
    installMobile: 'Add to Home Screen',
  },
}

export const pwaZhCN = {
  pwa: {
    guide: {
      iosTitle: '添加到主屏幕',
      ios1: '点浏览器工具栏里的「分享」按钮',
      ios2: '在菜单里选「添加到主屏幕」',
      ios3: '点「添加」。以后从主屏幕打开，全屏使用，不再显示浏览器地址栏',
      macTitle: '添加到程序坞',
      mac1: '在屏幕顶部的菜单栏点「文件」',
      mac2: '选「添加到程序坞」',
      mac3: '点「添加」。以后从程序坞打开，在独立的窗口里使用',
      ok: '知道了',
    },
    update: {
      title: '有新版本',
      hint: '刷新页面即可使用',
      reload: '刷新',
      later: '稍后',
    },
  },
}

export const pwaEnUS: Widen<typeof pwaZhCN> = {
  pwa: {
    guide: {
      iosTitle: 'Add to Home Screen',
      ios1: 'Tap the Share button in the browser toolbar',
      ios2: 'Choose "Add to Home Screen"',
      ios3: 'Tap "Add". Open it from your Home Screen to use it full screen, without the address bar',
      macTitle: 'Add to Dock',
      mac1: 'Click "File" in the menu bar at the top of the screen',
      mac2: 'Choose "Add to Dock"',
      mac3: 'Click "Add". Open it from the Dock to use it in its own window',
      ok: 'Got it',
    },
    update: {
      title: 'A new version is available',
      hint: 'Refresh the page to use it',
      reload: 'Refresh',
      later: 'Later',
    },
  },
}
