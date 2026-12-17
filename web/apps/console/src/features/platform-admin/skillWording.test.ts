import { describe, expect, it } from 'vitest'
import { createConsoleI18n } from '../../shared/i18n.ts'

// U6（ADR-370）：中文界面统一叫 "技能"，不出现 "Skill"；"YAML" 只出现在高级选项里。
function walk(o: unknown, path: string[] = [], out: [string, string][] = []): [string, string][] {
  if (typeof o === 'string') out.push([path.join('.'), o])
  else if (o && typeof o === 'object') for (const [k, v] of Object.entries(o)) walk(v, [...path, k], out)
  return out
}

describe('中文界面的 "技能" 用词（U6，ADR-370）', () => {
  it('中文文案里没有 "Skill"', async () => {
    const i18n = await createConsoleI18n('zh-CN')
    const all = walk(i18n.getResourceBundle('zh-CN', 'translation'))
    // 高级选项里解释 YAML 字段时可以出现字面量 "kind: Skill"
    const ALLOW = new Set(['skillsAdmin.form.specHint'])
    const hits = all.filter(([k, v]) => /Skill/.test(v) && !ALLOW.has(k)).map(([k, v]) => `${k}: ${v}`)
    expect(hits).toEqual([])
  })
  it('技能管理页的主视图文案不出现 "YAML"（只在高级选项里）', async () => {
    const i18n = await createConsoleI18n('zh-CN')
    const all = walk(i18n.getResourceBundle('zh-CN', 'translation'))
    const ADVANCED = /^skillsAdmin\.(form\.(spec|specHint|advanced\w*|fillExample)|err\.spec\w*)$/
    const hits = all
      .filter(([k, v]) => k.startsWith('skillsAdmin.') && /YAML/.test(v) && !ADVANCED.test(k))
      .map(([k, v]) => `${k}: ${v}`)
    expect(hits).toEqual([])
  })
})
