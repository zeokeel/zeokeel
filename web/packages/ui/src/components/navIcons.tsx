import {
  AppstoreOutlined,
  BarsOutlined,
  BellOutlined,
  CheckSquareOutlined,
  FolderOutlined,
  TableOutlined,
  UnorderedListOutlined,
} from '@ant-design/icons'
import type { ComponentType } from 'react'
import { APP_ICONS } from './appIcons.tsx'

/** 菜单专用图标（应用图标库之外，ADR-136）：站点导航的默认图标，DSL Navigation 的 icon 也可使用。 */
const NAV_ICONS: Readonly<Record<string, ComponentType>> = {
  table: TableOutlined,
  folder: FolderOutlined,
  'check-square': CheckSquareOutlined,
  bell: BellOutlined,
  bars: BarsOutlined,
  'unordered-list': UnorderedListOutlined,
}

/** 未知图标名或未给图标时的通用图标。 */
export const NAV_ICON_FALLBACK: ComponentType = AppstoreOutlined

/** 图标名 → 图标组件：应用图标库（第 5.4 节）优先，其次菜单专用图标，都没有时为通用图标。 */
export function navIcon(name: string | undefined): ComponentType {
  if (!name) return NAV_ICON_FALLBACK
  return APP_ICONS[name] ?? NAV_ICONS[name] ?? NAV_ICON_FALLBACK
}
