# console 功能目录（features/）

console 的每个功能放在 `src/features/<功能名>/` 下。中央路由（`src/routes.tsx`）、平台框架（`layout/Shell.tsx`）与应用框架（`layout/AppLayout.tsx`）由 console 代理维护，**其他功能不要修改它们**：只需在自己的目录中导出下面两个约定文件，`import.meta.glob` 会自动收集。

## 1. `routes.tsx`：路由与导航

```ts
import type { RouteObject } from 'react-router'
import type { NavItem } from '../types.ts'

export const routes: RouteObject[] = [
  // 平台框架内（默认）：path 相对 "/"
  { id: 'platform-admin-idp', path: 'admin/idp', Component: IdpPage },
  // 应用框架内：path 相对 "/apps/:app"
  { id: 'app-search', path: 'search', Component: SearchPage, handle: { frame: 'app' } },
  // 不带框架：path 为绝对路径
  { id: 'login', path: '/login', Component: LoginPage, handle: { frame: 'none' } },
]

export const nav: NavItem[] = [
  {
    key: 'idp',
    group: 'platform-admin',
    label: 'idp.title',
    path: '/admin/idp',
    order: 40,
    requires: { capability: 'platform.idp.list' },
  },
]
```

### 路由（`RouteObject[]`，react-router 8）

| 字段                   | 约定                                                                                                                                                                                      |
| ---------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `id`                   | **必填**，全局唯一（重复时启动即报错）。命名：平台管理 `platform-admin-<x>`，应用管理 `app-admin-<x>`，个人设置 `me-<x>`，应用内 `app-<x>`                                                |
| `handle.frame`         | `'shell'`（默认，平台框架）、`'app'`（应用框架 `/apps/:app`，侧边栏为应用 Navigation）、`'none'`（无框架，如登录页、确认页）                                                              |
| `handle.frame: 'site'` | 应用站点（`SiteShell`，`/a/:app` 与 `/t/:app`，第 12.12 节）自有页面；path 相对站点根                                                                                                     |
| `handle.shell`         | `'site'`：`frame: 'app'` 的终端用户页面（对象、视图、审批、检索）同时出现在应用站点中（路由 ID 在 `/a` 下加 `site:`、`/t` 下加 `site-test:` 前缀）；构建者页面（应用管理、AI 助手）不声明 |
| `path`                 | `shell` / `app` 下为相对路径（写成 `/admin/x` 或 `/apps/:app/x` 也可以，收集时自动改为相对路径；未写 `handle.frame` 而 path 以 `/apps/:app/` 开头时自动归入应用框架）                     |

- 路由表中**不得**出现具体应用、对象、字段名（第 12.1 节）；应用与对象一律用 `:app`、`:object` 参数。
- 页面一律按需加载：`{ id, path, ...lazyPage(() => import('./XPage.tsx'), (m) => m.XPage) }`（`../lazy.tsx`，带 `HydrateFallback`），不要在 `routes.tsx` 中静态导入页面组件；只有首屏页面（登录、确认、授权、工作台）直接用 `Component`（第 12.2 节、ADR-045，`routes.test.ts` 检查）。`routes.tsx` 也不要重新导出重型组件。
- 已有的兜底路由：`admin/*`（平台管理入口页）、`me/*`（个人设置入口页）、`apps/:app/admin/*`（应用管理入口页）、`*`（404）。更具体的路径自动优先。

### 导航（`NavItem[]`，类型见 `types.ts`）

