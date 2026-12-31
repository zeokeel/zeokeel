---
version: alpha
name: ZeoKeel Clarity
description: "ZeoKeel 的默认设计语言（v3「清晰」）：企业内部应用平台与个人 AI 助理。以中性实底、1px 边框、单一品牌蓝、8/12/16 圆角与 30/24/16/14/13/12 字号层级建立平静、可信、可长时间操作的界面；液态玻璃只作为外观页里的可选沉浸模式，永远不是默认值。"
colors:
  # 产品主色（语义层）：主操作、链接、焦点环、选中强调
  primary: "#3358D4"
  on-primary: "#FFFFFF"
  primary-hover: "#2848B8"
  primary-active: "#213C9E"
  primary-subtle: "#EEF2FD"
  # 语义色
  success: "#1A7F4B"
  warning: "#A15C07"
  error: "#C8322F"
  error-hover: "#A92724"
  info: "#3358D4"
  # 表面与中性色（浅色）
  canvas: "#F5F6F8"
  surface: "#FFFFFF"
  surface-muted: "#FAFBFC"
  elevated: "#FFFFFF"
  fill-hover: "#F0F2F5"
  fill-active: "#E8EBF0"
  border: "#E3E5EA"
  split: "#EDEFF2"
  scrim: "rgba(15, 17, 21, 0.48)"
  # 文字（浅色）
  text: "#1D2129"
  text-secondary: "#4E5669"
  text-tertiary: "#697184"
  text-disabled: "#828A99"
  focus-ring: "#3358D4"
  # 品牌展示色：只用于 brand mark / 官网展示性大字与装饰，不用于产品控件
  brand:
    blue: "#0D44F6"
    cyan: "#37E7FE"
    blue-dark: "#5B8BFF"
  # 终端 / 代码块（明暗共用）
  terminal-bg: "#1E2228"
  terminal-fg: "#E6E8EB"
  terminal-info: "#9ECBFF"
  terminal-error: "#FF9B94"
  terminal-muted: "#9AA1A9"
  # StatusTag 六种语义色（fg / bg / border），明暗对比度均 ≥ 4.5:1
  tag:
    default-fg: "#4E5669"
    default-bg: "#F0F2F5"
    default-border: "#E3E5EA"
    blue-fg: "#2848B8"
    blue-bg: "#EEF2FD"
    blue-border: "#C9D5F7"
    green-fg: "#16703F"
    green-bg: "#E8F5EE"
    green-border: "#BFE3CE"
    orange-fg: "#97520A"
    orange-bg: "#FFF4E5"
    orange-border: "#F6D9AE"
    red-fg: "#B02A27"
    red-bg: "#FDEEEE"
    red-border: "#F5C9C8"
    purple-fg: "#6339B5"
    purple-bg: "#F3EEFC"
    purple-border: "#DDD0F6"
    dark:
      default-fg: "#B4BAC6"
      default-bg: "#262A33"
      default-border: "#363B47"
      blue-fg: "#A3B6FF"
      blue-bg: "#1C2547"
      blue-border: "#2E3D73"
      green-fg: "#74D6A4"
      green-bg: "#132F20"
      green-border: "#1F4A31"
      orange-fg: "#F2BA6B"
      orange-bg: "#352511"
      orange-border: "#523A17"
      red-fg: "#FF9E9A"
      red-bg: "#3A1B1B"
      red-border: "#5A2826"
      purple-fg: "#C7AEFF"
      purple-bg: "#2A1F45"
      purple-border: "#40306A"
  # 暗色主题：只替换颜色与状态色，字号/间距/尺寸共用
  dark:
    primary: "#7B96F7"
    on-primary: "#0B1020"
    primary-hover: "#94ABFF"
    primary-active: "#6B86E8"
    primary-subtle: "#1D2645"
    success: "#4CC38A"
    warning: "#E5A13A"
    error: "#F47C78"
    error-hover: "#FF9E9A"
    info: "#7B96F7"
    canvas: "#0F1115"
    surface: "#171A21"
    surface-muted: "#13161C"
    elevated: "#1E222B"
    fill-hover: "#242833"
    fill-active: "#2C313D"
    border: "#2E333E"
    split: "#252933"
    scrim: "rgba(0, 0, 0, 0.58)"
    text: "#E6E8EE"
    text-secondary: "#B4BAC6"
    text-tertiary: "#959DAC"
    text-disabled: "#6E7686"
    focus-ring: "#7B96F7"
    terminal-bg: "#1E2228"
    terminal-fg: "#E6E8EB"
    terminal-info: "#9ECBFF"
    terminal-error: "#FF9B94"
    terminal-muted: "#9AA1A9"

typography:
  display:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Noto Sans CJK SC', 'Source Han Sans SC', sans-serif"
    fontSize: 30px
    fontWeight: 600
    lineHeight: 38px
    letterSpacing: 0px
  page-title:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Noto Sans CJK SC', 'Source Han Sans SC', sans-serif"
    fontSize: 24px
    fontWeight: 600
    lineHeight: 32px
    letterSpacing: 0px
  section-title:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Noto Sans CJK SC', 'Source Han Sans SC', sans-serif"
    fontSize: 16px
    fontWeight: 600
    lineHeight: 24px
    letterSpacing: 0px
  body:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Noto Sans CJK SC', 'Source Han Sans SC', sans-serif"
    fontSize: 14px
    fontWeight: 400
    lineHeight: 22px
    letterSpacing: 0px
  body-strong:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Noto Sans CJK SC', 'Source Han Sans SC', sans-serif"
    fontSize: 14px
    fontWeight: 500
    lineHeight: 22px
    letterSpacing: 0px
  compact:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Noto Sans CJK SC', 'Source Han Sans SC', sans-serif"
    fontSize: 13px
    fontWeight: 500
    lineHeight: 20px
    letterSpacing: 0px
  caption:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Noto Sans CJK SC', 'Source Han Sans SC', sans-serif"
    fontSize: 12px
    fontWeight: 400
    lineHeight: 18px
    letterSpacing: 0px
  button:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Noto Sans CJK SC', 'Source Han Sans SC', sans-serif"
    fontSize: 14px
    fontWeight: 500
    lineHeight: 20px
    letterSpacing: 0px
  input-lg:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Noto Sans CJK SC', 'Source Han Sans SC', sans-serif"
    fontSize: 16px
    fontWeight: 400
    lineHeight: 24px
    letterSpacing: 0px
  code:
    fontFamily: "'SFMono-Regular', Consolas, 'Liberation Mono', 'Noto Sans Mono CJK SC', monospace"
    fontSize: 12px
    fontWeight: 400
    lineHeight: 20px
    letterSpacing: 0px

rounded:
  xs: 4px
  control: 8px
  card: 12px
  panel: 16px
  full: 9999px

spacing:
  xxs: 4px
  xs: 8px
  sm: 12px
  md: 16px
  lg: 20px
  xl: 24px
  2xl: 32px
  3xl: 40px
  4xl: 48px
  5xl: 64px

motion:
  fast:
    duration: 150ms
    timingFunction: cubic-bezier(0.22, 1, 0.36, 1)
  slow:
    duration: 240ms
    timingFunction: cubic-bezier(0.22, 1, 0.36, 1)

