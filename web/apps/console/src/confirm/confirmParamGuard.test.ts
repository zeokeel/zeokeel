import { paramRows } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { createConsoleI18n } from '../shared/i18n.ts'
import known from './knownConfirmCaps.json'

// 守卫（N1，ADR-373）：助理可调用、可能弹确认卡的平台写能力，确认卡的参数表不显示英文键名。
// 能力与参数清单由 Go 测试 TestKnownConfirmCapsFixtureInSync 从能力目录生成并保持同步。
const fmt = { locale: 'zh-CN', timeZone: 'Asia/Shanghai', yes: '是', no: '否' }
const IDENT = /^[A-Za-z_][A-Za-z0-9_]*$/

describe('确认卡不显示原始键名（已知能力）', async () => {
  for (const lng of ['zh-CN', 'en-US']) {
    const i18n = await createConsoleI18n(lng)
    const label = (k: string, p?: Record<string, unknown>) => (i18n.exists(k) ? i18n.t(k, p ?? {}) : undefined)
    it(`${lng}：${known.length} 个能力的每个参数都有业务名称`, () => {
      expect(known.length).toBeGreaterThan(50)
      const raw: string[] = []
      for (const cap of known) {
        const rows = paramRows(
          cap.params.map((name) => ({ name, title: name, value: 'x' })),
          [],
          fmt,
          { capabilityId: cap.id, label },
        )
        for (const r of rows) {
          if (r.title === r.name || (lng === 'zh-CN' && IDENT.test(r.title)))
            raw.push(`${cap.id}.${r.name} → ${r.title}`)
        }
      }
      expect(raw).toEqual([])
    })
  }
})
