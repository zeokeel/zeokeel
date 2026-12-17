import type { AppAbility } from '@zeokeel/api-client'
import type { ComponentType } from 'react'
import type { RouteObject } from 'react-router'

/**
 * 路由挂载位置（RouteObject.handle.frame）：
 * - `none`：不带任何框架（登录页、确认页、授权页），path 为绝对路径；
 * - `shell`（默认）：平台框架（顶栏 + 侧边栏）内，path 相对 `/`；
 * - `app`：应用框架（/apps/:app，侧边栏为应用 Navigation）内，path 相对 `/apps/:app`；
 * - `site`：应用站点（SiteShell，/a/:app 与 /t/:app，第 12.12 节）内，path 相对站点根；
 * - `studio`：构建工作室（ConsoleShell 内的 /studio/:app，第 12.11.3 节），path 相对 `/studio/:app`。
 */
export type RouteFrame = 'none' | 'shell' | 'app' | 'site' | 'studio'

export interface FeatureRouteHandle {
  frame?: RouteFrame
  /**
   * 所属外壳（第 12.3.5 节）：frame: app 的页面声明 shell: 'site' 时同时出现在应用站点
   * （/a/:app、/t/:app 的 SiteShell）中；应用管理、AI 助手等构建者页面不声明。
   */
  shell?: 'console' | 'site'
  /** 受限页面的访问条件：不满足时路由守卫显示 "无权访问"，不挂载页面（第 12.11.5 节）。 */
  requires?: NavRequires
  /** 无权访问页的说明文案键（"这里是…的地方"）；缺省按 requires 推断为平台管理或应用内页面的通用说明。 */
  about?: string
}

/**
 * 导航分组：
 * - `main`：平台框架侧边栏顶层（首页、通知、检索……）；
 * - `platform-admin`：平台框架侧边栏 "平台管理" 子菜单，同时列在 /admin 入口页；
 * - `me`：平台框架侧边栏 "个人设置" 子菜单，同时列在 /me 入口页；
 * - `app`：应用框架侧边栏中 Navigation 之后的平台入口（审批中心、检索、应用管理）；
 * - `app-admin`：应用管理入口页 /apps/:app/admin 的列表。
 */
export type NavGroup = 'main' | 'platform-admin' | 'me' | 'app' | 'app-admin'

/**
 * 显示条件（导航项与路由守卫共用，第 12.11.5 节，ADR-232）；多个条件同时给出时全部满足才显示。
 * 只决定显示，后端仍完整校验（第 12.1 节第 4 条）。不得按角色名判断（源码守卫 scripts/check-role-literals.mjs）。
 */
export interface NavRequires {
  /** 平台权限集 platform.me.permissions 的 abilities（数组表示任一）。 */
  ability?: string | readonly string[]
  /** 能力 ID（数组表示任一）；`{app}` 替换为当前应用。按 /api/capabilities（已按权限裁剪）判定。 */
  capability?: string | readonly string[]
  /** 当前应用 platform.me.permissions.apps[] 的摘要（use / test / owner / develop / manage / allData，数组表示任一）。 */
  appAbility?: AppAbility | readonly AppAbility[]
}

export interface NavItem {
  /** 分组内唯一；也是菜单的选中项。 */
  key: string
  group: NavGroup
  /** i18n 文案键。 */
  label: string
  /** `app` / `app-admin` 分组为相对 /apps/:app 的路径（如 `admin/roles`），其他分组为绝对路径。 */
  path: string
  /** 升序；缺省 100。 */
  order?: number
  requires?: NavRequires
}

/** features/<名>/routes.tsx 的导出。 */
export interface FeatureModule {
  routes: RouteObject[]
  nav?: NavItem[]
  /** 构建工作室的布局（顶部条等，第 12.11.3 节）：包住全部 frame: studio 的页面；最多一个功能导出。 */
  studioLayout?: ComponentType
}

/** 文案树：叶子为字符串。 */
export interface MessageTree {
  [key: string]: string | MessageTree
}

/** features/<名>/i18n.ts 的导出：两种语言键集合必须一致。 */
export interface FeatureMessages {
  messages: { 'zh-CN': MessageTree; 'en-US': MessageTree }
}
