import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { SkillEditorForm } from './SkillsAdminPage.tsx'
import { buildSkillSpec } from './skillBasic.ts'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })
const wrap = (node: ReactNode) => {
  const qc = new QueryClient()
  qc.setQueryData(['capabilities'], [{ id: 'crm.contract.get', title: '查看合同', app: 'crm' }])
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <App>{node}</App>
      </RendererProvider>
    </QueryClientProvider>
  )
}
const noop = () => {}
const text = (html: string) => html.replace(/<[^>]+>/g, ' ')

describe('技能编辑：业务表单为主，YAML 是高级选项（U6，ADR-370）', () => {
  it('新建：填 "技能名称 / 什么时候用 / 怎么做 / 可以使用的操作"，不直接露出 YAML 文本框', async () => {
    const html = await renderHtml(
      wrap(
        <SkillEditorForm
          mode="create"
          initial={{ name: '', spec: '', scopeLevel: 'org' }}
          orgAdmin={false}
          scope={undefined}
          item={null}
          onClose={noop}
          onSaved={noop}
        />,
      ),
    )
    for (const zk of ['skill-title-input', 'skill-when-input', 'skill-prompt-input', 'skill-caps-select'])
      expect(html).toContain(`data-zk="${zk}"`)
    expect(html).not.toContain('data-zk="skill-spec-input"')
    expect(html).not.toContain('data-zk="skill-name-input"')
    const t = text(html)
    expect(t).toContain('技能名称')
    expect(t).toContain('什么时候用')
    expect(t).toContain('怎么做')
    expect(t).toContain('高级选项')
    expect(t).not.toMatch(/Skill|metadata|apiVersion/)
  })

  it('编辑由业务表单创建的技能：表单回填，不显示 YAML', async () => {
    const spec = buildSkillSpec(
      'contract-review',
      { title: '合同审核', when: '审核合同时', prompt: '先读合同', capabilities: ['crm.contract.get'] },
      'paas.example.com/v1',
    )
    const html = await renderHtml(
      wrap(
        <SkillEditorForm
          mode="update"
          initial={{ name: 'contract-review', spec, scopeLevel: 'org' }}
          orgAdmin={false}
          scope={undefined}
          item={null}
          onClose={noop}
          onSaved={noop}
        />,
      ),
    )
    expect(html).toContain('value="合同审核"')
    expect(html).toContain('审核合同时')
    expect(html).toContain('先读合同')
    expect(html).toContain('查看合同')
    expect(html).not.toContain('data-zk="skill-spec-input"')
  })

  it('编辑手写的定义（含业务表单不支持的字段）：直接打开高级编辑，并说明原因', async () => {
    const spec =
      'apiVersion: paas.example.com/v1\nkind: Skill\nmetadata:\n  name: t\n  title: 示例\nspec:\n  when: x\n  capabilities: []\n  prompt: y\n  resources: [a]\n'
    const html = await renderHtml(
      wrap(
        <SkillEditorForm
          mode="update"
          initial={{ name: 't', spec, scopeLevel: 'org' }}
          orgAdmin={false}
          scope={undefined}
          item={null}
          onClose={noop}
          onSaved={noop}
        />,
      ),
    )
    expect(html).toContain('data-zk="skill-spec-input"')
    expect(html).toContain('data-zk="skill-yaml-only"')
    expect(html).not.toContain('data-zk="skill-title-input"')
  })
})