components:
  button-primary:
    backgroundColor: "{colors.primary}"
    textColor: "{colors.on-primary}"
    typography: "{typography.button}"
    rounded: "{rounded.control}"
    padding: "0 16px"
    height: 36px
  button-primary-hover:
    backgroundColor: "{colors.primary-hover}"
    textColor: "{colors.on-primary}"
    typography: "{typography.button}"
    rounded: "{rounded.control}"
    padding: "0 16px"
    height: 36px
  button-primary-active:
    backgroundColor: "{colors.primary-active}"
    textColor: "{colors.on-primary}"
    typography: "{typography.button}"
    rounded: "{rounded.control}"
    padding: "0 16px"
    height: 36px
  button-secondary:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text}"
    typography: "{typography.button}"
    rounded: "{rounded.control}"
    padding: "0 16px"
    height: 36px
  button-secondary-hover:
    backgroundColor: "{colors.fill-hover}"
    textColor: "{colors.text}"
    typography: "{typography.button}"
    rounded: "{rounded.control}"
    padding: "0 16px"
    height: 36px
  button-danger:
    backgroundColor: "{colors.error}"
    textColor: "{colors.on-primary}"
    typography: "{typography.button}"
    rounded: "{rounded.control}"
    padding: "0 16px"
    height: 36px
  button-danger-hover:
    backgroundColor: "{colors.error-hover}"
    textColor: "{colors.on-primary}"
    typography: "{typography.button}"
    rounded: "{rounded.control}"
    padding: "0 16px"
    height: 36px
  input:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text}"
    typography: "{typography.body}"
    rounded: "{rounded.control}"
    padding: "0 12px"
    height: 36px
  input-placeholder:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text-tertiary}"
    typography: "{typography.body}"
    rounded: "{rounded.control}"
    padding: "0 12px"
    height: 36px
  link:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.primary}"
    typography: "{typography.body}"
  card:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text}"
    typography: "{typography.body}"
    rounded: "{rounded.card}"
    padding: 20px
  card-dark:
    backgroundColor: "{colors.dark.surface}"
    textColor: "{colors.dark.text}"
    typography: "{typography.body}"
    rounded: "{rounded.card}"
    padding: 20px
  nav-item:
    backgroundColor: "{colors.surface-muted}"
    textColor: "{colors.text-secondary}"
    typography: "{typography.body}"
    rounded: "{rounded.control}"
    padding: "0 12px"
    height: 34px
  nav-item-selected:
    backgroundColor: "{colors.fill-active}"
    textColor: "{colors.text}"
    typography: "{typography.body}"
    rounded: "{rounded.control}"
    padding: "0 12px"
    height: 34px
  nav-item-dark:
    backgroundColor: "{colors.dark.surface-muted}"
    textColor: "{colors.dark.text-secondary}"
    typography: "{typography.body}"
    rounded: "{rounded.control}"
    padding: "0 12px"
    height: 34px
  nav-item-selected-dark:
    backgroundColor: "{colors.dark.fill-active}"
    textColor: "{colors.dark.text}"
    typography: "{typography.body}"
    rounded: "{rounded.control}"
    padding: "0 12px"
    height: 34px
  table-header:
    backgroundColor: "{colors.surface-muted}"
    textColor: "{colors.text-secondary}"
    typography: "{typography.compact}"
    height: 40px
  tag-default:
    backgroundColor: "{colors.tag.default-bg}"
    textColor: "{colors.tag.default-fg}"
    typography: "{typography.caption}"
    rounded: "{rounded.xs}"
    padding: "0 8px"
  tag-blue:
    backgroundColor: "{colors.tag.blue-bg}"
    textColor: "{colors.tag.blue-fg}"
    typography: "{typography.caption}"
    rounded: "{rounded.xs}"
    padding: "0 8px"
  tag-green:
    backgroundColor: "{colors.tag.green-bg}"
    textColor: "{colors.tag.green-fg}"
    typography: "{typography.caption}"
    rounded: "{rounded.xs}"
    padding: "0 8px"
  tag-orange:
    backgroundColor: "{colors.tag.orange-bg}"
    textColor: "{colors.tag.orange-fg}"
    typography: "{typography.caption}"
    rounded: "{rounded.xs}"
    padding: "0 8px"
  tag-red:
    backgroundColor: "{colors.tag.red-bg}"
    textColor: "{colors.tag.red-fg}"
    typography: "{typography.caption}"
    rounded: "{rounded.xs}"
    padding: "0 8px"
  tag-purple:
    backgroundColor: "{colors.tag.purple-bg}"
    textColor: "{colors.tag.purple-fg}"
    typography: "{typography.caption}"
    rounded: "{rounded.xs}"
    padding: "0 8px"
  ai-composer:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.text}"
    typography: "{typography.input-lg}"
    rounded: "{rounded.card}"
    padding: 12px
  modal:
    backgroundColor: "{colors.elevated}"
    textColor: "{colors.text}"
    typography: "{typography.body}"
    rounded: "{rounded.panel}"
    padding: 24px
  modal-dark:
    backgroundColor: "{colors.dark.elevated}"
    textColor: "{colors.dark.text}"
    typography: "{typography.body}"
    rounded: "{rounded.panel}"
    padding: 24px
  code-block:
    backgroundColor: "{colors.terminal-bg}"
    textColor: "{colors.terminal-fg}"
    typography: "{typography.code}"
    rounded: "{rounded.control}"
    padding: 12px
  app-icon:
    backgroundColor: "{colors.primary}"
    textColor: "{colors.on-primary}"
    typography: "{typography.section-title}"
    rounded: "{rounded.card}"
    size: 40px
---

## Overview

ZeoKeel 是**企业自己部署、MIT 协议开源**的应用平台与个人 AI 助理。用户在这里连续工作一整天：查客户、填表单、走审批、让助理跑任务。设计语言叫 **Clarity（清晰）**：平静、精确、可预测，优先让数据与操作本身成为主角，而不是让装饰抢注意力。

默认界面是**平面实底**：中性页面底色 + 白色内容面 + 1px 边框，没有环境光斑、没有渐变底、没有呼吸动画。层级由字号、字重、间距、底色阶梯和 1px 边框建立；阴影只留给浮层。品牌蓝 `{colors.primary}` 是唯一的彩色强调色，只用于主操作、链接、焦点和选中强调；成功、警告、错误只表达语义。

**Key Characteristics:**

- **实底优先**：`{colors.canvas}`（浅色 #F5F6F8 / 深色 #0F1115）页面底，`{colors.surface}` 承载卡片与内容；侧栏比内容区略深或略浅一级，用 1px `{colors.split}` 分隔。
- **单一强调色**：主操作、链接、焦点环统一使用 `{colors.primary}` #3358D4；一个视图区域只有一个主按钮。品牌展示蓝 `{colors.brand.blue}` #0D44F6 与青蓝渐变只属于品牌标记与官网展示，不进入产品控件。
- **平面层级**：卡片默认无阴影、无位移、无玻璃；靠 1px `{colors.border}` 和底色阶梯分层。阴影只用于下拉、气泡、对话框、抽屉。
- **方角体系**：控件 `{rounded.control}` 8px · 卡片 `{rounded.card}` 12px · 浮层 `{rounded.panel}` 16px · 标签 `{rounded.xs}` 4px。文字按钮永远不是 999px 胶囊；只有头像、状态点和真正的圆形图标按钮用 `{rounded.full}`。
- **CJK 先行**：系统字体栈，不加载外部字体；正文 14/22，最小 12px；界面字重只用 400 / 500 / 600，产品界面不使用 700 以上。
- **强标题锚点**：页面标题 `{typography.page-title}` 24/32，AI 首页问候 `{typography.display}` 30/38，区段标题 `{typography.section-title}` 16/24，表头 `{typography.compact}` 13/20，元信息 `{typography.caption}` 12/18。
- **一套外壳**：全站统一左侧栏（宽 260，收起 64），没有顶部 header；对话、应用站点、管理后台、构建工作室、个人设置都在同一外壳内。
- **可选沉浸**：液态玻璃、背景图、环境光是外观页里的可选「沉浸」外观，不是默认主题；默认关闭，并始终尊重减少透明度、低端设备与对比度下限。认证页（登录 / 确认 / 授权）是固定的品牌场景例外，不随个人外观偏好关闭，但仍遵守同样的对比度与降级约束。

**Surfaces:**

