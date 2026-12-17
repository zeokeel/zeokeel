// 模型与计费（第 12.11.1 节，ADR-421）：一个导航入口，三个页签——模型（模型源与按用途选用）、计费与用量（概览、用量、
// 预算、价目）、部门用量。页签按平台权限集显示；只看得到一个页签时不显示页签条。各页面本身不改，由这里包一层页签条。
import { useTranslation } from '@zeokeel/i18n'
import { usePermissionSet } from '@zeokeel/renderer'
import { PageHeader, tokens } from '@zeokeel/ui'
import { Tabs } from 'antd'
import type { ReactNode } from 'react'
import { Navigate, useLocation, useNavigate } from 'react-router'
import { AiModelPage } from './AiModelPage.tsx'
import { BillingPage } from './BillingPage.tsx'
import { DeptUsagePage } from './DeptUsagePage.tsx'
import { type ModelsTab, modelsHome, modelsTabOf, modelsTabPath, modelsTabs } from './modelsTabs.ts'

const LABEL: Readonly<Record<ModelsTab, string>> = {
  models: 'modelsBilling.tabs.models',
  billing: 'modelsBilling.tabs.billing',
  usage: 'modelsBilling.tabs.usage',
}

// 各页签原来的说明文字保留在页头 description（页签条在页头之下）
const DESCRIPTION: Readonly<Record<ModelsTab, string>> = {
  models: 'aiModel.subtitle',
  billing: 'billing.subtitle',
  usage: 'deptUsage.subtitle',
}

/** 模型与计费的统一外壳：H1「模型与计费」（页头）→ 页签条 → 各页内容。 */
function ModelsShell({ tab, children }: { tab: ModelsTab; children: ReactNode }) {
  const { t } = useTranslation()
  return (
    <div data-zk="models-page" data-tab={tab}>
      <PageHeader title={t('modelsBilling.nav')} description={t(DESCRIPTION[tab])} />
      <ModelsTabs />
      {children}
    </div>
  )
}

export function ModelsTabs() {
  const { t } = useTranslation()
  const { pathname } = useLocation()
  const navigate = useNavigate()
  const tabs = modelsTabs(usePermissionSet()?.abilities ?? [])
  if (tabs.length < 2) return null
  return (
    <nav aria-label={t('modelsBilling.nav')} data-zk="models-tabs" style={{ marginBottom: tokens.space[2] }}>
      <Tabs
        activeKey={modelsTabOf(pathname)}
        onChange={(k) => navigate(modelsTabPath(k as ModelsTab))}
        items={tabs.map((k) => ({ key: k, label: <span data-tab={k}>{t(LABEL[k])}</span> }))}
      />
    </nav>
  )
}

/** /admin/models：有 admin.ai 时为模型页；否则跳到第一个能看的页签（分级管理员、审计员）。 */
export function ModelsHome() {
  const perms = usePermissionSet()
  if (!perms) return null
  const home = modelsHome(perms.abilities)
  if (home !== 'models') return <Navigate to={home} replace />
  return (
    <ModelsShell tab="models">
      <AiModelPage />
    </ModelsShell>
  )
}

/** /admin/models/billing：计费与用量。 */
export function ModelsBillingPage() {
  return (
    <ModelsShell tab="billing">
      <BillingPage />
    </ModelsShell>
  )
}

/** /admin/models/usage：部门用量。 */
export function ModelsUsagePage() {
  return (
    <ModelsShell tab="usage">
      <DeptUsagePage />
    </ModelsShell>
  )
}
