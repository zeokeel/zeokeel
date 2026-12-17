import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { beforeAll, describe, expect, it } from 'vitest'
import { type RowAction, RowActions, splitRowActions } from './RowActions.tsx'

let i18n: Awaited<ReturnType<typeof createI18n>>
beforeAll(async () => {
  i18n = await createI18n('zh-CN')
})

function html(node: ReactNode): string {
  return renderToString(
    <I18nextProvider i18n={i18n}>
      <App>{node}</App>
    </I18nextProvider>,
  )
}

const noop = () => {}
const keys = (xs: readonly RowAction[]) => xs.map((x) => x.key)

describe('splitRowActions（表格行内操作收敛，第 12.10.4 节 DataTable 约定）', () => {
  const edit: RowAction = { key: 'edit', label: '编辑', onClick: noop }
  const reset: RowAction = { key: 'reset', label: '重置密码', onClick: noop }
  const revoke: RowAction = { key: 'revoke', label: '强制下线', onClick: noop }
  const del: RowAction = { key: 'delete', label: '删除', danger: true, onClick: noop, confirm: { title: '删除？' } }

  it('默认只外露 1 个操作，其余进 "更多"', () => {
    const s = splitRowActions([edit, reset, revoke])
    expect(keys(s.inline)).toEqual(['edit'])
    expect(keys(s.menu)).toEqual(['reset', 'revoke'])
  })

  it('最多外露 2 个（传入更大的值也按 2 处理）', () => {
    const s = splitRowActions([edit, reset, revoke], 5)
    expect(keys(s.inline)).toEqual(['edit', 'reset'])
    expect(keys(s.menu)).toEqual(['revoke'])
  })

  it('危险操作永不外露，排在菜单最后', () => {
    const s = splitRowActions([del, edit, reset], 2)
    expect(keys(s.inline)).toEqual(['edit', 'reset'])
    expect(keys(s.menu)).toEqual(['delete'])
    expect(keys(splitRowActions([del, reset, edit], 1).menu)).toEqual(['edit', 'delete'])
  })

  it('不可用的操作不外露（不出现一排灰块），在菜单中带原因', () => {
    const s = splitRowActions([{ ...edit, disabledReason: '不能编辑自己' }, reset])
    expect(keys(s.inline)).toEqual(['reset'])
    expect(keys(s.menu)).toEqual(['edit'])
  })

  it('hidden 的操作不显示', () => {
    const s = splitRowActions([{ ...edit, hidden: true }, reset])
    expect(keys(s.inline)).toEqual(['reset'])
    expect(s.menu).toEqual([])
    expect(s.placeholders).toEqual([])
  })

  it('本行的外露操作不可用或不适用时留出同宽的占位，"⋯" 与其他行对齐（ADR-140）', () => {
    const s = splitRowActions([{ ...edit, hidden: true }, { ...reset, disabledReason: '系统账号' }, del])
    expect(s.inline).toEqual([])
    expect(keys(s.placeholders)).toEqual(['edit'])
    expect(splitRowActions([edit, reset, del]).placeholders).toEqual([])
  })
})

describe('RowActions 渲染', () => {
  it('外露操作是文字链接按钮；其余收进 "更多操作" 图标按钮', () => {
    const out = html(
      <RowActions
        actions={[
          { key: 'edit', label: '编辑', onClick: noop, action: 'user-edit' },
          { key: 'reset', label: '重置密码', onClick: noop },
          { key: 'delete', label: '删除', danger: true, onClick: noop, confirm: { title: '删除？' } },
        ]}
      />,
    )
    expect(out).toContain('data-zk="row-actions"')
    expect(out).toMatch(
      /<button[^>]*(ant-btn-link[^>]*data-action="user-edit"|data-action="user-edit"[^>]*ant-btn-link)/,
    )
    expect(out).toContain('编辑')
    // 菜单项不在初始 HTML 中（点开才渲染）
    expect(out).not.toContain('重置密码')
    expect(out).not.toContain('ant-btn-dangerous')
    expect(out).toContain('aria-label="更多操作"')
  })

  it('没有需要收起的操作时不显示 "更多"', () => {
    const out = html(<RowActions actions={[{ key: 'edit', label: '编辑', onClick: noop }]} />)
    expect(out).not.toContain('更多操作')
  })

  it('占位不可见、不可聚焦，不被读屏读出', () => {
    const out = html(
      <RowActions
        actions={[
          { key: 'edit', label: '编辑', hidden: true },
          { key: 'reset', label: '重置密码', disabledReason: '系统账号' },
        ]}
      />,
    )
    expect(out).toMatch(
      /data-zk="row-action-placeholder"[^>]*aria-hidden="true"|aria-hidden="true"[^>]*data-zk="row-action-placeholder"/,
    )
    expect(out).toMatch(/data-zk="row-action-placeholder"[^>]*style="[^"]*visibility:hidden/)
    expect(out).toContain('aria-label="更多操作"')
  })

  it('没有任何可见操作时不渲染', () => {
    expect(html(<RowActions actions={[{ key: 'x', label: 'x', hidden: true }]} />)).not.toContain('row-actions')
  })
})