- **Console / 应用站点**：使用 `@zeokeel/ui` 的 token、antd 主题与组件；所有颜色/字号/间距/圆角从 token 取值，不写裸 hex。
- **移动端 H5**：同一套 token 映射到 antd-mobile 主题变量；底部标签栏 ≤ 5，页面内边距 12–16px，触控目标 ≥ 44×44；不默认启用玻璃。
- **官网**：共享品牌色与语义色；可以使用展示性排版（hero 约 clamp(34px, 5.4vw, 58px)、字重 650–800、品牌展示蓝与青蓝渐变）以及更宽的版心；不套用控制台外壳。
- **浏览器扩展**：弹窗宽度 360px，使用同一套 token 与明暗主题；被控状态整合在连接卡内（操作中标题 + 紧凑停止按钮），页内控制条为顶部居中的浮动卡片；名称按 ADR-554 保持静态，不纳入 OEM 品牌注入。
- **品牌单一来源**：品牌名、logo、图标、界面品牌文案只以 `brands/` 为准；前端使用 `@zeokeel/brand`；生成物不手改。

## Colors

颜色定义在 `web/packages/ui/src/theme/tokens.ts`（`tokens` / `darkTokens`），通过 `--zk-color-*` CSS 变量与 antd 主题同时下发。浅色与暗色共用语义名，暗色组见 frontmatter `colors.dark`。

### Brand & Accent

- **`{colors.primary}` #3358D4**：产品主色。主按钮、链接、聚焦环、选中强调；对白底 6.02:1、对页面底 5.57:1。
- **`{colors.on-primary}` #FFFFFF**：主色上的文字色；暗色主题用 `{colors.dark.on-primary}` #0B1020。
- **`{colors.primary-hover}` #2848B8 / `{colors.primary-active}` #213C9E**：悬停 / 按下；白色文字对比度分别为 7.75:1 / 9.52:1。
- **`{colors.primary-subtle}` #EEF2FD**：选中项的轻量主色底、引用/消息的轻量填充；不用于大块背景。
- **`{colors.brand.blue}` #0D44F6 / `{colors.brand.cyan}` #37E7FE**：品牌展示色，只用于 logo、官网展示字与装饰性渐变（#37E7FE → #0946EF）；不得作为产品界面按钮/链接/状态色。
- **`{colors.focus-ring}`**：默认与主色相同；当品牌主色与背景对比不足 3:1 时改用正文色（见 `antdTheme.ts` 的 `focusRingColor`）。

### Surface

浅色主题的表面阶梯：

| Role | Token | 值 | 用途 |
|---|---|---|---|
| Page canvas | `{colors.canvas}` | #F5F6F8 | 页面底色、`html/body` |
| Sidebar | `{colors.surface-muted}` | #FAFBFC | 侧栏、表头、分组底 |
| Surface | `{colors.surface}` | #FFFFFF | 卡片、区块、表格、输入框、浮层 |
| Elevated | `{colors.elevated}` | #FFFFFF | 菜单、气泡、对话框；浅色下与卡片同色，靠边框和阴影区分 |
| Hover | `{colors.fill-hover}` | #F0F2F5 | 列表/菜单悬停、次按钮悬停 |
| Active | `{colors.fill-active}` | #E8EBF0 | 导航选中、按下 |
| Border | `{colors.border}` | #E3E5EA | 控件、卡片、分区外边框 |
| Split | `{colors.split}` | #EDEFF2 | 卡片内分隔线、表格分隔线 |
| Scrim | `{colors.scrim}` | rgba(15,17,21,.48) | 模态遮罩 |

暗色主题：`{colors.dark.canvas}` #0F1115 页面 < `{colors.dark.surface-muted}` #13161C 侧栏 < `{colors.dark.surface}` #171A21 卡片 < `{colors.dark.elevated}` #1E222B 浮层；`fill-hover` #242833、`fill-active` #2C313D、`border` #2E333E、`split` #252933。深灰而不是纯黑，层级靠 6px–8px 的明度差与 1px 边框表达。

### Text

| Role | Light | Dark | 用途 |
|---|---|---|---|
| Primary | `{colors.text}` #1D2129 | `{colors.dark.text}` #E6E8EE | 标题、正文、关键数字 |
| Secondary | `{colors.text-secondary}` #4E5669 | `{colors.dark.text-secondary}` #B4BAC6 | 说明、表头、次要操作 |
| Tertiary | `{colors.text-tertiary}` #697184 | `{colors.dark.text-tertiary}` #959DAC | 占位符、元信息、图表轴 |
| Disabled | `{colors.text-disabled}` #828A99 | `{colors.dark.text-disabled}` #6E7686 | 禁用控件（仍保持 ≥ 3:1） |
| On Primary | `{colors.on-primary}` #FFFFFF | `{colors.dark.on-primary}` #0B1020 | 主色按钮文字 |

所有正文/次要文字在对应表面保持 ≥ 4.5:1；三级文字在白底 4.89:1、在页面底 4.52:1，属于下限，不主动再往浅调。禁用态允许 3:1。不要用纯灰叠加透明来“柔和”文字——直接选语义 token。

### Semantic & Status

- **Success** `{colors.success}` #1A7F4B · **Warning** `{colors.warning}` #A15C07 · **Error** `{colors.error}` #C8322F · **Info** `{colors.info}` #3358D4。
- 语义色只表达状态，不用于装饰；错误文字、错误边框、错误按钮都取 `error` 及其衍生态，不再出现第二套红。
- `StatusTag` 六种色调（fg / bg / border），全部 ≥ 4.5:1：`default`、`blue`、`green`、`orange`、`red`、`purple`，具体值见 `colors.tag` 与 `colors.tag.dark`。状态标签必须有文字，不允许只靠颜色或小圆点传达状态。
- 测试版标识使用橙色带 `#D97706` / 测试版底色 `#FFF7E6` / 文字 `#B45309`，只用于测试环境提示，不进入普通状态色板。

### Data & Terminal

终端与代码块在明暗主题下都使用深色 `{colors.terminal-bg}` #1E2228 与 `{colors.terminal-fg}` #E6E8EB；信息 `#9ECBFF`、错误 `#FF9B94`、弱化 `#9AA1A9` 对底 ≥ 6:1。图表主色使用 primary 与状态色，网格线用 `split`，禁止彩色渐变背景。数字列使用等宽数字（`tabular-nums`），货币、百分比、日期保持统一小数位。

### Color Usage Rules

- 先选语义 token（`primary` / `surface` / `text-secondary` / `divider` …），不要直接取色板 hex。
- 一个视图区域内只有一个主按钮（primary）；次要操作用 default 按钮或文字链接。
- 背景不做渐变、不做彩色光斑、不做半透明彩色大块；除可选玻璃模式外，表面均为实底。
- 链接色在浅色为 primary、暗色为 `{colors.dark.primary}`；不要用系统默认蓝色。
- 只允许一个蓝色强调色；不要引入 AI 紫、青色 CTA 或其他“科技色”。
- 禁止用绿/红区分纯装饰；语义色必须伴随图标或文字。
- 应用站点可通过 DSL `branding.primaryColor` 覆盖主色，这是唯一允许的外来色；暗色下自动向白色提亮到与卡片底 ≥ 4.5:1。

## Typography

### Font Family

- **UI 字体栈（CJK 优先，无网络字体）**：`-apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans CJK SC", "Source Han Sans SC", sans-serif`。Windows / macOS / Linux 均落到系统中文黑体，不加载 webfont。
- **等宽字体栈**：`"SFMono-Regular", Consolas, "Liberation Mono", "Noto Sans Mono CJK SC", monospace`。用于代码、ID、金额输入中的等宽数字与控制台。
- 不新增品牌字体；品牌差异由 logo、色彩与排版层级表达，而不是字体文件。官网可使用品牌展示字重，但字体栈保持同一系统栈。

### Hierarchy

