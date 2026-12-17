# @zeokeel/ui · 设计系统

控制台与应用站点共用的设计 token 与平台组件（规格第 12.10 节）。**token 是颜色、字号、间距、圆角、阴影、动效的唯一来源**：业务代码不得写死 `#xxxxxx` 颜色或 `px` 数值（Biome 插件 `biome-plugins/no-hardcoded-style.grit` 检查，适用范围见根目录 `biome.json` 的 overrides；新包请把自己的目录加进去）。

## 1. 根部接入

```tsx
import { ZkNavigationProvider, ZkThemeProvider } from '@zeokeel/ui'

<ZkThemeProvider locale={zhCN} branding={站点的 branding /* 控制台不传 */} density="default">
  {/* 在 RouterProvider 之内的根路由组件里再包一层，让 ui 组件内的链接走单页导航 */}
  <ZkNavigationProvider navigate={useNavigate()}>…</ZkNavigationProvider>
</ZkThemeProvider>
```

`ZkThemeProvider` = antd `ConfigProvider`（`antdTheme(tokens, branding, {density})`）+ antd `<App>` + 注入 CSS 变量 `--zk-*` 与全局基础样式（字体栈、选中色、焦点环、滚动条、`prefers-reduced-motion`、组件的悬停样式）。中文按钮不再插入空格（"提交" 而非 "提 交"）。

- 应用站点：`branding.primaryColor` 只替换主色；与白色对比度 < 3:1 时主色按钮文字自动改为深色。`branding.density: compact` → 控件高 32、表格行高 36。
- 局部预览（外观设置的实时预览）：`<ZkBrandScope branding={…}>` 只覆盖子树主色。

## 2. 取值方式

| 场景                                    | 写法                                                                                                |
| --------------------------------------- | --------------------------------------------------------------------------------------------------- |
| inline style 的数值                     | `tokens.space[4]`（16）、`tokens.font.size.lg`、`tokens.radius.card`、`tokens.layout.headerHeight`  |
| inline style 的颜色（随 branding 变化） | `cssVar('color.primary')` → `var(--zk-color-primary)`；`cssVar('color.textSecondary')` 等           |
| 需要 px 字符串                          | `px(tokens.font.lineHeight.md)`                                                                     |
| 1px 边框 / 内描边 / 浅色底              | `hairline()`、`hairline(cssVar('color.split'))`、`ring(color)`、`tint(cssVar('color.primary'), 12)` |
| antd 组件                               | 直接用 antd，主题已下发；需要 token 时 `theme.useToken()`                                           |
| 等宽数字列                              | `className="zk-num"`（右对齐 + tabular-nums）或 `zk-tabular`                                        |
| 平铺区块 / 卡片                         | `<Section title extra>`；或类名 `zk-card`（可加 `zk-card-interactive` 悬停描边）、`zk-section`      |
| 芯片按钮                                | `<button className="zk-chip" aria-pressed>`（模板芯片、追问选项、示例提示）                         |

主要 token（`tokens`）：

- 色彩 `tokens.color`：`primary #3358D4`、`success`、`warning`、`error`、`envTest #D97706`（**只用于测试版标识**）/ `envTestBg` / `envTestText`、`bgLayout #F5F6F8`、`bgContainer #FFF`、`bgSider #FAFBFC`、`border`、`split`、`text` / `textSecondary` / `textTertiary` / `textDisabled`、`fillHover`、`primaryBgSubtle`。
- 字号 / 行高：`xs 12/20`、`base 14/22`、`md 16/24`（卡片标题）、`lg 20/28`（页面标题）、`xl 24/32`（问候、向导步骤标题）、`xxl 30/38`（每页至多一处）。字重 400 / 500 / 600。
- 间距 `space`：1=4、2=8、3=12、4=16、5=20、6=24、8=32、10=40、12=48、16=64。
- 布局 `layout`：页面内边距 24（窄屏 16）、卡片内边距 20 / 间距 16、顶栏 56、侧边栏 232 / 64、内容最大宽度 1200、工作台 1280、表单单列 720。
- 控件高 36 / 32 / 40；圆角 4（标签）/ 6（控件）/ 8（卡片）/ 12（对话框、向导面板）；阴影 `sm / md / lg`（平铺卡片不加阴影）；动效 150 / 240 ms。

规则（第 12.10.1 节）：顶栏、侧边栏一律浅色；彩色只用于状态与主操作；**一个视图中主色实心按钮最多一个**。

## 3. 组件

