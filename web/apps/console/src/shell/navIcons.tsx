import {
  ApiOutlined,
  AppstoreOutlined,
  BarChartOutlined,
  BellOutlined,
  BgColorsOutlined,
  CheckSquareOutlined,
  ControlOutlined,
  DeploymentUnitOutlined,
  FilterOutlined,
  GlobalOutlined,
  KeyOutlined,
  LinkOutlined,
  LockOutlined,
  NotificationOutlined,
  RobotOutlined,
  SafetyCertificateOutlined,
  ScheduleOutlined,
  SettingOutlined,
  TeamOutlined,
  ThunderboltOutlined,
  UserSwitchOutlined,
} from '@ant-design/icons'
import type { ReactNode } from 'react'
import type { AdminSectionKey } from './consoleNav.ts'

// 控制台导航图标（ADR-127）：统一用 @ant-design/icons 的 Outlined 线框风格，每一项一个语义图标。

/** 个人设置各项（导航键 → 图标）。 */
export const ME_NAV_ICON: Readonly<Record<string, ReactNode>> = {
  notifications: <BellOutlined />,
  security: <LockOutlined />,
  preferences: <ControlOutlined />,
  appearance: <BgColorsOutlined />,
  'notification-settings': <NotificationOutlined />,
  consents: <SafetyCertificateOutlined />,
  mcp: <RobotOutlined />,
  connectors: <LinkOutlined />,
  connections: <ApiOutlined />,
  delegate: <UserSwitchOutlined />,
  'api-tokens': <KeyOutlined />,
  'saved-views': <FilterOutlined />,
  jobs: <ScheduleOutlined />,
  browser: <GlobalOutlined />,
  skills: <ThunderboltOutlined />,
  usage: <BarChartOutlined />,
  'assistant-rules': <CheckSquareOutlined />,
}

/** 个人设置项的图标；新增而未登记的项回落到齿轮（导航图标测试会提醒补登记）。 */
export function meNavIcon(key: string): ReactNode {
  return ME_NAV_ICON[key] ?? <SettingOutlined />
}

/** 主导航 "我的应用"（使用者视角）。 */
export const MY_APPS_ICON: ReactNode = <AppstoreOutlined />

/** 平台管理分组；"应用"（管理者视角：部署、导入导出）与 "我的应用" 区分。 */
export const ADMIN_SECTION_ICON: Readonly<Record<AdminSectionKey, ReactNode>> = {
  org: <TeamOutlined />,
  apps: <DeploymentUnitOutlined />,
  login: <KeyOutlined />,
  integration: <ApiOutlined />,
  open: <LinkOutlined />,
  ai: <RobotOutlined />,
  system: <SettingOutlined />,
}
