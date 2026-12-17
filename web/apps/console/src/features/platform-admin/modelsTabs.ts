// 模型与计费的页签（第 12.11.1 节，ADR-421）：只被按需加载的 ModelsHome 引用。
import { MODELS_BILLING_PATH, MODELS_PATH, MODELS_USAGE_PATH } from './adminPaths.ts'

export type ModelsTab = 'models' | 'billing' | 'usage'

const TAB_ABILITY: ReadonlyArray<[ModelsTab, string, string]> = [
  ['models', 'admin.ai', MODELS_PATH],
  ['billing', 'admin.billing', MODELS_BILLING_PATH],
  ['usage', 'admin.usage', MODELS_USAGE_PATH],
]

/** 能看到的页签（按平台权限集）。 */
export function modelsTabs(abilities: readonly string[]): ModelsTab[] {
  return TAB_ABILITY.filter(([, a]) => abilities.includes(a)).map(([k]) => k)
}

export function modelsTabPath(tab: ModelsTab): string {
  return TAB_ABILITY.find(([k]) => k === tab)?.[2] ?? MODELS_PATH
}

/** 当前页签（按路径）。 */
export function modelsTabOf(pathname: string): ModelsTab {
  if (pathname.startsWith(MODELS_BILLING_PATH)) return 'billing'
  if (pathname.startsWith(MODELS_USAGE_PATH)) return 'usage'
  return 'models'
}

/** 入口 /admin/models：有 admin.ai 时显示模型页（'models'），否则返回第一个能看的页签地址。 */
export function modelsHome(abilities: readonly string[]): 'models' | string {
  const tabs = modelsTabs(abilities)
  if (tabs.length === 0 || tabs[0] === 'models') return 'models'
  return modelsTabPath(tabs[0] as ModelsTab)
}
