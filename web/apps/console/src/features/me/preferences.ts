import type { UiPreferenceSet, UiPreferences } from '@zeokeel/api-client'

/** 两份偏好之间变化的键 → platform.ui.preferences.set 的输入（一次一个键；value 为 null 表示删除）。 */
export function preferenceChanges(current: UiPreferences, next: UiPreferences): UiPreferenceSet[] {
  const out: UiPreferenceSet[] = []
  for (const [key, value] of Object.entries(next)) {
    if (value !== undefined && JSON.stringify(current[key]) !== JSON.stringify(value)) out.push({ key, value })
  }
  for (const key of Object.keys(current)) {
    if (current[key] !== undefined && next[key] === undefined) out.push({ key, value: null })
  }
  return out
}

/**
 * 偏好表单的初值：未设置的主题、语言、密度显示当前生效的缺省值（浅色、当前界面语言、舒适），下拉框不留空；
 * 其他键原样保留（默认首页已在第八轮移除，旧值不再展示，也不再写回，ADR-440）。
 */
export function preferenceFormValues(current: UiPreferences, language: string): UiPreferences {
  // 旧的 defaultHome 不再出现在表单里（工作台已取消，ADR-440）；保存时原值保留在偏好中，不写回也不改动
  const { defaultHome: _legacy, ...rest } = current
  return {
    ...rest,
    theme: rest.theme ?? 'light',
    locale: rest.locale ?? (language.startsWith('en') ? 'en-US' : 'zh-CN'),
    density: rest.density ?? 'comfortable',
  }
}

/** 表单值 → 要保存的偏好：合并到当前偏好上，其他键不丢。 */
export function preferencesToSave(current: UiPreferences, values: UiPreferences): UiPreferences {
  return { ...current, ...values }
}
