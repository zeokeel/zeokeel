import { App } from 'antd'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { ConfirmButton, confirmPlan } from './ConfirmButton.tsx'

const html = (n: ReactNode) => renderToString(<App>{n}</App>)
const noop = () => {}

describe('confirmPlan（二次确认的统一规则，第 12.10.4 节）', () => {
  it('危险操作用对话框（Modal.confirm），确认按钮为红色，按钮文字默认与操作同名', () => {
    expect(confirmPlan({ danger: true, label: '删除' })).toEqual({ mode: 'modal', okDanger: true, okText: '删除' })
  })

  it('普通操作用气泡确认（Popconfirm），确认按钮为主色', () => {
    expect(confirmPlan({ label: '批准' })).toEqual({ mode: 'popconfirm', okDanger: false, okText: '批准' })
  })

  it('显式 okText 优先；操作名不是纯文本时不推断（用组件库默认 "确定"）', () => {
    expect(confirmPlan({ label: '删除', okText: '永久删除', danger: true }).okText).toBe('永久删除')
    expect(confirmPlan({ label: <span>删除</span> }).okText).toBeUndefined()
  })
})

describe('ConfirmButton 渲染', () => {
  it('危险操作渲染红色按钮，带 data-action', () => {
    const s = html(
      <ConfirmButton danger confirm={{ title: '删除这个日历？' }} onConfirm={noop} data-action="cal-delete">
        删除
      </ConfirmButton>,
    )
    expect(s).toContain('ant-btn-dangerous')
    expect(s).toContain('data-action="cal-delete"')
    expect(s).toMatch(/删\s?除/)
  })

  it('透传按钮类型、尺寸与禁用', () => {
    const s = html(
      <ConfirmButton type="primary" size="small" disabled confirm={{ title: '批准？' }} onConfirm={noop}>
        批准
      </ConfirmButton>,
    )
    expect(s).toContain('ant-btn-primary')
    expect(s).toContain('ant-btn-sm')
    expect(s).toMatch(/<button[^>]*disabled/)
  })
})
