import { describe, expect, it } from 'vitest'
import { preferenceChanges, preferenceFormValues, preferencesToSave } from './preferences.ts'

describe('preferenceChanges（platform.ui.preferences.set 一次一个键）', () => {
  it('只提交变化的键；去掉的键以 null 删除', () => {
    expect(
      preferenceChanges(
        { theme: 'light', pageSize: 20, cols: { a: 1 } },
        { theme: 'dark', pageSize: 20, cols: { a: 1 } },
      ),
    ).toEqual([{ key: 'theme', value: 'dark' }])
    expect(preferenceChanges({ theme: 'light', density: 'compact' }, { theme: 'light' })).toEqual([
      { key: 'density', value: null },
    ])
    expect(preferenceChanges({}, { locale: 'en-US', pageSize: 50 })).toEqual([
      { key: 'locale', value: 'en-US' },
      { key: 'pageSize', value: 50 },
    ])
  })
})

describe('preferenceFormValues（下拉框不留空，显示当前生效的值）', () => {
  it('未设置的主题、语言、密度显示缺省值：浅色、当前界面语言、舒适', () => {
    expect(preferenceFormValues({}, 'zh-CN')).toEqual({
      theme: 'light',
      locale: 'zh-CN',
      density: 'comfortable',
    })
    expect(preferenceFormValues({}, 'en')).toMatchObject({ locale: 'en-US' })
  })
  it('已设置的值原样保留，其他键（如 pageSize、列宽）不丢', () => {
    expect(
      preferenceFormValues({ theme: 'system', locale: 'en-US', density: 'compact', pageSize: 50 }, 'zh-CN'),
    ).toEqual({ theme: 'system', locale: 'en-US', density: 'compact', pageSize: 50 })
  })
})

describe('默认首页偏好已移除（ADR-440：工作台已取消）', () => {
  it('表单初值不再包含 defaultHome；旧值留在偏好里不会被写回或改动', () => {
    expect('defaultHome' in preferenceFormValues({ defaultHome: 'workbench' }, 'zh-CN')).toBe(false)
    const next = preferencesToSave({ defaultHome: 'workbench' }, { theme: 'dark' })
    expect(next).toEqual({ defaultHome: 'workbench', theme: 'dark' })
    expect(preferenceChanges({ defaultHome: 'workbench' }, next)).toEqual([{ key: 'theme', value: 'dark' }])
  })
})
