import { describe, expect, it } from 'vitest'
import { brandCopy } from './brand.ts'
import { createI18n, resources, supportedLocales } from './index.ts'

function keys(obj: Record<string, unknown>, prefix = ''): string[] {
  return Object.entries(obj).flatMap(([k, v]) =>
    v !== null && typeof v === 'object' ? keys(v as Record<string, unknown>, `${prefix}${k}.`) : [`${prefix}${k}`],
  )
}

describe('i18n（第 12.7 节）', () => {
  it('支持 zh-CN 与 en-US', () => {
    expect(supportedLocales).toEqual(['zh-CN', 'en-US'])
  })

  it('两种语言的键集合一致', () => {
    expect(keys(resources['en-US']).sort()).toEqual(keys(resources['zh-CN']).sort())
  })

  it('没有空文案', () => {
    for (const lng of supportedLocales) {
      for (const k of keys(resources[lng])) {
        const v = k.split('.').reduce<unknown>((o, p) => (o as Record<string, unknown>)[p], resources[lng])
        expect(v, `${lng}:${k}`).not.toBe('')
      }
    }
  })

  it('实例之间互不影响：addResourceBundle 不写进共享的 resources', async () => {
    const a = await createI18n('zh-CN')
    a.addResourceBundle('zh-CN', 'translation', { common: { onlyInA: 'A' } }, true, false)
    const b = await createI18n('zh-CN')
    expect(a.exists('common.onlyInA')).toBe(true)
    expect(b.exists('common.onlyInA')).toBe(false)
    expect((resources['zh-CN'] as unknown as { common: Record<string, string> }).common.onlyInA).toBeUndefined()
  })

  it('createI18n 按语言返回文案，默认 zh-CN', async () => {
    const zh = await createI18n()
    expect(zh.t('common.yes')).toBe('是')
    const en = await createI18n('en-US')
    expect(en.t('common.yes')).toBe('Yes')
  })

  it('产品名与标语来自品牌目录 brand/i18n（ADR-047、ADR-446、ADR-447）', async () => {
    const zh = await createI18n()
    expect(zh.t('app.title')).toBe(brandCopy['zh-CN'].product)
    expect(zh.t('app.tagline')).toBe(brandCopy['zh-CN'].tagline)
    expect(zh.t('app.subTagline')).toBe(brandCopy['zh-CN'].subTagline)
    const en = await createI18n('en-US')
    expect(en.t('app.title')).toBe(brandCopy['en-US'].product)
    expect(en.t('app.tagline')).toBe(brandCopy['en-US'].tagline)
    expect(en.t('app.subTagline')).toBe(brandCopy['en-US'].subTagline)
  })

  it('未知语言回退到 zh-CN', async () => {
    const x = await createI18n('fr-FR')
    expect(x.t('common.yes')).toBe('是')
  })

  it('error.*：平台缺陷的统一文案带编号（ADR-041）', async () => {
    const zh = await createI18n()
    expect(zh.t('error.defect', { ref: 'abc' })).toBe('平台内部错误，已记录，编号 abc')
    expect(zh.t('error.defectNoRef')).toBe('平台内部错误，已记录')
    const en = await createI18n('en-US')
    expect(en.t('error.defect', { ref: 'abc' })).toContain('abc')
  })

  it('插值', async () => {
    const zh = await createI18n()
    expect(zh.t('confirm.expiresIn', { time: '00:30' })).toContain('00:30')
  })
})

describe('移动端文案（第 12.6 节）', () => {
  it('mobile.* 与登录页 IdP 入口文案', async () => {
    const zh = await createI18n()
    expect(zh.t('mobile.tab.todo')).toBe('待办')
    expect(zh.t('mobile.desktopOnly')).toBe('该字段请在桌面端编辑')
    expect(zh.t('login.sso')).toBe('其他登录方式')
    const en = await createI18n('en-US')
    expect(en.t('mobile.tab.todo')).toBe('To-do')
    expect(en.t('login.sso')).toBe('Other sign-in options')
  })
})

describe('仪表盘与保存的视图文案（第 12.3.2、12.9 节）', () => {
  it('dashboard.* 与 savedView.*', async () => {
    const zh = await createI18n()
    expect(zh.t('dashboard.count')).toBe('数量')
    expect(zh.t('savedView.saveAs')).toBe('另存为')
    expect(zh.t('savedView.errors.nameTaken')).toBe('已有同名视图')
    const en = await createI18n('en-US')
    expect(en.t('dashboard.fn.sum')).toBe('sum')
    expect(en.t('savedView.invalidSpec')).toBe('Some conditions are no longer valid')
  })
})
