import { describe, expectTypeOf, it } from 'vitest'
import type {
  FormResource,
  InboundResource,
  NavigationResource,
  ObjectResource,
  PrintTemplateResource,
  PublicFormResource,
  ViewResource,
} from './index.ts'

describe('生成的类型', () => {
  it('View 的 type 为枚举', () => {
    expectTypeOf<ViewResource['spec']['type']>().toEqualTypeOf<
      'table' | 'kanban' | 'calendar' | 'dashboard' | 'detail' | 'pivot' | 'gantt' | 'tree'
    >()
  })

  it('M4 新 kind 可用', () => {
    expectTypeOf<InboundResource['kind']>().toEqualTypeOf<'Inbound'>()
    expectTypeOf<PublicFormResource['spec']['object']>().toEqualTypeOf<string>()
    expectTypeOf<PrintTemplateResource['kind']>().toEqualTypeOf<'PrintTemplate'>()
  })

  it('Form 的 uischema、Navigation 的 items、Object 的 schema 可用', () => {
    expectTypeOf<FormResource['spec']['object']>().toEqualTypeOf<string>()
    expectTypeOf<NavigationResource['spec']['items']>().toBeArray()
    expectTypeOf<ObjectResource['kind']>().toEqualTypeOf<'Object'>()
  })
})