| Token | Size | Weight | Line Height | Letter Spacing | 用途 |
|---|---|---|---|---|---|
| `{typography.display}` | 30px | 600 | 38px | 0px | AI 首页问候、空状态大标题（`xxl`） |
| `{typography.page-title}` | 24px | 600 | 32px | 0px | 页面标题（`PageHeader` h1） |
| `{typography.section-title}` | 16px | 600 | 24px | 0px | 卡片/区块/弹层标题、应用名、区段首 |
| `{typography.body-strong}` | 14px | 500 | 22px | 0px | 强调正文、表单标签、按钮（按钮用 button token） |
| `{typography.body}` | 14px | 400 | 22px | 0px | 默认正文、表格单元格、表单值 |
| `{typography.compact}` | 13px | 500 | 20px | 0px | 表头、工具条标签、密集信息 |
| `{typography.caption}` | 12px | 400 | 18px | 0px | 元信息、辅助说明、时间戳、标签 |
| `{typography.button}` | 14px | 500 | 20px | 0px | 所有按钮文字 |
| `{typography.input-lg}` | 16px | 400 | 24px | 0px | AI 输入框等大输入区（移动端避免聚焦缩放） |
| `{typography.code}` | 12px | 400 | 20px | 0px | 代码、ID、终端 |

### Principles

- **中文优先**：中文正文 14/22（1.57），最小 12px；不设置负字距，不压缩中文字间距；英文与数字可启用 `font-variant-numeric: tabular-nums`。
- **三级阅读**：页面标题（24）→ 区段（16）→ 正文（14）→ 元信息（12）；不再用 20px 作为页面标题，不在正文区使用低于 12px 的字。
- **字重克制**：产品界面只用 400 / 500 / 600。不要用 700+ 模拟强调；强调优先用字号、字重 600 或颜色 `text` / `text-secondary` 的对比。
- **行长**：说明文字最多 760px；表单与详情里的长文本 720px 上限；表格单元格可截断并保留 tooltip；标题可用 `text-wrap: balance`，正文不用。
- **数字与单位**：KPI 数值 24/600；单位与后缀用 12/14 次级色，不与数字同重。金额保留两位小数，日期与时间使用 `Asia/Shanghai` 或用户时区并显式标注。
- **断行**：中文长词、URL、邮箱在卡片与表格中 `overflow-wrap: anywhere`；按钮与标签 `white-space: nowrap`，不用单字换行。
- **官网例外**：官网 hero 使用 `clamp(34px, 5.4vw, 58px)`、字重 650–800 的展示性标题，以及最大 1200px 版心；这是营销展示尺度，不复制到控制台或移动端。

## Layout

### Spacing System

基础单位 4px。刻度（frontmatter `spacing`）：`xxs` 4 · `xs` 8 · `sm` 12 · `md` 16 · `lg` 20 · `xl` 24 · `2xl` 32 · `3xl` 40 · `4xl` 48 · `5xl` 64（px）。

- 页面内边距 24px（< 768px 为 16px）；卡片内边距 20px；卡片间距 16px；区段间距 24–32px。
- 表单：字段间距 16px，分组间距 32px，表单最大宽度 720px；标签在上，帮助/错误紧随字段。
- 工具条控件高 36px（紧凑 32px），控件宽度三档：140 / 200 / 240px（短下拉 / 普通输入 / 搜索与人员选择）。
- 表格行高 44px（紧凑 36px）；按钮高 36px（紧凑 32 / 大 40）；触屏最小 44×44px。
- 不要用不在刻度上的任意像素间距；需要更细的对齐时用 4px 的倍数。

### Grid & Container

- 内容最大宽度 **1200px**（设置 / 列表 / 详情 / 管理页）；工作台与 AI 首页最大 **1280px**；AI 对话列宽 **≤ 760px**。
- 统一外壳：左侧栏 260px（收起 64px，`< 900px` 为抽屉），**没有顶部 header**；品牌区 56px；左侧栏底部固定头像菜单、管理入口、任务中心、通知铃。
- 页面内容区：`PageHeader` 在卡片外；列表页的筛选、页签、批量操作与表格在**同一张卡片**内；管理页 KPI → 需要处理 → 入口网格自上而下。
- 卡片网格：`repeat(auto-fill, minmax(280px, 1fr))`，列表/看板/仪表盘等专用视图按 `renderer` 约定。
- 表单详情两栏只在 ≥1200px 使用；窄屏单列，标签在上。

### Page Templates

- **AI 首页**：居中单列（≤760px）：30px 问候 → 一行说明 → 模式切换（有构建权限时）→ 输入框 → 待办数字条（4 项）→ 下一步卡片（2–3 列）→ 最近列表。页面底色用 surface，不铺玻璃。
- **列表页**：`PageHeader`（标题 + 说明 + 右侧主操作）→ 一张卡片内：工具条（视图、筛选、搜索、列设置）→ 表格/卡片列表 → 计数；卡片圆角 12，页头在卡片外。
- **详情页**：面包屑 + 标题 + 状态标签 + 关键字段摘要；操作右侧（次操作在左，主操作在右）；字段、附件、审批记录分卡片；无数据的分区给内联空态，不留巨幅空白。
- **管理概览**：3 个 KPI 卡片（已上线应用 / 今日 AI 用量 / 进行中的助理任务）→ 「需要处理」列表 → 分组入口网格（3 列，图标 + 标题 + 一行说明 + 进入箭头）。
- **设置/外观**：两栏（左设置、右实时预览，预览 sticky）；≤1199px 单列且预览置顶；背景与透明度是可选项，预览必须与真实外壳一致。
- **构建工作室**：应用头部（图标、名称、版本/环境状态、主要操作）→ 二级导航（主组：概览 / AI 构建 / 测试版 / 发布与版本；其余收进默认折叠的「手动编辑」，ADR-555）→ 概览卡（草稿变更、使用情况、测试版/正式版）；操作收进溢出菜单按 900/600/480px 断点。

### Unified Shell

- 全站只有一套外壳：品牌区 → 全局搜索（`/` 聚焦）→ 中部导航 → 底部 dock；AI、我的应用、管理后台、个人设置、构建工作室、业务应用共用。
- 侧栏选中态为中性灰底 `{colors.fill-active}` + 正文色，不使用主色大块（沿用 ADR-352）；当前页用 `aria-current="page"` 表达。
- 页面仅有一个 `main`；首个可聚焦元素是「跳到主要内容」；工具条只在侧栏收起或窄屏时出现。
- 业务应用的站点外壳复用平台外壳：左栏顶部有「← 返回 AI」、应用图标与名称、应用导航。

### Responsive Behavior

| Name | Width | 行为 |
|---|---|---|
| Desktop wide | ≥ 1440px | 侧栏常驻 260；AI 面板可右侧停靠 520；内容最多 1200/1280 |
| Desktop | 1200–1439px | 两栏设置/详情可用；AI 面板为模态抽屉 |
| Tablet landscape | 1024–1199px | 两栏收为单列；向导步骤转纵向 |
| Tablet portrait | 900–1023px | 侧栏常驻；卡片网格 2 列 |
| Narrow | 768–899px | 侧栏变抽屉，页面工具条显示「展开侧栏」+ Logo |
| Phone (web) | < 768px | 桌面站点保留抽屉外壳；在触屏设备上引导/跳转 `/m`；表格不折行、横向滚动 |
| Mobile H5 | 320–430px | 单列，12–16px 内边距，底部标签栏 ≤ 5 项，吸底输入区 |

- 触控目标：桌面指针 ≥ 32×32px，`pointer: coarse` 下按钮、链接、芯片、页签 ≥ 44×44px；图标-仅按钮必须有 `aria-label`。
- 滚动内容不能被固定页签/底栏遮挡：底部留白 = 固定栏高度 + safe-area；聊天页需减去 `.m-body` 底部 padding，空对话不能自动滚到底。
- 字号不随视口无限放大：产品界面保持上表尺寸；官网可用 clamp；表格在窄屏保持可读列宽并允许横向滚动，不压缩列内文字。
- 所有宽度遵守 8 的倍数节奏；横向溢出 `scrollWidth ≤ clientWidth` 是硬性验收项。