| 字段                     | 说明                                                                                                          |
| ------------------------ | ------------------------------------------------------------------------------------------------------------- |
| `key`                    | 分组内唯一；也是菜单选中项                                                                                    |
| `group`                  | 见下表                                                                                                        |
| `label`                  | i18n 文案键（见第 2 节）                                                                                      |
| `path`                   | `app` / `app-admin` 分组为相对 `/apps/:app` 的路径（如 `admin/roles`）；其他分组为绝对路径（如 `/admin/idp`） |
| `order`                  | 升序，缺省 100                                                                                                |
| `requires`               | 显示条件（同时给出时全部满足才显示）。**只决定显示**，后端仍完整校验                                          |
| `requires.capability`    | 能力 ID 或数组（任一）；`{app}` 替换为当前应用。按 `/api/capabilities`（已按当前用户权限裁剪）判定，优先使用  |
| `requires.platformRoles` | 平台角色（任一），如 `['platform_admin', 'auditor']`，取自 `platform.user.me` 的 `platformRoles`              |

| `group`          | 出现位置                                                                 | 已占用的 order                                                                                                                                                     |
| ---------------- | ------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `main`           | 平台框架侧边栏顶层                                                       | 首页 0、通知 10                                                                                                                                                    |
| `platform-admin` | 侧边栏 "平台管理" 子菜单 + `/admin` 入口页（没有可见项时整个子菜单隐藏） | 应用 10、用户 20、部门 30、岗位与职级 32、用户组 35、离职交接 37、身份源 40、OAuth 客户端 50、外部服务 52、平台角色 55、审计 60、平台任务 70、设置 80、系统状态 90 |
| `me`             | 侧边栏 "个人设置" 子菜单 + `/me` 入口页                                  | 安全 10、偏好 20、我的授权 30、审批委托 32、外部连接 35、我的任务 40                                                                                               |
| `app`            | 应用框架侧边栏中 Navigation 之后的平台入口                               | 审批中心 10、检索 20、AI 助手 30、应用管理 90                                                                                                                      |
| `app-admin`      | 应用管理入口页 `/apps/:app/admin`                                        | DSL 10、迁移 20、结构漂移 25、角色成员 30、回收站 40、设置 50、密钥 60、BI 70                                                                                      |

## 2. `i18n.ts`：文案（可选）

界面文案全部走 i18n（第 12.7 节）。功能自己的文案放在本目录的 `i18n.ts`，由 `createConsoleI18n` 加入 `@zeokeel/i18n` 的实例（不需要修改 `packages/i18n`）：

```ts
export const messages = {
  'zh-CN': { idp: { title: '身份源' } },
  'en-US': { idp: { title: 'Identity providers' } },
}
```

- **首屏文案与页面文案分开（第 12.2 节、ADR-215）**：`i18n.ts` 随入口加载，只放导航标签（`nav[].label`）以及外壳、登录 / 确认 / 授权页、工作台用到的文案；按需页面的文案放在同目录的 `i18n.lazy.ts`（导出同样的 `messages`），首次进入按需页面（`lazyPage`）时一起加载。`React.lazy` 的按需组件要写成 `lazy(() => withPageMessages(import('./X.tsx')))`（`../lazy.tsx`）。同一叶子键只能出现在其中一个文件。`messages.test.ts` 从 `main.tsx` 沿静态 import 检查：入口可达的源码引用的功能文案键都必须在 `i18n.ts` 中；入口携带的功能文案不超过 40 KB。
- 两种语言键集合必须一致、不得有空文案（`features/messages.test.ts` 自动检查每个功能）。
- 用功能自己的顶层命名空间（如 `idp.*`）。同一叶子键在两个功能中出现时启动报错；与 `@zeokeel/i18n` 核心文案同名时以核心文案为准。

## 3. 公共工具

- `shared/useAction.ts`：`useAction()`（busy + 出错提示）、`idem()`（mutation 幂等键）。
- `shared/useMe.ts`：当前用户（`platform.user.me`）。
- `features/useNav.ts`：`useCapabilities(app?)`（能力集合，与渲染器共用查询键）、`useNav(group, app?)`。
- `shared/testing.tsx`：`renderHtml(node, lng?, path?)`，在 i18n（含功能文案）与 MemoryRouter 中渲染为 HTML，供 vitest 使用。
- 调用后端只能通过 `@zeokeel/api-client`（`useApiClient()` 取实例）。
