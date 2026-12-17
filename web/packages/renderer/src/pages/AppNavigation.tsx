import { Skeleton } from 'antd'
import { useManifest } from '../context.tsx'
import { NavigationMenu } from '../NavigationMenu.tsx'
import { navEntries } from '../navigation.ts'
import { useSiteBase } from '../site.tsx'

// ---------- 导航 ----------

/** 应用侧边栏：Navigation（第 5.12 节）；无 Navigation 时列出可读对象。 */
export function AppNavigation({
  app,
  selected,
  onNavigate,
}: {
  app: string
  selected?: string
  onNavigate: (to: string) => void
}) {
  const manifest = useManifest(app)
  const base = useSiteBase(app)
  if (!manifest.data) return manifest.isPending ? <Skeleton active paragraph={{ rows: 4 }} /> : null
  return <NavigationMenu entries={navEntries(app, manifest.data, base)} selected={selected} onNavigate={onNavigate} />
}