## Elevation & Depth

默认平面。层级用**表面阶梯 + 1px 边框**表达：

| Level | Treatment | 用途 |
|---|---|---|
| 0 · flat | 无阴影、无边框 | 页面底色、文字、分隔线 |
| 1 · surface | `{colors.surface}` + 1px `{colors.border}` | 卡片、区块、表格、输入框（默认无阴影） |
| 2 · hovered/selected | `{colors.fill-hover}` / `{colors.fill-active}` 或边框向主色混合 35–40% | 菜单项、导航选中、可交互卡片悬停（不位移） |
| 3 · floating | `{colors.elevated}` + 阴影 `shadow.md` + 1px `split` | 下拉、气泡、选择器、抽屉 |
| 4 · modal | `{colors.elevated}` + 阴影 `shadow.lg` | 对话框、确认框、全屏浮层 |

**阴影 token（不进入组件 token，但代码必须复用）：**

- `shadow.sm`: `0 1px 2px rgba(29,33,41,.06), 0 2px 8px rgba(29,33,41,.06)` — 仅用于小浮层/焦点态，不用于静止卡片。
- `shadow.md`: `0 4px 12px rgba(29,33,41,.10), 0 1px 3px rgba(29,33,41,.06)` — 下拉、气泡、抽屉。
- `shadow.lg`: `0 12px 32px rgba(29,33,41,.14), 0 2px 6px rgba(29,33,41,.06)` — 对话框、模态面板。

暗色下阴影更弱，层级主要靠 `surface` → `elevated` 的明度差与 1px `border`；边框在两个主题中都必须可见。卡片 hover 只改变边框/背景，**不叠加阴影、不位移、不缩放**。

### Glass（可选外观，不是默认）

允许用户在外观页主动启用「沉浸」外观（玻璃侧栏/浮层、背景图、环境光）。启用时：

- 背景、外壳、菜单与面板可半透明并带 `backdrop-filter`（模糊 4–10px、saturate 1.25）；内容层（卡片、表格、正文）保持实底或高不透明度。
- 不透明度必须满足：正文/次要/辅助/链接在最坏背景上 ≥ 4.5:1；焦点环 ≥ 3:1；这是硬下限，不是建议值。
- 尊重 `prefers-reduced-transparency`、`prefers-contrast: more`、`prefers-reduced-motion`；低端设备（≤2 核 / ≤2GB / saveData）自动退回实底。
- 默认主题不得启用玻璃、环境光、背景图或呼吸动画；`data-zk-glass` 的默认值应为 `off`，只有用户显式选择沉浸外观时才为 `on`。
- 认证页（登录 / 确认 / 授权）的液态玻璃是品牌场景例外（规格 12.11.1）；它不读取个人外观开关，仍受减少透明度、系统设置、浏览器能力与低性能设备降级约束。

### Borders & Focus

- 控件边框 1px `{colors.border}`；聚焦时边框变 `{colors.primary}` 并加 1px 外描边（`controlOutlineWidth: 1`）；键盘焦点统一 `2px solid {colors.focus-ring}` + `outline-offset: 2px`。
- 禁用态用 `text-disabled` + `fill-hover` 底，不降低整个组件透明度到不可读；禁用按钮保持文字 ≥ 3:1。
- 不依赖阴影表达可点击：可点击元素必须有 hover 边框/底色变化与可见焦点环。

## Shapes

### Border Radius Scale

| Token | Value | 用途 |
|---|---|---|
| `{rounded.xs}` | 4px | 状态标签、徽标、内联代码、快捷键 |
| `{rounded.control}` | 8px | 按钮、输入框、选择器、分段控件、过滤芯片、导航项、树节点 |
| `{rounded.card}` | 12px | 卡片、区块、表格容器、首页功能块、AI 输入面板、应用图标（40px） |
| `{rounded.panel}` | 16px | 对话框、抽屉、下拉菜单、气泡、选择器浮层 |
| `{rounded.full}` | 9999px | 头像、状态圆点、圆形图标按钮（仅 true circle） |

- **禁止**文字按钮使用 999px 胶囊；液态玻璃模式中的全局 `.ant-btn { border-radius: 999px }` 已移除，认证页品牌场景的胶囊按钮是例外（ADR-553）。
- 悬浮外壳的 22px 大圆角只在可选的沉浸外观里可能存在；默认外壳为通栏，无圆角、无外边距。
- 嵌套圆角逐级减小：面板 16 → 卡片 12 → 内部控件 8 → 标签 4；嵌套项不反向大于父级。
- 分割线/边框遵循 1px hairline；圆角与边框必须同时存在，避免无边框大圆角色块。

### Iconography & App Icons

- 图标统一使用 `@ant-design/icons` 线框风格（1px–1.5px 语义，16px 导航 / 20px 页头与空态）；不要与实心图标在同一层级混用，不用 emoji 当结构图标。
- 图标-only 按钮必须有 `aria-label` / tooltip，并保持 32×32（桌面）/ 44×44（触控）命中区；装饰性图标 `aria-hidden="true"`。
- 应用图标：40×40 方块，圆角 `{rounded.card}`；优先品牌 logo（`branding.logo`），其次模板/应用 icon，再次名称首字；底色优先 `branding.primaryColor`，否则按名称稳定取色；图标块使用平面填充，白/深色字由对比度决定，不加投影。
- 空态/错误插画采用同一套线稿，保持单色 + 语义色点缀；不超过一个视觉焦点。

### Illustration & Media

- 插图只在空态、错误、引导步骤中出现；线稿风格、2px 内描边、透明底、在明暗主题下可读。
- 产品截图/图片保持原始宽高比，不裁切关键 UI；圆角 12px；边框 1px `split`；不加浮夸阴影。
- 不用装饰性背景图或纹理填充内容区（可选外观模式除外）。

## Motion & Micro-interaction

**Duration / Easing**：`motion.fast` 150ms、`motion.slow` 240ms；缓动 `cubic-bezier(0.22, 1, 0.36, 1)`（快速进入、柔和收尾）。只对 `opacity`、`transform`、颜色/边框/阴影做过渡；**不**动画 `width` / `height` / `top` / `left` 等布局属性。

### Motion Patterns

- 按钮/菜单/链接 hover：150ms 颜色/背景过渡；不位移、不缩放（触屏可加轻微按压反馈）。
- 页面/卡片首次进入：最多一次 240ms 6px 上移 + 淡入；之后不再触发。
- 下拉/气泡/对话框：150–240ms 淡入 + 轻微缩放（0.96 → 1）；退出比进入快（150ms）；不得阻塞焦点。
- 加载：骨架屏保留已知布局（CLS < 0.1）；按钮 loading 原位显示；不要全屏 spinner 替代有结构的加载态。
- 数据更新：数字变化用直接替换或轻微淡入，不做跳动/滚动计数器；图表动画不超过 300ms。

### Reduced Motion

`prefers-reduced-motion: reduce` 下：动效时长降到 0.01ms（全局规则）；去掉入场位移、环境光呼吸、循环装饰动画、平滑滚动；保留必要的加载指示（静态或最短变化）。玻璃模式下的按压/透镜/弹性动画同样关闭。

## Voice & Content Strategy

