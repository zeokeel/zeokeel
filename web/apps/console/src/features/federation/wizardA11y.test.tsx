import type { ApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { emptyConnectDraft } from './mcpAuth.ts'
import { emptyStdioDraft } from './myMcpStdio.ts'
import { RemoteMcpForm } from './RemoteMcpForm.tsx'
import { StdioMcpForm } from './StdioMcpForm.tsx'

// 自定义连接向导的表单无障碍（r7 遗留 1）：每个字段标题都关联到对应的输入框，
// 每个输入框都有可读的名称（关联的 label 或 aria-label），读屏软件能读出 "名称，编辑框"。

const client = { call: () => new Promise(() => {}) } as unknown as ApiClient
const wrap = (n: ReactNode) =>
  renderHtml(
    <RendererProvider client={client}>
      <App>{n}</App>
    </RendererProvider>,
  )

const attr = (tag: string, name: string) => tag.match(new RegExp(`\\s${name}="([^"]*)"`))?.[1]

/** 表单项的 label 都有 for，且 for 指向页面里存在的元素；所有可输入的控件都有名称。 */
function expectLabelled(html: string) {
  const labels = [...html.matchAll(/<label[^>]*>/g)].map((m) => m[0]).filter((l) => l.includes('ant-form-item'))
  expect(labels.length).toBeGreaterThan(0)
  const fors = new Set<string>()
  for (const l of labels) {
    const f = attr(l, 'for')
    expect(f, `表单项标题没有关联输入框：${l}`).toBeTruthy()
    expect(html, `label for="${f}" 找不到对应的元素`).toContain(`id="${f}"`)
    fors.add(f as string)
  }
  const controls = [...html.matchAll(/<(input|textarea)\b[^>]*>/g)]
    .map((m) => m[0])
    .filter((c) => !/type="(hidden|radio)"/.test(c))
  expect(controls.length).toBeGreaterThan(0)
  for (const c of controls) {
    const id = attr(c, 'id')
    const named = (id && fors.has(id)) || attr(c, 'aria-label') || attr(c, 'aria-labelledby')
    expect(named, `输入框没有可读的名称：${c}`).toBeTruthy()
  }
  // 单选组：用 aria-labelledby 指向字段标题
  for (const g of html.matchAll(/<div[^>]*class="[^"]*ant-radio-group[^"]*"[^>]*>/g)) {
    const by = attr(g[0], 'aria-labelledby')
    expect(by, `单选组没有名称：${g[0]}`).toBeTruthy()
    expect(html).toContain(`id="${by}"`)
  }
}

describe('自定义连接向导：label 与输入框关联（r7 遗留 1）', () => {
  it('网络地址方式：名称、地址、令牌、高级选项里的每个字段都有关联', async () => {
    const d = { ...emptyConnectDraft(), clientId: 'abc', headers: [{ name: 'X-Key', value: '' }] }
    const html = await wrap(
      <RemoteMcpForm
        d={d}
        set={() => {}}
        show={() => undefined}
        disabled={false}
        phase="needToken"
        result={{ result: 'need_token', callbackUrl: 'https://p.example.com/cb' }}
        showToken
        onShowToken={() => {}}
        advanced={['advanced']}
        onAdvanced={() => {}}
        onSubmit={() => {}}
      />,
    )
    expect(html).toContain('data-field="title"')
    expect(html).toContain('data-field="clientSecret"')
    expect(html).toMatch(/ant-radio-group[^>]*aria-labelledby=|aria-labelledby=[^>]*ant-radio-group/)
    expectLabelled(html)
  })

  it('在电脑环境里运行：名称、启动命令、环境变量、更多设置的每个字段都有关联', async () => {
    const d = { ...emptyStdioDraft(), env: [{ name: 'API_KEY', value: '' }] }
    const html = await wrap(<StdioMcpForm d={d} set={() => {}} touched={false} />)
    expect(html).toContain('data-field="command"')
    expect(html).toContain('data-field="timeout"')
    expectLabelled(html)
  })
})