| 组件                                    | 用法要点                                                                                                                                                                                                                                                                                                                                                                                                  |
| --------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `PageHeader`                            | `title`（20/600 的 h1）、`description`、`actions`（主操作放最后）、`breadcrumb`（只在三级以上页面）、`icon`、`tags`、`footer`（如 Tabs）                                                                                                                                                                                                                                                                  |
| `EmptyState`                            | `illustration`（`apps` `inbox` `list` `search` `error` `start`）、`title`（一句话，必填）、`description`、`action`（一个主操作）、`secondary`、`size`（`large` 页面级 / `default` / `compact`）。**每个列表、待办、应用列表都必须有空状态**                                                                                                                                                               |
| `ErrorState`                            | 数据加载失败：`error`、`onRetry`（react-query 的 `refetch`）                                                                                                                                                                                                                                                                                                                                              |
| `StatusTag`                             | `value`、`label`；颜色按 `colors`（字段 `x-zeokeel-ui.colors`）或 `stateMachine` 自动分配，也可 `color` 直接指定；`dot` 显示圆点                                                                                                                                                                                                                                                                          |
| `EnvBadge` / `EnvBand` / `EnvBanner`    | 测试版徽标、顶部 4px 色带、色带 + 可折叠提示条（`appName`、`actions` 放角色视角切换等管理员操作、`onCollapsedChange`）                                                                                                                                                                                                                                                                                    |
| `AppIcon`                               | `name`、`icon`（`APP_ICONS` 中的名字，如 `wallet` `team` `shop` `project`；未知时显示首字）、`logo`（data URI，只以 `<img>` 显示）、`color`、`size`                                                                                                                                                                                                                                                       |
| `AppCard`                               | `app`（`platform.app.list` 的项）、`openHref`（站点）、`buildHref`（构建工作室；终端用户不传）；阶段由 `appStage(app)` 推导：创建中 / 构建中 / 待发布 / 已上线 / 已停用                                                                                                                                                                                                                                   |
| `TemplateCard`                          | `template`（`platform.template.list` 的项）、`href`；截图 `/template-shots/<name>/<file>` 缺失时显示 `TemplateCover` 分类插图                                                                                                                                                                                                                                                                             |
| `StepWizard`                            | `steps`、`current`、`onStepClick`（回看已完成步骤）、`heading` / `subheading`、`onNext` / `nextLabel` / `nextDisabled` / `nextLoading`（大号主按钮）、`onPrev`、`footerExtra`（如 "跳过"）、`toolbar`（如 "稍后继续"、"放弃此应用"）；≥ 1024 横向，窄屏纵向                                                                                                                                               |
| `ChangeList`                            | `items`（提议 `items` 或草稿变更：`{id, kind, name, title, group?, change: added/modified/removed, before?, after?, requires?}`）、`selected` + `onSelectedChange`（受控；勾选自动带上依赖、取消自动去掉依赖它的项并提示）、`disabled`（过期提议）、`renderStatus`（"已接受"）、`renderActions`（"撤销"）。"查看差异" 打开 Monaco DiffEditor（按需加载）。纯逻辑 `toggleChange` / `groupChanges` 也已导出 |
| `QuestionCard`                          | `questions`（`ask_user` 的 `{id, text, options?, multiple?, allowOther?}`）、`onSubmit(answers)`（`{[id]: string[]}`）、`answered`（给出时折叠为摘要）、`submitting`、`disabled`                                                                                                                                                                                                                          |
| `KpiCard` / `ChartCard`                 | 指标：`title`、`value`、`suffix`、`delta` / `deltaText` / `higherIsBetter`、`hint`、`loading`；图表外框：`title`、`extra`、`height`                                                                                                                                                                                                                                                                       |
| `Section`                               | 平铺区块（白底、边框、无阴影），`title`、`extra`、`flush`（行自带内边距时）                                                                                                                                                                                                                                                                                                                               |
| `ZkLink` / `spaClick` / `useZkNavigate` | 站内链接：真实 `<a href>`，单击单页导航；antd `Button` 用 `href={to} onClick={spaClick(navigate, to)}`                                                                                                                                                                                                                                                                                                    |
| `useMediaQuery`                         | 响应式判断（SSR 安全）                                                                                                                                                                                                                                                                                                                                                                                    |

## 4. 文案与可访问性

- 组件文案在 `@zeokeel/i18n` 的 `zk.*` 命名空间（`packages/i18n/src/design.ts`）。
- token 中所有文字 / 背景组合对比度 ≥ 4.5:1（`theme/tokens.test.ts` 逐对检查；状态标签六色同样检查）。
- 插图对读屏隐藏；空状态 `role="status"`；测试版提示条 `role="note"`。

## 5. 组件规范以外的通用业务组件

`EntitySelect`（人员 / 部门 / 记录选择）、`FileUpload`、`RichTextEditor`、金额与百分比工具，用法见各文件注释。