- **语气**：平静、精确、可信，像一个懂业务的同事。不用感叹号、不用营销口号、不卖萌、不制造焦虑。
- **语言**：中文优先；标识符、字段名、代码、API 路径保留英文。中文短标签与按钮不加句号；完整句子使用全角标点；英文按钮用 sentence case，不 Title Case。
- **按钮**：动词 + 对象，具体到操作结果——「新建应用」「保存修改」「设为全站默认」「重新发送」，不用含糊的「确定」「提交」。危险操作按钮写清后果，确认框标题与按钮同名。
- **错误**：发生什么 + 原因 + 下一步；字段级错误紧跟字段，多错误表单顶部给错误摘要并聚焦第一个错误；不责怪用户（「无法保存」而不是「你输入错了」）。
- **空态**：标题说明「这里是什么/缺什么」，一句说明解释如何产生内容，一个主操作引导下一步；不写空洞的「暂无数据」。
- **引导与提示**：解释为什么、影响什么，使用 ≤ 2 行的辅助说明；可操作的建议用链接或按钮，不用纯文字命令。
- **品牌与术语**：品牌名、产品名、助理名取自 `brands/<brand>/brand.json` 与其 i18n 文案；服务端/客户端不硬编码品牌字符串；技术标识通过 `@zeokeel/brand` 或后端 `internal/brand` 读取。
- **数据表达**：数字与单位分开（`52,659 tokens`），百分比带 `%`，金额带币种符号并保留两位小数；日期用 `YYYY-MM-DD` 或带时区的格式；ID 用等宽字体。
- **占位符不是标签**：输入框上方始终有可见 label；placeholder 只给示例（如「例如：华东精密」），不重复 label。

## Components

所有通用组件位于 `web/packages/ui/src/components`，antd 默认控件由 `ZkThemeProvider` 注入主题；业务代码不要私造同形状样式。以下数值与 frontmatter `components` 一致。

### Buttons

- **Primary**：`{components.button-primary}` — 主色底、白色文字、8px 圆角、高 36px、横向 padding 16px、`{typography.button}`；hover `{components.button-primary-hover}`，active `{components.button-primary-active}`。一个视图区域只能有一个 primary。
- **Secondary/default**：`{components.button-secondary}` — 白底 + 1px `border` + 正文色；hover 底色 `fill-hover`；用于并列的次要操作。
- **Danger**：`{components.button-danger}` — 仅用于删除/停用等破坏性操作的最终确认；hover `{components.button-danger-hover}`；不用于普通取消或警示。
- **Text/link 按钮**：无填充无边框，文字用 `primary` 或 `text-secondary`；最小命中高 32px（触控 44px）；必须有 hover 下划/底色反馈。
- **Icon-only**：32×32，圆角 8（不是圆形，除非明确是圆形 affordance）；必须带 `aria-label` 与 tooltip。
- 尺寸：普通 36px / 紧凑 32px / 大 40px；**禁止** 999px 胶囊。禁用态保持可读（≥ 3:1）；loading 时按钮宽不变，显示 loading 图标或文案「正在…」。
- 触控（`pointer: coarse`）下所有按钮/链接至少 44×44px 命中区；不要只用图标表达关键操作。

### Inputs & Forms

- **Input/Select/Picker**：`{components.input}` — 36px 高、8px 圆角、1px `border`、padding 12px、正文 14；placeholder 用 `{components.input-placeholder}`（`text-tertiary`）。
- 聚焦：边框 `primary` + 1px outline + 3px 轻主色外圈（或 2px focus ring），不要移除焦点环；错误：边框 `error`、字段下方错误文字 12px，同时在表单顶部提供错误摘要。
- 标签在上（14/500），必填项有可见标记；帮助文字 12px `text-tertiary`；不要在输入框内放唯一标签。
- 控件宽度三档：140 / 200 / 240px；窄屏 `max-width: 100%`；工具条换行而不是压缩输入框。
- 日期/时间显式标注时区；金额输入右对齐、等宽数字；多行文本 `white-space: pre-wrap`，禁止无提示截断。
- 多步表单：步骤条 16px 标题 + 14px 说明；上一步为默认按钮，下一步为 primary；窄屏步骤条纵向，页脚按钮可换行。

### Cards & Sections

- **Card**：`{components.card}` — 白底、1px `border`、12px 圆角、20px 内边距、默认**无阴影**；深色 `{components.card-dark}`。卡片标题 16/24/600，副标题 14/22 secondary；不要卡片套卡片（需要分区时用 `Section` + 1px 分隔标题）。
- **Section**：`{colors.surface}` 底 + 1px 边框 + 12px 圆角；头部 52px 左右（上下 12–16px、左右 20px），标题 16/600，操作区右对齐；头部下 1px `split` 分隔。
- 可交互卡片 hover：边框向主色混合 35–40%，不移动、不抬起、不加阴影；焦点环 2px `focus-ring`。
- KPI 卡：标题 14/500 secondary，数值 24/600，单位/后缀 12/14 tertiary，变化与说明 12；数字等宽右对齐。
- 卡片内信息按 4/8/12/16 间距排；同一行多张卡等高；无数据时使用 `EmptyState`（inline 或 page）而不是空白大卡。

### Tables

- 表头：`{components.table-header}` — 13px/500 `text-secondary`，底 `surface-muted`，高 40px；无竖向分隔线（操作列左侧可有 1px 分隔 + 轻微投影提示固定列）。
- 表体：14/400，行高 44px（紧凑 36px），单元格左右 12px；行 hover `fill-hover`；行间 `split` 1px。
- 数字、金额右对齐、等宽；文本左对齐；日期/枚举列保留足够宽度；单元格不折行，窄屏允许横向滚动，不压缩成单字竖排。
- 操作列：最多 2 个可见文字操作（高频），其余收入「更多操作」菜单；危险操作放在菜单末尾并以红字 + 二次确认；操作列固定宽度，不挤压内容列。
- 排序、筛选、列设置图标 16px，默认弱化（`text-tertiary`），激活时主色；排序状态用 `aria-sort` 或文字说明，不只靠箭头朝向。
- 空表使用内联 `EmptyState` + 主操作；加载使用骨架行（保留表头）而不是空白卡片。

### Status Tags & Chips

- **StatusTag**：高 22px 左右、padding 0 8px、4px 圆角、12px/400（重要状态可用 500）；fg / bg / border 取 `colors.tag.*`；可选 6px 语义圆点；必须包含文字（「已上线」「需要留意」「构建中」）。
- **操作型 Chip**：8px 圆角、高 28–32px（触控 44px）、1px 边框、选中态主色浅底 + 主色文字；不用于状态表达。
- 标签数量多时允许换行；不允许标签因拥挤而省略成无上下文的单字。禁止用颜色相近的两种标签表达不同状态。

### Tabs & Segmented

- **Tabs**：文字 14/500，选中文字 `text` + 2px primary 下划线；未选中 `text-secondary`；水平间距 24px；不换行时可横向滚动并渐隐边缘。
- **Segmented**：轨道 `fill-hover`/`surface-muted`、8px 外圆角、高 36px；选中项白底/浮层底 + `shadow.sm` + 正文色；内部项圆角 = 外圆角 − 2px；不用于危险操作或跨页面导航。
- 分段筛选（全部/构建中/…）使用 Segmented；页签切换用 Tabs，不要混用。

### Navigation & Shell

- **Sidebar**：宽 260px（收起 64px）、`surface-muted` 底、右侧 1px `split`；品牌区高 56px；顶部全局搜索框高 36px、8px 圆角；主操作（新对话 / 新建应用）整行 36px。
- **导航项**：`{components.nav-item}`（高 34px、8px 圆角、padding 12px、`text-secondary`）；选中 `{components.nav-item-selected}`（`fill-active` 底 + 正文色，加粗 500）；图标 16px 线框，与文字间距 8px；分组标题 12px/500 `text-tertiary`，不折叠（平铺入口）。
- **底部 dock**：头像菜单（用户菜单）+ 管理后台入口 + 任务中心 + 通知铃；图标 32×32（触控 44px），角标用主色底白字或错误红（按语义），不显示多余文字。
- 全局搜索：`/` 聚焦；结果按应用/功能/对话分组；空态给示例；命中词高亮用主色浅底；不要把搜索做成模态遮罩——它是侧栏内的输入框 + 浮层。
- 移动端：底部标签栏 5 项（首页/待办/助理/通知/我的之类，按产品现状）；当前项主色；中间不悬浮异形按钮；安全区留白 `env(safe-area-inset-*)`。
- 面包屑只在三级以上出现（12px `text-tertiary`）；返回链接统一「← 返回 AI」。

