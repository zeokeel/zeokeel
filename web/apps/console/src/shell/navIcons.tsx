import {
  ApartmentOutlined,
  ApiOutlined,
  AppstoreOutlined,
  AuditOutlined,
  BankOutlined,
  BarChartOutlined,
  BellOutlined,
  BgColorsOutlined,
  CalendarOutlined,
  CheckSquareOutlined,
  ChromeOutlined,
  CloudServerOutlined,
  ClusterOutlined,
  CommentOutlined,
  ControlOutlined,
  CrownOutlined,
  DashboardOutlined,
  DeploymentUnitOutlined,
  DesktopOutlined,
  FieldTimeOutlined,
  FilterOutlined,
  GlobalOutlined,
  IdcardOutlined,
  KeyOutlined,
  LinkOutlined,
  LockOutlined,
  LoginOutlined,
  NotificationOutlined,
  RobotOutlined,
  SafetyCertificateOutlined,
  SafetyOutlined,
  ScheduleOutlined,
  SettingOutlined,
  SwapOutlined,
  TeamOutlined,
  ThunderboltOutlined,
  UserOutlined,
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

/** 管理后台 "概览"（/admin，ADR-490）。 */
export const ADMIN_HOME_ICON: ReactNode = <DashboardOutlined />

/** 平台管理各入口（导航键 → 图标；侧栏与入口页共用，ADR-490）。 */
export const PLATFORM_ADMIN_ICON: Readonly<Record<string, ReactNode>> = {
  apps: <AppstoreOutlined />,
  users: <UserOutlined />,
  departments: <ApartmentOutlined />,
  companies: <BankOutlined />,
  positions: <IdcardOutlined />,
  groups: <TeamOutlined />,
  handover: <SwapOutlined />,
  calendars: <CalendarOutlined />,
  'login-methods': <LoginOutlined />,
  'oauth-clients': <ApiOutlined />,
  mcp: <SafetyOutlined />,
  'connector-catalog': <LinkOutlined />,
  federation: <ClusterOutlined />,
  bots: <CommentOutlined />,
  routines: <FieldTimeOutlined />,
  roles: <CrownOutlined />,
  assistant: <RobotOutlined />,
  models: <CloudServerOutlined />,
  skills: <ThunderboltOutlined />,
  runtime: <DesktopOutlined />,
  browser: <ChromeOutlined />,
  audit: <AuditOutlined />,
  jobs: <ScheduleOutlined />,
  settings: <SettingOutlined />,
  announce: <NotificationOutlined />,
  system: <DashboardOutlined />,
}

export function adminNavIcon(key: string): ReactNode {
  return PLATFORM_ADMIN_ICON[key] ?? <SettingOutlined />
}
