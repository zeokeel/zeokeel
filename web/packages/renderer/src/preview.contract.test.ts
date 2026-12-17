// 预览 manifest 与后端 <app>.ui.manifest（应用管理员视角）的契约测试：fixture 取自真实后端（第 14.6 节第 ③ 步）。
import { describe, expect, it } from 'vitest'
import { manifestFromDsl } from './preview.ts'

type Fixture = { app: string; content: unknown; manifest: Record<string, unknown> }
// fixture 由 Vite 在构建期收集（不依赖 node:fs，renderer 只用浏览器类型）
const fixtures = Object.values(
  import.meta.glob<Fixture>('./__fixtures__/preview-*.json', { eager: true, import: 'default' }),
) as Fixture[]

type Def = { id?: string; title?: string; spec: { object?: string; type?: string } }
// 视图 / 表单只比较身份与归属：spec 由后端按 Go 类型重新序列化（如列 "a" → {field: "a"}），渲染器两种写法都接受
const defs = (m: unknown) =>
  Object.fromEntries(
    Object.entries((m ?? {}) as Record<string, Def>).map(([k, v]) => [
      k,
      { id: v.id, title: v.title, object: v.spec.object, type: v.spec.type },
    ]),
  )
// 只比较由 DSL 决定的部分；etag、snapshot、user、站点环境与上线状态由后端运行时决定
const pick = (m: Record<string, unknown>) => ({
  objects: m.objects,
  views: defs(m.views),
  forms: defs(m.forms),
  navigation: m.navigation,
  timeZone: m.timeZone,
})

describe('manifestFromDsl 与后端 ui.manifest 一致（admin 视角）', () => {
  it('有 fixture', () => expect(fixtures.length).toBeGreaterThan(0))
  for (const f of fixtures) {
    it(f.app, () => {
      const got = JSON.parse(JSON.stringify(manifestFromDsl(f.app, f.content))) as Record<string, unknown>
      expect(pick(got)).toEqual(pick(f.manifest))
    })
  }
})
