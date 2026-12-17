import { describe, expect, it } from 'vitest'
import { aboutText, askFromSearch, askHref, bytesToBase64, siteAskContext } from './ask.ts'

describe('移动端站点 "问助理" 的页面上下文（ADR-263）', () => {
  it('由站点路径推出上下文：应用、对象、记录、视图', () => {
    expect(siteAskContext('/a/crm')).toEqual({ app: 'crm' })
    expect(siteAskContext('/a/crm/objects/customer')).toEqual({ app: 'crm', object: 'customer' })
    expect(siteAskContext('/a/crm/objects/customer/0193')).toEqual({ app: 'crm', object: 'customer', recordId: '0193' })
    expect(siteAskContext('/a/crm/objects/customer/0193/edit')).toEqual({
      app: 'crm',
      object: 'customer',
      recordId: '0193',
    })
    expect(siteAskContext('/a/crm/objects/customer/new')).toEqual({ app: 'crm', object: 'customer' })
    expect(siteAskContext('/t/crm/views/pipeline')).toEqual({ app: 'crm', view: 'pipeline' })
    expect(siteAskContext('/assistant')).toBeUndefined()
  })

  it('问助理地址带上文字与上下文并要求发送；新对话页还原', () => {
    const href = askHref('这个客户最近有什么商机？', { app: 'crm', object: 'customer', recordId: '0193' })
    expect(href.startsWith('/assistant/new?')).toBe(true)
    const back = askFromSearch(new URLSearchParams(href.split('?')[1]))
    expect(back).toEqual({
      text: '这个客户最近有什么商机？',
      context: { app: 'crm', object: 'customer', recordId: '0193' },
      send: true,
    })
    expect(askFromSearch(new URLSearchParams('q=hi'))).toEqual({ text: 'hi', context: undefined, send: false })
  })

  it('"关于：" 一行用显示名，记录显示为 "当前记录"', () => {
    expect(
      aboutText({ app: 'crm', object: 'customer', recordId: 'x' }, { app: '客户管理', object: '客户' }, '当前记录'),
    ).toBe('客户管理 · 客户 · 当前记录')
    expect(aboutText({ app: 'crm' }, {}, '当前记录')).toBe('crm')
  })
})

describe('移动端上传（ADR-263）', () => {
  it('字节转 base64', () => {
    expect(bytesToBase64(new TextEncoder().encode('hi'))).toBe('aGk=')
  })
})