### Page Header

- 标题 `{typography.page-title}` 24/32/600；左侧可选图标/应用图标；标题后紧跟状态标签（`StatusTag`，高 22px）。
- 说明 14/22 `text-secondary`，最大宽 760px；与标题间距 4px；页面标题区底部间距 20–24px。
- 操作区右对齐，次要操作在左、主操作在最右；窄屏换行，主操作保持可见。
- 面包屑在标题上方，12/18 `text-tertiary`，当前项 `text-secondary`；只有一级时不显示面包屑。

### Modals, Drawers & Menus

- **Modal**：`{components.modal}`（16px 圆角、24px 内边距、`elevated` 底、`shadow.lg`）；标题 16/24/600；底部按钮右对齐，主操作最右；宽度 min(560px, calc(100vw − 32px))，确认框 420px。
- **Drawer**：16px 圆角（贴边侧可 0）、`elevated` 底、标题 16/600、底部操作固定；遮罩 `scrim`；打开时焦点锁定在抽屉内，关闭后回到触发元素；触发元素已消失时回到原区域。
- **Dropdown/Menu**：8px 圆角、`elevated` 底、`shadow.md`、1px `border`；项高 34–36px，项圆角 8px；危险项置于末尾并用 `error` 文字；键盘 ↑/↓/Esc 正常。
- 所有浮层：`role="dialog"` / `role="menu"` 正确语义、`aria-modal`、标题关联；Tab 不离开浮层；Esc 关闭；无阴影/边框的“幽灵浮层”不允许。
- 确认框必须写清后果与对象，主按钮与操作同名；破坏性操作使用 danger 按钮。

### AI Home & Composer

- **AI 首页**：白底（`surface`）或深色 `canvas`；问候 `{typography.display}` 30/38/600（`text`）；一行说明 14/22 secondary；有构建权限时显示「对话 / 构建应用」Segmented（36px）。
- **Composer**：`{components.ai-composer}` — 12px 圆角、1px `border`、12px padding、无默认阴影；正文输入 16/24（中英文混排更舒适）；聚焦时边框 `primary` + 3px 轻主色外圈；发送按钮为 32px 圆形（粗指针 44px），未输入时禁用但保持可见；附件/引用按钮 32px（触控 44px）。
- **待办条**：最多 4 项，每项数字 24/600 + 标签 14；卡片为 `canvas` 底 12px 圆角、无边框或 1px `split`；零值弱化为 `text-tertiary` 400。
- **下一步卡片**：2–3 列网格，每张卡 12px 圆角、`canvas` 底、padding 12–16；标题 14/500、说明 12/18 secondary、操作文字按钮 14/500 primary；不要投影/玻璃。
- **最近列表**：两列，行高 32–36，hover `fill-hover`；标题 14、时间/应用 12 `text-tertiary`。
- 对话消息：用户气泡 `primary-subtle` 底 + 正文 14/1.7、圆角 12px；助手内容无气泡、直接排版在 `surface` 上；代码块 `{components.code-block}`；引用 chip 8px 圆角。

### Feedback, Empty & Error States

- **Toast/Message**：顶部居中偏上（避让移动端状态栏），`elevated` 底、8px 圆角、`shadow.md`、正文 14；成功/失败消息 4–6 秒自动消失，错误可手动关闭；不要用它承载需要用户处理的长内容。
- **Inline Empty**：用于卡片内/表格空态；高度 ≥48px、居中一行或两行（图标 16px + 正文 14 + 可操作链接）；`role="status"`。
- **Page Empty**：用于页面级空态；140px 线稿插画 + 16/600 标题 + 14 描述 + 一个主操作；`role="status"`；不要只有插画没有下一步。
- **Error**：插画使用 `error` 语义色；标题说明「加载失败」/「无法保存」，说明中包含可执行的原因与重试按钮；表单错误在字段旁 + 顶部摘要；`role="alert"`。
- **Skeleton**：与真实内容同结构（标题 + 2–5 行 / 表格行），不闪白、不改变布局；超过 300ms 才显示，减少闪烁。

### Charts

- 图表只使用 principal `primary`、语义色与 6 色 StatusTag 色板；背景透明或 `surface`，网格线 `split` 1px，坐标轴文字 12px `text-tertiary`。
- 数据序列必须同时有颜色 + 图例/标签/不同线型，不只靠颜色；Tooltip 用 `elevated` 底 + 8px 圆角 + `shadow.md`；默认不加 3D、渐变、发光、阴影。
- 数字与轴标签用等宽数字；空数据给「暂无数据」+ 一句说明；加载骨架保持图表高度，避免 CLS。

## Do's and Don'ts

### Do

- 默认使用**实底平面**：`{colors.canvas}` 页面底、`{colors.surface}` 卡片、1px `{colors.border}`，不用光晕/渐变背景。
- 一个视图区域只放一个 primary 主按钮；其余操作使用 default / 文字按钮 / 更多菜单。
- 用 `{typography.page-title}` 24 做页面标题锚点，`{typography.section-title}` 16 做区段，正文 14，元信息 12；表头 13/500。
- 圆角只用 4 / 8 / 12 / 16 / full 五档并按角色使用；按钮与输入框用 8，卡片用 12，浮层用 16。
- 用语义 token 取色（`text-secondary`、`border`、`fill-hover`、`tag.*`），不写裸 hex / rgb。
- 每个交互元素都有 hover、focus-visible、disabled、loading 状态；触控 ≥44×44px。
- 表单标签可见、错误靠近字段、必填有标记；危险操作二次确认并写清对象。
- 空态/错误态给下一步操作；加载用保留结构的骨架屏。
- 数字用 `tabular-nums`，金额保留两位小数并带币种；日期带时区或明确格式。
- 所有品牌名、logo、文案从 `brands/` / `@zeokeel/brand` 读取；浏览器扩展名称按 ADR-554 保持静态、不纳入 OEM 品牌注入。
- 深色模式逐项验证文字、边框、焦点环与禁用态，不假设浅色值直接可用。

### Don't

- 不要把液态玻璃、环境光斑、渐变底、呼吸动画作为默认主题；不要默认把 `data-zk-glass` 设为 `on`。
- 不要使用 22px 悬浮外壳圆角、10px 外壳外边距、999px 文字按钮胶囊。
- 不要给静态卡片加默认阴影或 hover 位移/抬升/缩放；阴影只给浮层。
- 不要引入第二个蓝色强调色或 AI 紫/青色 CTA；品牌展示蓝只用于 logo 与官网展示。
- 不要在内容区使用彩色渐变、玻璃叠玻璃、背景图/纹理（可选外观模式除外）。
- 不要使用 700 以上字重做产品 UI 强调；不要用低于 12px 的正文/元信息。
- 不要把 placeholder 当标签；不要只靠颜色/图标表达状态；不要用 emoji 当结构图标。
- 不要让表格在窄屏变成单字竖排；不要隐藏操作列或把危险操作放在主按钮位置。
- 不要在按钮/标签里换行或截断到只剩单字；不要无提示地截断长 ID/金额。
- 不要硬编码 `ZeoKeel`、颜色、字重或 `999px`；不要手改 `brand.gen.json` / `branddata.gen.go` 等生成物。

## Agent Prompt Guide

### Quick Color Reference

- **Primary action / link / focus**：`{colors.primary}` #3358D4（暗色 `{colors.dark.primary}` #7B96F7）；hover #2848B8；active #213C9E。
- **Page canvas**：`{colors.canvas}` #F5F6F8（暗色 #0F1115）。
- **Card / surface**：`{colors.surface}` #FFFFFF（暗色 #171A21）；卡片边框 `{colors.border}` #E3E5EA（暗色 #2E333E）。
- **Sidebar / table header**：`{colors.surface-muted}` #FAFBFC（暗色 #13161C）。
- **Primary text**：`{colors.text}` #1D2129（暗色 #E6E8EE）；secondary #4E5669（暗色 #B4BAC6）；tertiary #697184（暗色 #959DAC）。
- **Status tags**：default #4E5669 on #F0F2F5；blue #2848B8 on #EEF2FD；green #16703F on #E8F5EE；orange #97520A on #FFF4E5；red #B02A27 on #FDEEEE；purple #6339B5 on #F3EEFC（暗色见 `colors.tag.dark`）。
- **Terminal/code**：`{colors.terminal-bg}` #1E2228 with `{colors.terminal-fg}` #E6E8EB。

