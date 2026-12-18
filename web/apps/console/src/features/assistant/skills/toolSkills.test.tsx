import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient, MY_SKILLS_KEY } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../../shared/testing.tsx'
import { MySkillsPage } from './MySkillsPage.tsx'
import { TOOL_SKILLS_KEY, ToolSkillGroupsView, type ToolSkillList, toggleToolSkill } from './ToolSkills.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const list: ToolSkillList = {
  available: true,
  tools: [
    {
      name: 'officecli',
      title: 'OfficeCLI',
      license: 'Apache-2.0',
      skills: [
        {
          key: 'officecli/word',
          name: 'word',
          title: 'Word 文档',
          description: '读写 .docx：Use when the user asks',
          enabled: true,
        },
        { key: 'officecli/excel', name: 'excel', title: 'Excel 表格', description: '读写 .xlsx', enabled: false },
      ],
    },
  ],
}

function wrap(qc: QueryClient, node: ReactNode) {
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <App>{node}</App>
      </RendererProvider>
    </QueryClientProvider>
  )
}

describe('随助理电脑提供的技能（ADR-459）', () => {
  it('按工具分组，每项有开关；描述只取业务说明', async () => {
    const html = await renderHtml(
      wrap(new QueryClient(), <ToolSkillGroupsView data={list} onOpen={() => {}} onToggle={() => {}} />),
    )
    expect(html).toContain('随助理电脑提供的技能')
    expect(html).toContain('OfficeCLI')
    expect(html).toContain('Word 文档')
    expect(html).toContain('读写 .docx')
    expect(html).not.toContain('Use when')
    expect(html.match(/role="switch"/g)?.length).toBe(2)
    expect(html).toContain('data-key="officecli/excel"')
  })

  it('助理电脑不可用时给出说明，不列技能', async () => {
    const html = await renderHtml(
      wrap(
        new QueryClient(),
        <ToolSkillGroupsView data={{ available: false, tools: [] }} onOpen={() => {}} onToggle={() => {}} />,
      ),
    )
    expect(html).toContain('助理电脑当前不可用')
    expect(html).not.toContain('role="switch"')
  })

  it('英文界面', async () => {
    const html = await renderHtml(
      wrap(new QueryClient(), <ToolSkillGroupsView data={list} onOpen={() => {}} onToggle={() => {}} />),
      'en-US',
    )
    expect(html).toContain('Skills from the assistant')
    expect(html).toContain('Provided by OfficeCLI')
  })

  it('管理员视图：只读，不显示开关', async () => {
    const html = await renderHtml(
      wrap(new QueryClient(), <ToolSkillGroupsView data={list} admin onOpen={() => {}} onToggle={() => {}} />),
    )
    expect(html).toContain('Word 文档')
    expect(html).not.toContain('role="switch"')
    expect(html).toContain('员工可以在')
  })

  it('toggleToolSkill 只改对应一项', () => {
    const next = toggleToolSkill(list, 'officecli/excel', true)
    expect(next.tools[0]?.skills.map((s) => s.enabled)).toEqual([true, true])
    expect(list.tools[0]?.skills[1]?.enabled).toBe(false)
  })

  it('我的技能页带出工具技能分组', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
    qc.setQueryData(MY_SKILLS_KEY, { items: [], mineCount: 0, mineLimit: 100 })
    qc.setQueryData(TOOL_SKILLS_KEY, list)
    const html = await renderHtml(wrap(qc, <MySkillsPage />), 'zh-CN', '/assistant/skills')
    expect(html).toContain('随助理电脑提供的技能')
  })
})
