import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient, MY_SKILLS_KEY } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import {
  CONNECTORS_KEY,
  type ConnectorCard,
  type ConnectorMine,
  catalogSkillGroups,
  employeeSkillGroups,
} from '../../../shared/connectors.ts'
import { renderHtml } from '../../../shared/testing.tsx'
import { ConnectorSkillGroupsView } from './ConnectorSkills.tsx'
import { MySkillsPage } from './MySkillsPage.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const skills = (c: string, t: string) => [
  { key: `${c}/overview`, name: 'overview', title: `${t}使用总览`, description: `第一次用${t}先读`, overview: true },
  { key: `${c}/im`, name: 'im', title: `${t}消息`, description: '找群、看聊天记录；发消息要员工确认', overview: false },
]

const card = (o: Partial<ConnectorCard>): ConnectorCard => ({
  name: 'lark',
  title: '飞书',
  vendor: '飞书',
  description: '',
  version: '1.0.101',
  iconData: '',
  abilities: [],
  status: 'available',
  statusText: '',
  hint: '',
  action: 'detail',
  mode: 'org',
  modeText: '',
  authOptions: [],
  enabled: true,
  ...o,
})

const mine: ConnectorMine = {
  customAllowed: false,
  items: [
    card({
      name: 'dingtalk',
      title: '钉钉',
      status: 'not_connected',
      skills: skills('dingtalk', '钉钉'),
      skillsActive: false,
      skillsHint: '授权钉钉后，助理会按这些技能帮你处理钉钉里的事',
    }),
    card({ skills: skills('lark', '飞书'), skillsActive: true }),
    card({ name: 'wecom', title: '企业微信', status: 'not_enabled', skills: [], skillsActive: false }),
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

describe('随连接器提供的技能（ADR-419）', () => {
  it('技能卡片只显示一句业务说明：官方说明里的英文路由提示、命令和字段名不出现在列表里（r7 走查）', async () => {
    const groups = [
      {
        name: 'lark',
        title: '飞书',
        active: true,
        hint: '',
        needsAction: false,
        skills: [
          {
            key: 'lark/mail',
            name: 'mail',
            title: '飞书邮件',
            description: '飞书邮箱：Use when user mentions 起草邮件',
            overview: false,
          },
          {
            key: 'lark/contact',
            name: 'contact',
            title: '飞书通讯录',
            description: '飞书通讯录:按姓名解析成 open_id,或反查。',
            overview: false,
          },
          {
            key: 'lark/cal',
            name: 'cal',
            title: '飞书日历',
            description: '飞书日历：管理日历日程和会议室。查看/搜索日程',
            overview: false,
          },
        ],
      },
    ]
    const html = await renderHtml(
      wrap(new QueryClient(), <ConnectorSkillGroupsView groups={groups} onOpen={() => {}} />),
    )
    expect(html).toContain('飞书日历：管理日历日程和会议室')
    expect(html).not.toContain('查看/搜索日程')
    expect(html).not.toContain('Use when')
    expect(html).not.toContain('open_id')
    expect(html).toContain('飞书通讯录')
  })

  it('员工分组：未开通的不列，已生效的排前面，未生效的给出去授权', () => {
    const g = employeeSkillGroups(mine)
    expect(g.map((x) => x.name)).toEqual(['lark', 'dingtalk'])
    expect(g[0]).toMatchObject({ active: true, needsAction: false, hint: '' })
    expect(g[1]).toMatchObject({ active: false, needsAction: true })
    expect(g[1]?.hint).toContain('授权钉钉')
    expect(employeeSkillGroups(undefined)).toEqual([])
  })

  it('管理员分组：目录里带技能的连接器都列出', () => {
    const g = catalogSkillGroups({
      dir: '',
      importCommand: '',
      // biome-ignore lint/suspicious/noExplicitAny: 测试只关心技能字段
      items: [{ name: 'lark', title: '飞书', skills: skills('lark', '飞书') } as any, { name: 'x', title: 'X' } as any],
    })
    expect(g.map((x) => x.name)).toEqual(['lark'])
    expect(g[0]?.active).toBe(true)
  })

  it('员工视图：标明“随飞书连接器提供”，未生效时有“去授权”，没有技术词', async () => {
    const html = await renderHtml(
      wrap(new QueryClient(), <ConnectorSkillGroupsView groups={employeeSkillGroups(mine)} onOpen={() => {}} />),
      'zh-CN',
      '/assistant/skills',
    )
    expect(html).toContain('随飞书连接器提供')
    expect(html).toContain('随钉钉连接器提供')
    expect(html).toContain('已生效')
    expect(html).toContain('暂未生效')
    expect(html).toContain('去授权')
    expect(html).toContain('飞书消息')
    expect(html).not.toContain('>lark/im') // 技能标识只在 data 属性里，不显示
    expect(html).not.toMatch(/CLI|token|OAuth|MCP/)
  })

  it('管理员视图：不显示员工的生效状态和去授权', async () => {
    const html = await renderHtml(
      wrap(new QueryClient(), <ConnectorSkillGroupsView groups={employeeSkillGroups(mine)} admin onOpen={() => {}} />),
      'zh-CN',
      '/admin/skills',
    )
    expect(html).toContain('随飞书连接器提供')
    expect(html).not.toContain('去授权')
    expect(html).not.toContain('暂未生效')
  })

  it('我的技能页带出连接器技能分组', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
    qc.setQueryData(MY_SKILLS_KEY, { items: [], mineCount: 0, mineLimit: 100 })
    qc.setQueryData(CONNECTORS_KEY, mine)
    const html = await renderHtml(wrap(qc, <MySkillsPage />), 'zh-CN', '/assistant/skills')
    expect(html).toContain('随连接器提供的技能')
    expect(html).toContain('随飞书连接器提供')
  })
})