### Example Component Prompts

1. *"Build a ZeoKeel list page: PageHeader with a 24px/32px 600 title and a 14px secondary description, one 12px-radius white card with a 1px #E3E5EA border and no shadow, a 36px toolbar with 8px-radius controls, and a table with a #FAFBFC header (13px/500 secondary text), 44px rows, 1px #EDEFF2 row dividers, right-aligned tabular numbers, and 12px/4px status tags. Primary button #3358D4, 8px radius, white 14px/500 text. Dark mode uses canvas #0F1115, surface #171A21, text #E6E8EE."*
2. *"Create an AI home in ZeoKeel: white canvas, centered 760px column, 30px/38px 600 greeting in #1D2129, 14px #4E5669 lead, a 36px segmented control with 8px radius on a #F0F2F5 track, a 12px-radius composer with 1px #E3E5EA border, 12px padding, 16px input text, and a 32px circular send button; below it a four-column todo strip on #F5F6F8 tiles with 12px radius, no shadows or gradients. In dark mode use #0F1115 canvas, #171A21 composer, #E6E8EE text."*
3. *"Build a modal form: 16px-radius #FFFFFF panel (dark #1E222B), 24px padding, 16px/24px 600 title, 36px/8px inputs with 12px horizontal padding, labels 14px/500 above, 12px helpers in #697184, footer buttons right-aligned with default and #3358D4 primary (8px radius). Use backdrop rgba(15,17,21,.48), focus trapping, Esc to close, and return focus to the trigger."*
4. *"Create a StatusTag: 22px height, 4px radius, 0 8px padding, 12px/400 text, one of the six semantic fg/bg/border pairs from the spec, optional 6px dot, always with a text label — never color alone. Use blue for processing, green for done, orange for needs attention, red for errors, purple for custom states, default for neutral."*
5. *"Style a data table empty state: keep the table header visible, show a centered inline EmptyState (16px line icon + 14px body + 13px secondary description + a text link action) inside the card, role=status; no giant blank card, no floating illustration. Primary action is a text link in #3358D4; hover underline."*

### Iteration Guide

1. 先判断页面属于哪个模板（AI 首页 / 列表 / 详情 / 管理概览 / 设置 / 工作室），再套用对应的 `PageHeader`、卡片和间距，不自由发挥。
2. 检查颜色：主色是否只出现在主操作/链接/焦点/选中？是否有裸 hex、第二个蓝色或渐变？状态色是否都有文字？
3. 检查圆角：控件 8、卡片 12、浮层 16、标签 4、头像/圆点 full；是否出现 999px 文字按钮或 22px 外壳？
4. 检查层级：页标题 24、区段 16、正文 14、表头 13、元信息 12；是否用 20px 当页标题或 700+ 字重？
5. 检查深度：静止卡片是否无阴影？浮层是否只用 shadow.md/lg？hover 是否只改颜色/边框？
6. 检查表单：标签是否在框上方、错误是否在字段旁、焦点环是否可见、触控目标是否 ≥44×44？
7. 检查状态：loading（骨架，不跳布局）、empty（给主操作）、error（给原因与重试）、disabled（≥3:1）、focus（2px 环）。
8. 检查暗色：逐项看文字/边框/禁用/标签/浮层；不要直接反相，使用 `colors.dark` token。
9. 改完后运行 `npx -y @google/design.md lint DESIGN.md`，确保 0 errors；再跑前端主题/无障碍守卫与视觉回归。
10. 任何新的组件先归入三类之一：按钮类（8px）、容器类（12px）、浮层类（16px）；放不进三类的先讨论规范，不要新增例外。

## Implementation Map

| 层 | 位置 | 本规范中的角色 |
|---|---|---|
| 设计 token 唯一来源 | `web/packages/ui/src/theme/tokens.ts` | 颜色、字号（`size` / `lineHeight`）、间距、尺寸、圆角、阴影、动效、断点、明暗 token |
| antd 映射 | `web/packages/ui/src/theme/antdTheme.ts` | `ConfigProvider` 主题：主色、边框、控件高度、表格行高、焦点环、按钮文字对比度 |
| 全局样式/变量 | `cssVars.ts`、`globalCss.ts`、`componentCss.ts` | `--zk-*` CSS 变量、焦点环、滚动条、reduce-motion、公共组件类 |
| 玻璃/外观 | `glass.ts`、`glassRuntime.ts`、`ThemedRoot.tsx` | 仅作可选「沉浸」外观；默认应关闭；对比度下限与降级策略 |
| 移动端 | `web/apps/mobile/src/styles.css`、`theme.tsx` | 同一 token 映射到 antd-mobile；深色/浅色；44px 触控 |
| 官网 | `website/assets/css/main.css` | 共享品牌色与语义色；展示性尺度与品牌展示蓝为例外 |
| 浏览器扩展 | `browser-extension/src/popup.css`、`popup.html`、`manifest.json` | 复用同一 token 与明暗；被控状态卡、两步移除确认与浮动控制条（ADR-554）；名称静态、不做 OEM 注入 |
| 品牌源 | `brands/<brand>/brand.json`、`logo.svg`、`logo-dark.svg` | 品牌名/文案/logo 唯一来源；生成物不手改 |
| 规格与决策 | `docs/spec/12-ui-rendering.md`（12.10–12.12）、`docs/spec/19-decisions.md` | 规格是工程唯一权威；默认主题与 token 已按 ADR-553 同步到规格与实现 |

## Known Gaps（当前实现与规范的差异）

- **已落地（ADR-553、ADR-554、ADR-555）**：默认实底与可选沉浸玻璃（`appearance.immersive` 缺省 false；旧背景图偏好视为开启；认证页品牌场景例外）；圆角 4/8/12/16、字号 13/20 compact、页面标题 24/32、AI 问候 30/38、首页分区标题 16/24；表头 13/500；卡片默认无阴影、hover 只改边框；AI 输入框与首页卡片 12px；按钮 / 芯片不再 999px；控制台与移动端外观入口均已提供沉浸开关；移动端 `/m/assistant/new` 空态不再被自动滚动推走；浏览器扩展弹窗改为 v3 token 与暗色，被控状态整合进连接卡，停止/移除交互重做，页内横幅改为紧凑浮动控制条；应用创建/修改 AI 优先（自动名称与标识、手工编辑与低频设置默认收起）。
- **品牌范围（已确认，不是缺口）**：官网按角色使用品牌展示蓝；浏览器扩展名称按 ADR-554 保持静态、不纳入 OEM 品牌注入（已有静态名称保留，不再要求构建期替换）。
- **移动端细节**：空对话滚动已修复；移动端其余 44px 触控与少量旧组件样式仍按既有守卫逐步收口。
- **信息架构**：管理后台 7 组 28 个入口平铺（ADR-490）较长；本规范不改变导航信息架构，仅统一视觉与交互；后续简化需单独 ADR。
- **验证**：`npx -y @google/design.md lint DESIGN.md` 0 errors（仍有全局语义 token 的 orphaned-tokens 警告）；`test-short`、主题 / 对比度 / 无障碍守卫、相关 Playwright 用例（`141-r8-glass`、`78-mobile-polish`、`150-shell-finish` 等）以及 `node --test browser-extension/tests/*.test.cjs`（Playwright 可用时含 `popup-ui.test.cjs` / `cdp-e2e.test.cjs`）仍需在每次改动后运行；视觉基线如使用固定截图需按仓库规则重生成后复核。
