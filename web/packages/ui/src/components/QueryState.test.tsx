import { errorFromResponse } from '@zeokeel/api-client'
import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { beforeAll, describe, expect, it } from 'vitest'
import { ZkThemeProvider } from '../theme/index.ts'
import { EmptyState } from './EmptyState.tsx'
import { type QueryLike, QueryState, queryEmpty } from './QueryState.tsx'

let i18n: Awaited<ReturnType<typeof createI18n>>
beforeAll(async () => {
  i18n = await createI18n('zh-CN')
})
const html = (n: ReactNode) =>
  renderToString(
    <I18nextProvider i18n={i18n}>
      <ZkThemeProvider>{n}</ZkThemeProvider>
    </I18nextProvider>,
  )

const q = (o: Partial<QueryLike>): QueryLike => ({
  isPending: false,
  isError: false,
  error: null,
  data: undefined,
  refetch: () => undefined,
  ...o,
})
const empty = <EmptyState title="还没有客户" action={<button type="button">新建客户</button>} />
const err500 = errorFromResponse(500, { code: 'internal', message: 'x' }, 'r-1')

describe('QueryState：加载、错误、空、内容只显示一种（ADR-130）', () => {
  it('加载中显示骨架', () => {
    const s = html(
      <QueryState query={q({ isPending: true })} empty={empty} isEmpty>
        内容
      </QueryState>,
    )
    expect(s).toContain('ant-skeleton')
    expect(s).not.toContain('还没有客户')
  })
  it('出错时只显示错误与重试，不显示 "还没有…·新建…" 空状态', () => {
    const s = html(
      <QueryState query={q({ isError: true, error: err500 })} empty={empty} isEmpty>
        内容
      </QueryState>,
    )
    expect(s).toContain('平台内部错误，已记录，编号 r-1')
    expect(s).toContain('重试')
    expect(s).not.toContain('还没有客户')
    expect(s).not.toContain('新建客户')
  })
  it('没有数据时显示空状态', () => {
    const s = html(
      <QueryState query={q({ data: [] })} empty={empty} isEmpty>
        内容
      </QueryState>,
    )
    expect(s).toContain('还没有客户')
    expect(s).not.toContain('内容')
  })
  it('有数据时显示内容；后台刷新失败但已有数据时仍显示内容', () => {
    expect(
      html(
        <QueryState query={q({ data: [1] })} empty={empty} isEmpty={false}>
          内容
        </QueryState>,
      ),
    ).toContain('内容')
    expect(
      html(
        <QueryState query={q({ data: [1], isError: true, error: err500 })} empty={empty} isEmpty={false}>
          内容
        </QueryState>,
      ),
    ).toContain('内容')
  })
})

describe('queryEmpty：表格空位（emptyText）在出错时显示错误而不是空状态', () => {
  it('出错 → 区块级错误态，带重试', () => {
    const s = html(queryEmpty(q({ isError: true, error: err500 }), empty))
    expect(s).toContain('data-size="inline"')
    expect(s).toContain('重试')
    expect(s).not.toContain('还没有客户')
  })
  it('403 → 只说明原因，不提供重试', () => {
    const e = errorFromResponse(403, { code: 'forbidden', message: '无权查看', retryable: false })
    const s = html(queryEmpty(q({ isError: true, error: e }), empty))
    expect(s).toContain('无权查看')
    expect(s).not.toContain('重试')
  })
  it('未出错 → 原空状态', () => {
    expect(html(queryEmpty(q({ data: [] }), empty))).toContain('还没有客户')
  })
})
