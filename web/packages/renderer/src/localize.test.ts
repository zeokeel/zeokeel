import { describe, expect, it } from 'vitest'
import { localizeManifest, pickTitle } from './localize.ts'
import type { UiManifest } from './manifest.ts'

describe('pickTitle（按用户语言选显示名，第 5.3.1 节，ADR-052）', () => {
  const titles = { 'en-US': 'Customer', 'zh-TW': '客戶' }
  it('完全相同的语言标记优先', () => {
    expect(pickTitle('客户', titles, 'en-US')).toBe('Customer')
    expect(pickTitle('客户', titles, 'zh-TW')).toBe('客戶')
    expect(pickTitle('Customer', { 'en-GB': 'Customer (UK)' }, 'en-GB', 'en-US')).toBe('Customer (UK)')
  })
  it('其次取主语言相同的项（按键排序的第一项），大小写不敏感', () => {
    expect(pickTitle('客户', titles, 'en-GB')).toBe('Customer')
    expect(pickTitle('客户', titles, 'en')).toBe('Customer')
    expect(pickTitle('客户', { 'en-US': 'A', 'en-AU': 'B' }, 'en-GB')).toBe('B')
    expect(pickTitle('客户', titles, 'EN-us')).toBe('Customer')
  })
  it('用户语言与应用默认语言（title 的语言）主语言相同时用 title', () => {
    expect(pickTitle('客户', titles, 'zh-CN')).toBe('客户')
    expect(pickTitle('客户', { 'en-US': 'Customer' }, 'zh-HK')).toBe('客户')
    expect(pickTitle('Customer', { 'zh-CN': '客户' }, 'en-GB', 'en-US')).toBe('Customer')
    expect(pickTitle('Customer', { 'zh-CN': '客户' }, 'zh-TW', 'en-US')).toBe('客户')
  })
  it('没有匹配或没有 titles 时回落 title', () => {
    expect(pickTitle('客户', undefined, 'en-US')).toBe('客户')
    expect(pickTitle(undefined, titles, 'fr-FR')).toBeUndefined()
    expect(pickTitle('客户', { 'en-US': '' }, 'en-US')).toBe('客户')
  })
})

const manifest: UiManifest = {
  objects: {
    customer: {
      title: '客户',
      titles: { 'en-US': 'Customer' },
      schema: {
        type: 'object',
        properties: {
          name: { type: 'string', title: '名称', 'x-zeokeel-titles': { 'en-US': 'Name' } },
          level: { type: 'string', title: '等级' },
        },
      },
      stateMachine: {
        field: 'level',
        transitions: [
          {
            name: 'up',
            title: '升级',
            from: ['a'],
            to: 'b',
            input: {
              type: 'object',
              properties: { why: { type: 'string', title: '原因', 'x-zeokeel-titles': { 'en-US': 'Reason' } } },
            },
          },
        ],
      },
    },
  },
  views: { pool: { title: '公海', titles: { 'en-US': 'Pool' }, spec: { object: 'customer', type: 'table' } } },
  forms: { f: { title: '表单', titles: { 'en-US': 'Form' }, spec: { object: 'customer' } } },
  printTemplates: {
    card: { title: '客户卡片', titles: { 'en-US': 'Customer Card' }, object: 'customer', mode: 'record' },
  },
  actions: {
    claim: {
      title: '领取',
      titles: { 'en-US': 'Claim' },
      object: 'customer',
      kind: 'mutation',
      risk: 'low',
      confirm: 'none',
      bulk: true,
      input: {
        type: 'object',
        properties: { note: { type: 'string', title: '说明', 'x-zeokeel-titles': { 'en-US': 'Note' } } },
      },
      output: {
        type: 'object',
        properties: { n: { type: 'integer', title: '数量', 'x-zeokeel-titles': { 'en-US': 'Count' } } },
      },
    },
  },
  app: {
    key: 'crm',
    title: '客户关系管理',
    titles: { 'en-US': 'CRM' },
    branding: {
      title: '客户关系管理',
      primaryColor: '#000',
      navLayout: 'sidebar',
      home: 'auto',
      density: 'comfortable',
    },
    env: 'prod',
    launched: true,
  },
}

describe('localizeManifest', () => {
  it('把对象、字段、视图、表单、动作、流转参数、应用的 title 换成用户语言', () => {
    const m = localizeManifest(manifest, 'en-US')
    const c = m.objects.customer
    expect(c?.title).toBe('Customer')
    expect(c?.schema.properties?.name?.title).toBe('Name')
    expect(c?.schema.properties?.level?.title).toBe('等级')
    expect(c?.stateMachine?.transitions[0]?.input?.properties?.why?.title).toBe('Reason')
    expect(m.views?.pool?.title).toBe('Pool')
    expect(m.forms?.f?.title).toBe('Form')
    expect(m.printTemplates?.card?.title).toBe('Customer Card')
    expect(m.actions?.claim?.title).toBe('Claim')
    expect(m.actions?.claim?.input?.properties?.note?.title).toBe('Note')
    expect(m.actions?.claim?.output?.properties?.n?.title).toBe('Count')
    expect(m.app?.title).toBe('CRM')
  })
  it('应用默认语言为 en-US 时，en 用户看 title，zh-CN 用户看 titles', () => {
    const app = manifest.app
    if (!app) throw new Error('夹具缺少 app')
    const m: UiManifest = {
      ...manifest,
      app: { ...app, defaultLocale: 'en-US' },
      objects: { c: { title: 'Customer', titles: { 'zh-CN': '客户' }, schema: { type: 'object' } } },
    }
    expect(localizeManifest(m, 'en-GB').objects.c?.title).toBe('Customer')
    expect(localizeManifest(m, 'zh-CN').objects.c?.title).toBe('客户')
  })
  it('默认语言下内容不变（返回同一对象），且不修改输入', () => {
    expect(localizeManifest(manifest, 'zh-CN')).toBe(manifest)
    localizeManifest(manifest, 'en-US')
    expect(manifest.objects.customer?.title).toBe('客户')
    expect(manifest.objects.customer?.schema.properties?.name?.title).toBe('名称')
  })
})
