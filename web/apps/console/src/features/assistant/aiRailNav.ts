// AI 工作台侧栏导航的扩展点（第 21.3.3 节，ADR-351；第八轮 r8rail 压成两行图标，ADR-424）。
//
// 侧栏结构（自上而下）：
//   品牌区（Logo + 收起）→ 新对话 + 搜索对话 → 两行小图标（每行 4 个，图标下短标签）：
//     第一行 work：待办（带数量）、任务、定时、文件；第二行 personal：技能、连接器、知识库、记忆
//   → "应用（N）" 一行（点开九宫格弹层）→ 对话列表（占剩余高度）→ 底部（浏览器状态、助理身份与设置）。
//
// 其他工作包新增入口：只在 AI_RAIL_NAV 里加一项（或改已有项的 to），不要改 RailNav.tsx / HistoryRail.tsx。
// 每行放 4 个，超出会换到下一行，新增前先和产品确认取舍。
// - section：'work'（办事）或 'personal'（个性化：技能、连接、记忆这类"让助理更懂我"的设置）。
// - label：完整名称（无障碍名称与悬停提示）；short：图标下的短标签（最多 3 个字）；都是 i18n 键。
// - icon：@ant-design/icons 的组件（不是 JSX 元素）。
// - requires：与 NavItem 相同的显示条件（只决定显示，后端仍校验）。
// - match：选中判定的路径前缀（缺省为 to）。
// "待办"（待我处理）是抽屉而非页面，由 RailNav 固定放在第一行第一位，不在本数组中。

import {
  ApiOutlined,
  BookOutlined,
  BulbOutlined,
  FieldTimeOutlined,
  FolderOpenOutlined,
  ReadOutlined,
  UnorderedListOutlined,
} from '@ant-design/icons'
import type { ComponentType } from 'react'
import type { NavRequires } from '../types.ts'

export type AiRailSection = 'work' | 'personal'

export interface AiRailNavItem {
  /** 分区内唯一；也用作 data-nav。 */
  key: string
  section: AiRailSection
  /** 目标路径（站内绝对路径）。 */
  to: string
  /** 完整名称的 i18n 键（无障碍名称、悬停提示）。 */
  label: string
  /** 图标下短标签的 i18n 键（最多 3 个字）。 */
  short: string
  icon: ComponentType<{ 'aria-hidden'?: boolean | 'true' }>
  /** 升序；缺省 100。 */
  order?: number
  /** 选中判定的路径前缀（缺省为 to）。 */
  match?: string
  /** 测试与埋点用的 data-action。 */
  action?: string
  requires?: NavRequires
}

/** "待办" 图标的短标签（完整名称为 aiShell.tools.pending）。 */
export const PENDING_SHORT = 'aiShell.nav.short.pending'

export const AI_RAIL_NAV: AiRailNavItem[] = [
  {
    key: 'tasks',
    short: 'aiShell.nav.short.tasks',
    section: 'work',
    to: '/assistant/tasks',
    label: 'assistantWorkbench.links.tasks',
    icon: UnorderedListOutlined,
    order: 20,
    action: 'assistant-view-all',
  },
  {
    key: 'routines',
    short: 'aiShell.nav.short.routines',
    section: 'work',
    to: '/assistant/routines',
    label: 'assistantRoutines.navLink',
    icon: FieldTimeOutlined,
    order: 30,
    action: 'assistant-routines-link',
  },
  {
    key: 'files',
    short: 'aiShell.nav.short.files',
    section: 'work',
    to: '/assistant/files',
    label: 'assistantWorkbench.links.files',
    icon: FolderOpenOutlined,
    order: 40,
    action: 'assistant-files-link',
  },
  // 「个性化」：r6skill（我的技能）、r6kb（知识库）、r6mcp（我的连接）、r6memory（记忆）可改 to 指向各自的新页面
  {
    key: 'skills',
    short: 'aiShell.nav.short.skills',
    section: 'personal',
    // r6skill "我的技能"（/assistant/skills，与 /me/skills 同一页面，ADR-335～338）
    to: '/assistant/skills',
    label: 'aiShell.nav.skills',
    icon: BulbOutlined,
    order: 10,
    action: 'ai-rail-skills',
    requires: { ability: 'me.skills' },
  },
  {
    // 知识库（第 22 章，ADR-355～358）：员工只读浏览、库管理员在同一页面管理
    key: 'knowledge',
    short: 'aiShell.nav.short.knowledge',
    section: 'personal',
    to: '/assistant/knowledge',
    label: 'aiShell.nav.knowledge',
    icon: ReadOutlined,
    order: 15,
    action: 'ai-rail-knowledge',
    requires: { capability: 'platform.kb.list' },
  },
  {
    key: 'connections',
    short: 'aiShell.nav.short.connections',
    section: 'personal',
    // 连接器（第 23.5.7.1 节，ADR-386）：原 "我的 MCP 连接" 改名并上移到技能旁边；页面含微信、连接器与自定义连接
    to: '/me/connectors',
    label: 'connectors.title',
    icon: ApiOutlined,
    order: 12,
    action: 'ai-rail-connections',
    requires: { capability: ['platform.connector.mine', 'platform.federation.mine.list'] },
  },
  {
    key: 'memory',
    short: 'aiShell.nav.short.memory',
    section: 'personal',
    to: '/assistant/memory',
    label: 'aiShell.nav.memory',
    icon: BookOutlined,
    order: 30,
    action: 'ai-rail-memory',
  },
]

/** 某分区的导航项（按 order 升序，同序保持声明顺序）；visible 为显示条件判定（缺省全部显示）。 */
export function railSection(
  items: readonly AiRailNavItem[],
  section: AiRailSection,
  visible: (i: AiRailNavItem) => boolean = () => true,
): AiRailNavItem[] {
  return items
    .map((i, idx) => ({ i, idx }))
    .filter(({ i }) => i.section === section && visible(i))
    .sort((a, b) => (a.i.order ?? 100) - (b.i.order ?? 100) || a.idx - b.idx)
    .map(({ i }) => i)
}

/** 当前路径命中的导航项 key：取最长匹配前缀（/assistant/tasks/123 命中 tasks）。 */
export function railSelected(items: readonly AiRailNavItem[], pathname: string): string | undefined {
  let best: AiRailNavItem | undefined
  for (const i of items) {
    const p = i.match ?? i.to
    if (pathname === p || pathname.startsWith(`${p}/`)) {
      if (!best || p.length > (best.match ?? best.to).length) best = i
    }
  }
  return best?.key
}
